package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

// storedPendingThreads holds a session's thread rows, by thread key, while its
// recorded threads are written back. After a rollback nearly all of them are
// already as recorded, and a long session has hundreds: looking each one up and
// writing it took two statements a thread.
type storedPendingThreads map[string]storedPendingThread

type storedPendingThread struct {
	description, status, hookType, metadata sql.NullString
	resolvedTurn, sourceTurn, priority      sql.NullInt64
	updatedAt                               time.Time
}

// readStoredPendingThreadsTx reads the newest row of every thread key, the one
// a write goes to. The database compares the keys, as the write does.
func readStoredPendingThreadsTx(ctx context.Context, tx *sql.Tx, chatSessionID string) (storedPendingThreads, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT thread_key, description, status, resolved_turn, source_turn, priority,
		       hook_type, hook_metadata_json, updated_at
		FROM (
			SELECT pending_threads.*, ROW_NUMBER() OVER (PARTITION BY thread_key ORDER BY id DESC) AS newest
			FROM pending_threads
			WHERE chat_session_id = ?
		) ranked
		WHERE newest = 1
	`, chatSessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stored := storedPendingThreads{}
	for rows.Next() {
		var key string
		var row storedPendingThread
		if err := rows.Scan(&key, &row.description, &row.status, &row.resolvedTurn, &row.sourceTurn, &row.priority,
			&row.hookType, &row.metadata, &row.updatedAt); err != nil {
			return nil, err
		}
		stored[key] = row
	}
	return stored, rows.Err()
}

// projectTx writes a recorded thread back unless its row already is as
// updatePendingThreadByID would leave it.
func (stored storedPendingThreads) projectTx(ctx context.Context, tx *sql.Tx, chatSessionID, valueJSON string) error {
	var value struct {
		PendingThread *PendingThread `json:"pending_thread"`
	}
	if json.Unmarshal([]byte(valueJSON), &value) != nil || value.PendingThread == nil {
		return nil
	}
	row, ok := stored[value.PendingThread.ThreadKey]
	if ok && row.equals(value.PendingThread) {
		return nil
	}
	if ok {
		// Known, but no longer as read: an empty row equals nothing.
		stored[value.PendingThread.ThreadKey] = storedPendingThread{}
	} else {
		// The database may take this key for one spelled differently.
		clear(stored)
	}
	return projectNarrativePendingThreadTx(ctx, tx, chatSessionID, valueJSON)
}

func (row storedPendingThread) equals(p *PendingThread) bool {
	// Columns without a new text keep what they have; 0 is written as NULL.
	text := func(have sql.NullString, want string) bool {
		return strings.TrimSpace(want) == "" || (have.Valid && have.String == want)
	}
	number := func(have sql.NullInt64, want int) bool {
		return have.Valid == (want != 0) && (want == 0 || have.Int64 == int64(want))
	}
	return text(row.description, p.Description) &&
		text(row.status, firstNonEmptyString(p.Status, "open")) &&
		number(row.resolvedTurn, p.ResolvedTurn) && number(row.sourceTurn, p.SourceTurn) && number(row.priority, p.Priority) &&
		text(row.hookType, p.HookType) &&
		text(row.metadata, firstNonEmptyString(p.HookMetadataJSON, p.DetailsJSON)) &&
		!p.UpdatedAt.IsZero() && row.updatedAt.Equal(p.UpdatedAt.Truncate(time.Millisecond))
}
