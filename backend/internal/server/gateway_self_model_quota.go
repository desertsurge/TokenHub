package server

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

type GatewaySelfModelQuota struct {
	State string `json:"state"`
	*GatewayEffectiveModelQuota
}

type GatewayEffectiveModelQuota struct {
	Name   string                 `json:"name"`
	Models []string               `json:"models"`
	Daily  gatewaySelfQuotaPeriod `json:"daily"`
	Weekly gatewaySelfQuotaPeriod `json:"weekly"`
}

type gatewaySelfQuotaPeriod struct {
	Limit     *int64           `json:"limit"`
	Source    quotaTokenSource `json:"source"`
	ExpiresAt *time.Time       `json:"expires_at,omitempty"`
	Used      int64            `json:"used"`
}

func (s *GormStore) GatewaySelfModelQuota(tenantID, principalID string) (GatewaySelfModelQuota, error) {
	var snapshot GatewaySelfModelQuota
	err := s.db.Transaction(func(tx *gorm.DB) error {
		group, err := gatewayModelGroupForUser(tx, APIKey{ManagedBy: gatewayModelAccessKeyManagedBy,
			PrincipalType: "user", TenantExternalID: tenantID, PrincipalExternalID: principalID})
		if err != nil {
			if AsHTTPError(err).Code == "user_group_unresolved" {
				snapshot.State = "unresolved"
				return nil
			}
			return err
		}
		if group == nil {
			snapshot.State = "disabled"
			return nil
		}
		effective := &GatewayEffectiveModelQuota{Name: group.Name, Models: []string{}}
		switch group.ModelAccessMode {
		case "restricted":
			if err := tx.Model(&Model{}).Where("id IN ? AND status = ?", group.Models, StatusActive).Order("name").Pluck("name", &effective.Models).Error; err != nil {
				return err
			}
		case "deny_all":
		default:
			snapshot.State = "unresolved"
			return nil
		}
		now, err := s.databaseNow(tx)
		if err != nil {
			return err
		}
		var override GatewayUserQuotaOverride
		err = tx.First(&override, "tenant_external_id = ? AND external_principal_id = ?", tenantID, principalID).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		limits, err := resolveUserQuotaTokenLimits(now, userQuotaTokenTemplate{
			DailyTokens: group.QuotaTemplate.DailyTokens, WeeklyTokens: group.QuotaTemplate.WeeklyTokens,
		}, userQuotaTokenOverrides{DailyTokens: override.DailyTokens, WeeklyTokens: override.WeeklyTokens})
		if err != nil {
			return err
		}
		for _, item := range []struct {
			kind   quotaPeriodType
			scope  string
			field  resolvedQuotaTokenField
			result *gatewaySelfQuotaPeriod
		}{
			{quotaPeriodDay, modelGroupQuotaDayScope, limits.DailyTokens, &effective.Daily},
			{quotaPeriodWeek, modelGroupQuotaWeekScope, limits.WeeklyTokens, &effective.Weekly},
		} {
			period, err := periodFor(now, "Asia/Shanghai", item.kind)
			if err != nil {
				return err
			}
			var bucket QuotaBucket
			err = tx.Where("key_id = ? AND scope = ? AND bucket = ? AND attributed_user_id = ? AND tenant_external_id = ?",
				userQuotaBucketKey(principalID, tenantID), item.scope, period.BucketKey, principalID, tenantID).Take(&bucket).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if bucket.TotalTokens < 0 || bucket.TotalTokens > maxSafeTokenLimit {
				return fmt.Errorf("invalid group quota counter")
			}
			*item.result = gatewaySelfQuotaPeriod{Limit: item.field.Limit, Source: item.field.Source, ExpiresAt: item.field.ExpiresAt, Used: bucket.TotalTokens}
		}
		snapshot = GatewaySelfModelQuota{State: "active", GatewayEffectiveModelQuota: effective}
		return nil
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	return snapshot, err
}
