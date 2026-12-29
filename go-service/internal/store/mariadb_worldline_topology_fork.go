package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// GetWorldlineTopologySnapshot reads, as of one moment, the sessions of the
// anchor session's character, how they forked, and their completed turns.
func (m *mariadbStore) GetWorldlineTopologySnapshot(ctx context.Context, anchorSessionID string, limit int) (WorldlineTopologySnapshot, error) {
	if err := m.ensureDB(); err != nil {
		return WorldlineTopologySnapshot{}, err
	}
	anchorSessionID = strings.TrimSpace(anchorSessionID)
	if anchorSessionID == "" {
		return WorldlineTopologySnapshot{}, errors.New("anchor_session_id is required")
	}
	if limit <= 0 {
		limit = 100
	}
	tx, err := m.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return WorldlineTopologySnapshot{}, err
	}
	defer func() { _ = tx.Rollback() }() // no effect once committed
	snapshot, err := readWorldlineTopology(ctx, tx, anchorSessionID, min(limit, 1000))
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		return WorldlineTopologySnapshot{}, err
	}
	return snapshot, nil
}

func readWorldlineTopology(ctx context.Context, tx *sql.Tx, anchorSessionID string, limit int) (WorldlineTopologySnapshot, error) {
	snapshot := WorldlineTopologySnapshot{AnchorSessionID: anchorSessionID, SessionIDs: []string{}, LineageRecords: []ForkLineageRecord{}, CompletedTurns: []WorldlineCompletedTurn{}}
	characters, err := queryTexts(ctx, tx, `
		SELECT DISTINCT stable_character_id
		FROM session_route_bindings
		WHERE canonical_session_id = ? AND binding_state = 'active'
		ORDER BY stable_character_id ASC
		LIMIT 2
	`, anchorSessionID)
	switch {
	case err != nil:
		return snapshot, err
	case len(characters) == 0:
		return snapshot, ErrNotFound
	case len(characters) > 1:
		return snapshot, errors.New("anchor session is bound to multiple stable characters")
	}
	snapshot.StableCharacterID = characters[0]

	snapshot.SessionIDs, err = queryTexts(ctx, tx, `
		SELECT canonical_session_id
		FROM session_route_bindings
		WHERE stable_character_id = ? AND binding_state = 'active'
		GROUP BY canonical_session_id
		ORDER BY CASE WHEN canonical_session_id = ? THEN 0 ELSE 1 END,
		         canonical_session_id ASC
		LIMIT ?
	`, snapshot.StableCharacterID, anchorSessionID, limit+1)
	if err != nil {
		return snapshot, err
	}
	if len(snapshot.SessionIDs) == 0 {
		return snapshot, ErrNotFound
	}
	if len(snapshot.SessionIDs) > limit {
		snapshot.SessionIDs, snapshot.Truncated = snapshot.SessionIDs[:limit], true
	}

	args := make([]any, len(snapshot.SessionIDs))
	for i, sessionID := range snapshot.SessionIDs {
		args[i] = sessionID
	}
	err = queryRows(ctx, tx, func(row rowScanner) error {
		record, err := scanForkLineage(row)
		snapshot.LineageRecords = append(snapshot.LineageRecords, record)
		return err
	}, `SELECT `+forkLineageColumns+`
		FROM session_fork_lineage
		WHERE chat_session_id IN `+placeholders(len(args))+`
		ORDER BY chat_session_id ASC, imported_at DESC, id DESC
	`, args...)
	if err != nil {
		return snapshot, err
	}

	// A turn is completed once it has a user's and an assistant's text. The
	// first letter tells whether there is one; a long text is not read through.
	const hasText = `(ASCII(content) NOT IN (0, 32) OR CHAR_LENGTH(TRIM(content)) > 0)`
	err = queryRows(ctx, tx, func(row rowScanner) error {
		var turn WorldlineCompletedTurn
		err := row.Scan(&turn.ChatSessionID, &turn.TurnIndex)
		if turn.ChatSessionID = strings.TrimSpace(turn.ChatSessionID); turn.ChatSessionID != "" && turn.TurnIndex > 0 {
			snapshot.CompletedTurns = append(snapshot.CompletedTurns, turn)
		}
		return err
	}, `
		SELECT chat_session_id, turn_index
		FROM chat_logs
		WHERE chat_session_id IN `+placeholders(len(args))+`
		  AND turn_index > 0
		GROUP BY chat_session_id, turn_index
		HAVING MAX(CASE WHEN LOWER(TRIM(role)) = 'user' AND `+hasText+` THEN 1 ELSE 0 END) = 1
		   AND MAX(CASE WHEN LOWER(TRIM(role)) = 'assistant' AND `+hasText+` THEN 1 ELSE 0 END) = 1
		ORDER BY turn_index ASC, chat_session_id ASC
		LIMIT ?
	`, append(args, worldlineTopologyCompletedTurnLimit+1)...)
	if len(snapshot.CompletedTurns) > worldlineTopologyCompletedTurnLimit {
		snapshot.CompletedTurns, snapshot.TurnsTruncated = snapshot.CompletedTurns[:worldlineTopologyCompletedTurnLimit], true
	}
	return snapshot, err
}

type rowScanner interface{ Scan(...any) error }

// queryRows calls read for each row of a query.
func queryRows(ctx context.Context, tx mariaQueryer, read func(rowScanner) error, query string, args ...any) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := read(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// queryTexts reads the texts of a query's only column, without blank ones.
func queryTexts(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]string, error) {
	texts := []string{}
	err := queryRows(ctx, tx, func(row rowScanner) error {
		var text string
		err := row.Scan(&text)
		if text = strings.TrimSpace(text); text != "" {
			texts = append(texts, text)
		}
		return err
	}, query, args...)
	return texts, err
}
