package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// MemoryVectorCompletion is one vector operation that was carried out. A memory
// also hands over its vector, to be kept with its row.
type MemoryVectorCompletion struct {
	OutboxID        int64
	Materialization *MemoryVectorMaterialization
}

// MemoryVectorGroupCompletionStore marks a claimed group as done with one
// commit. Operations are judged one by one: the first result holds the error of
// each, and the second is set when nothing was written.
type MemoryVectorGroupCompletionStore interface {
	CompleteMemoryVectorOperations(ctx context.Context, leaseOwner string, now time.Time, done []MemoryVectorCompletion) ([]error, error)
}

var _ MemoryVectorGroupCompletionStore = (*mariadbStore)(nil)

func (d *dualWriteStore) CompleteMemoryVectorOperations(ctx context.Context, leaseOwner string, now time.Time, done []MemoryVectorCompletion) ([]error, error) {
	if primary, ok := d.primary.(MemoryVectorGroupCompletionStore); ok {
		return primary.CompleteMemoryVectorOperations(ctx, leaseOwner, now, done)
	}
	if shadow, ok := d.shadow.(MemoryVectorGroupCompletionStore); ok {
		return shadow.CompleteMemoryVectorOperations(ctx, leaseOwner, now, done)
	}
	return nil, ErrNotEnabled
}

func (m *mariadbStore) CompleteMemoryVectorOperations(ctx context.Context, leaseOwner string, now time.Time, done []MemoryVectorCompletion) ([]error, error) {
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	if len(done) == 0 {
		return nil, nil
	}
	m.memoryDerivationWriteMu.Lock()
	defer m.memoryDerivationWriteMu.Unlock()
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }() // Does nothing after the commit.
	now = nonZeroTime(now)

	operations, err := lockLeasedVectorOperations(ctx, tx, done)
	if err != nil {
		return nil, err
	}
	results := make([]error, len(done))
	completed, stale := []any{}, []any{}
	for i, item := range done {
		operation, found := operations[item.OutboxID]
		if !found {
			results[i] = ErrLeaseExpired
			continue
		}
		var fenced bool
		if fenced, results[i] = operation.check(leaseOwner, now, item.Materialization); fenced {
			stale = append(stale, item.OutboxID)
		}
		if results[i] == nil && item.Materialization != nil {
			missing, err := storeMaterializedMemoryVector(ctx, tx, operation, item.Materialization)
			if err != nil {
				return nil, err
			}
			results[i] = missing
		}
		if results[i] == nil {
			completed = append(completed, item.OutboxID)
		}
	}
	if len(stale) > 0 {
		if _, err := tx.ExecContext(ctx, `
			UPDATE memory_vector_outbox
			SET status = 'stale_rejected', lease_owner = NULL, lease_until = NULL,
			    last_error = 'source_revision_fence_rejected', updated_at = ?
			WHERE id IN `+placeholders(len(stale))+`
		`, append([]any{now}, stale...)...); err != nil {
			return nil, err
		}
	}
	if len(completed) > 0 {
		if _, err := tx.ExecContext(ctx, `
			UPDATE memory_vector_outbox
			SET status = 'completed', retry_after = NULL,
			    lease_owner = NULL, lease_until = NULL, last_error = NULL, updated_at = ?
			WHERE id IN `+placeholders(len(completed))+`
		`, append([]any{now}, completed...)...); err != nil {
			return nil, err
		}
	}
	return results, tx.Commit()
}

// leasedVectorOperation is what a queued operation and its source look like now.
type leasedVectorOperation struct {
	status, operation, sessionID, revision, documentID string
	requiredState, sourceState                         string
	sourceTurn                                         int
	owner                                              sql.NullString
	leaseUntil                                         sql.NullTime
}

func lockLeasedVectorOperations(ctx context.Context, tx *sql.Tx, done []MemoryVectorCompletion) (map[int64]leasedVectorOperation, error) {
	ids := make([]any, len(done))
	for i, item := range done {
		ids[i] = item.OutboxID
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT o.id, o.status, o.operation, o.chat_session_id, o.source_revision,
		       o.document_id, o.lease_owner, o.lease_until,
		       o.required_source_state, s.lifecycle_state, s.turn_index
		FROM memory_vector_outbox o
		JOIN memory_source_revisions s
		  ON s.chat_session_id = o.chat_session_id
		 AND s.source_revision = o.source_revision
		WHERE o.id IN `+placeholders(len(ids))+`
		ORDER BY o.id
		FOR UPDATE
	`, ids...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	operations := make(map[int64]leasedVectorOperation, len(done))
	for rows.Next() {
		var id int64
		var o leasedVectorOperation
		if err := rows.Scan(&id, &o.status, &o.operation, &o.sessionID, &o.revision, &o.documentID,
			&o.owner, &o.leaseUntil, &o.requiredState, &o.sourceState, &o.sourceTurn); err != nil {
			return nil, err
		}
		operations[id] = o
	}
	return operations, rows.Err()
}

// check tells whether the operation still belongs to the worker and its source
// is still in the state it was queued for. fenced asks to mark it as rejected.
func (o leasedVectorOperation) check(leaseOwner string, now time.Time, vector *MemoryVectorMaterialization) (fenced bool, err error) {
	if o.status == "stale_rejected" {
		return false, ErrSourceRevisionStale
	}
	if o.status != "leased" || !o.leaseUntil.Valid || o.owner.String != leaseOwner || o.leaseUntil.Time.Before(now) {
		return false, ErrLeaseExpired
	}
	if vector != nil {
		if o.operation != "upsert" {
			return false, ErrLeaseExpired
		}
		if o.sessionID != strings.TrimSpace(vector.ChatSessionID) ||
			o.revision != strings.TrimSpace(vector.SourceRevision) ||
			o.documentID != strings.TrimSpace(vector.DocumentID) {
			return false, fmt.Errorf("memory vector materialization identity mismatch")
		}
	}
	if (o.requiredState == "active") != (o.sourceState == "active") {
		return true, ErrSourceRevisionStale
	}
	return false, nil
}

// storeMaterializedMemoryVector keeps the vector with its memory. rejected
// means that this memory cannot take it; err, that the database failed.
func storeMaterializedMemoryVector(ctx context.Context, tx *sql.Tx, operation leasedVectorOperation, vector *MemoryVectorMaterialization) (rejected, err error) {
	var embedding []float64
	if strings.TrimSpace(vector.EmbeddingModel) == "" || vector.SourceRowID <= 0 ||
		json.Unmarshal([]byte(strings.TrimSpace(vector.EmbeddingJSON)), &embedding) != nil || len(embedding) == 0 {
		return fmt.Errorf("invalid memory vector materialization"), nil
	}
	var memoryTurn int
	switch err := tx.QueryRowContext(ctx, `
		SELECT turn_index
		FROM memories
		WHERE id = ? AND chat_session_id = ?
		FOR UPDATE
	`, vector.SourceRowID, operation.sessionID).Scan(&memoryTurn); {
	case err == sql.ErrNoRows:
		return fmt.Errorf("materialized memory row is missing"), nil
	case err != nil:
		return nil, err
	case memoryTurn != operation.sourceTurn:
		return fmt.Errorf("materialized memory row source turn mismatch"), nil
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE memories
		SET embedding = ?, embedding_model = ?
		WHERE id = ? AND chat_session_id = ?
	`, vector.EmbeddingJSON, vector.EmbeddingModel, vector.SourceRowID, operation.sessionID)
	return nil, err
}
