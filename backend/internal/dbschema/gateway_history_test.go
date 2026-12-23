package dbschema

import (
	"context"
	"testing"
)

func gatewayHistoryRegistryForTest() []Migration {
	noop := func(context.Context, MigrationExecer) error { return nil }
	return []Migration{
		{Version: 7, Name: "add-gateway-integration-schema", Phase: PhaseExpand, Go: noop, ChecksumOverride: "tokenhub-schema-gateway-integration-v1"},
		{Version: 8, Name: "complete-gateway-integration-schema", Phase: PhaseExpand, Go: noop, ChecksumOverride: "tokenhub-schema-gateway-integration-storage-v1"},
		{Version: 34, Name: "reconcile-gateway-integration-schema", Phase: PhaseExpand, Go: noop, ChecksumOverride: "tokenhub-schema-gateway-integration-v1"},
		{Version: 35, Name: "reconcile-gateway-integration-storage", Phase: PhaseExpand, Go: noop, ChecksumOverride: "tokenhub-schema-gateway-integration-storage-v1"},
	}
}

func TestGatewayIntegrationHistoryVerifiesAcrossDialects(t *testing.T) {
	for dialect, row := range map[Dialect]Applied{
		DialectSQLite:   {Version: 7, Name: "add-gateway-control-plane-schema-sqlite", Phase: PhaseExpand, Checksum: "tokenhub-schema-gateway-control-plane-sqlite-v1"},
		DialectPostgres: {Version: 8, Name: "add-gateway-control-plane-schema-postgres", Phase: PhaseExpand, Checksum: "tokenhub-schema-gateway-control-plane-postgres-v1"},
	} {
		runner := &Runner{dialect: dialect, registry: gatewayHistoryRegistryForTest()}
		if err := runner.verifyApplied([]Applied{row}); err != nil {
			t.Fatalf("known gateway history rejected: %v", err)
		}
	}
}

func TestGatewayHistoryRejectsUnknownOrIncompleteBridge(t *testing.T) {
	for _, change := range []string{"checksum", "name", "phase", "dirty", "missing_expansion", "changed_expansion", "changed_original"} {
		t.Run(change, func(t *testing.T) {
			runner := &Runner{dialect: DialectSQLite, registry: gatewayHistoryRegistryForTest()}
			row := Applied{Version: 7, Name: "add-gateway-control-plane-schema-sqlite", Phase: PhaseExpand, Checksum: "tokenhub-schema-gateway-control-plane-sqlite-v1"}
			switch change {
			case "checksum":
				row.Checksum = "unknown"
			case "name":
				row.Name = "unknown"
			case "phase":
				row.Phase = PhaseContract
			case "dirty":
				row.Dirty = true
			case "missing_expansion":
				runner.registry = runner.registry[:3]
			case "changed_expansion":
				runner.registry[2].ChecksumOverride = "unknown"
			case "changed_original":
				runner.registry[0].ChecksumOverride = "unknown"
			}
			if err := runner.verifyApplied([]Applied{row}); err == nil {
				t.Fatal("unrecognized migration history accepted")
			}
		})
	}
}
