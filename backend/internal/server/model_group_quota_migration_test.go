package server

import (
	"database/sql"
	"testing"
)

func TestModelGroupQuotaMigrationPreservesUTCUsageAndReplays(t *testing.T) {
	database, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	database.SetMaxOpenConns(1)
	if _, err := database.Exec(`CREATE TABLE quota_buckets (key_id text, scope text, bucket text, total_tokens integer)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO quota_buckets VALUES ('existing-key', 'day', '2026-12-10', 77)`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := modelGroupQuotaAdmissionMigration().Go(t.Context(), directSQLMigrationExecer{DB: database}); err != nil {
			t.Fatal(err)
		}
	}
	var tokens int64
	if err := database.QueryRow(`SELECT total_tokens FROM quota_buckets WHERE key_id = 'existing-key'`).Scan(&tokens); err != nil || tokens != 77 {
		t.Fatalf("migration changed existing UTC quota usage: tokens=%d err=%v", tokens, err)
	}
	var count int64
	if err := database.QueryRow(`SELECT COUNT(*) FROM model_group_quota_admissions`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("new request ledger must start empty: count=%d err=%v", count, err)
	}
}
