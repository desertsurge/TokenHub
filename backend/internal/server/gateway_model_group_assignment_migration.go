package server

import (
	"context"

	"tokenhub/backend/internal/dbschema"
)

func gatewayModelGroupAssignmentMigration() dbschema.Migration {
	return dbschema.Migration{
		Version:          37,
		Name:             "add-gateway-model-group-assignments",
		Go:               addGatewayModelGroupAssignmentSchema,
		ChecksumOverride: "tokenhub-schema-gateway-model-group-assignments-v1",
		StatementBudget:  4,
	}
}

func addGatewayModelGroupAssignmentSchema(ctx context.Context, db dbschema.MigrationExecer) error {
	var schema string
	isPostgres := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema) == nil
	table := `CREATE TABLE IF NOT EXISTS gateway_model_group_assignments (
		id text PRIMARY KEY, tenant_id text, external_principal_id text,
		resolution_status text, group_id text, group_external_id text,
		group_policy_revision integer, source_organization_id text, resolution_path text,
		reason text, relation_revision integer, request_id text,
		created_at datetime, updated_at datetime)`
	if isPostgres {
		table = `CREATE TABLE IF NOT EXISTS gateway_model_group_assignments (
			id text PRIMARY KEY, tenant_id text, external_principal_id text,
			resolution_status text, group_id text, group_external_id text,
			group_policy_revision bigint, source_organization_id text, resolution_path text,
			reason text, relation_revision bigint, request_id text,
			created_at timestamptz, updated_at timestamptz)`
	}
	if _, err := db.ExecContext(ctx, table); err != nil {
		return err
	}
	for _, statement := range []string{
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_model_group_assignment_principal ON gateway_model_group_assignments (tenant_id, external_principal_id)`,
		`CREATE INDEX IF NOT EXISTS idx_gateway_model_group_assignments_tenant_id ON gateway_model_group_assignments (tenant_id)`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}
