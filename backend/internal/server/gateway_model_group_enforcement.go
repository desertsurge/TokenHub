package server

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"gorm.io/gorm"
)

type gatewayModelGroupEnforcementInput struct {
	TenantID    string `json:"tenant_id"`
	Enabled     *bool  `json:"enabled"`
	RequestedBy string `json:"requested_by"`
}

func (s *Server) handleGatewayModelGroupEnforcement(w http.ResponseWriter, r *http.Request) {
	if !s.requireGatewayIntegrationToken(w, r) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
		if !s.requireGatewayIntegrationTenant(w, r, tenantID) {
			return
		}
		enabled, err := s.store.GetGatewayModelGroupEnforcement(tenantID)
		if err != nil {
			writeError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"tenant_id": tenantID, "enabled": enabled})
	case http.MethodPut:
		var input gatewayModelGroupEnforcementInput
		if err := s.decodeJSON(w, r, &input); err != nil {
			writeError(w, r, err)
			return
		}
		if !s.requireGatewayIntegrationTenant(w, r, input.TenantID) {
			return
		}
		if input.Enabled == nil || strings.TrimSpace(input.RequestedBy) == "" {
			writeError(w, r, NewHTTPError(http.StatusBadRequest, "invalid_model_group_enforcement", "Enabled and requested_by are required"))
			return
		}
		if err := s.store.SetGatewayModelGroupEnforcement(strings.TrimSpace(input.TenantID), strings.TrimSpace(input.RequestedBy), *input.Enabled); err != nil {
			writeError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"tenant_id": strings.TrimSpace(input.TenantID), "enabled": *input.Enabled})
	default:
		writeError(w, r, NewHTTPError(http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed"))
	}
}

func (s *GormStore) GetGatewayModelGroupEnforcement(tenantID string) (bool, error) {
	var tenant GatewayTenant
	if err := s.db.First(&tenant, "external_tenant_id = ? AND status = ? AND deleted_at IS NULL", tenantID, StatusActive).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, NewHTTPError(http.StatusNotFound, "gateway_tenant_unavailable", "Gateway tenant is unavailable")
		}
		return false, err
	}
	return gatewayModelGroupEnforcementEnabled(s.db, tenant.ID)
}

func gatewayModelGroupEnforcementEnabled(tx *gorm.DB, tenantID string) (bool, error) {
	var state struct {
		Enabled bool `gorm:"column:model_group_enforcement_enabled"`
	}
	if err := tx.Table("gateway_tenants").Select("model_group_enforcement_enabled").Where("id = ?", tenantID).Take(&state).Error; err != nil {
		return false, err
	}
	return state.Enabled, nil
}

func (s *GormStore) SetGatewayModelGroupEnforcement(tenantID string, requestedBy string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := s.lockScopeForUpdate(tx, "model_group_tenant", tenantID); err != nil {
			return err
		}
		var tenant GatewayTenant
		if err := tx.First(&tenant, "external_tenant_id = ? AND status = ? AND deleted_at IS NULL", tenantID, StatusActive).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return NewHTTPError(http.StatusNotFound, "gateway_tenant_unavailable", "Gateway tenant is unavailable")
			}
			return err
		}
		if err := validateGatewayModelAccessKeyRequester(tx, tenant.ID, requestedBy); err != nil {
			return err
		}
		before, err := gatewayModelGroupEnforcementEnabled(tx, tenant.ID)
		if err != nil {
			return err
		}
		if before == enabled {
			return nil
		}
		if enabled {
			if err := preflightGatewayModelGroupEnforcement(tx, tenant); err != nil {
				return err
			}
		}
		if err := tx.Table("gateway_tenants").Where("id = ?", tenant.ID).Update("model_group_enforcement_enabled", enabled).Error; err != nil {
			return err
		}
		return tx.Create(&AuditEvent{
			ID: NewID("audit"), ActorUserID: requestedBy, Action: "gateway_model_group_enforcement_changed",
			ResourceType: "gateway_tenant", ResourceID: tenant.ID, Status: "success",
			BeforeSnapshot: snapshotJSON(map[string]any{"enabled": before}),
			AfterSnapshot:  snapshotJSON(map[string]any{"enabled": enabled}), CreatedAt: time.Now().UTC(),
		}).Error
	})
}

func preflightGatewayModelGroupEnforcement(tx *gorm.DB, tenant GatewayTenant) error {
	var resources []AdminResource
	if err := tx.Where("kind = ?", "teams").Find(&resources).Error; err != nil {
		return err
	}
	groups := make(map[string]GatewayModelGroup)
	defaultCount := 0
	for _, resource := range resources {
		if !isGatewayModelPolicyGroup(resource) || stringField(resource.Fields, "tenant_id") != tenant.ExternalTenantID {
			continue
		}
		group := gatewayModelGroupFromResource(resource)
		groups[group.ID] = group
		if group.IsDefault && group.Status == StatusActive {
			defaultCount++
		}
	}
	if defaultCount != 1 {
		return NewHTTPError(http.StatusConflict, "model_group_enforcement_not_ready", "Exactly one active default model group is required")
	}
	var principals []GatewayPrincipal
	if err := tx.Where("tenant_id = ? AND status = ? AND deleted_at IS NULL", tenant.ID, StatusActive).Find(&principals).Error; err != nil {
		return err
	}
	for _, principal := range principals {
		var assignment GatewayModelGroupAssignment
		if err := tx.First(&assignment, "tenant_id = ? AND external_principal_id = ?", tenant.ID, principal.ExternalPrincipalID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return NewHTTPError(http.StatusConflict, "model_group_enforcement_not_ready", "Active principal has no model group assignment")
			}
			return err
		}
		if assignment.ResolutionStatus == "denied" {
			continue
		}
		group := groups[assignment.GroupID]
		if assignment.ResolutionStatus != "resolved" || group.ID == "" || group.Status != StatusActive ||
			group.ExternalGroupID != assignment.GroupExternalID || group.PolicyRevision != assignment.GroupPolicyRevision {
			return NewHTTPError(http.StatusConflict, "model_group_enforcement_not_ready", "Active principal has no usable model group")
		}
	}
	return nil
}
