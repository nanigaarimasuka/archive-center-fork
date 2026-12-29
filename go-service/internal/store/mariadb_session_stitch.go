package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

const SessionMigrationModeStitch = "stitch_keep_sources"

type SessionStitchRequest struct {
	SourceSessionIDs        []string                                           `json:"source_session_ids"`
	CurrentSessionID        string                                             `json:"current_session_id"`
	OperationID             string                                             `json:"operation_id"`
	RebuildPublicProjection func(extractionJSON, storedEvidence string) string `json:"-"`
}

type SessionStitchSegment struct {
	SessionID   string `json:"session_id"`
	Ordinal     int    `json:"ordinal"`
	Offset      int    `json:"offset"`
	ThroughTurn int    `json:"through_turn"`
}

type SessionStitchResult struct {
	MigrationID              int64                  `json:"migration_id"`
	TargetSessionID          string                 `json:"target_session_id"`
	Segments                 []SessionStitchSegment `json:"segments"`
	CurrentOffset            int                    `json:"current_offset"`
	CurrentSourceSessionID   string                 `json:"current_source_session_id"`
	CurrentSourceSessionIDs  []string               `json:"current_source_session_ids"`
	CurrentInputGroupAliases map[string][]string    `json:"current_input_group_aliases,omitempty"`
	EntityIDMap              map[string]string      `json:"-"`
}

type SessionStitchStore interface {
	StitchSessions(context.Context, SessionStitchRequest) (*SessionStitchResult, error)
}

// The request order is the author's story order. The active chat is always the
// last segment. Existing source rows are read in one transaction and never
// updated, locked for future use, or deleted by this operation.
func (m *mariadbStore) StitchSessions(ctx context.Context, req SessionStitchRequest) (*SessionStitchResult, error) {
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	current := strings.TrimSpace(req.CurrentSessionID)
	if current == "" || strings.TrimSpace(req.OperationID) == "" {
		return nil, errors.New("current_session_id and operation_id are required")
	}
	ids := []string{}
	seen := map[string]bool{current: true}
	for _, id := range req.SourceSessionIDs {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	if len(ids) == 0 {
		return nil, errors.New("select at least one previous session")
	}
	ids = append(ids, current)
	target := "stitch_" + sessionMigrationStringHash("session-stitch.v1", req.OperationID, strings.Join(ids, "\x1f"))[:40]
	conn, err := m.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	var acquired int
	if err := conn.QueryRowContext(ctx, `SELECT GET_LOCK(?, 60)`, target).Scan(&acquired); err != nil {
		return nil, err
	}
	if acquired != 1 {
		return nil, errors.New("session stitch is still processing; retry this operation")
	}
	defer restoreConnection(conn, `SELECT RELEASE_LOCK(?)`, target)
	// Use the existing migration ledger for retry and restart recovery.
	var migrationID int64
	var note string
	err = conn.QueryRowContext(ctx, `SELECT id, COALESCE(operator_note,'') FROM session_migrations WHERE target_session_id=? AND mode=? AND status NOT IN ('rolled_back','rollback_partial') ORDER BY id DESC LIMIT 1`, target, SessionMigrationModeStitch).Scan(&migrationID, &note)
	if err == nil {
		var result SessionStitchResult
		if err := json.Unmarshal([]byte(note), &result); err != nil {
			return nil, err
		}
		result.MigrationID, result.TargetSessionID = migrationID, target
		result.EntityIDMap, err = m.sessionStitchEntityMap(ctx, migrationID)
		return &result, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	schemas, err := readSessionMigrationSchemasTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	manifest := SessionMigrationManifest()
	snapshots := make([]map[string][]sessionMigrationRow, len(ids))
	targetRows := map[string][]sessionMigrationRow{}
	for _, entry := range manifest {
		plan, _ := SessionMigrationExecutionPlanFor(entry.Table)
		if err := sessionMigrationValidateSchema(schemas, plan); err != nil {
			return nil, err
		}
		for i, id := range ids {
			if snapshots[i] == nil {
				snapshots[i] = map[string][]sessionMigrationRow{}
			}
			rows, err := sessionMigrationReadManifestRows(ctx, tx, entry, plan, id)
			if err != nil {
				return nil, err
			}
			snapshots[i][entry.Table] = rows
		}
		targetRows[entry.Table], err = sessionMigrationReadManifestRows(ctx, tx, entry, plan, target)
		if err != nil {
			return nil, err
		}
	}
	// A stitched current chat still displays only its own tail, not the earlier
	// segments already imported into it. Keep that boundary through another join.
	var previousNote string
	previous := SessionStitchResult{CurrentSourceSessionID: current}
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(operator_note,'') FROM session_migrations WHERE target_session_id=? AND mode=? AND status NOT IN ('rolled_back','rollback_partial') ORDER BY id DESC LIMIT 1`, current, SessionMigrationModeStitch).Scan(&previousNote); err == nil {
		if err := json.Unmarshal([]byte(previousNote), &previous); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	rows, segments, err := sessionStitchSnapshot(ids, snapshots, current, req.RebuildPublicProjection, previous.CurrentOffset)
	if err != nil {
		return nil, err
	}
	result := &SessionStitchResult{TargetSessionID: target, Segments: segments, CurrentOffset: segments[len(segments)-1].Offset + previous.CurrentOffset, CurrentSourceSessionID: previous.CurrentSourceSessionID}
	result.CurrentSourceSessionIDs = append([]string{current}, previous.CurrentSourceSessionIDs...)
	result.CurrentInputGroupAliases = sessionStitchInputGroupAliases(snapshots[len(snapshots)-1]["audit_logs"], previous.CurrentInputGroupAliases)
	encoded, _ := json.Marshal(result)
	snapshots = nil // the copy frees the texts it is done with
	execution, err := completeSessionMigrationSnapshotTx(ctx, tx, SessionMigrationCompleteRequest{
		SourceSessionID: current, TargetSessionID: target, Mode: SessionMigrationModeStitch, OperatorNote: string(encoded),
	}, rows, targetRows, nil)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	result.MigrationID, result.EntityIDMap = execution.MigrationID, execution.EntityIDMap
	return result, nil
}

// Preserve the existing acceptance journal's group-member identities without
// copying its old-session lifecycle decisions or transient provider requests.
func sessionStitchInputGroupAliases(rows []sessionMigrationRow, prior map[string][]string) map[string][]string {
	result := map[string][]string{}
	appendIDs := func(key string, ids []string) {
		for _, id := range ids {
			found := false
			for _, old := range result[key] {
				if old == id {
					found = true
					break
				}
			}
			if id != "" && !found {
				result[key] = append(result[key], id)
			}
		}
	}
	for key, ids := range prior {
		appendIDs(key, ids)
	}
	for _, row := range rows {
		if row.Values["event_type"].Text != "source_acceptance_transition" {
			continue
		}
		var state struct {
			LogicalTurnID      string   `json:"logical_turn_id"`
			UserLogicalTurnIDs []string `json:"user_logical_turn_ids"`
		}
		if json.Unmarshal([]byte(row.Values["details_json"].Text), &state) == nil && state.LogicalTurnID != "" {
			appendIDs(state.LogicalTurnID, state.UserLogicalTurnIDs)
		}
	}
	return result
}

func (m *mariadbStore) sessionStitchEntityMap(ctx context.Context, id int64) (map[string]string, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT source_key, target_key FROM session_migration_artifact_row_map WHERE migration_id=? AND table_name='entity_identities' AND key_column_name='stable_entity_id'`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var a, b string
		if err := rows.Scan(&a, &b); err != nil {
			return nil, err
		}
		out[a] = b
	}
	return out, rows.Err()
}

// Explicit coordinate names only: duration, age, dates and prose are not turns.
func sessionStitchTurnColumn(key string) bool {
	switch key {
	case "turn_index", "source_turn", "source_turn_index", "source_turn_start", "source_turn_end", "turn_anchor", "first_seen_turn", "last_seen_turn", "first_turn", "last_turn", "last_evidence_turn", "created_turn", "resolved_turn", "last_verified_turn", "from_turn", "to_turn", "paid_turn", "cleared_turn", "valid_from_turn", "valid_to_turn", "candidate_source_turn":
		return true
	}
	return false
}

// sessionStitchJSONTurn tells whether a JSON field holds a turn. These are the
// names of the columns, and those that only notes inside a JSON column have: a
// correction, for one, is ordered by the turn it was recorded at. Of a relation
// also valid_from and valid_to are turns, which elsewhere are story dates.
func sessionStitchJSONTurn(object map[string]any, key string) bool {
	switch key {
	case "recorded_turn", "repair_recorded_turn", "restored_source_turn", "evidence_source_turn", "anchor_source_turn", "previous_source_turn", "source_turns", "source_evidence_turns":
		return true
	case "valid_from", "valid_to":
		_, relation := object["predicate"]
		return relation
	}
	return sessionStitchTurnColumn(key)
}

// sessionStitchMoveTurns adds offset to a turn, or to each of a list.
func sessionStitchMoveTurns(value any, offset int) any {
	switch value := value.(type) {
	case json.Number:
		if turn, err := strconv.Atoi(value.String()); err == nil && turn > 0 {
			return turn + offset
		}
	case []any:
		for i, item := range value {
			if _, ok := item.(json.Number); ok {
				value[i] = sessionStitchMoveTurns(item, offset)
			}
		}
	}
	return value
}

func sessionStitchJSON(raw string, offset int, replacements map[string]string) string {
	var value any
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	if d.Decode(&value) != nil {
		return raw
	}
	var visit func(any)
	visit = func(v any) {
		switch v := v.(type) {
		case []any:
			for _, item := range v {
				visit(item)
			}
		case map[string]any:
			for key, item := range v {
				if sessionStitchJSONTurn(v, key) {
					v[key] = sessionStitchMoveTurns(item, offset)
				}
				if text, ok := item.(string); ok {
					switch key {
					case "entity_id", "character_id", "subject_entity_id", "actor_entity_id", "source_revision", "logical_turn_id", "source_logical_turn_id":
						if replacement, ok := replacements[text]; ok {
							v[key] = replacement
						}
					}
				}
				visit(item)
			}
		}
	}
	visit(value)
	return canonJSON(value)
}

// Keep the selected order explicit in the durable operation note.
func sessionStitchCurrentOffset(raw string) (int, bool) {
	var result SessionStitchResult
	if json.Unmarshal([]byte(raw), &result) != nil || len(result.Segments) == 0 {
		return 0, false
	}
	return result.CurrentOffset, true
}

var _ SessionStitchStore = (*mariadbStore)(nil)
