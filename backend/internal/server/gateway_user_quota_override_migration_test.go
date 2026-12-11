package server

import (
	"database/sql"
	"testing"
)

func TestGatewayUserQuotaOverrideMigrationPreservesUsageAndIsIdempotent(t *testing.T) {
	database, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	database.SetMaxOpenConns(1)
	if _, err := database.Exec(`CREATE TABLE quota_buckets (key_id text, scope text, total_tokens integer);
		INSERT INTO quota_buckets VALUES ('existing-user', 'model_group_week', 77)`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := gatewayUserQuotaOverrideMigration().Go(t.Context(), directSQLMigrationExecer{DB: database}); err != nil {
			t.Fatal(err)
		}
	}
	var tokens int64
	if err := database.QueryRow(`SELECT total_tokens FROM quota_buckets WHERE key_id = 'existing-user'`).Scan(&tokens); err != nil || tokens != 77 {
		t.Fatalf("override migration changed quota usage: tokens=%d err=%v", tokens, err)
	}
	if _, err := database.Exec(`INSERT INTO gateway_user_quota_overrides
		(tenant_external_id, external_principal_id, revision, request_id, requested_by, reason, updated_at)
		VALUES ('tenant-one', 'user-one', 1, 'first', 'admin-one', 'Agreed quota', CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO gateway_user_quota_overrides
		(tenant_external_id, external_principal_id, revision, request_id, requested_by, reason, updated_at)
		VALUES ('tenant-one', 'user-one', 2, 'second', 'admin-one', 'Agreed quota', CURRENT_TIMESTAMP)`); err == nil {
		t.Fatal("duplicate tenant/principal quota rows were accepted")
	}
	if _, err := database.Exec(`INSERT INTO gateway_user_quota_overrides
		(tenant_external_id, external_principal_id, revision, request_id, requested_by, reason, updated_at)
		VALUES ('tenant-two', 'user-one', 1, 'other-tenant', 'admin-two', 'Agreed quota', CURRENT_TIMESTAMP)`); err != nil {
		t.Fatalf("same principal should have a separate tenant quota: %v", err)
	}
}
