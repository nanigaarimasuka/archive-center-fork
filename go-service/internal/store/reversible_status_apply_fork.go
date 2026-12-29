package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ApplyReversibleStatusTransition saves a change of a state with its event, all
// or nothing. A change that was saved before is answered with what is there.
func (m *mariadbStore) ApplyReversibleStatusTransition(ctx context.Context, transition ReversibleStatusTransition) (result ReversibleStatusTransitionResult, returnErr error) {
	a := &reversibleStatusApply{
		store: m, ctx: ctx, transition: transition, event: transition.Event,
		sourceRevision: strings.TrimSpace(transition.SourceRevision),
		sourceUnitID:   strings.TrimSpace(transition.SourceUnitID),
		repair:         strings.TrimSpace(transition.SourceContract) == StateRepairContract,
	}
	if a.repair {
		if err := a.markAsRepair(); err != nil {
			return result, err
		}
	}
	defer func() {
		returnErr = reversibleStatusTransitionLockDiagnostic(returnErr, a.sourceRevision, a.sourceUnitID, a.event)
	}()
	if err := m.ensureDB(); err != nil {
		return result, err
	}
	if !a.namesItsSource() {
		return result, ErrSourceRevisionStale
	}

	// Join the source/outbox writer lane before taking any InnoDB locks. The
	// outbox join can lock the source PRIMARY before its unique revision index;
	// this transition's revision lookup takes those locks in the opposite order.
	m.memoryDerivationWriteMu.Lock()
	defer m.memoryDerivationWriteMu.Unlock()
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback() }() // Does nothing after the commit.
	a.tx = tx
	if err := a.save(); err != nil {
		return result, err
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	return a.result, nil
}

type reversibleStatusApply struct {
	store          *mariadbStore
	ctx            context.Context
	tx             *sql.Tx
	transition     ReversibleStatusTransition
	event          StatusChangeEvent
	sourceRevision string
	sourceUnitID   string
	repair         bool // changed by hand and not by an accepted source
	sourceTurn     int  // the turn of the source revision, 0 without one
	result         ReversibleStatusTransitionResult
}

// markAsRepair writes into the evidence that the change is a repair, and the
// pending thread to restore into the value.
func (a *reversibleStatusApply) markAsRepair() error {
	t, event := &a.transition, &a.event
	event.EvidenceJSON = repairStatusEvidence(event.EvidenceJSON, a.sourceRevision, a.sourceUnitID, t.DeleteCurrent)
	if t.CurrentValue != nil {
		current := *t.CurrentValue
		current.EvidenceJSON = repairStatusEvidence(current.EvidenceJSON, a.sourceRevision, a.sourceUnitID, false)
		if t.PendingSnapshot != nil {
			current.ValueJSON = repairPendingSnapshotValue(current.ValueJSON, t.PendingSnapshot)
			event.NewValueJSON = current.ValueJSON
		}
		t.CurrentValue = &current
	}
	if !t.DeleteCurrent {
		return nil
	}
	value := map[string]any{}
	_ = json.Unmarshal([]byte(event.NewValueJSON), &value)
	if value == nil {
		value = map[string]any{}
	}
	if t.PendingSnapshot != nil {
		value["pending_thread"] = t.PendingSnapshot
		value["repair_pending_snapshot"] = true
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	event.NewValueJSON = string(encoded)
	return nil
}

// namesItsSource tells whether the event and the value are complete and name
// the source they come from.
func (a *reversibleStatusApply) namesItsSource() bool {
	event := a.event
	if a.sourceUnitID == "" ||
		strings.TrimSpace(event.ChatSessionID) == "" ||
		strings.TrimSpace(event.StatusKey) == "" ||
		strings.TrimSpace(event.OwnerScope) == "" ||
		strings.TrimSpace(event.OwnerID) == "" ||
		event.SourceTurn < 0 {
		return false
	}
	if !a.repair && (strings.TrimSpace(a.transition.SourceContract) != acceptedSourceObservationContract ||
		a.sourceRevision == "" || event.SourceTurn == 0) {
		return false
	}
	if !a.isEvidenceOfSource(event.EvidenceJSON) {
		return false
	}
	current := a.transition.CurrentValue
	return current == nil ||
		current.ChatSessionID == event.ChatSessionID &&
			current.StatusKey == event.StatusKey &&
			current.OwnerScope == event.OwnerScope &&
			current.OwnerID == event.OwnerID &&
			current.SourceTurn == event.SourceTurn &&
			a.isEvidenceOfSource(current.EvidenceJSON)
}

func (a *reversibleStatusApply) isEvidenceOfSource(raw string) bool {
	evidence := map[string]any{}
	return json.Unmarshal([]byte(raw), &evidence) == nil &&
		strings.TrimSpace(fmt.Sprint(evidence["source_revision"])) == a.sourceRevision &&
		strings.TrimSpace(fmt.Sprint(evidence["source_unit_id"])) == a.sourceUnitID
}

// save does the work inside the transaction.
func (a *reversibleStatusApply) save() error {
	if err := a.lockSource(); err != nil {
		return err
	}
	if replayed, err := a.findReplay(); err != nil || replayed {
		return err
	}
	if a.transition.CurrentValue != nil || (a.repair && a.transition.DeleteCurrent) {
		if err := a.refuseOlderThanCurrent(); err != nil {
			return err
		}
	}
	if a.repair && len(a.transition.ArtifactChanges) > 0 {
		changes, err := applyStateRepairArtifactsTx(a.ctx, a.tx, a.event.ChatSessionID, a.sourceUnitID, a.transition.ArtifactChanges, nonZeroTime(a.event.CreatedAt))
		if err != nil {
			return err
		}
		a.event.EvidenceJSON = stateRepairArtifactsEvidence(a.event.EvidenceJSON, changes)
	}
	if err := a.saveCurrentValue(); err != nil {
		return err
	}
	priorEventID, err := a.store.latestActiveStatusEventIDTx(a.ctx, a.tx, a.event)
	if err != nil {
		return err
	}
	if err := a.insertEvent(); err != nil {
		return err
	}
	if a.sourceRevision != "" {
		if err := insertStatusTransitionDependenciesTx(a.ctx, a.tx, a.event, a.sourceRevision, a.sourceUnitID, priorEventID); err != nil {
			return err
		}
	}
	if a.repair && a.transition.PendingSnapshot != nil {
		return restoreRepairPendingSnapshotTx(a.ctx, a.tx, a.event.ChatSessionID, a.transition.PendingSnapshot)
	}
	if a.transition.CurrentValue != nil && !a.transition.DeleteCurrent && a.event.StatusKey == "narrative_state" {
		return projectNarrativePendingThreadTx(a.ctx, a.tx, a.event.ChatSessionID, a.result.CurrentValue.ValueJSON)
	}
	return nil
}

// lockSource locks the source revision, which must still be the active one.
func (a *reversibleStatusApply) lockSource() error {
	if a.sourceRevision == "" {
		// Imported history has no accepted-source row to lock. Reuse its existing
		// registry row to serialize operation replay without fabricating a source.
		var registryID int64
		return a.tx.QueryRowContext(a.ctx, `SELECT id FROM status_schema_registry WHERE id = ? FOR UPDATE`, a.event.RegistryID).Scan(&registryID)
	}
	var lifecycle string
	err := a.tx.QueryRowContext(a.ctx, `
		SELECT lifecycle_state, turn_index
		FROM memory_source_revisions
		WHERE chat_session_id = ? AND source_revision = ?
		FOR UPDATE
	`, a.event.ChatSessionID, a.sourceRevision).Scan(&lifecycle, &a.sourceTurn)
	if errors.Is(err, sql.ErrNoRows) || err == nil && strings.TrimSpace(lifecycle) != "active" {
		return ErrSourceRevisionStale
	}
	return err
}

// findReplay answers with the saved event if this change was saved before.
func (a *reversibleStatusApply) findReplay() (bool, error) {
	turn := a.sourceTurn
	if turn != a.event.SourceTurn {
		turn = 0
	}
	existing, err := statusEventBySourceUnit(a.ctx, a.tx, a.event.ChatSessionID, a.sourceRevision, a.sourceUnitID, turn)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	a.result.Event = existing
	a.result.Replayed = true
	if a.transition.CurrentValue != nil && !a.transition.DeleteCurrent {
		rows, err := a.store.listStatusCurrentValuesWithExecutor(a.ctx, a.tx, a.event.ChatSessionID, a.event.OwnerScope, a.event.OwnerID, a.event.StatusKey)
		if err != nil {
			return false, err
		}
		if len(rows) > 0 {
			a.result.CurrentValue = rows[0]
		}
	}
	return true, nil
}

// refuseOlderThanCurrent locks the current value and refuses a change that was
// observed in an earlier turn.
func (a *reversibleStatusApply) refuseOlderThanCurrent() error {
	owner := []any{a.event.ChatSessionID, a.event.OwnerScope, a.event.OwnerID, a.event.StatusKey}
	var existingTurn sql.NullInt64
	err := a.tx.QueryRowContext(a.ctx, `
		SELECT `+statusObservationTurnSQL("current_value")+`
		FROM status_current_values current_value
		WHERE chat_session_id = ? AND owner_scope = ? AND owner_id = ? AND status_key = ?
		FOR UPDATE
	`, owner...).Scan(&existingTurn)
	if errors.Is(err, sql.ErrNoRows) {
		// Explicit removal is still a projection observation. It keeps the
		// same ordering as a materialized value when a delayed source arrives.
		err = a.tx.QueryRowContext(a.ctx, `
			SELECT `+statusObservationTurnSQL("event")+`
			FROM status_change_events event
			LEFT JOIN memory_source_revisions source_revision
			  ON `+evidenceSourceRevisionSQL("event", "source_revision")+`
			WHERE event.chat_session_id = ? AND event.owner_scope = ? AND event.owner_id = ? AND event.status_key = ?
			  AND `+statusProjectionSourceSQL("event", "source_revision")+`
			  AND JSON_UNQUOTE(JSON_EXTRACT(event.evidence_json, '$.current_projection')) = 'true'
			  AND JSON_UNQUOTE(JSON_EXTRACT(event.evidence_json, '$.projection_action')) = 'remove'
			ORDER BY `+statusObservationTurnSQL("event")+` DESC, event.id DESC
			LIMIT 1 FOR UPDATE
		`, owner...).Scan(&existingTurn)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if existingTurn.Valid && int(existingTurn.Int64) > StatusChangeEventObservationTurn(a.event) {
		return ErrStatusProjectionStale
	}
	return nil
}

// saveCurrentValue writes the new value, or removes it for a repair that says so.
func (a *reversibleStatusApply) saveCurrentValue() error {
	if a.repair && a.transition.DeleteCurrent {
		_, err := a.tx.ExecContext(a.ctx, `DELETE FROM status_current_values WHERE chat_session_id = ? AND owner_scope = ? AND owner_id = ? AND status_key = ?`,
			a.event.ChatSessionID, a.event.OwnerScope, a.event.OwnerID, a.event.StatusKey)
		return err
	}
	if a.transition.CurrentValue == nil {
		return nil
	}
	current := *a.transition.CurrentValue
	now := nonZeroTime(current.CreatedAt)
	state := firstNonEmptyString(current.WriteState, "current")
	res, err := a.tx.ExecContext(a.ctx, `
		INSERT INTO status_current_values (
			chat_session_id, registry_id, status_key, owner_scope, owner_id, owner_label,
			value_kind, value_json, evidence_json, source_turn, write_state, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, 0), ?, ?)
		ON DUPLICATE KEY UPDATE
			id = LAST_INSERT_ID(id),
			registry_id = VALUES(registry_id),
			owner_label = VALUES(owner_label),
			value_kind = VALUES(value_kind),
			value_json = VALUES(value_json),
			evidence_json = VALUES(evidence_json),
			source_turn = VALUES(source_turn),
			write_state = VALUES(write_state),
			updated_at = CURRENT_TIMESTAMP(3)
	`, current.ChatSessionID, current.RegistryID, current.StatusKey, current.OwnerScope, current.OwnerID,
		nullableString(current.OwnerLabel), current.ValueKind, current.ValueJSON, current.EvidenceJSON,
		current.SourceTurn, state, now)
	if err != nil {
		return err
	}
	if id, idErr := res.LastInsertId(); idErr == nil && id > 0 {
		current.ID = id
	}
	current.CreatedAt = now
	current.UpdatedAt = now
	current.WriteState = state
	a.result.CurrentValue = current
	a.event.StatusValueID = current.ID
	return nil
}

func (a *reversibleStatusApply) insertEvent() error {
	event := a.event
	event.CreatedAt = nonZeroTime(event.CreatedAt)
	event.EventState = firstNonEmptyString(event.EventState, "recorded")
	res, err := a.tx.ExecContext(a.ctx, `
		INSERT INTO status_change_events (
			chat_session_id, registry_id, status_value_id, status_key, owner_scope, owner_id,
			event_kind, previous_value_json, new_value_json, evidence_json, source_turn,
			story_clock_json, event_state, created_at
		) VALUES (?, ?, NULLIF(?, 0), ?, ?, ?, ?, ?, ?, ?, NULLIF(?, 0), ?, ?, ?)
	`, event.ChatSessionID, event.RegistryID, event.StatusValueID, event.StatusKey, event.OwnerScope, event.OwnerID,
		event.EventKind, nullableString(event.PreviousValueJSON), nullableString(event.NewValueJSON),
		event.EvidenceJSON, event.SourceTurn, nullableString(event.StoryClockJSON), event.EventState, event.CreatedAt)
	if err != nil {
		return err
	}
	if id, idErr := res.LastInsertId(); idErr == nil && id > 0 {
		event.ID = id
	}
	a.event, a.result.Event = event, event
	return nil
}

func (m *mariadbStore) GetReversibleStatusEventBySourceUnit(ctx context.Context, chatSessionID, sourceRevision, sourceUnitID string) (StatusChangeEvent, error) {
	if err := m.ensureDB(); err != nil {
		return StatusChangeEvent{}, err
	}
	turn := 0
	err := m.db.QueryRowContext(ctx, `SELECT turn_index FROM memory_source_revisions WHERE chat_session_id = ? AND source_revision = ?`,
		chatSessionID, sourceRevision).Scan(&turn)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return StatusChangeEvent{}, err
	}
	return statusEventBySourceUnit(ctx, m.db, chatSessionID, sourceRevision, sourceUnitID, turn)
}

// statusEventBySourceUnit finds the event a unit of a source led to. With the
// source's turn it reads only the events of that turn. Without it (0) it reads
// all of the session's, 47 ms for 11,000 of them.
func statusEventBySourceUnit(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, chatSessionID, sourceRevision, sourceUnitID string, turn int) (StatusChangeEvent, error) {
	args := []any{chatSessionID, sourceRevision, sourceUnitID}
	ofTurn := ""
	if turn > 0 {
		ofTurn = "AND source_turn = ?"
		args = append(args, turn)
	}
	return scanStatusChangeEvent(db.QueryRowContext(ctx, `
		SELECT id, chat_session_id, registry_id, status_value_id, status_key, owner_scope, owner_id,
		       event_kind, previous_value_json, new_value_json, evidence_json, source_turn,
		       story_clock_json, event_state, created_at
		FROM status_change_events
		WHERE chat_session_id = ?
		  AND COALESCE(JSON_UNQUOTE(JSON_EXTRACT(evidence_json, '$.source_revision')), '') = ?
		  AND JSON_UNQUOTE(JSON_EXTRACT(evidence_json, '$.source_unit_id')) = ?
		  `+ofTurn+`
		ORDER BY id DESC
		LIMIT 1
	`, args...))
}
