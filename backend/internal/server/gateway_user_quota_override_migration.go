package server

import (
	"context"

	"tokenhub/backend/internal/dbschema"
)

func gatewayUserQuotaOverrideMigration() dbschema.Migration {
	return dbschema.Migration{
		Version: 41, Name: "add-gateway-user-quota-overrides",
		Go: addGatewayUserQuotaOverrideSchema, ChecksumOverride: "tokenhub-schema-gateway-user-quota-overrides-v1",
		StatementBudget: 2,
	}
}

func addGatewayUserQuotaOverrideSchema(ctx context.Context, db dbschema.MigrationExecer) error {
	var schema string
	updatedAtType := "datetime"
	if db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema) == nil {
		updatedAtType = "timestamptz"
	}
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS gateway_user_quota_overrides (
		tenant_external_id text NOT NULL, external_principal_id text NOT NULL,
		revision bigint NOT NULL CHECK (revision > 0 AND revision <= 9007199254740991),
		request_id text NOT NULL, requested_by text NOT NULL, reason text NOT NULL,
		daily_tokens text, weekly_tokens text, updated_at `+updatedAtType+` NOT NULL,
		PRIMARY KEY (tenant_external_id, external_principal_id))`)
	return err
}
