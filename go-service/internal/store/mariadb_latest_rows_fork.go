package store

import (
	"context"
	"database/sql"
)

// The queries here pick the newest row of each group from one scan of a
// session. Looking up the newest row once per stored row grew with the square
// of the session: seconds per read after a thousand turns.

// latestWorldRulesSQL lists the last version of every world rule of one
// session (its only argument), narrowed by condition on current_rule.
func latestWorldRulesSQL(condition string) string {
	return `
		SELECT current_rule.id, current_rule.chat_session_id, current_rule.scope, current_rule.scope_name,
		       current_rule.category, current_rule.` + "`key`" + `, current_rule.value_json, current_rule.genre,
		       current_rule.source_turn, current_rule.pinned, current_rule.suppressed, current_rule.user_corrected,
		       current_rule.created_at, current_rule.updated_at
		FROM (
			SELECT id, ROW_NUMBER() OVER (
			         PARTITION BY scope, ` + "`key`" + `, scope_name
			         ORDER BY COALESCE(source_turn, 0) DESC, id DESC
			       ) AS recency
			FROM world_rules
			WHERE chat_session_id = ?
		) ranked
		JOIN world_rules current_rule ON current_rule.id = ranked.id
		WHERE ranked.recency = 1` + condition + `
		ORDER BY current_rule.scope, current_rule.category, current_rule.` + "`key`"
}

// latestCharacterStatesSQL lists the last state of every character of one
// session. Every state holds the whole profile, so the full history is far
// larger than its last rows; it is ranked by id before any profile is read.
// Names are told apart byte by byte and rows without a name are all kept: the
// caller decides which of those are the same character.
const latestCharacterStatesSQL = `
		SELECT state.id, state.chat_session_id, state.character_name, state.appearance_json, state.personality_json,
		       state.status_json, state.relationships_json, state.speech_style_json, state.field_provenance_json,
		       state.turn_index, state.created_at, state.updated_at
		FROM (
			SELECT id, character_name, ROW_NUMBER() OVER (
			         PARTITION BY BINARY character_name
			         ORDER BY turn_index DESC, id DESC
			       ) AS recency
			FROM character_states
			WHERE chat_session_id = ?
		) ranked
		JOIN character_states state ON state.id = ranked.id
		WHERE ranked.recency = 1 OR TRIM(ranked.character_name) = ''
		ORDER BY state.turn_index DESC, state.id DESC`

// characterStatesBeforeSQL lists the last state every character had before a
// turn. Its arguments are the session and the turn twice; 0 means no limit.
const characterStatesBeforeSQL = `
		SELECT state.id, state.chat_session_id, state.character_name, state.appearance_json,
		       state.personality_json, state.status_json, state.relationships_json,
		       state.speech_style_json, state.field_provenance_json, state.turn_index, state.created_at, state.updated_at
		FROM (
			SELECT id, ROW_NUMBER() OVER (
			         PARTITION BY character_name
			         ORDER BY COALESCE(turn_index, 0) DESC, id DESC
			       ) AS recency
			FROM character_states
			WHERE chat_session_id = ?
			  AND (? <= 0 OR COALESCE(turn_index, 0) < ?)
		) ranked
		JOIN character_states state ON state.id = ranked.id
		WHERE ranked.recency = 1
		ORDER BY state.turn_index DESC, state.id DESC`

// sessionStateRecentLogs is how many messages the session state looks at for
// the characters mentioned last.
const sessionStateRecentLogs = 8

// newestChatLogs lists the last messages of a session, the newest first.
func newestChatLogs(ctx context.Context, tx *sql.Tx, chatSessionID string, limit int) ([]ChatLog, error) {
	logs := []ChatLog{}
	err := queryRows(ctx, tx, func(row rowScanner) error {
		var log ChatLog
		err := row.Scan(&log.ID, &log.ChatSessionID, &log.TurnIndex, &log.Role, &log.Content, &log.CreatedAt)
		logs = append(logs, log)
		return err
	}, `
		SELECT id, chat_session_id, turn_index, role, content, created_at
		FROM chat_logs
		WHERE chat_session_id = ?
		ORDER BY turn_index DESC, id DESC
		LIMIT ?
	`, chatSessionID, limit)
	return logs, err
}
