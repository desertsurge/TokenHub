package server

import (
	"context"
	"fmt"

	"tokenhub/backend/internal/dbschema"
)

func modelGroupQuotaAdmissionMigration() dbschema.Migration {
	return dbschema.Migration{
		Version: 40, Name: "persist-model-group-user-quota-admissions",
		Go: addModelGroupQuotaAdmissionSchema, ChecksumOverride: "tokenhub-schema-model-group-user-quota-admissions-v1",
		StatementBudget: 4,
	}
}

func addModelGroupQuotaAdmissionSchema(ctx context.Context, db dbschema.MigrationExecer) error {
	var schema string
	isPostgres := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema) == nil
	statement := `CREATE TABLE IF NOT EXISTS model_group_quota_admissions (
		request_id text PRIMARY KEY, tenant_id text NOT NULL, user_id text NOT NULL, user_quota_id text NOT NULL,
		day_bucket text NOT NULL, week_bucket text NOT NULL, held_tokens integer NOT NULL CHECK (held_tokens > 0),
		status text NOT NULL CHECK (status IN ('reserved', 'settled', 'recovered')),
		actual_tokens integer NOT NULL DEFAULT 0 CHECK (actual_tokens >= 0),
		admitted_at datetime NOT NULL, expires_at datetime NOT NULL, settled_at datetime)`
	if isPostgres {
		statement = `CREATE TABLE IF NOT EXISTS model_group_quota_admissions (
			request_id text PRIMARY KEY, tenant_id text NOT NULL, user_id text NOT NULL, user_quota_id text NOT NULL,
			day_bucket text NOT NULL, week_bucket text NOT NULL, held_tokens bigint NOT NULL CHECK (held_tokens > 0),
			status text NOT NULL CHECK (status IN ('reserved', 'settled', 'recovered')),
			actual_tokens bigint NOT NULL DEFAULT 0 CHECK (actual_tokens >= 0),
			admitted_at timestamptz NOT NULL, expires_at timestamptz NOT NULL, settled_at timestamptz)`
	}
	if _, err := db.ExecContext(ctx, statement); err != nil {
		return fmt.Errorf("create model group quota admissions: %w", err)
	}
	_, err := db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_model_group_quota_admission_recovery ON model_group_quota_admissions (status, expires_at)`)
	return err
}
