package server

import (
	"net/http"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	modelGroupQuotaDayScope  = "model_group_day"
	modelGroupQuotaWeekScope = "model_group_week"
)

type modelGroupQuotaReservation struct {
	TenantID    string
	UserID      string
	UserQuotaID string
	DayBucket   string
	WeekBucket  string
	HeldTokens  int64
}

func (s *GormStore) reserveModelGroupUserQuota(tx *gorm.DB, tenantID, userID string, admittedAt time.Time, limits resolvedUserQuotaTokenLimits, tokens int64) (modelGroupQuotaReservation, error) {
	tenantID = strings.TrimSpace(tenantID)
	userID = strings.TrimSpace(userID)
	if tenantID == "" || userID == "" || tokens <= 0 {
		return modelGroupQuotaReservation{}, NewHTTPError(http.StatusServiceUnavailable, "quota_reservation_unavailable", "User quota reservation is unavailable")
	}
	day, err := periodFor(admittedAt, "Asia/Shanghai", quotaPeriodDay)
	if err != nil {
		return modelGroupQuotaReservation{}, err
	}
	week, err := periodFor(admittedAt, "Asia/Shanghai", quotaPeriodWeek)
	if err != nil {
		return modelGroupQuotaReservation{}, err
	}
	quotaID := userQuotaBucketKey(userID, tenantID)
	if err := s.lockScopeForUpdate(tx, "model_group_user_quota", quotaID); err != nil {
		return modelGroupQuotaReservation{}, err
	}
	dayCounter, err := s.quotaBucketForUpdateWithTenant(tx, quotaID, modelGroupQuotaDayScope, day.BucketKey, tenantID, userID)
	if err != nil {
		return modelGroupQuotaReservation{}, err
	}
	weekCounter, err := s.quotaBucketForUpdateWithTenant(tx, quotaID, modelGroupQuotaWeekScope, week.BucketKey, tenantID, userID)
	if err != nil {
		return modelGroupQuotaReservation{}, err
	}
	if exceedsModelGroupTokenQuota(dayCounter.TotalTokens, limits.DailyTokens.Limit, tokens) {
		return modelGroupQuotaReservation{}, NewHTTPError(http.StatusTooManyRequests, "user_daily_quota_exceeded", "User daily token quota exceeded")
	}
	if exceedsModelGroupTokenQuota(weekCounter.TotalTokens, limits.WeeklyTokens.Limit, tokens) {
		return modelGroupQuotaReservation{}, NewHTTPError(http.StatusTooManyRequests, "user_weekly_quota_exceeded", "User weekly token quota exceeded")
	}
	dayCounter.TotalTokens = saturatingAddNonNegative(dayCounter.TotalTokens, tokens)
	weekCounter.TotalTokens = saturatingAddNonNegative(weekCounter.TotalTokens, tokens)
	if err := tx.Save(&dayCounter).Error; err != nil {
		return modelGroupQuotaReservation{}, err
	}
	if err := tx.Save(&weekCounter).Error; err != nil {
		return modelGroupQuotaReservation{}, err
	}
	return modelGroupQuotaReservation{TenantID: tenantID, UserID: userID, UserQuotaID: quotaID, DayBucket: day.BucketKey, WeekBucket: week.BucketKey, HeldTokens: tokens}, nil
}

func exceedsModelGroupTokenQuota(used int64, limit *int64, requested int64) bool {
	return limit != nil && (used >= *limit || saturatingAddNonNegative(used, requested) > *limit)
}

func (s *GormStore) settleModelGroupUserQuota(tx *gorm.DB, reservation modelGroupQuotaReservation, actualTokens int64) error {
	if reservation.UserQuotaID != userQuotaBucketKey(reservation.UserID, reservation.TenantID) || reservation.DayBucket == "" || reservation.WeekBucket == "" || reservation.HeldTokens <= 0 {
		return NewHTTPError(http.StatusServiceUnavailable, "quota_reservation_unavailable", "User quota reservation is invalid")
	}
	if actualTokens < 0 {
		actualTokens = 0
	}
	if err := s.lockScopeForUpdate(tx, "model_group_user_quota", reservation.UserQuotaID); err != nil {
		return err
	}
	for _, period := range []struct{ scope, bucket string }{
		{modelGroupQuotaDayScope, reservation.DayBucket},
		{modelGroupQuotaWeekScope, reservation.WeekBucket},
	} {
		query := tx
		if s.dbDriver == "postgres" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var counter QuotaBucket
		err := query.First(&counter, "key_id = ? AND scope = ? AND bucket = ? AND attributed_user_id = ? AND tenant_external_id = ?", reservation.UserQuotaID, period.scope, period.bucket, reservation.UserID, reservation.TenantID).Error
		if err != nil {
			if err == gorm.ErrRecordNotFound {
				return NewHTTPError(http.StatusServiceUnavailable, "quota_reservation_unavailable", "User quota bucket is unavailable")
			}
			return err
		}
		if counter.TotalTokens < reservation.HeldTokens {
			return NewHTTPError(http.StatusServiceUnavailable, "quota_reservation_unavailable", "User quota bucket has insufficient reserved tokens")
		}
		refundQuotaReservation(&counter.QuotaCounter, reservation.HeldTokens)
		counter.TotalTokens = saturatingAddNonNegative(counter.TotalTokens, actualTokens)
		if err := tx.Save(&counter).Error; err != nil {
			return err
		}
	}
	return nil
}
