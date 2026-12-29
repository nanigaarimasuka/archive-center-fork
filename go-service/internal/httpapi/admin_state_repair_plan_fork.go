package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// planAdminStateRepair works out what a repair of a stored state, or the undo
// of an earlier repair, would change.
func (s *Server) planAdminStateRepair(ctx context.Context, sid string, entry adminStateRepairEntry, now time.Time) (adminStateRepairPlan, error) {
	run := &adminStateRepairPlanning{server: s, sid: sid, entry: entry, now: now}
	for _, step := range []func(context.Context) error{run.findUndoneEvent, run.findTarget, run.readSource, run.changeValues, run.describe, run.undoArtifacts} {
		if err := step(ctx); err != nil {
			return run.plan, err
		}
	}
	return run.plan, nil
}

type adminStateRepairPlanning struct {
	server *Server
	sid    string
	// entry is the request, completed with the owner and key of its target.
	entry adminStateRepairEntry
	now   time.Time
	plan  adminStateRepairPlan
	// undone is the repair to undo, if this is an undo.
	undone         *store.StatusChangeEvent
	undoneEvidence map[string]any
	// The proof of the new value.
	source         map[string]any
	sourceTurn     int
	sourceRevision string
	// The value and the pending thread after the repair, nil if there is none.
	after        *store.StatusCurrentValue
	pendingAfter *store.PendingThread
}

// adminStatusEvent is the session's status event with this id, or nil.
func adminStatusEvent(ctx context.Context, reader store.StatusLifecycleStore, sid string, id int64) (*store.StatusChangeEvent, error) {
	events, err := reader.ListStatusChangeEvents(ctx, sid, "", "", "", -1)
	if err != nil {
		return nil, err
	}
	return firstCopy(events, func(event *store.StatusChangeEvent) bool { return event.ID == id }), nil
}

// firstCopy is a copy of the first matching row, or nil.
func firstCopy[T any](rows []T, matches func(*T) bool) *T {
	for i := range rows {
		if matches(&rows[i]) {
			row := rows[i]
			return &row
		}
	}
	return nil
}

func (run *adminStateRepairPlanning) findUndoneEvent(ctx context.Context) error {
	reader, ok := run.server.Store.(store.StatusLifecycleStore)
	if !ok {
		return fmt.Errorf("state history reader unavailable")
	}
	id := run.entry.UndoEventID
	if id <= 0 {
		return nil
	}
	event, err := adminStatusEvent(ctx, reader, run.sid, id)
	if err != nil {
		return err
	}
	if event == nil {
		return fmt.Errorf("repair event %d not found in session", id)
	}
	run.undone, run.undoneEvidence = event, parseJSONMap(event.EvidenceJSON)
	if stringFromMap(run.undoneEvidence, "repair_contract") != store.StateRepairContract {
		return fmt.Errorf("event %d is not a state repair", id)
	}
	run.entry.StatusKey, run.entry.OwnerScope, run.entry.OwnerID = event.StatusKey, event.OwnerScope, event.OwnerID
	run.entry.OperationID = extractionFirstNonEmpty(run.entry.OperationID, fmt.Sprintf("undo:%d", id))
	return nil
}

// findTarget reads the current value and the pending thread to repair.
func (run *adminStateRepairPlanning) findTarget(ctx context.Context) error {
	reader, ok := run.server.Store.(store.StatusCurrentValueStore)
	if !ok {
		return fmt.Errorf("current state reader unavailable")
	}
	entry := &run.entry
	entry.StatusKey = extractionFirstNonEmpty(entry.StatusKey, narrativeStateStatusKey)
	currents, err := reader.ListStatusCurrentValues(ctx, run.sid, entry.OwnerScope, entry.OwnerID, entry.StatusKey, -1)
	if err != nil {
		return err
	}
	var pending *store.PendingThread
	if entry.PendingThreadKey != "" {
		if pending, err = run.pendingThread(ctx, func(thread *store.PendingThread) bool { return thread.ThreadKey == entry.PendingThreadKey }); err != nil {
			return err
		}
		if pending == nil {
			return fmt.Errorf("pending source %q not found", entry.PendingThreadKey)
		}
		claim := narrativePendingClaim(*pending, "repair", 0)
		entry.OwnerScope, entry.OwnerID = narrativeStateOwnerScope(claim), narrativeStateOwnerID(claim)
	}
	run.plan.Before = firstCopy(currents, func(current *store.StatusCurrentValue) bool {
		return current.OwnerID == entry.OwnerID && current.OwnerScope == entry.OwnerScope
	})
	if pending == nil && run.plan.Before != nil {
		if pending, err = run.pendingOfValue(ctx, parseJSONMap(run.plan.Before.ValueJSON)); err != nil {
			return err
		}
	}
	run.plan.BeforePending = pending
	if run.plan.Before == nil && pending == nil && run.undone == nil {
		return fmt.Errorf("existing state or pending target not found")
	}
	return nil
}

func (run *adminStateRepairPlanning) pendingThread(ctx context.Context, matches func(*store.PendingThread) bool) (*store.PendingThread, error) {
	threads, err := run.server.Store.ListPendingThreads(ctx, run.sid, "all")
	if err != nil {
		return nil, err
	}
	return firstCopy(threads, matches), nil
}

// pendingOfValue is the thread a value belongs to: the stored one if it still
// exists, else the copy in the value.
func (run *adminStateRepairPlanning) pendingOfValue(ctx context.Context, value map[string]any) (*store.PendingThread, error) {
	snapshot := narrativePendingSnapshot(value)
	lifecycleKey := normalizeNarrativeLifecycleKey(stringFromMap(value, "lifecycle_key"))
	if snapshot == nil && lifecycleKey == "" {
		return nil, nil
	}
	stored, err := run.pendingThread(ctx, func(thread *store.PendingThread) bool {
		if snapshot != nil {
			return thread.ThreadKey == snapshot.ThreadKey
		}
		return normalizeNarrativeLifecycleKey(stringFromMap(parseJSONMap(thread.HookMetadataJSON), "lifecycle_key")) == lifecycleKey
	})
	if err != nil || stored != nil {
		return stored, err
	}
	return snapshot, nil
}

func (run *adminStateRepairPlanning) readSource(ctx context.Context) error {
	if run.undone != nil {
		run.source = mapFromAny(run.undoneEvidence["repair_source"])
		run.sourceTurn, run.sourceRevision = run.undone.SourceTurn, stringFromMap(run.undoneEvidence, "source_revision")
		return nil
	}
	var err error
	run.source, run.sourceTurn, run.sourceRevision, err = run.server.adminStateRepairStoredSource(ctx, run.sid, run.entry.Source)
	return err
}

func (run *adminStateRepairPlanning) changeValues(context.Context) error {
	if run.undone != nil {
		return run.restoreValues()
	}
	if len(run.entry.Replacement) == 0 {
		return fmt.Errorf("stored source available; explicit interpretation still required")
	}
	run.replaceValues()
	return nil
}

// restoreValues takes the values from before the undone repair.
func (run *adminStateRepairPlanning) restoreValues() error {
	undone := run.undone
	if before := mapFromAny(run.undoneEvidence["repair_before"]); len(before) > 0 {
		restored := &store.StatusCurrentValue{}
		if err := json.Unmarshal([]byte(mustCompactJSON(before)), restored); err != nil {
			return err
		}
		// Copied repair history retains its origin snapshot, but undo writes
		// the selected branch using the copied registry and owner identity.
		restored.ChatSessionID, restored.RegistryID = run.sid, undone.RegistryID
		restored.StatusKey, restored.OwnerScope, restored.OwnerID = undone.StatusKey, undone.OwnerScope, undone.OwnerID
		run.after = restored
	}
	if before := mapFromAny(run.undoneEvidence["repair_before_pending"]); len(before) > 0 {
		restored := &store.PendingThread{}
		if err := json.Unmarshal([]byte(mustCompactJSON(before)), restored); err != nil {
			return err
		}
		restored.ChatSessionID = run.sid
		run.pendingAfter = restored
	}
	return nil
}

// replaceValues puts the requested fields into the current value, or into a
// new value for the pending thread.
func (run *adminStateRepairPlanning) replaceValues() {
	pending := run.plan.BeforePending
	var current store.StatusCurrentValue
	var payload map[string]any
	if run.plan.Before != nil {
		current = *run.plan.Before
		payload = parseJSONMap(current.ValueJSON)
	} else {
		claim := narrativePendingClaim(*pending, "repair", 0)
		current = store.StatusCurrentValue{ChatSessionID: run.sid, StatusKey: narrativeStateStatusKey, OwnerScope: narrativeStateOwnerScope(claim), OwnerID: narrativeStateOwnerID(claim), OwnerLabel: narrativeStateOwnerLabel(claim), ValueKind: "note", WriteState: "current"}
		payload = narrativeStateValuePayload(claim, "", pending.SourceTurn)
	}
	maps.Copy(payload, run.entry.Replacement)
	payload["source_turn"] = run.sourceTurn
	// A repair does not create a new promise origin from a completion.
	delete(payload, "pending_thread")
	if pending != nil {
		run.pendingAfter = run.replacedPending(*pending, payload)
		payload["pending_thread"] = *run.pendingAfter
	}
	current.ValueJSON, current.SourceTurn = mustCompactJSON(payload), run.sourceTurn
	run.after = &current
}

func (run *adminStateRepairPlanning) replacedPending(pending store.PendingThread, payload map[string]any) *store.PendingThread {
	pending.Status = narrativeLifecycleProjectionStatus(normalizeNarrativeTransition(stringFromMap(payload, "transition")))
	pending.SourceTurn, pending.LastSeenTurn, pending.UpdatedAt = run.sourceTurn, run.sourceTurn, run.now
	pending.ResolvedTurn = 0
	if pending.Status == "resolved" {
		pending.ResolvedTurn, pending.ResolutionNote = run.sourceTurn, stringFromMap(payload, "value")
	}
	metadata := parseJSONMap(pending.HookMetadataJSON)
	metadata["status"], metadata["transition"], metadata["value"] = pending.Status, payload["transition"], payload["value"]
	pending.HookMetadataJSON = mustCompactJSON(metadata)
	return &pending
}

// recordedTurn is the turn at which the repair is noted: the chat's last one.
func (run *adminStateRepairPlanning) recordedTurn(ctx context.Context) int {
	turn := run.sourceTurn
	if latest, err := run.server.latestChatTurn(ctx, run.sid); err == nil {
		turn = max(turn, latest)
	}
	if run.plan.Before != nil {
		turn = max(turn, store.StatusCurrentObservationTurn(*run.plan.Before))
	}
	return turn
}

// describe writes the event and the transition that carry out the repair.
func (run *adminStateRepairPlanning) describe(ctx context.Context) error {
	plan, entry, after := &run.plan, run.entry, run.after
	operation := extractionFirstNonEmpty(entry.OperationID, operationKey("state-repair", run.sid, mustCompactJSON(entry)))
	unit := "state-repair:" + operation
	evidence := map[string]any{
		"repair_contract": store.StateRepairContract, "repair_operation_id": operation,
		"repair_recorded_turn": run.recordedTurn(ctx), "repair_at": run.now.Format(time.RFC3339Nano),
		"repair_source": run.source, "repair_before": plan.Before, "repair_before_pending": plan.BeforePending,
		"source_turn": run.sourceTurn, "source_revision": run.sourceRevision, "source_unit_id": unit,
		"current_projection": true, "source": "admin.state_repair", "evidence_excerpt": stringFromMap(run.source, "text"),
	}
	event := store.StatusChangeEvent{ChatSessionID: run.sid, StatusKey: entry.StatusKey, OwnerScope: entry.OwnerScope, OwnerID: entry.OwnerID, EventKind: "repair", SourceTurn: run.sourceTurn, EventState: "recorded", CreatedAt: run.now}
	if plan.Before != nil {
		event.RegistryID, event.PreviousValueJSON = plan.Before.RegistryID, plan.Before.ValueJSON
	}
	if run.undone != nil {
		evidence["undo_event_id"] = run.undone.ID
		event.RegistryID = run.undone.RegistryID
	}
	if after != nil {
		if run.undone != nil {
			original := parseJSONMap(after.EvidenceJSON)
			evidence["restored_source_turn"], evidence["restored_evidence"] = after.SourceTurn, original
			evidence["evidence_excerpt"], evidence["direct_evidence_ids"] = original["evidence_excerpt"], original["direct_evidence_ids"]
		}
		event.RegistryID, event.NewValueJSON = after.RegistryID, after.ValueJSON
	} else {
		evidence["projection_action"] = "remove"
		event.EventKind = "repair_undo"
	}
	event.EvidenceJSON = mustCompactJSON(evidence)
	if after != nil {
		after.EvidenceJSON, after.SourceTurn, after.UpdatedAt = event.EvidenceJSON, run.sourceTurn, run.now
		if after.CreatedAt.IsZero() {
			after.CreatedAt = run.now
		}
	}
	plan.OperationID, plan.After, plan.Event, plan.Source = operation, after, event, run.source
	plan.Transition = store.ReversibleStatusTransition{SourceContract: store.StateRepairContract, SourceRevision: run.sourceRevision, SourceUnitID: unit, CurrentValue: after, DeleteCurrent: after == nil, PendingSnapshot: run.pendingAfter, Event: event}
	return nil
}

// undoArtifacts turns the artifact changes of the undone repair around.
func (run *adminStateRepairPlanning) undoArtifacts(context.Context) error {
	if run.undone == nil {
		return nil
	}
	var changes []store.StateRepairArtifactChange
	if err := json.Unmarshal([]byte(mustCompactJSON(run.undoneEvidence["repair_artifacts"])), &changes); err != nil {
		return err
	}
	for i := range changes {
		change := &changes[i]
		change.VectorBeforeJSON, change.VectorAfterJSON = change.VectorAfterJSON, change.VectorBeforeJSON
		change.Before, change.After = change.After, change.Before
	}
	run.plan.Transition.ArtifactChanges = append(run.plan.Transition.ArtifactChanges, changes...)
	return nil
}
