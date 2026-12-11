package server

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestModelGroupQuotaAdmissionPersistsWithBucketsAndRejectsReplay(t *testing.T) {
	store := NewMemoryStore()
	at := time.Date(2026, 12, 10, 4, 0, 0, 0, time.UTC)
	limit := int64(100)
	limits := resolvedUserQuotaTokenLimits{DailyTokens: resolvedQuotaTokenField{Limit: &limit}, WeeklyTokens: resolvedQuotaTokenField{Limit: &limit}}
	reserve := func(requestID string, tokens int64) error {
		return store.db.Transaction(func(tx *gorm.DB) error {
			_, err := store.reserveModelGroupUserQuotaForRequest(tx, requestID, "tenant-one", "user-one", at, limits, tokens)
			return err
		})
	}
	if err := reserve("request-one", 60); err != nil {
		t.Fatal(err)
	}
	if err := reserve("request-one", 60); err == nil || AsHTTPError(err).Code != "quota_admission_replayed" {
		t.Fatalf("duplicate request should not reserve or dispatch again: %v", err)
	}
	if err := reserve("request-two", 50); err == nil || AsHTTPError(err).Code != "user_daily_quota_exceeded" {
		t.Fatalf("failed admission should use the first request's hold: %v", err)
	}
	var count int64
	if err := store.db.Model(&modelGroupQuotaAdmission{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("only the successful request should have durable admission state: count=%d err=%v", count, err)
	}
	if err := store.db.Transaction(func(tx *gorm.DB) error {
		_, err := store.reserveModelGroupUserQuotaForRequest(tx, "request-rolled-back", "tenant-one", "user-one", at, limits, 20)
		if err != nil {
			return err
		}
		return gorm.ErrInvalidTransaction
	}); err != gorm.ErrInvalidTransaction {
		t.Fatalf("expected synthetic transaction failure: %v", err)
	}
	if err := reserve("request-three", 40); err != nil {
		t.Fatalf("rolled-back reservation must not consume balance: %v", err)
	}
}

func TestModelGroupQuotaAdmissionRecoversAfterReopeningWithoutRefundingUnknownUsage(t *testing.T) {
	databaseURL := "sqlite://" + filepath.Join(t.TempDir(), "quota-recovery.db")
	store, err := OpenStoreForMaintenance(databaseURL, Config{})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(-time.Hour)
	limit := int64(100)
	limits := resolvedUserQuotaTokenLimits{DailyTokens: resolvedQuotaTokenField{Limit: &limit}, WeeklyTokens: resolvedQuotaTokenField{Limit: &limit}}
	if err := store.db.Transaction(func(tx *gorm.DB) error {
		_, err := store.reserveModelGroupUserQuotaForRequest(tx, "crashed-request", "tenant-one", "user-one", at, limits, 80)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStoreForMaintenance(databaseURL, Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if count, err := reopened.recoverModelGroupUserQuotaAdmissions(t.Context()); err != nil || count != 1 {
		t.Fatalf("expired admission was not recovered: count=%d err=%v", count, err)
	}
	if count, err := reopened.recoverModelGroupUserQuotaAdmissions(t.Context()); err != nil || count != 0 {
		t.Fatalf("recovery replay changed an already recovered request: count=%d err=%v", count, err)
	}
	var admission modelGroupQuotaAdmission
	if err := reopened.db.First(&admission, "request_id = ?", "crashed-request").Error; err != nil {
		t.Fatal(err)
	}
	if admission.Status != "recovered" || admission.ActualTokens != 80 {
		t.Fatalf("unknown usage should retain the conservative charge: %+v", admission)
	}
	if err := reopened.db.Transaction(func(tx *gorm.DB) error {
		_, err := reopened.reserveModelGroupUserQuotaForRequest(tx, "after-crash", "tenant-one", "user-one", at, limits, 30)
		return err
	}); err == nil || AsHTTPError(err).Code != "user_daily_quota_exceeded" {
		t.Fatalf("restart must not replenish the same period: %v", err)
	}
	if err := reopened.db.Transaction(func(tx *gorm.DB) error {
		return reopened.settleModelGroupUserQuotaRequest(tx, "crashed-request", 25)
	}); err != nil {
		t.Fatalf("late authoritative usage must reconcile recovery: %v", err)
	}
	if err := reopened.db.Transaction(func(tx *gorm.DB) error {
		_, err := reopened.reserveModelGroupUserQuotaForRequest(tx, "after-late-settlement", "tenant-one", "user-one", at, limits, 75)
		return err
	}); err != nil {
		t.Fatalf("late settlement did not release the unused hold: %v", err)
	}
	if count, err := reopened.recoverModelGroupUserQuotaAdmissions(t.Context()); err != nil || count != 1 {
		t.Fatalf("new expired reservation should be independently recoverable: count=%d err=%v", count, err)
	}
}

func TestModelGroupQuotaAdmissionSettlementIsIdempotentAndPeriodStable(t *testing.T) {
	store := NewMemoryStore()
	at := time.Date(2026, 12, 13, 15, 59, 59, 0, time.UTC)
	limit := int64(100)
	limits := resolvedUserQuotaTokenLimits{DailyTokens: resolvedQuotaTokenField{Limit: &limit}, WeeklyTokens: resolvedQuotaTokenField{Limit: &limit}}
	if err := store.db.Transaction(func(tx *gorm.DB) error {
		_, err := store.reserveModelGroupUserQuotaForRequest(tx, "settle-once", "tenant-one", "user-one", at, limits, 80)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := store.db.Transaction(func(tx *gorm.DB) error {
			return store.settleModelGroupUserQuotaRequest(tx, "settle-once", 25)
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.db.Transaction(func(tx *gorm.DB) error {
		return store.settleModelGroupUserQuotaRequest(tx, "settle-once", 30)
	}); err == nil || AsHTTPError(err).Code != "quota_settlement_conflict" {
		t.Fatalf("different settlement payload must conflict: %v", err)
	}
	if err := store.db.Transaction(func(tx *gorm.DB) error {
		return store.settleModelGroupUserQuotaRequest(tx, "missing-request", 25)
	}); err == nil || AsHTTPError(err).Code != "quota_reservation_unavailable" {
		t.Fatalf("missing admission must fail closed: %v", err)
	}
	day, _ := periodFor(at, "Asia/Shanghai", quotaPeriodDay)
	week, _ := periodFor(at, "Asia/Shanghai", quotaPeriodWeek)
	for _, period := range []struct{ scope, bucket string }{{modelGroupQuotaDayScope, day.BucketKey}, {modelGroupQuotaWeekScope, week.BucketKey}} {
		var bucket QuotaBucket
		if err := store.db.First(&bucket, "key_id = ? AND scope = ? AND bucket = ?", userQuotaBucketKey("user-one", "tenant-one"), period.scope, period.bucket).Error; err != nil {
			t.Fatal(err)
		}
		if bucket.TotalTokens != 25 {
			t.Fatalf("replayed settlement changed %s: %d", period.scope, bucket.TotalTokens)
		}
	}
	var admission modelGroupQuotaAdmission
	if err := store.db.First(&admission, "request_id = ?", "settle-once").Error; err != nil {
		t.Fatal(err)
	}
	if admission.Status != "settled" || admission.ActualTokens != 25 {
		t.Fatalf("settlement status was not persisted: %+v", admission)
	}
}

func TestModelGroupQuotaAdmissionFailsClosedWhenReservationBucketIsMissing(t *testing.T) {
	store := NewMemoryStore()
	at := time.Date(2026, 12, 10, 4, 0, 0, 0, time.UTC)
	limit := int64(100)
	limits := resolvedUserQuotaTokenLimits{DailyTokens: resolvedQuotaTokenField{Limit: &limit}, WeeklyTokens: resolvedQuotaTokenField{Limit: &limit}}
	if err := store.db.Transaction(func(tx *gorm.DB) error {
		_, err := store.reserveModelGroupUserQuotaForRequest(tx, "missing-week-bucket", "tenant-one", "user-one", at, limits, 80)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Where("scope = ?", modelGroupQuotaWeekScope).Delete(&QuotaBucket{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Transaction(func(tx *gorm.DB) error {
		return store.settleModelGroupUserQuotaRequest(tx, "missing-week-bucket", 25)
	}); err == nil || AsHTTPError(err).Code != "quota_reservation_unavailable" {
		t.Fatalf("missing ledger bucket must prevent partial settlement: %v", err)
	}
	var day QuotaBucket
	if err := store.db.First(&day, "scope = ?", modelGroupQuotaDayScope).Error; err != nil || day.TotalTokens != 80 {
		t.Fatalf("failed settlement changed the day hold: tokens=%d err=%v", day.TotalTokens, err)
	}
	var admission modelGroupQuotaAdmission
	if err := store.db.First(&admission, "request_id = ?", "missing-week-bucket").Error; err != nil || admission.Status != "reserved" {
		t.Fatalf("failed settlement changed request state: status=%s err=%v", admission.Status, err)
	}
}

func TestModelGroupQuotaAdmissionRecoveryRunsWithExistingJobRecovery(t *testing.T) {
	store := NewMemoryStore()
	t.Cleanup(func() { _ = store.Close() })
	limit := int64(100)
	limits := resolvedUserQuotaTokenLimits{DailyTokens: resolvedQuotaTokenField{Limit: &limit}, WeeklyTokens: resolvedQuotaTokenField{Limit: &limit}}
	if err := store.db.Transaction(func(tx *gorm.DB) error {
		_, err := store.reserveModelGroupUserQuotaForRequest(tx, "orphaned-sync-request", "tenant-one", "user-one", time.Now().UTC().Add(-time.Hour), limits, 80)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	server := NewWithConfig(store, Config{SecretKey: "test_secret", ResponseWorkerStartupEnabled: true, ResponseWorkerConcurrency: 1, ResponsePollIntervalMillis: 10})
	t.Cleanup(func() { _ = server.Shutdown(context.Background()) })
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var admission modelGroupQuotaAdmission
		if err := store.db.First(&admission, "request_id = ?", "orphaned-sync-request").Error; err != nil {
			t.Fatal(err)
		}
		if admission.Status == "recovered" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	assertModelGroupAsyncQuota(t, store, "orphaned-sync-request", "recovered", 80)
}
