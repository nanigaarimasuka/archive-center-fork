package httpapi

import (
	"context"
	"errors"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// observedStatusKind is a kind of status the Critic's observations keep, such
// as habits or relationships.
type observedStatusKind struct {
	lane, name, saveCall  string // in the save result
	statusKey, ownerScope string
	schemaName, label     string
	options               map[string]any
}

// observedStatusSaver saves the statuses of one kind: each observation as an
// event, and the latest one of an owner as its current value.
type observedStatusSaver struct {
	ctx        context.Context
	sid        string
	kind       observedStatusKind
	store      store.ReversibleStatusTransitionStore
	registryID int64
	current    map[string]store.StatusCurrentValue // by owner
	now        time.Time
	result     *artifactSaveResult
}

// observedStatus is an observation to save.
type observedStatus struct {
	unit                                      *store.PreciseMemoryUnit
	sourceUnitID                              string
	ownerID, ownerLabel, eventKind, valueJSON string
	evidence                                  map[string]any
	current                                   bool // else for the history only
}

func (s *Server) openObservedStatus(ctx context.Context, sid string, kind observedStatusKind, now time.Time, result *artifactSaveResult) (*observedStatusSaver, bool) {
	saver := &observedStatusSaver{ctx: ctx, sid: sid, kind: kind, current: map[string]store.StatusCurrentValue{}, now: now, result: result}
	var ok bool
	if saver.store, ok = s.Store.(store.ReversibleStatusTransitionStore); !ok {
		result.addSkipReason(kind.lane, "atomic_status_transition_store_unavailable", nil)
		return nil, false
	}
	if saver.registryID, ok = saver.definition(s.Store); !ok {
		return nil, false
	}
	values, err := saver.store.ListReversibleStatusCurrentValues(ctx, sid, kind.ownerScope, []string{kind.statusKey})
	if err != nil {
		result.addSkipReason(kind.lane, "current_projection_read_failed", err.Error())
		return nil, false
	}
	for _, value := range values {
		if value.StatusKey == kind.statusKey && value.OwnerScope == kind.ownerScope {
			saver.current[value.OwnerID] = value
		}
	}
	return saver, true
}

// definition is the id of the kind's definition in the session, saved if it is
// not there yet.
func (saver *observedStatusSaver) definition(st store.Store) (int64, bool) {
	kind, result := saver.kind, saver.result
	registry, ok := st.(store.StatusSchemaRegistryStore)
	if !ok {
		result.addSkipReason(kind.lane, "status_schema_registry_unavailable", nil)
		return 0, false
	}
	definition, err := registry.GetStatusSchemaDefinitionByKey(saver.ctx, saver.sid, kind.statusKey, kind.ownerScope)
	if err == nil {
		return definition.ID, true
	}
	if !errors.Is(err, store.ErrNotFound) {
		result.addSkipReason(kind.lane, "status_schema_lookup_failed", err.Error())
		return 0, false
	}
	result.Attempted++
	definitions, err := registry.SaveStatusSchemaDefinitions(saver.ctx, []store.StatusSchemaDefinition{{
		ChatSessionID: saver.sid,
		SchemaName:    kind.schemaName,
		StatusKey:     kind.statusKey,
		Label:         kind.label,
		OwnerScope:    kind.ownerScope,
		ValueKind:     "object",
		OptionsJSON:   mustCompactJSON(kind.options),
		RegistryState: "active",
		CreatedAt:     saver.now,
		UpdatedAt:     saver.now,
	}})
	if err != nil {
		saver.fail("SaveStatusSchemaDefinitions("+kind.name+")", err)
	}
	if err != nil || len(definitions) == 0 {
		return 0, false
	}
	result.StatusSchemaDefinitions++
	return definitions[0].ID, true
}

func (saver *observedStatusSaver) fail(call string, err error) {
	saver.result.Errors++
	saver.result.ErrorDetails = append(saver.result.ErrorDetails, call+": "+err.Error())
}

// replayed tells whether the observation is saved already, or cannot be looked up.
func (saver *observedStatusSaver) replayed(unit *store.PreciseMemoryUnit, sourceUnitID string) bool {
	_, err := saver.store.GetReversibleStatusEventBySourceUnit(saver.ctx, saver.sid, unit.SourceRevision, sourceUnitID)
	if errors.Is(err, store.ErrNotFound) {
		return false
	}
	if err != nil {
		saver.result.addSkipReason(saver.kind.lane, "source_unit_lookup_failed", err.Error())
	} else {
		saver.skipReplay(sourceUnitID)
	}
	return true
}

func (saver *observedStatusSaver) skipReplay(sourceUnitID string) {
	saver.result.addSkipReason(saver.kind.lane, "source_unit_replay_idempotent", map[string]any{"source_unit_id": sourceUnitID})
}

// save saves an observation, for the history only if a newer one was saved
// meanwhile. It tells whether it was saved, and whether as the current value.
func (saver *observedStatusSaver) save(status observedStatus) (saved, current bool) {
	previous := saver.current[status.ownerID]
	event := store.StatusChangeEvent{
		ChatSessionID:     saver.sid,
		RegistryID:        saver.registryID,
		StatusKey:         saver.kind.statusKey,
		OwnerScope:        saver.kind.ownerScope,
		OwnerID:           status.ownerID,
		EventKind:         status.eventKind,
		PreviousValueJSON: previous.ValueJSON,
		NewValueJSON:      status.valueJSON,
		EvidenceJSON:      mustCompactJSON(status.evidence),
		SourceTurn:        status.unit.SourceTurnEnd,
		EventState:        "history_only",
		CreatedAt:         saver.now,
	}
	var value *store.StatusCurrentValue
	if status.current {
		event.EventState = "recorded"
		value = &store.StatusCurrentValue{
			ChatSessionID: saver.sid,
			RegistryID:    saver.registryID,
			StatusKey:     saver.kind.statusKey,
			OwnerScope:    saver.kind.ownerScope,
			OwnerID:       status.ownerID,
			OwnerLabel:    status.ownerLabel,
			ValueKind:     "object",
			ValueJSON:     status.valueJSON,
			EvidenceJSON:  event.EvidenceJSON,
			SourceTurn:    status.unit.SourceTurnEnd,
			WriteState:    "current",
			CreatedAt:     previous.CreatedAt,
			UpdatedAt:     saver.now,
		}
		if value.CreatedAt.IsZero() {
			value.CreatedAt = saver.now
		}
	}
	apply := func() (store.ReversibleStatusTransitionResult, error) {
		return saver.store.ApplyReversibleStatusTransition(saver.ctx, store.ReversibleStatusTransition{
			SourceContract: status.unit.SourceContract,
			SourceRevision: status.unit.SourceRevision,
			SourceUnitID:   status.sourceUnitID,
			CurrentValue:   value,
			Event:          event,
		})
	}
	saver.result.Attempted++
	applied, err := apply()
	if value != nil && errors.Is(err, store.ErrStatusProjectionStale) {
		status.evidence["current_projection"] = false
		status.evidence["resolution_status"] = "concurrent_newer_projection_history_only"
		event.EvidenceJSON, event.EventState, value = mustCompactJSON(status.evidence), "history_only", nil
		applied, err = apply()
	}
	if err != nil {
		saver.fail(saver.kind.saveCall, err)
		return false, false
	}
	if applied.Replayed {
		saver.skipReplay(status.sourceUnitID)
		return false, false
	}
	if value != nil {
		saver.current[status.ownerID] = applied.CurrentValue
	}
	return true, value != nil
}
