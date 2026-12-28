package store

import (
	"context"
	"strings"
)

// CharacterNameLister lists the names ListCharacterStates would return, in the
// same order, without reading the states. A state holds the whole profile of
// its character.
type CharacterNameLister interface {
	ListCharacterNames(ctx context.Context, chatSessionID string) ([]string, error)
}

// latestCharacterNamesSQL keeps the rows latestCharacterStatesSQL keeps.
const latestCharacterNamesSQL = `
		SELECT character_name
		FROM (
			SELECT id, turn_index, character_name, ROW_NUMBER() OVER (
			         PARTITION BY BINARY character_name
			         ORDER BY turn_index DESC, id DESC
			       ) AS recency
			FROM character_states
			WHERE chat_session_id = ?
		) ranked
		WHERE recency = 1 OR TRIM(character_name) = ''
		ORDER BY turn_index DESC, id DESC`

func (m *mariadbStore) ListCharacterNames(ctx context.Context, chatSessionID string) ([]string, error) {
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	rows, err := m.db.QueryContext(ctx, latestCharacterNamesSQL, chatSessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var named []CharacterState
	seen := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		key := strings.ToLower(strings.TrimSpace(name))
		if key != "" && seen[key] {
			continue
		}
		seen[key] = true
		named = append(named, CharacterState{CharacterName: name})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	// A character can exist by a manual edit alone.
	if named, err = mariaApplyCharacterManualEdits(ctx, m.db, chatSessionID, "", named); err != nil {
		return nil, err
	}
	names := make([]string, len(named))
	for i, state := range named {
		names[i] = state.CharacterName
	}
	return names, nil
}
