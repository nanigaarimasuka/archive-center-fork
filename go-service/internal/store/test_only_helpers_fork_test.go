package store

import (
	"context"
	"database/sql"
)

// The functions of this file are used by tests only.

func sessionMigrationInsertManifestRow(
	ctx context.Context,
	tx *sql.Tx,
	migrationID int64,
	entry SessionMigrationManifestEntry,
	plan SessionMigrationExecutionPlan,
	source sessionMigrationRow,
	targetSessionID string,
	maps *sessionMigrationKeyMaps,
) (sessionMigrationRow, string, []sessionMigrationDeferredFK, error) {
	row, err := sessionMigrationPrepareRow(entry, plan, source, targetSessionID, maps)
	if err != nil {
		return sessionMigrationRow{}, "", nil, err
	}
	rows := []sessionMigrationPreparedRow{row}
	if err := sessionMigrationInsertPreparedRows(ctx, tx, migrationID, entry, plan, rows, maps); err != nil {
		return sessionMigrationRow{}, "", nil, err
	}
	return rows[0].target, rows[0].target.Values[plan.PrimaryKey[0]].Text, rows[0].deferred, nil
}

func SessionMigrationExecutionPlans() []SessionMigrationExecutionPlan {
	out := make([]SessionMigrationExecutionPlan, 0, len(sessionMigrationManifestV1))
	for _, entry := range sessionMigrationManifestV1 {
		if plan, ok := SessionMigrationExecutionPlanFor(entry.Table); ok {
			out = append(out, plan)
		}
	}
	return out
}

func SessionMigrationMetadataExclusions() []SessionMigrationMetadataExclusion {
	out := make([]SessionMigrationMetadataExclusion, len(sessionMigrationMetadataExclusionsV1))
	for index, entry := range sessionMigrationMetadataExclusionsV1 {
		out[index] = entry
		out[index].SessionColumns = append([]string(nil), entry.SessionColumns...)
	}
	return out
}
