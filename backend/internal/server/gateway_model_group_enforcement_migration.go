package server

import (
	"context"
	"fmt"

	"tokenhub/backend/internal/dbschema"
)

func gatewayModelGroupEnforcementMigration() dbschema.Migration {
	return dbschema.Migration{
		Version:          23,
		Name:             "add-gateway-model-group-enforcement",
		Go:               addGatewayModelGroupEnforcement,
		ChecksumOverride: "tokenhub-schema-gateway-model-group-enforcement-v1",
		StatementBudget:  3,
	}
}

func addGatewayModelGroupEnforcement(ctx context.Context, db dbschema.MigrationExecer) error {
	var schema string
	if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err == nil {
		if _, err := db.ExecContext(ctx, `ALTER TABLE gateway_tenants ADD COLUMN IF NOT EXISTS model_group_enforcement_enabled boolean NOT NULL DEFAULT false`); err != nil {
			return fmt.Errorf("add gateway model group enforcement column: %w", err)
		}
		return nil
	}
	exists, err := sqliteColumnExists(ctx, db, "gateway_tenants", "model_group_enforcement_enabled")
	if err != nil {
		return fmt.Errorf("inspect gateway model group enforcement column: %w", err)
	}
	if !exists {
		if _, err := db.ExecContext(ctx, `ALTER TABLE "gateway_tenants" ADD COLUMN "model_group_enforcement_enabled" numeric NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("add gateway model group enforcement column: %w", err)
		}
	}
	return nil
}
