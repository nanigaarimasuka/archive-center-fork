package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	_ "github.com/go-sql-driver/mysql"
)

// mariadbStore is the R1 MariaDB shadow target implementation.
// It is opened only through AC_STORE_MODE=mariadb_shadow and remains behind
// the dual-write wrapper with noop primary, so it is not an authority switch.
func (m *mariadbStore) SaveChatLog(ctx context.Context, log *ChatLog) error {
	if err := m.ensureDB(); err != nil {
		return err
	}
	if log == nil || strings.TrimSpace(log.ChatSessionID) == "" {
		return ErrInvalidRecord
	}
	role := strings.ToLower(strings.TrimSpace(log.Role))
	log.Role = role
	saved, err := m.db.ExecContext(ctx, `
		INSERT INTO chat_logs (chat_session_id, turn_index, role, content, created_at)
		VALUES (?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE id = LAST_INSERT_ID(id)
	`, log.ChatSessionID, log.TurnIndex, role, log.Content, nonZeroTime(log.CreatedAt))
	if err != nil {
		return err
	}
	if added, err := saved.RowsAffected(); err == nil && added == 1 {
		log.ID, err = saved.LastInsertId()
		return err
	}

	// The turn has a line of this role already: it must be the same.
	var existingContent string
	if err := m.db.QueryRowContext(ctx, `
		SELECT id, content
		FROM chat_logs
		WHERE chat_session_id = ? AND turn_index = ? AND role = ?
		LIMIT 1
	`, log.ChatSessionID, log.TurnIndex, role).Scan(&log.ID, &existingContent); err != nil {
		return err
	}
	if strings.TrimSpace(existingContent) != strings.TrimSpace(log.Content) {
		return fmt.Errorf("chat log role conflict for session %s turn %d role %s", log.ChatSessionID, log.TurnIndex, role)
	}
	return nil
}

func (m *mariadbStore) ListChatLogs(ctx context.Context, chatSessionID string, fromTurn, toTurn int) ([]ChatLog, error) {
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	selection := rowSelectionFromContext(ctx)
	only, args := selection.where([]any{chatSessionID, fromTurn, fromTurn, toTurn, toTurn})
	query := `
		SELECT ` + selection.columns("id, chat_session_id, turn_index, role, content, created_at", "content") + `
		FROM chat_logs
		WHERE chat_session_id = ? AND (? <= 0 OR turn_index >= ?) AND (? <= 0 OR turn_index <= ?)` + only + `
		ORDER BY turn_index ASC, id ASC
	`
	rows, err := m.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ChatLog
	for rows.Next() {
		var item ChatLog
		if err := rows.Scan(&item.ID, &item.ChatSessionID, &item.TurnIndex, &item.Role, &item.Content, &item.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (m *mariadbStore) LatestSessionTurnIndex(ctx context.Context, chatSessionID string) (int, error) {
	if err := m.ensureDB(); err != nil {
		return 0, err
	}
	var latest int
	if err := m.db.QueryRowContext(ctx, `
		SELECT COALESCE(MAX(turn_index), 0)
		FROM chat_logs
		WHERE chat_session_id = ?
	`, chatSessionID).Scan(&latest); err != nil {
		return 0, err
	}
	return latest, nil
}

func (m *mariadbStore) LatestTimelineTurnIndex(ctx context.Context, chatSessionID string) (int, error) {
	if err := m.ensureDB(); err != nil {
		return 0, err
	}
	var latest int
	err := m.db.QueryRowContext(ctx, `
		SELECT GREATEST(0, COALESCE(MAX(latest), 0)) FROM (
			SELECT MAX(turn_index) AS latest FROM chat_logs WHERE chat_session_id = ?
			UNION ALL SELECT MAX(turn_index) FROM memories WHERE chat_session_id = ?
			UNION ALL SELECT MAX(turn_anchor) FROM direct_evidence_records WHERE chat_session_id = ?
			UNION ALL SELECT MAX(source_turn) FROM kg_triples WHERE chat_session_id = ?
			UNION ALL SELECT MAX(to_turn) FROM episode_summaries WHERE chat_session_id = ?
		) AS timeline_turns
	`, chatSessionID, chatSessionID, chatSessionID, chatSessionID, chatSessionID).Scan(&latest)
	return latest, err
}

func (m *mariadbStore) SaveEffectiveInput(ctx context.Context, in *EffectiveInput) error {
	if err := m.ensureDB(); err != nil {
		return err
	}
	if in == nil || strings.TrimSpace(in.ChatSessionID) == "" {
		return ErrInvalidRecord
	}
	_, err := m.db.ExecContext(ctx, `
		INSERT INTO effective_input_logs (chat_session_id, turn_index, effective_input, created_at)
		VALUES (?, ?, ?, ?)
	`, in.ChatSessionID, in.TurnIndex, in.EffectiveInput, nonZeroTime(in.CreatedAt))
	return err
}

func (m *mariadbStore) GetEffectiveInput(ctx context.Context, chatSessionID string, turnIndex int) (*EffectiveInput, error) {
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	var item EffectiveInput
	err := m.db.QueryRowContext(ctx, `
		SELECT id, chat_session_id, turn_index, effective_input, created_at
		FROM effective_input_logs
		WHERE chat_session_id = ? AND turn_index = ?
		ORDER BY id DESC
		LIMIT 1
	`, chatSessionID, turnIndex).Scan(&item.ID, &item.ChatSessionID, &item.TurnIndex, &item.EffectiveInput, &item.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func (m *mariadbStore) ListEffectiveInputs(ctx context.Context, chatSessionID string, fromTurn, toTurn int) ([]EffectiveInput, error) {
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	rows, err := m.db.QueryContext(ctx, `
		SELECT `+rowSelectionFromContext(ctx).columns("id, chat_session_id, turn_index, effective_input, created_at", "effective_input")+`
		FROM effective_input_logs
		WHERE chat_session_id = ? AND (? <= 0 OR turn_index >= ?) AND (? <= 0 OR turn_index <= ?)
		ORDER BY turn_index ASC, id ASC
	`, chatSessionID, fromTurn, fromTurn, toTurn, toTurn)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []EffectiveInput{}
	for rows.Next() {
		var item EffectiveInput
		if err := rows.Scan(&item.ID, &item.ChatSessionID, &item.TurnIndex, &item.EffectiveInput, &item.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (m *mariadbStore) SaveMemory(ctx context.Context, mem *Memory) error {
	if err := m.ensureDB(); err != nil {
		return err
	}
	if mem == nil || strings.TrimSpace(mem.ChatSessionID) == "" {
		return ErrInvalidRecord
	}
	res, err := m.db.ExecContext(ctx, `
		INSERT INTO memories (
			chat_session_id, turn_index, summary_json, embedding, embedding_model,
			importance, emotional_boost, evidence, emotional_intensity,
			narrative_significance, place_wing, place_room, created_at
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, mem.ChatSessionID, mem.TurnIndex, nullableString(mem.SummaryJSON), nullableString(mem.Embedding),
		nullableString(mem.EmbeddingModel), mem.Importance, mem.EmotionalBoost, nullableString(mem.Evidence),
		mem.EmotionalIntensity, mem.NarrativeSignificance, nullableString(mem.PlaceWing),
		nullableString(mem.PlaceRoom), nonZeroTime(mem.CreatedAt))
	if err == nil {
		if id, idErr := res.LastInsertId(); idErr == nil {
			mem.ID = id
		}
	}
	return err
}

func (m *mariadbStore) ListMemories(ctx context.Context, chatSessionID string, fromTurn, toTurn int) ([]Memory, error) {
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	selection := rowSelectionFromContext(ctx)
	only, args := selection.where([]any{chatSessionID, fromTurn, fromTurn, toTurn, toTurn})
	rows, err := m.db.QueryContext(ctx, `
		SELECT `+selection.columns(memoryColumns, memoryLongColumns...)+`
		FROM memories
		WHERE chat_session_id = ? AND (? <= 0 OR turn_index >= ?) AND (? <= 0 OR turn_index <= ?)`+only+`
		ORDER BY turn_index ASC, id ASC
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Memory
	for rows.Next() {
		var item Memory
		var summaryJSON, embedding, embeddingModel, evidence, placeWing, placeRoom sql.NullString
		if err := rows.Scan(
			&item.ID, &item.ChatSessionID, &item.TurnIndex, &summaryJSON, &embedding,
			&embeddingModel, &item.Importance, &item.EmotionalBoost, &evidence,
			&item.EmotionalIntensity, &item.NarrativeSignificance, &placeWing,
			&placeRoom, &item.CreatedAt,
		); err != nil {
			return nil, err
		}
		item.SummaryJSON = stringFromNull(summaryJSON)
		item.Embedding = stringFromNull(embedding)
		item.EmbeddingModel = stringFromNull(embeddingModel)
		item.Evidence = stringFromNull(evidence)
		item.PlaceWing = stringFromNull(placeWing)
		item.PlaceRoom = stringFromNull(placeRoom)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (m *mariadbStore) ListMemoriesRange(ctx context.Context, chatSessionID string, fromTurn, toTurn int, includeIDs []int64) ([]Memory, error) {
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	idClause := ""
	args := []any{chatSessionID, fromTurn, fromTurn, toTurn, toTurn}
	if len(includeIDs) > 0 {
		placeholders := make([]string, 0, len(includeIDs))
		for _, id := range includeIDs {
			if id <= 0 {
				continue
			}
			placeholders = append(placeholders, "?")
			args = append(args, id)
		}
		if len(placeholders) > 0 {
			idClause = " OR id IN (" + strings.Join(placeholders, ",") + ")"
		}
	}
	selection := rowSelectionFromContext(ctx)
	only, args := selection.where(args)
	rows, err := m.db.QueryContext(ctx, `
		SELECT `+selection.columns(memoryColumns, memoryLongColumns...)+`
		FROM memories
		WHERE chat_session_id = ?
			AND (turn_index < 0 OR ((? <= 0 OR turn_index >= ?) AND (? <= 0 OR turn_index <= ?))`+idClause+`)`+only+`
		ORDER BY turn_index ASC, id ASC
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Memory
	for rows.Next() {
		var item Memory
		var summaryJSON, embedding, embeddingModel, evidence, placeWing, placeRoom sql.NullString
		if err := rows.Scan(
			&item.ID, &item.ChatSessionID, &item.TurnIndex, &summaryJSON, &embedding,
			&embeddingModel, &item.Importance, &item.EmotionalBoost, &evidence,
			&item.EmotionalIntensity, &item.NarrativeSignificance, &placeWing,
			&placeRoom, &item.CreatedAt,
		); err != nil {
			return nil, err
		}
		item.SummaryJSON = stringFromNull(summaryJSON)
		item.Embedding = stringFromNull(embedding)
		item.EmbeddingModel = stringFromNull(embeddingModel)
		item.Evidence = stringFromNull(evidence)
		item.PlaceWing = stringFromNull(placeWing)
		item.PlaceRoom = stringFromNull(placeRoom)
		out = append(out, item)
	}
	return out, rows.Err()
}

// updateSessionRow writes columns of one row of a session. A row that is gone is
// ErrNotFound; values that were there already are not.
func (m *mariadbStore) updateSessionRow(ctx context.Context, table string, set []string, args []any, id int64, chatSessionID string) error {
	const row = " WHERE id = ? AND chat_session_id = ?"
	result, err := m.db.ExecContext(ctx, "UPDATE "+table+" SET "+strings.Join(set, ", ")+row, append(args, id, chatSessionID)...)
	if err != nil {
		return err
	}
	return m.foundWhenUnchanged(ctx, result, "SELECT 1 FROM "+table+row, id, chatSessionID)
}

func (m *mariadbStore) UpdateMemoryImportance(ctx context.Context, chatSessionID string, memoryID int64, importance float64) error {
	if err := m.ensureDB(); err != nil {
		return err
	}
	return m.updateSessionRow(ctx, "memories", []string{"importance = ?"}, []any{importance}, memoryID, chatSessionID)
}

func (m *mariadbStore) UpdateMemoryExplorerFields(ctx context.Context, chatSessionID string, memoryID int64, patch MemoryExplorerPatch) error {
	if err := m.ensureDB(); err != nil {
		return err
	}
	set := []string{}
	args := []any{}
	if patch.SummaryJSON != nil {
		set = append(set, "summary_json = ?")
		args = append(args, *patch.SummaryJSON)
	}
	if patch.Importance != nil {
		set = append(set, "importance = ?")
		args = append(args, *patch.Importance)
	}
	if patch.PlaceWing != nil {
		set = append(set, "place_wing = ?")
		args = append(args, *patch.PlaceWing)
	}
	if patch.PlaceRoom != nil {
		set = append(set, "place_room = ?")
		args = append(args, *patch.PlaceRoom)
	}
	if len(set) == 0 {
		return ErrNotEnabled
	}
	return m.updateSessionRow(ctx, "memories", set, args, memoryID, chatSessionID)
}

func (m *mariadbStore) UpdateKGTripleExplorerFields(ctx context.Context, chatSessionID string, tripleID int64, patch KGTripleExplorerPatch) error {
	if err := m.ensureDB(); err != nil {
		return err
	}
	set := []string{}
	args := []any{}
	if patch.Subject != nil {
		set = append(set, "subject = ?")
		args = append(args, *patch.Subject)
	}
	if patch.Predicate != nil {
		set = append(set, "predicate = ?")
		args = append(args, *patch.Predicate)
	}
	if patch.Object != nil {
		set = append(set, "object = ?")
		args = append(args, *patch.Object)
	}
	if patch.ValidFrom.Set {
		set = append(set, "valid_from = ?")
		args = append(args, optionalIntArg(patch.ValidFrom))
	}
	if patch.ValidTo.Set {
		set = append(set, "valid_to = ?")
		args = append(args, optionalIntArg(patch.ValidTo))
	}
	if len(set) == 0 {
		return ErrNotEnabled
	}
	return m.updateSessionRow(ctx, "kg_triples", set, args, tripleID, chatSessionID)
}

func (m *mariadbStore) DeleteMemoryByID(ctx context.Context, chatSessionID string, memoryID int64) error {
	if err := m.ensureDB(); err != nil {
		return err
	}
	_, err := m.db.ExecContext(ctx, `
		DELETE FROM memories
		WHERE id = ? AND chat_session_id = ?
	`, memoryID, chatSessionID)
	return err
}

func (m *mariadbStore) DeleteDirectEvidenceByID(ctx context.Context, chatSessionID string, recordID int64) error {
	if err := m.ensureDB(); err != nil {
		return err
	}
	_, err := m.db.ExecContext(ctx, `
		DELETE FROM direct_evidence_records
		WHERE id = ? AND chat_session_id = ?
	`, recordID, chatSessionID)
	return err
}

func (m *mariadbStore) DeleteKGTripleByID(ctx context.Context, chatSessionID string, tripleID int64) error {
	if err := m.ensureDB(); err != nil {
		return err
	}
	_, err := m.db.ExecContext(ctx, `
		DELETE FROM kg_triples
		WHERE id = ? AND chat_session_id = ?
	`, tripleID, chatSessionID)
	return err
}

func (m *mariadbStore) DeleteCharacterByName(ctx context.Context, chatSessionID string, characterName string) error {
	if err := m.ensureDB(); err != nil {
		return err
	}
	name := strings.TrimSpace(characterName)
	if name == "" {
		return ErrNotFound
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM character_states WHERE chat_session_id = ? AND character_name = ?", chatSessionID, name); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM character_events WHERE chat_session_id = ? AND character_name = ?", chatSessionID, name); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM entities
		WHERE chat_session_id = ?
		  AND name = ?
		  AND (entity_type IS NULL OR entity_type = '' OR LOWER(entity_type) IN ('character', 'person', 'npc', 'protagonist', 'persona', 'player'))
	`, chatSessionID, name); err != nil {
		return err
	}
	return tx.Commit()
}

func (m *mariadbStore) UpdateDirectEvidenceExplorerFields(ctx context.Context, chatSessionID string, recordID int64, patch DirectEvidenceExplorerPatch) error {
	if err := m.ensureDB(); err != nil {
		return err
	}
	set := []string{}
	args := []any{}
	if patch.EvidenceText != nil {
		set = append(set, "evidence_text = ?")
		args = append(args, *patch.EvidenceText)
	}
	if patch.ArchiveState != nil {
		set = append(set, "archive_state = ?")
		args = append(args, *patch.ArchiveState)
	}
	if patch.CaptureVerification != nil {
		set = append(set, "capture_verification = ?")
		args = append(args, *patch.CaptureVerification)
	}
	if patch.CommittedGate != nil {
		set = append(set, "committed_gate = ?")
		args = append(args, *patch.CommittedGate)
	}
	if patch.RepairNeeded != nil {
		set = append(set, "repair_needed = ?")
		args = append(args, *patch.RepairNeeded)
	}
	if patch.Tombstoned != nil {
		set = append(set, "tombstoned = ?")
		args = append(args, *patch.Tombstoned)
	}
	if patch.SupersededByID.Set {
		set = append(set, "superseded_by_id = ?")
		args = append(args, optionalIntArg(patch.SupersededByID))
	}
	if len(set) == 0 {
		return ErrNotEnabled
	}
	return m.updateSessionRow(ctx, "direct_evidence_records", set, args, recordID, chatSessionID)
}

func optionalIntArg(value OptionalIntPatch) any {
	if value.Value == nil {
		return nil
	}
	return *value.Value
}

func (m *mariadbStore) SaveEvidence(ctx context.Context, e *DirectEvidence) error {
	if err := m.ensureDB(); err != nil {
		return err
	}
	if e == nil || strings.TrimSpace(e.ChatSessionID) == "" {
		return ErrInvalidRecord
	}
	res, err := m.db.ExecContext(ctx, `
		INSERT INTO direct_evidence_records (
			chat_session_id, evidence_kind, evidence_text, source_turn_start, source_turn_end,
			turn_anchor, source_message_ids_json, source_hash, archive_state, capture_stage,
			capture_verification, committed_gate, lineage_json, repair_needed, tombstoned,
			superseded_by_id, created_at
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, e.ChatSessionID, e.EvidenceKind, e.EvidenceText, e.SourceTurnStart, e.SourceTurnEnd,
		e.TurnAnchor, nullableString(e.SourceMessageIDsJSON), nullableString(e.SourceHash),
		e.ArchiveState, e.CaptureStage, e.CaptureVerification, nullableString(e.CommittedGate),
		nullableString(e.LineageJSON), e.RepairNeeded, e.Tombstoned, e.SupersededByID, nonZeroTime(e.CreatedAt))
	if err == nil {
		if id, idErr := res.LastInsertId(); idErr == nil && id > 0 {
			e.ID = id
		}
	}
	return err
}

func (m *mariadbStore) ListEvidence(ctx context.Context, chatSessionID string) ([]DirectEvidence, error) {
	return m.queryEvidence(ctx, "chat_session_id = ?", chatSessionID)
}

// queryEvidence lists the rows matching condition by start turn, then id.
func (m *mariadbStore) queryEvidence(ctx context.Context, condition string, args ...any) ([]DirectEvidence, error) {
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	selection := rowSelectionFromContext(ctx)
	only, args := selection.where(args)
	rows, err := m.db.QueryContext(ctx, `
		SELECT `+selection.columns(evidenceColumns, evidenceLongColumns...)+`
		FROM direct_evidence_records
		WHERE `+condition+only+`
		ORDER BY source_turn_start ASC, id ASC
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DirectEvidence
	for rows.Next() {
		var item DirectEvidence
		var turnAnchor, supersededByID sql.NullInt64
		var sourceMessageIDsJSON, sourceHash, committedGate, lineageJSON sql.NullString
		if err := rows.Scan(
			&item.ID, &item.ChatSessionID, &item.EvidenceKind, &item.EvidenceText,
			&item.SourceTurnStart, &item.SourceTurnEnd, &turnAnchor,
			&sourceMessageIDsJSON, &sourceHash, &item.ArchiveState, &item.CaptureStage,
			&item.CaptureVerification, &committedGate, &lineageJSON, &item.RepairNeeded,
			&item.Tombstoned, &supersededByID, &item.CreatedAt,
		); err != nil {
			return nil, err
		}
		item.TurnAnchor = intFromNull(turnAnchor)
		item.SourceMessageIDsJSON = stringFromNull(sourceMessageIDsJSON)
		item.SourceHash = stringFromNull(sourceHash)
		item.CommittedGate = stringFromNull(committedGate)
		item.LineageJSON = stringFromNull(lineageJSON)
		item.SupersededByID = int64FromNull(supersededByID)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (m *mariadbStore) ListEvidenceRange(ctx context.Context, chatSessionID string, fromTurn, toTurn int, includeIDs []int64) ([]DirectEvidence, error) {
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	idClause := ""
	args := []any{chatSessionID, fromTurn, fromTurn, toTurn, toTurn}
	if len(includeIDs) > 0 {
		placeholders := make([]string, 0, len(includeIDs))
		for _, id := range includeIDs {
			if id <= 0 {
				continue
			}
			placeholders = append(placeholders, "?")
			args = append(args, id)
		}
		if len(placeholders) > 0 {
			idClause = " OR id IN (" + strings.Join(placeholders, ",") + ")"
		}
	}
	selection := rowSelectionFromContext(ctx)
	only, args := selection.where(args)
	rows, err := m.db.QueryContext(ctx, `
		SELECT `+selection.columns(evidenceColumns, evidenceLongColumns...)+`
		FROM direct_evidence_records
		WHERE chat_session_id = ?
			AND tombstoned = FALSE
			AND COALESCE(superseded_by_id, 0) = 0
			AND (
				source_turn_start < 0 OR ((? <= 0 OR GREATEST(source_turn_start, source_turn_end, COALESCE(turn_anchor, 0)) >= ?)
			 AND (? <= 0 OR GREATEST(source_turn_start, source_turn_end, COALESCE(turn_anchor, 0)) <= ?))`+idClause+`
			)`+only+`
		ORDER BY source_turn_start ASC, id ASC
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DirectEvidence
	for rows.Next() {
		var item DirectEvidence
		var turnAnchor, supersededByID sql.NullInt64
		var sourceMessageIDsJSON, sourceHash, committedGate, lineageJSON sql.NullString
		if err := rows.Scan(
			&item.ID, &item.ChatSessionID, &item.EvidenceKind, &item.EvidenceText,
			&item.SourceTurnStart, &item.SourceTurnEnd, &turnAnchor,
			&sourceMessageIDsJSON, &sourceHash, &item.ArchiveState, &item.CaptureStage,
			&item.CaptureVerification, &committedGate, &lineageJSON, &item.RepairNeeded,
			&item.Tombstoned, &supersededByID, &item.CreatedAt,
		); err != nil {
			return nil, err
		}
		item.TurnAnchor = intFromNull(turnAnchor)
		item.SourceMessageIDsJSON = stringFromNull(sourceMessageIDsJSON)
		item.SourceHash = stringFromNull(sourceHash)
		item.CommittedGate = stringFromNull(committedGate)
		item.LineageJSON = stringFromNull(lineageJSON)
		item.SupersededByID = int64FromNull(supersededByID)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (m *mariadbStore) SaveKGTriple(ctx context.Context, t *KGTriple) error {
	if err := m.ensureDB(); err != nil {
		return err
	}
	if t == nil || strings.TrimSpace(t.ChatSessionID) == "" {
		return ErrInvalidRecord
	}
	_, err := m.db.ExecContext(ctx, `
		INSERT INTO kg_triples (chat_session_id, subject, predicate, object, valid_from, valid_to, source_turn, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, t.ChatSessionID, t.Subject, t.Predicate, t.Object, t.ValidFrom, t.ValidTo, t.SourceTurn, nonZeroTime(t.CreatedAt))
	return err
}

func (m *mariadbStore) ListKGTriples(ctx context.Context, chatSessionID string) ([]KGTriple, error) {
	return m.queryKGTriples(ctx, "chat_session_id = ?", chatSessionID)
}

// queryKGTriples lists the rows matching condition by id.
func (m *mariadbStore) queryKGTriples(ctx context.Context, condition string, args ...any) ([]KGTriple, error) {
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	selection := rowSelectionFromContext(ctx)
	only, args := selection.where(args)
	rows, err := m.db.QueryContext(ctx, `
		SELECT `+selection.columns(kgTripleColumns, kgTripleLongColumns...)+`
		FROM kg_triples
		WHERE `+condition+only+`
		ORDER BY id ASC
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []KGTriple
	for rows.Next() {
		var item KGTriple
		var validFrom, validTo, sourceTurn sql.NullInt64
		if err := rows.Scan(&item.ID, &item.ChatSessionID, &item.Subject, &item.Predicate,
			&item.Object, &validFrom, &validTo, &sourceTurn, &item.CreatedAt); err != nil {
			return nil, err
		}
		item.ValidFrom = intFromNull(validFrom)
		item.ValidTo = intFromNull(validTo)
		item.SourceTurn = intFromNull(sourceTurn)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (m *mariadbStore) ListKGTriplesRange(ctx context.Context, chatSessionID string, fromTurn, toTurn int) ([]KGTriple, error) {
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	rows, err := m.db.QueryContext(ctx, `
		SELECT id, chat_session_id, subject, predicate, object, valid_from, valid_to, source_turn, created_at
		FROM kg_triples
		WHERE chat_session_id = ?
			AND (
				source_turn < 0 OR valid_to IS NULL OR valid_to = 0
				OR ((? <= 0 OR source_turn >= ?) AND (? <= 0 OR source_turn <= ?))
			)
		ORDER BY id ASC
	`, chatSessionID, fromTurn, fromTurn, toTurn, toTurn)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []KGTriple
	for rows.Next() {
		var item KGTriple
		var validFrom, validTo, sourceTurn sql.NullInt64
		if err := rows.Scan(&item.ID, &item.ChatSessionID, &item.Subject, &item.Predicate,
			&item.Object, &validFrom, &validTo, &sourceTurn, &item.CreatedAt); err != nil {
			return nil, err
		}
		item.ValidFrom = intFromNull(validFrom)
		item.ValidTo = intFromNull(validTo)
		item.SourceTurn = intFromNull(sourceTurn)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (m *mariadbStore) SaveAuditLog(ctx context.Context, a *AuditLog) (resultErr error) {
	// Audit persistence must be diagnosable even when its caller cannot save
	// another audit entry (or deliberately ignores this optional write failure).
	defer func() {
		if resultErr != nil {
			slog.ErrorContext(ctx, "audit log persistence failed", "error", resultErr)
		}
	}()
	if err := m.ensureDB(); err != nil {
		return err
	}
	if a == nil {
		return ErrInvalidRecord
	}
	// An unresolved turn uses -1 in request diagnostics, not a database row ID.
	// Keep those diagnostics while representing the absent audit target as NULL.
	var targetID any = a.TargetID
	if a.TargetID < 0 {
		targetID = nil
	}
	_, err := m.db.ExecContext(ctx, `
		INSERT INTO audit_logs (created_at, event_type, chat_session_id, target_type, target_id, summary, details_json, source)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, nonZeroTime(a.CreatedAt), a.EventType, nullableString(a.ChatSessionID), nullableString(a.TargetType),
		targetID, nullableString(a.Summary), nullableString(a.DetailsJSON), nullableString(a.Source))
	return err
}

func (m *mariadbStore) ListAuditLogs(ctx context.Context, chatSessionID string, eventType string, limit int) ([]AuditLog, error) {
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	selection := rowSelectionFromContext(ctx)
	details, args := selection.auditDetailsColumn()
	only, args := selection.where(append(args, strings.TrimSpace(chatSessionID), chatSessionID, strings.TrimSpace(eventType), eventType))
	querySQL := `
		SELECT id, created_at, event_type, chat_session_id, target_type, target_id, summary, ` + details + `, source
		FROM audit_logs
		WHERE (? = '' OR chat_session_id = ?) AND (? = '' OR event_type = ?)` + only + `
		ORDER BY created_at DESC, id DESC
	`
	if limit > 0 {
		querySQL += "\nLIMIT ?"
		args = append(args, limit)
	}
	rows, err := m.db.QueryContext(ctx, querySQL, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []AuditLog
	for rows.Next() {
		var item AuditLog
		var sid, targetType, summary, detailsJSON, source sql.NullString
		var targetID sql.NullInt64
		if err := rows.Scan(&item.ID, &item.CreatedAt, &item.EventType, &sid, &targetType,
			&targetID, &summary, &detailsJSON, &source); err != nil {
			return nil, err
		}
		item.ChatSessionID = stringFromNull(sid)
		item.TargetType = stringFromNull(targetType)
		item.TargetID = int64FromNull(targetID)
		item.Summary = stringFromNull(summary)
		item.DetailsJSON = stringFromNull(detailsJSON)
		item.Source = stringFromNull(source)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (m *mariadbStore) CountAuditLogs(ctx context.Context, chatSessionID string, eventType string) (int, error) {
	if err := m.ensureDB(); err != nil {
		return 0, err
	}
	var total int
	if err := m.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM audit_logs
		WHERE (? = '' OR chat_session_id = ?) AND (? = '' OR event_type = ?)
	`, strings.TrimSpace(chatSessionID), chatSessionID, strings.TrimSpace(eventType), eventType).Scan(&total); err != nil {
		return 0, err
	}
	return total, nil
}

func (m *mariadbStore) ListSupersessionResolutions(ctx context.Context, chatSessionID string, limit int) ([]SupersessionResolutionRecord, error) {
	logs, err := m.ListAuditLogs(ctx, chatSessionID, "supersession_resolution", limit)
	if err != nil {
		return nil, err
	}
	out := make([]SupersessionResolutionRecord, 0, len(logs))
	for _, item := range logs {
		out = append(out, mariaSupersessionResolutionRecordFromAudit(item))
	}
	return out, nil
}

func mariaSupersessionResolutionRecordFromAudit(a AuditLog) SupersessionResolutionRecord {
	out := SupersessionResolutionRecord{
		ID:            a.ID,
		CreatedAt:     a.CreatedAt,
		ChatSessionID: a.ChatSessionID,
		TargetType:    a.TargetType,
		TargetID:      a.TargetID,
		DetailsJSON:   a.DetailsJSON,
		Source:        a.Source,
	}
	var details map[string]any
	if unmarshalExact(a.DetailsJSON, &details) == nil {
		out.ResolutionClass = stringFromAny(details["resolution_class"])
		out.SourceTurn = intFromAny(details["source_turn"])
		out.RelationshipKey = stringFromAny(details["relationship_key"])
		out.Reason = stringFromAny(details["reason"])
		if target := mapFromAny(details["target"]); target != nil {
			out.TargetType = firstNonEmptyString(stringFromAny(target["type"]), out.TargetType)
			if id := int64FromAny(target["id"]); id > 0 {
				out.TargetID = id
			}
		}
		if newTarget := mapFromAny(details["new_target"]); newTarget != nil {
			out.NewTargetType = stringFromAny(newTarget["type"])
			out.NewTargetID = int64FromAny(newTarget["id"])
		}
	}
	return out
}

func mapFromAny(raw any) map[string]any {
	value, _ := raw.(map[string]any)
	return value
}

func stringFromAny(raw any) string {
	switch value := raw.(type) {
	case string:
		return strings.TrimSpace(value)
	case fmt.Stringer:
		return strings.TrimSpace(value.String())
	case nil:
		return ""
	case float64: // Sprint would write a million as 1e+06.
		return strconv.FormatFloat(value, 'f', -1, 64)
	default:
		return strings.TrimSpace(fmt.Sprint(raw))
	}
}

func intFromAny(raw any) int {
	return int(int64FromAny(raw))
}

func int64FromAny(raw any) int64 {
	switch value := raw.(type) {
	case int:
		return int64(value)
	case int64:
		return value
	case float64:
		return int64(value)
	case json.Number:
		if out, err := value.Int64(); err == nil {
			return out
		}
		out, _ := value.Float64()
		return int64(out)
	case string:
		out, _ := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		return out
	default:
		return 0
	}
}
