package store

import (
	"context"
	"database/sql"
	"strings"
)

// sessionMigrationBatchRows is how many rows of bookkeeping one INSERT carries.
const sessionMigrationBatchRows = 500

// sessionMigrationRowBatch collects rows for one INSERT. A session copy notes
// two or three map rows for each copied row; sent one by one, those took more
// round trips than the copy itself.
type sessionMigrationRowBatch struct {
	insert string // up to and including VALUES
	row    string // the placeholders of one row
	args   []any
	rows   int
}

func (b *sessionMigrationRowBatch) add(ctx context.Context, tx *sql.Tx, args ...any) error {
	b.args = append(b.args, args...)
	b.rows++
	if b.rows < sessionMigrationBatchRows {
		return nil
	}
	return b.flush(ctx, tx)
}

func (b *sessionMigrationRowBatch) flush(ctx context.Context, tx *sql.Tx) error {
	if b.rows == 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, b.insert+" "+b.row+strings.Repeat(", "+b.row, b.rows-1), b.args...)
	b.args, b.rows = b.args[:0], 0
	return err
}

// sessionMigrationMapBatches holds the map rows of a copy that are not sent
// yet. Nothing reads those tables until the copy is over; flush sends the rest.
type sessionMigrationMapBatches struct {
	artifactKeys sessionMigrationRowBatch
	rowIDs       sessionMigrationRowBatch
}

func newSessionMigrationMapBatches() *sessionMigrationMapBatches {
	return &sessionMigrationMapBatches{
		artifactKeys: sessionMigrationRowBatch{
			insert: `INSERT INTO session_migration_artifact_row_map (
			migration_id, table_name, key_column_name, source_key, target_key, row_status
		) VALUES`, row: "(?, ?, ?, ?, ?, ?)",
		},
		rowIDs: sessionMigrationRowBatch{
			insert: `INSERT INTO session_migration_row_map (
			migration_id, table_name, source_row_id, target_row_id, row_status
		) VALUES`, row: "(?, ?, ?, ?, 'copied')",
		},
	}
}

func (b *sessionMigrationMapBatches) flush(ctx context.Context, tx *sql.Tx) error {
	if err := b.artifactKeys.flush(ctx, tx); err != nil {
		return err
	}
	return b.rowIDs.flush(ctx, tx)
}

// recordArtifactKey notes which key a copied row got: in the batch of a
// running copy, or at once when the maps have none.
func (maps *sessionMigrationKeyMaps) recordArtifactKey(ctx context.Context, tx *sql.Tx, migrationID int64, table, column, source, target, rowStatus string) error {
	if maps.batches == nil {
		return sessionMigrationInsertArtifactKeyMapTx(ctx, tx, migrationID, table, column, source, target, rowStatus)
	}
	if err := sessionMigrationCheckRowStatus(rowStatus); err != nil {
		return err
	}
	return maps.batches.artifactKeys.add(ctx, tx, migrationID, table, column, source, target, rowStatus)
}

// recordRowID does the same for the numeric ids of a copied row.
func (maps *sessionMigrationKeyMaps) recordRowID(ctx context.Context, tx *sql.Tx, migrationID int64, table string, source, target int64) error {
	if maps.batches == nil {
		return insertSessionMigrationRowMap(ctx, tx, migrationID, table, source, target)
	}
	return maps.batches.rowIDs.add(ctx, tx, migrationID, table, source, target)
}

// insertSessionMigrationExpectedVectors notes the vectors the copy must have.
func insertSessionMigrationExpectedVectors(ctx context.Context, tx *sql.Tx, migrationID int64, ids []string, documents map[string]SessionMigrationVectorDocument) error {
	batch := sessionMigrationRowBatch{
		insert: `INSERT INTO session_migration_vector_expected_ids (
				migration_id, document_id, source_table, source_row_id, observed
			) VALUES`, row: "(?, ?, ?, ?, FALSE)",
	}
	for _, id := range ids {
		document := documents[id]
		if err := batch.add(ctx, tx, migrationID, document.ID, document.SourceTable, document.SourceRowID); err != nil {
			return err
		}
	}
	return batch.flush(ctx, tx)
}
