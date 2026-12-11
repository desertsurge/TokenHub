package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"gorm.io/gorm"
)

func (s *GormStore) GetGatewayUserQuotaOverride(tenantID, principalID string) (GatewayUserQuotaOverride, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var result GatewayUserQuotaOverride
	err := s.db.Joins("JOIN gateway_tenants AS gt ON gt.external_tenant_id = gateway_user_quota_overrides.tenant_external_id").
		Joins("JOIN gateway_principals AS gp ON gp.tenant_id = gt.id AND gp.external_principal_id = gateway_user_quota_overrides.external_principal_id").
		Where("gt.status = ? AND gt.deleted_at IS NULL AND gp.status = ? AND gp.deleted_at IS NULL", StatusActive, StatusActive).
		First(&result, "gateway_user_quota_overrides.tenant_external_id = ? AND gateway_user_quota_overrides.external_principal_id = ?", strings.TrimSpace(tenantID), strings.TrimSpace(principalID)).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return GatewayUserQuotaOverride{}, NewHTTPError(http.StatusNotFound, "user_quota_override_not_found", "Personal quota override was not found")
	}
	return result, err
}

func (s *GormStore) ApplyGatewayUserQuotaOverride(input GatewayUserQuotaOverrideInput) (GatewayUserQuotaOverrideResult, error) {
	command, err := normalizeGatewayUserQuotaOverride(input)
	if err != nil {
		return GatewayUserQuotaOverrideResult{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	encoded, err := json.Marshal(command)
	if err != nil {
		return GatewayUserQuotaOverrideResult{}, err
	}
	commandHash := sha256.Sum256(encoded)
	digest := hex.EncodeToString(commandHash[:])
	requestHash := sha256.Sum256([]byte(command.TenantID + "\x00" + command.RequestID))
	correlationID := "user_quota_override:" + hex.EncodeToString(requestHash[:])
	var result GatewayUserQuotaOverrideResult
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := s.lockScopeForUpdate(tx, "user_quota_override_request", correlationID); err != nil {
			return err
		}
		if err := s.lockScopeForUpdate(tx, "model_group_user_quota", userQuotaBucketKey(command.PrincipalID, command.TenantID)); err != nil {
			return err
		}
		var tenant GatewayTenant
		if err := tx.First(&tenant, "external_tenant_id = ? AND status = ? AND deleted_at IS NULL", command.TenantID, StatusActive).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return NewHTTPError(http.StatusConflict, "gateway_tenant_unavailable", "Gateway tenant projection is not active")
			}
			return err
		}
		var previous AuditEvent
		if err := tx.First(&previous, "correlation_id = ? AND resource_type = ? AND status = ?", correlationID, "user_quota_override", "success").Error; err == nil {
			var receipt struct {
				CommandDigest string                         `json:"command_digest"`
				Result        GatewayUserQuotaOverrideResult `json:"result"`
			}
			if err := json.Unmarshal([]byte(previous.AfterSnapshot), &receipt); err != nil {
				return err
			}
			if receipt.CommandDigest != digest {
				return NewHTTPError(http.StatusConflict, "user_quota_override_request_conflict", "Request ID was reused with different quota data")
			}
			result = receipt.Result
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var current GatewayUserQuotaOverride
		err := tx.First(&current, "tenant_external_id = ? AND external_principal_id = ?", command.TenantID, command.PrincipalID).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := validateGatewayModelAccessKeyRequester(tx, tenant.ID, command.RequestedBy); err != nil {
			return err
		}
		var principal GatewayPrincipal
		if err := tx.First(&principal, "tenant_id = ? AND external_principal_id = ? AND status = ? AND deleted_at IS NULL", tenant.ID, command.PrincipalID, StatusActive).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return NewHTTPError(http.StatusConflict, "gateway_principal_unavailable", "Gateway principal projection is not active")
			}
			return err
		}
		if current.Revision == command.Revision {
			return NewHTTPError(http.StatusConflict, "user_quota_override_revision_conflict", "Personal quota revision already exists")
		}
		result = GatewayUserQuotaOverrideResult{Outcome: "ignored_stale", Data: current}
		if current.Revision < command.Revision {
			now, err := s.databaseNow(tx)
			if err != nil {
				return err
			}
			command.UpdatedAt = now
			if err := tx.Save(&command).Error; err != nil {
				return err
			}
			result = GatewayUserQuotaOverrideResult{Outcome: "applied", Data: command}
		}
		auditAt, err := s.databaseNow(tx)
		if err != nil {
			return err
		}
		return tx.Create(&AuditEvent{
			ID: NewID("audit"), ActorUserID: command.RequestedBy, CorrelationID: correlationID,
			Action: "gateway_user_quota_override_" + result.Outcome, ResourceType: "user_quota_override",
			ResourceID: userQuotaBucketKey(command.PrincipalID, command.TenantID), Status: "success",
			Message: "Personal quota snapshot processed through the integration API", BeforeSnapshot: snapshotJSON(current),
			AfterSnapshot: snapshotJSON(map[string]any{"command_digest": digest, "result": result}), CreatedAt: auditAt,
		}).Error
	})
	return result, err
}

func (s *GormStore) modelGroupUserQuotaOverrides(tx *gorm.DB, tenantID, principalID string) (userQuotaTokenOverrides, error) {
	if err := s.lockScopeForUpdate(tx, "model_group_user_quota", userQuotaBucketKey(principalID, tenantID)); err != nil {
		return userQuotaTokenOverrides{}, err
	}
	var current GatewayUserQuotaOverride
	err := tx.First(&current, "tenant_external_id = ? AND external_principal_id = ?", tenantID, principalID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return userQuotaTokenOverrides{}, nil
	}
	return userQuotaTokenOverrides{DailyTokens: current.DailyTokens, WeeklyTokens: current.WeeklyTokens}, err
}
