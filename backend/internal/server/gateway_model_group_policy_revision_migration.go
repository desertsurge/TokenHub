package server

import (
	"context"
	"fmt"

	"tokenhub/backend/internal/dbschema"
)

func gatewayModelGroupPolicyRevisionMigration() dbschema.Migration {
	return dbschema.Migration{
		Version:          39,
		Name:             "add-gateway-model-group-policy-snapshot-revision",
		Go:               addGatewayModelGroupPolicyRevision,
		ChecksumOverride: "tokenhub-schema-gateway-model-group-policy-snapshot-revision-v1",
		StatementBudget:  2,
	}
}

func addGatewayModelGroupPolicyRevision(ctx context.Context, db dbschema.MigrationExecer) error {
	var schema string
	if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err == nil {
		if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS gateway_model_group_policy_revisions (
			tenant_external_id text PRIMARY KEY,
			revision bigint NOT NULL DEFAULT 0 CHECK (revision >= 0 AND revision <= 9007199254740991)
		)`); err != nil {
			return fmt.Errorf("create model group policy revision table: %w", err)
		}
		return nil
	}
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS gateway_model_group_policy_revisions (
		tenant_external_id text PRIMARY KEY,
		revision integer NOT NULL DEFAULT 0 CHECK (revision >= 0 AND revision <= 9007199254740991)
	)`)
	if err != nil {
		return fmt.Errorf("create model group policy revision table: %w", err)
	}
	return nil
}
