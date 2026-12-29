package store

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"
)

const (
	// withdrawnRevisionsAtOnce and vectorOperationsAtOnce keep one statement
	// small while a long session is withdrawn.
	withdrawnRevisionsAtOnce = 200
	vectorOperationsAtOnce   = 500

	insertMemoryVectorOperation = `
		INSERT INTO memory_vector_outbox (
			contract_version, operation_key, operation, chat_session_id,
			source_revision, document_id, document_json, embedding_ready,
			required_source_state, status, attempts, retry_after, lease_owner,
			lease_until, last_error, created_at, updated_at
		) VALUES `
	memoryVectorOperationRow = "(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"
)

func memoryVectorOperationValues(item *MemoryVectorOutboxItem) []any {
	return []any{
		item.ContractVersion, item.OperationKey, item.Operation,
		item.ChatSessionID, item.SourceRevision, item.DocumentID,
		nullableString(strings.TrimSpace(item.DocumentJSON)), item.EmbeddingReady,
		item.RequiredSourceState, item.Status, item.Attempts,
		nullableTime(item.RetryAfter), nullableString(item.LeaseOwner),
		nullableTime(item.LeaseUntil), nullableString(item.LastError),
		nonZeroTime(item.CreatedAt), nonZeroTime(item.UpdatedAt),
	}
}

// withdrawMemorySourcesTx ends the given revisions and everything that was
// derived from them.
func withdrawMemorySourcesTx(ctx context.Context, tx *sql.Tx, sid string, revisions []string, supersededByRevision, lifecycleState, reason string, now time.Time, sourceStatePredicate string) error {
	deleted := lifecycleState == "deleted"
	ofRevisions := "WHERE chat_session_id = ? AND source_revision IN " + placeholders(len(revisions))
	ids := make([]any, 0, len(revisions)+1)
	ids = append(ids, sid)
	for _, revision := range revisions {
		ids = append(ids, revision)
	}
	update := func(statement, where string, values ...any) error {
		_, err := tx.ExecContext(ctx, statement+ofRevisions+where, append(values, ids...)...)
		return err
	}
	if err := update(`
		UPDATE memory_derivation_dependencies
		SET lifecycle_state = 'invalidated', invalidated_at = ?, updated_at = ?
		`, ` AND lifecycle_state = 'active'`, now, now); err != nil {
		return err
	}
	preciseStatePredicate, erasedFacts := " AND lifecycle_state = 'active'", ""
	if deleted {
		preciseStatePredicate, erasedFacts = "", `
		    evidence_excerpt = '', direct_evidence_ids_json = JSON_ARRAY(), payload_json = JSON_OBJECT(),
		    relationship_key = NULL, reveal_condition = NULL,`
	}
	if err := update(`
		UPDATE precise_memory_units
		SET lifecycle_state = 'invalidated',`+erasedFacts+`
		    updated_at = ?
		`, preciseStatePredicate, now); err != nil {
		return err
	}
	if err := update(`
		UPDATE memory_reprocessing_jobs
		SET status = 'stale_rejected', lease_owner = NULL, lease_until = NULL,
		    last_error = ?, updated_at = ?
		`, ` AND status IN ('pending', 'leased', 'retryable')`, reason, now); err != nil {
		return err
	}
	if err := update(`
		UPDATE memory_vector_outbox
		SET status = 'stale_rejected', lease_owner = NULL, lease_until = NULL,
		    last_error = ?, updated_at = ?
		`, ` AND operation = 'upsert' AND status IN ('pending', 'leased', 'retryable', 'needs_embedding')`, reason, now); err != nil {
		return err
	}
	erasedSource := ""
	if deleted {
		if err := update(`
			UPDATE memory_vector_outbox
			SET document_json = NULL, updated_at = ?
			`, ` AND operation = 'upsert'`, now); err != nil {
			return err
		}
		erasedSource = `, raw_user_content = '', raw_assistant_content = '',
		    source_message_id = NULL, source_generation_id = NULL, derived_result_json = NULL,
		    critic_input_snapshot_json = NULL, critic_input_snapshot_hash = NULL`
	}
	return update(`
		UPDATE memory_source_revisions
		SET lifecycle_state = ?, superseded_by_revision = ?,
		    invalidation_reason = ?, invalidated_at = ?, updated_at = ?`+erasedSource+`
		`, ` AND `+sourceStatePredicate, lifecycleState, nullableString(supersededByRevision), nullableString(reason), now, now)
}

// queuedVectorDocumentsTx returns the documents each revision has put into the
// vector store, in order.
func queuedVectorDocumentsTx(ctx context.Context, tx *sql.Tx, sid string, revisions []string) (map[string][]string, error) {
	values := make([]any, 0, len(revisions)+1)
	values = append(values, sid)
	for _, revision := range revisions {
		values = append(values, revision)
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT DISTINCT source_revision, document_id
		FROM memory_vector_outbox
		WHERE chat_session_id = ? AND source_revision IN `+placeholders(len(revisions))+`
		  AND operation = 'upsert' AND document_id <> ''
		ORDER BY document_id
	`, values...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	documents := map[string][]string{}
	for rows.Next() {
		var revision, documentID string
		if err := rows.Scan(&revision, &documentID); err != nil {
			return nil, err
		}
		documents[revision] = append(documents[revision], documentID)
	}
	return documents, rows.Err()
}

// enqueueNewMemoryVectorOperationsTx saves complete operations many at a time.
// One whose key is there already is saved by itself, which gives it a new key
// when the document was changed back in between.
func enqueueNewMemoryVectorOperationsTx(ctx context.Context, tx *sql.Tx, items []*MemoryVectorOutboxItem) error {
	for some := range slices.Chunk(items, vectorOperationsAtOnce) {
		keys := make([]any, len(some))
		for index, item := range some {
			keys[index] = item.OperationKey
		}
		existing, err := existingVectorOperationKeysTx(ctx, tx, keys)
		if err != nil {
			return err
		}
		fresh := make([]*MemoryVectorOutboxItem, 0, len(some))
		for _, item := range some {
			if !existing[item.OperationKey] {
				fresh = append(fresh, item)
				continue
			}
			if err := insertMemoryVectorOperationsTx(ctx, tx, fresh); err != nil {
				return err
			}
			fresh = fresh[:0]
			if _, err := enqueueMemoryVectorOperation(ctx, tx, item); err != nil {
				return err
			}
		}
		if err := insertMemoryVectorOperationsTx(ctx, tx, fresh); err != nil {
			return err
		}
	}
	return nil
}

func existingVectorOperationKeysTx(ctx context.Context, tx *sql.Tx, keys []any) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT operation_key FROM memory_vector_outbox WHERE operation_key IN `+placeholders(len(keys)), keys...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	existing := map[string]bool{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		existing[key] = true
	}
	return existing, rows.Err()
}

func insertMemoryVectorOperationsTx(ctx context.Context, tx *sql.Tx, items []*MemoryVectorOutboxItem) error {
	if len(items) == 0 {
		return nil
	}
	values := make([]any, 0, len(items)*strings.Count(memoryVectorOperationRow, "?"))
	for _, item := range items {
		values = append(values, memoryVectorOperationValues(item)...)
	}
	_, err := tx.ExecContext(ctx, insertMemoryVectorOperation+memoryVectorOperationRow+strings.Repeat(", "+memoryVectorOperationRow, len(items)-1), values...)
	if !preciseMemoryDuplicateKeyError(err) {
		return err
	}
	// Another writer saved one of them after the keys were read.
	for _, item := range items {
		if _, err := enqueueMemoryVectorOperation(ctx, tx, item); err != nil {
			return err
		}
	}
	return nil
}
