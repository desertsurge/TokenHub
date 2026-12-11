package server

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

func TestGatewayIntegrationMigrationIsRegistered(t *testing.T) {
	registered := map[int64]string{}
	for _, migration := range SchemaMigrationRegistry() {
		registered[migration.Version] = migration.Name
	}
	for version, name := range map[int64]string{
		7:  "add-gateway-control-plane-schema-sqlite",
		8:  "add-gateway-control-plane-schema-postgres",
		9:  "add-gateway-managed-users",
		10: "add-admin-oauth-oidc-nonce",
		11: "add-gateway-cost-center-projections",
		12: "add-gateway-organization-primary",
		15: "repair-gateway-control-plane-schema",
		16: "add-gateway-principal-email",
		17: "add-gateway-existing-user-link",
		18: "normalize-admin-oauth-nonce-nullability",
		19: "add-gateway-integration-schema",
		20: "complete-gateway-integration-schema",
		21: "persist-async-job-user-quota-scope",
		22: "add-gateway-model-group-assignments",
		23: "add-gateway-model-group-enforcement",
		24: "add-gateway-model-group-policy-snapshot-revision",
		25: "persist-model-group-user-quota-admissions",
		26: "add-gateway-user-quota-overrides",
	} {
		if registered[version] != name {
			t.Errorf("migration version %d = %q, want %q", version, registered[version], name)
		}
	}
}

func TestGatewayModelGroupPolicyRevisionMigrationUpgradesSQLiteSchema(t *testing.T) {
	database, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "model-group-policy-revision.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	for attempt := 0; attempt < 2; attempt++ {
		if err := gatewayModelGroupPolicyRevisionMigration().Go(context.Background(), directSQLMigrationExecer{DB: database}); err != nil {
			t.Fatalf("apply policy revision migration attempt %d: %v", attempt+1, err)
		}
	}
	var count int
	if err := database.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'gateway_model_group_policy_revisions'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("policy revision table count = %d, want 1", count)
	}
}

func TestGatewayModelGroupEnforcementMigrationUpgradesSQLiteSchema(t *testing.T) {
	database, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "model-group-enforcement.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if _, err := database.Exec(`CREATE TABLE gateway_tenants (id text PRIMARY KEY, external_tenant_id text)`); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := gatewayModelGroupEnforcementMigration().Go(context.Background(), directSQLMigrationExecer{DB: database}); err != nil {
			t.Fatalf("apply enforcement migration attempt %d: %v", attempt+1, err)
		}
	}
	var count int
	if err := database.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('gateway_tenants') WHERE name = 'model_group_enforcement_enabled' AND "notnull" = 1`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("model group enforcement column count = %d, want 1", count)
	}
}

func TestGatewayModelGroupAssignmentMigrationUpgradesSQLiteSchema(t *testing.T) {
	database, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "model-group-assignments.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	for attempt := 0; attempt < 2; attempt++ {
		if err := gatewayModelGroupAssignmentMigration().Go(context.Background(), directSQLMigrationExecer{DB: database}); err != nil {
			t.Fatalf("apply assignment migration attempt %d: %v", attempt+1, err)
		}
	}
	for _, name := range []string{"gateway_model_group_assignments", "idx_model_group_assignment_principal", "idx_gateway_model_group_assignments_tenant_id"} {
		var count int
		if err := database.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = ?`, name).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Errorf("schema object %s count = %d, want 1", name, count)
		}
	}
}

func TestGatewayExistingUserLinkMigrationUpgradesLegacySQLiteSchema(t *testing.T) {
	database, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "legacy-managed-user.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if _, err := database.Exec(`CREATE TABLE gateway_managed_users (external_principal_id text PRIMARY KEY, admin_user_id text NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO gateway_managed_users (external_principal_id, admin_user_id) VALUES ('legacy-principal', 'legacy-user')`); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := gatewayExistingUserLinkMigration().Go(context.Background(), directSQLMigrationExecer{DB: database}); err != nil {
			t.Fatalf("apply existing user link migration attempt %d: %v", attempt+1, err)
		}
	}
	var count int
	if err := database.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('gateway_managed_users') WHERE name = 'linked_existing' AND "notnull" = 1`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("gateway linked existing column count = %d, want 1", count)
	}
	var linkedExisting bool
	if err := database.QueryRow(`SELECT linked_existing FROM gateway_managed_users WHERE external_principal_id = 'legacy-principal'`).Scan(&linkedExisting); err != nil || linkedExisting {
		t.Fatalf("legacy managed user ownership changed: linked=%t err=%v", linkedExisting, err)
	}
}

func TestGatewayOrganizationPrimaryMigrationUpgradesLegacySQLiteSchema(t *testing.T) {
	database, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "legacy-organization-primary.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if _, err := database.Exec(`CREATE TABLE gateway_principal_organization_bindings (id text PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := gatewayOrganizationPrimaryMigration().Go(context.Background(), directSQLMigrationExecer{DB: database}); err != nil {
			t.Fatalf("apply organization primary migration attempt %d: %v", attempt+1, err)
		}
	}
	var count int
	if err := database.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('gateway_principal_organization_bindings') WHERE name = 'is_primary' AND "notnull" = 1`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("gateway organization primary column count = %d, want 1", count)
	}
}

func TestGatewayIntegrationMigrationUpgradesLegacySQLiteSchema(t *testing.T) {
	database, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "legacy-gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if _, err := database.Exec(`CREATE TABLE api_keys (id text PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}

	migration := gatewayIntegrationMigration()
	for attempt := 0; attempt < 2; attempt++ {
		if err := migration.Go(context.Background(), directSQLMigrationExecer{DB: database}); err != nil {
			t.Fatalf("apply gateway migration attempt %d: %v", attempt+1, err)
		}
	}

	for _, column := range gatewayAPIKeyColumns {
		var count int
		if err := database.QueryRow(
			`SELECT COUNT(*) FROM pragma_table_info('api_keys') WHERE name = ?`, column,
		).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Errorf("api_keys.%s count = %d, want 1", column, count)
		}
	}
	for table := range gatewayTableColumns {
		var count int
		if err := database.QueryRow(
			`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table,
		).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Errorf("table %s count = %d, want 1", table, count)
		}
	}
}

func TestGatewayIntegrationStorageMigrationUpgradesLegacySQLiteSchema(t *testing.T) {
	database, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "legacy-gateway-storage.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	for _, statement := range []string{
		`CREATE TABLE api_keys (id text PRIMARY KEY)`,
		`CREATE TABLE usage_records (id text PRIMARY KEY, request_id text, api_key_id text)`,
	} {
		if _, err := database.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}

	migration := gatewayIntegrationStorageMigration()
	for attempt := 0; attempt < 2; attempt++ {
		if err := migration.Go(context.Background(), directSQLMigrationExecer{DB: database}); err != nil {
			t.Fatalf("apply gateway storage migration attempt %d: %v", attempt+1, err)
		}
	}

	var count int
	if err := database.QueryRow(
		`SELECT COUNT(*) FROM pragma_table_info('api_keys') WHERE name = 'key_ciphertext'`,
	).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Errorf("api_keys.key_ciphertext count = %d, want 1", count)
	}
	if err := database.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_usage_request_key'`,
	).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Errorf("idx_usage_request_key count = %d, want 1", count)
	}
}

func TestAdminOAuthNonceMigrationCreatesExtensionTable(t *testing.T) {
	database, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "oauth-nonce.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	migration := adminOAuthNonceMigration()
	for attempt := 0; attempt < 2; attempt++ {
		if err := migration.Go(context.Background(), directSQLMigrationExecer{DB: database}); err != nil {
			t.Fatalf("apply oauth nonce migration attempt %d: %v", attempt+1, err)
		}
	}
	var count int
	if err := database.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'admin_o_auth_oidc_nonces'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("oauth nonce extension table count = %d, want 1", count)
	}
}

func TestGatewayCostCenterMigrationUpgradesLegacySQLiteSchema(t *testing.T) {
	database, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "legacy-cost-center.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if _, err := database.Exec(`CREATE TABLE gateway_projects (id text PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	migration := gatewayCostCenterMigration()
	for attempt := 0; attempt < 2; attempt++ {
		if err := migration.Go(context.Background(), directSQLMigrationExecer{DB: database}); err != nil {
			t.Fatalf("apply cost center migration attempt %d: %v", attempt+1, err)
		}
	}
	var count int
	if err := database.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('gateway_projects') WHERE name = 'cost_center_id'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("gateway_projects.cost_center_id count = %d, want 1", count)
	}
	for _, table := range []string{"gateway_cost_centers", "gateway_organization_cost_centers"} {
		if err := database.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("table %s count = %d, want 1", table, count)
		}
	}
}

func TestUsageCostCenterSnapshotMigrationUpgradesLegacySQLiteSchema(t *testing.T) {
	database, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "legacy-usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if _, err := database.Exec(`CREATE TABLE usage_records (id text PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	migration := usageCostCenterSnapshotMigration()
	for attempt := 0; attempt < 2; attempt++ {
		if err := migration.Go(context.Background(), directSQLMigrationExecer{DB: database}); err != nil {
			t.Fatalf("apply usage cost center migration attempt %d: %v", attempt+1, err)
		}
	}
	var count int
	if err := database.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('usage_records') WHERE name = 'cost_center_snapshot'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("usage_records.cost_center_snapshot count = %d, want 1", count)
	}
}
