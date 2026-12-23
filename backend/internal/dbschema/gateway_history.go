package dbschema

func isHistoricalGatewayIntegrationChecksum(registry []Migration, dialect Dialect, row Applied) bool {
	if row.Dirty || row.Phase != PhaseExpand {
		return false
	}
	switch row.Version {
	case 7:
		if row.Name != "add-gateway-control-plane-schema-sqlite" || row.Checksum != "tokenhub-schema-gateway-control-plane-sqlite-v1" || dialect != DialectSQLite {
			return false
		}
	case 8:
		if row.Name != "add-gateway-control-plane-schema-postgres" || row.Checksum != "tokenhub-schema-gateway-control-plane-postgres-v1" || dialect != DialectPostgres {
			return false
		}
	default:
		return false
	}
	required := map[int64]struct {
		name, checksum string
		dialect        Dialect
	}{
		7:  {"add-gateway-integration-schema", "tokenhub-schema-gateway-integration-v1", ""},
		8:  {"complete-gateway-integration-schema", "tokenhub-schema-gateway-integration-storage-v1", ""},
		34: {"reconcile-gateway-integration-schema", "tokenhub-schema-gateway-integration-v1", ""},
		35: {"reconcile-gateway-integration-storage", "tokenhub-schema-gateway-integration-storage-v1", ""},
	}
	for _, migration := range registry {
		expected, ok := required[migration.Version]
		if !ok {
			continue
		}
		if migration.Name != expected.name || migration.Checksum() != expected.checksum || migration.Dialect != expected.dialect || migration.Phase != PhaseExpand {
			return false
		}
		delete(required, migration.Version)
	}
	return len(required) == 0
}
