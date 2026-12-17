package server

import "tokenhub/backend/internal/dbschema"

// Enterprise versions 7..18 have already shipped. Keep their checksums and
// append upstream expansions in order, without reusing a deployed version.
func enterpriseUpstreamMigration(migration dbschema.Migration) dbschema.Migration {
	migration.Version += 12
	return migration
}

func enterpriseUpstreamOverviewMigrations() []dbschema.Migration {
	migrations := overviewProjectionMigrations()
	for i := range migrations {
		migrations[i] = enterpriseUpstreamMigration(migrations[i])
	}
	return migrations
}
