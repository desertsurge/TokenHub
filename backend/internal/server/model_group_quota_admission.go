package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"gorm.io/gorm"
)

type modelGroupQuotaAdmission struct {
	RequestID    string `gorm:"primaryKey"`
	TenantID     string
	UserID       string
	UserQuotaID  string
	DayBucket    string
	WeekBucket   string
	HeldTokens   int64
	Status       string
	ActualTokens int64
	AdmittedAt   time.Time
	ExpiresAt    time.Time
	SettledAt    *time.Time
}

func (s *GormStore) reserveModelGroupUserQuotaForRequest(tx *gorm.DB, requestID, tenantID, userID string, admittedAt time.Time, limits resolvedUserQuotaTokenLimits, tokens int64) (modelGroupQuotaAdmission, error) {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return modelGroupQuotaAdmission{}, NewHTTPError(http.StatusServiceUnavailable, "quota_reservation_unavailable", "User quota request identity is unavailable")
	}
	if err := s.lockScopeForUpdate(tx, "model_group_quota_request", requestID); err != nil {
		return modelGroupQuotaAdmission{}, err
	}
	var existing modelGroupQuotaAdmission
	err := tx.First(&existing, "request_id = ?", requestID).Error
	if err == nil {
		return modelGroupQuotaAdmission{}, NewHTTPError(http.StatusConflict, "quota_admission_replayed", "User quota request was already admitted")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return modelGroupQuotaAdmission{}, err
	}
	reservation, err := s.reserveModelGroupUserQuota(tx, tenantID, userID, admittedAt, limits, tokens)
	if err != nil {
		return modelGroupQuotaAdmission{}, err
	}
	admission := modelGroupQuotaAdmission{
		RequestID: requestID, TenantID: reservation.TenantID, UserID: reservation.UserID,
		UserQuotaID: reservation.UserQuotaID, DayBucket: reservation.DayBucket,
		WeekBucket: reservation.WeekBucket, HeldTokens: reservation.HeldTokens, Status: "reserved",
		AdmittedAt: admittedAt, ExpiresAt: admittedAt.Add(30 * time.Minute),
	}
	if err := tx.Create(&admission).Error; err != nil {
		return modelGroupQuotaAdmission{}, err
	}
	return admission, nil
}

func (s *GormStore) reserveEffectiveModelGroupQuota(tx *gorm.DB, key APIKey, requestID string, admittedAt time.Time, tokens int64) error {
	group, err := gatewayModelGroupForUser(tx, key)
	if err != nil || group == nil {
		return err
	}
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return NewHTTPError(http.StatusServiceUnavailable, "quota_reservation_unavailable", "User quota request identity is unavailable")
	}
	if err := s.lockScopeForUpdate(tx, "model_group_quota_request", requestID); err != nil {
		return err
	}
	overrides, err := s.modelGroupUserQuotaOverrides(tx, key.TenantExternalID, key.PrincipalExternalID)
	if err != nil {
		return err
	}
	policyAt, err := s.databaseNow(tx)
	if err != nil {
		return err
	}
	limits, err := resolveUserQuotaTokenLimits(policyAt, userQuotaTokenTemplate{
		DailyTokens: group.QuotaTemplate.DailyTokens, WeeklyTokens: group.QuotaTemplate.WeeklyTokens,
	}, overrides)
	if err != nil {
		return NewHTTPError(http.StatusServiceUnavailable, "quota_reservation_unavailable", "User quota policy is unavailable")
	}
	_, err = s.reserveModelGroupUserQuotaForRequest(tx, requestID, key.TenantExternalID, key.PrincipalExternalID, admittedAt, limits, maxInt64(tokens, 1))
	return err
}

func (s *GormStore) settleModelGroupUserQuotaIfReserved(tx *gorm.DB, requestID string, actualTokens int64, usageUnknown bool) error {
	if strings.TrimSpace(requestID) == "" {
		return nil
	}
	var count int64
	if err := tx.Model(&modelGroupQuotaAdmission{}).Where("request_id = ?", requestID).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return nil
	}
	if usageUnknown {
		return s.retainModelGroupUserQuotaIfReserved(tx, requestID)
	}
	return s.settleModelGroupUserQuotaRequest(tx, requestID, actualTokens)
}

func (s *GormStore) retainModelGroupUserQuotaIfReserved(tx *gorm.DB, requestID string) error {
	if strings.TrimSpace(requestID) == "" {
		return nil
	}
	if err := s.lockScopeForUpdate(tx, "model_group_quota_request", requestID); err != nil {
		return err
	}
	var admission modelGroupQuotaAdmission
	if err := tx.First(&admission, "request_id = ?", requestID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	if admission.Status == "settled" || admission.Status == "recovered" {
		return nil
	}
	if admission.Status != "reserved" {
		return NewHTTPError(http.StatusServiceUnavailable, "quota_reservation_unavailable", "User quota reservation state is unavailable")
	}
	now, err := s.databaseNow(tx)
	if err != nil {
		return err
	}
	return tx.Model(&admission).Updates(map[string]any{
		"status": "recovered", "actual_tokens": admission.HeldTokens, "settled_at": now,
	}).Error
}

func (s *GormStore) settleModelGroupUserQuotaRequest(tx *gorm.DB, requestID string, actualTokens int64) error {
	if requestID == "" {
		return NewHTTPError(http.StatusServiceUnavailable, "quota_reservation_unavailable", "User quota request identity is unavailable")
	}
	if err := s.lockScopeForUpdate(tx, "model_group_quota_request", requestID); err != nil {
		return err
	}
	var admission modelGroupQuotaAdmission
	if err := tx.First(&admission, "request_id = ?", requestID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return NewHTTPError(http.StatusServiceUnavailable, "quota_reservation_unavailable", "User quota admission is unavailable")
		}
		return err
	}
	if admission.Status == "settled" {
		if admission.ActualTokens == maxInt64(actualTokens, 0) {
			return nil
		}
		return NewHTTPError(http.StatusConflict, "quota_settlement_conflict", "User quota request was settled with different usage")
	}
	if admission.Status != "reserved" && admission.Status != "recovered" {
		return NewHTTPError(http.StatusServiceUnavailable, "quota_reservation_unavailable", "User quota reservation state is unavailable")
	}
	reservation := modelGroupQuotaReservation{
		TenantID: admission.TenantID, UserID: admission.UserID, UserQuotaID: admission.UserQuotaID,
		DayBucket: admission.DayBucket, WeekBucket: admission.WeekBucket, HeldTokens: admission.HeldTokens,
	}
	if err := s.settleModelGroupUserQuota(tx, reservation, actualTokens); err != nil {
		return err
	}
	now, err := s.databaseNow(tx)
	if err != nil {
		return err
	}
	return tx.Model(&admission).Updates(map[string]any{
		"status": "settled", "actual_tokens": maxInt64(actualTokens, 0), "settled_at": now,
	}).Error
}

func (s *GormStore) recoverModelGroupUserQuotaAdmissions(ctx context.Context) (int, error) {
	now, err := s.databaseNow(s.db.WithContext(ctx))
	if err != nil {
		return 0, err
	}
	var requestIDs []string
	if err := s.db.WithContext(ctx).Model(&modelGroupQuotaAdmission{}).
		Where("status = ? AND expires_at <= ?", "reserved", now).
		Order("expires_at, request_id").Limit(100).Pluck("request_id", &requestIDs).Error; err != nil {
		return 0, err
	}
	recovered := 0
	for _, requestID := range requestIDs {
		changed := false
		err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := s.lockScopeForUpdate(tx, "model_group_quota_request", requestID); err != nil {
				return err
			}
			var admission modelGroupQuotaAdmission
			if err := tx.First(&admission, "request_id = ?", requestID).Error; err != nil {
				return err
			}
			if admission.Status != "reserved" || admission.ExpiresAt.After(now) {
				return nil
			}
			if err := tx.Model(&admission).Updates(map[string]any{
				"status": "recovered", "actual_tokens": admission.HeldTokens, "settled_at": now,
			}).Error; err != nil {
				return err
			}
			changed = true
			return nil
		})
		if err != nil {
			return recovered, err
		}
		if changed {
			recovered++
		}
	}
	return recovered, nil
}
