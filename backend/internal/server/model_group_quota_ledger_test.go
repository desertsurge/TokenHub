package server

import (
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestModelGroupUserQuotaReservationAggregatesUserAndRejectsAtomically(t *testing.T) {
	store := NewMemoryStore()
	firstDay := time.Date(2026, 12, 7, 16, 0, 0, 0, time.UTC)
	dailyLimit, weeklyLimit := int64(100), int64(150)
	limits := resolvedUserQuotaTokenLimits{
		DailyTokens:  resolvedQuotaTokenField{Limit: &dailyLimit},
		WeeklyTokens: resolvedQuotaTokenField{Limit: &weeklyLimit},
	}
	reserve := func(tenantID, userID string, at time.Time, tokens int64) error {
		return store.db.Transaction(func(tx *gorm.DB) error {
			_, err := store.reserveModelGroupUserQuota(tx, tenantID, userID, at, limits, tokens)
			return err
		})
	}
	if err := reserve("tenant-one", "user-one", firstDay, 80); err != nil {
		t.Fatal(err)
	}
	if err := reserve("tenant-one", "user-one", firstDay.Add(time.Hour), 30); err == nil || AsHTTPError(err).Code != "user_daily_quota_exceeded" {
		t.Fatalf("second admission should hit the same daily balance: %v", err)
	}
	if err := reserve("tenant-one", "user-one", firstDay.Add(24*time.Hour), 80); err == nil || AsHTTPError(err).Code != "user_weekly_quota_exceeded" {
		t.Fatalf("weekly rejection must take precedence on the next day: %v", err)
	}
	day, err := periodFor(firstDay.Add(24*time.Hour), "Asia/Shanghai", quotaPeriodDay)
	if err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := store.db.Model(&QuotaBucket{}).Where("key_id = ? AND scope = ? AND bucket = ?", userQuotaBucketKey("user-one", "tenant-one"), "model_group_day", day.BucketKey).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("failed weekly reservation created a daily debit: %d", count)
	}
	if err := reserve("tenant-two", "user-one", firstDay, 80); err != nil {
		t.Fatalf("same user in another tenant should have a separate balance: %v", err)
	}
	if err := reserve("tenant-one", "user-one", firstDay.Add(7*24*time.Hour), 80); err != nil {
		t.Fatalf("new week should have a fresh balance: %v", err)
	}
}

func TestModelGroupUserQuotaSettlementUsesAdmissionBuckets(t *testing.T) {
	store := NewMemoryStore()
	admittedAt := time.Date(2026, 12, 13, 15, 59, 59, 0, time.UTC)
	limit := int64(100)
	limits := resolvedUserQuotaTokenLimits{
		DailyTokens:  resolvedQuotaTokenField{Limit: &limit},
		WeeklyTokens: resolvedQuotaTokenField{Limit: &limit},
	}
	var reservation modelGroupQuotaReservation
	if err := store.db.Transaction(func(tx *gorm.DB) error {
		var err error
		reservation, err = store.reserveModelGroupUserQuota(tx, "tenant-one", "user-one", admittedAt, limits, 80)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Transaction(func(tx *gorm.DB) error {
		return store.settleModelGroupUserQuota(tx, reservation, 25)
	}); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{"model_group_day", "model_group_week"} {
		var bucket QuotaBucket
		bucketName := reservation.DayBucket
		if scope == "model_group_week" {
			bucketName = reservation.WeekBucket
		}
		if err := store.db.First(&bucket, "key_id = ? AND scope = ? AND bucket = ?", reservation.UserQuotaID, scope, bucketName).Error; err != nil {
			t.Fatal(err)
		}
		if bucket.TotalTokens != 25 {
			t.Fatalf("%s was not reconciled against admission period: %d", scope, bucket.TotalTokens)
		}
	}
}
