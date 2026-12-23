//go:build integration

package server

import (
	"context"
	"database/sql"
	"fmt"
)

// appendAnalyticsSequenceSeeds reads the analytics_sequences seed rows from db
// and appends a stable INSERT per row to statements. The boolean column is
// written with the dialect's literals so the dump round-trips exactly.
func appendAnalyticsSequenceSeeds(ctx context.Context, db *sql.DB, label, falseLiteral, trueLiteral string, statements []string) ([]string, error) {
	seedRows, err := db.QueryContext(ctx,
		"SELECT name, last_value, sequence_offset, history_migrated FROM analytics_sequences ORDER BY name")
	if err != nil {
		return nil, fmt.Errorf("dump %s baseline seeds: %w", label, err)
	}
	defer func() { _ = seedRows.Close() }()
	for seedRows.Next() {
		var name string
		var lastValue, sequenceOffset int64
		var historyMigrated bool
		if err := seedRows.Scan(&name, &lastValue, &sequenceOffset, &historyMigrated); err != nil {
			return nil, err
		}
		historyFlag := falseLiteral
		if historyMigrated {
			historyFlag = trueLiteral
		}
		statements = append(statements, fmt.Sprintf(
			"INSERT INTO analytics_sequences (name, last_value, sequence_offset, history_migrated) VALUES ('%s', %d, %d, %s)",
			name, lastValue, sequenceOffset, historyFlag))
	}
	return statements, seedRows.Err()
}
