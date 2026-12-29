package httpapi

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// bodyEvent is one body event of a turn on its way into the state of a
// character: what happened before, and what it changes.
type bodyEvent struct {
	source      entityIdentitySourceContext
	turn        int
	kind        string
	semanticKey string
	sourceUnit  string
	character   bodyCharacterConfig
	observation map[string]any
	history     []store.StatusChangeEvent
	previous    store.StatusCurrentValue
	excerpt     string
	evidenceIDs []int64
}

// saveBodyTrackingFromExtraction saves the body events the critic found in a
// turn. One that cannot be saved is noted in result and does not stop the rest.
func (s *Server) saveBodyTrackingFromExtraction(ctx context.Context, sid string, turn int, extraction map[string]any, content string, evidence []store.DirectEvidence, now time.Time, result *artifactSaveResult) {
	if s == nil || s.Store == nil || result == nil {
		return
	}
	events := sliceFromAny(extraction["body_events"])
	source, accepted := storyClockSourceMetadata(ctx, sid, turn, content)
	if !accepted {
		if len(events) > 0 {
			result.addSkipReason("body_events", "accepted_source_required", nil)
		}
		return
	}
	cfg, err := s.initializeAutomaticBodyTracking(ctx, sid)
	if err != nil {
		result.addBodyError("body tracking settings: ", err)
		return
	}
	if !cfg.CycleTrackingEnabled && !cfg.AutomaticPregnancyEnabled || len(events) == 0 {
		return
	}
	atomicStore, ok := s.Store.(store.ReversibleStatusTransitionStore)
	if !ok {
		result.addSkipReason("body_events", "atomic_status_store_unavailable", nil)
		return
	}
	for index, raw := range events {
		event := bodyEvent{source: source, turn: turn, observation: storyClockJSONMap(mapFromAny(raw))}
		event.kind = stringFromMap(event.observation, "kind")
		switch event.kind {
		case "period_start", "pregnancy_confirmed", "pregnancy_ended", "recovery_started", "recovery_ended", "conception_exposure":
		default:
			continue // Other observations remain in the admitted source memory.
		}
		var found bool
		if event.character, found = s.bodyTrackingCharacter(ctx, sid, cfg, event.observation); !found {
			result.addSkipReason("body_events", "character_not_configured", map[string]any{"index": index})
			continue
		}
		event.semanticKey = strings.TrimSpace(stringFromMap(event.observation, "semantic_event_key"))
		if event.semanticKey == "" {
			event.semanticKey = fmt.Sprintf("source:%s:body:%d", source.LogicalTurnID, index)
		}
		s.saveBodyEvent(ctx, sid, cfg, &event, content, evidence, now, atomicStore, result)
	}
}

func (result *artifactSaveResult) addBodyError(what string, err error) {
	result.Errors++
	result.ErrorDetails = append(result.ErrorDetails, what+err.Error())
}

func (s *Server) saveBodyEvent(ctx context.Context, sid string, cfg bodyTrackingConfig, event *bodyEvent, content string, evidence []store.DirectEvidence, now time.Time, atomicStore store.ReversibleStatusTransitionStore, result *artifactSaveResult) {
	owner := event.character.EntityID
	event.sourceUnit = bodyTrackingEventSourceUnit(event.character, event.semanticKey)
	var err error
	if event.history, err = s.bodyTrackingActiveHistory(ctx, sid, owner); err != nil {
		result.addBodyError("body event history: ", err)
		return
	}
	s.bodyTrackingParentageObservation(ctx, sid, event.observation)
	var unchanged bool
	if event.observation, unchanged = bodyTrackingObservationUpdate(event.history, event.sourceUnit, event.observation); unchanged {
		return
	}
	values, err := s.bodyTrackingCurrentValues(ctx, sid)
	if err != nil {
		result.addBodyError("body current state: ", err)
		return
	}
	for _, value := range values {
		if value.OwnerID == owner {
			event.previous = value
		}
	}
	definition, err := s.ensureBodyTrackingDefinition(ctx, sid, now)
	if err != nil {
		result.addBodyError("", err)
		return
	}
	event.excerpt = sanitizeEvidenceExcerptForTurn(stringFromMap(event.observation, "evidence_excerpt"), content)
	event.evidenceIDs = storyClockMatchingEvidenceIDs(evidence, sid, event.turn, event.excerpt)
	event.describe(reversibleObservationContext(ctx, s.Store, sid))

	projection, isCurrent := bodyTrackingObservationProjection(event.previous, event.character, event.observation, event.turn)
	proof := event.proof(isCurrent)
	if event.kind == "conception_exposure" {
		model, cycles := bodyTrackingExposureModel(cfg, event.character, event.previous, event.observation, event.history)
		model["source"], model["visibility"] = event.observation["source"], event.observation["visibility"]
		proof["model_result"], proof["model_cycles"] = model, cycles
		if isCurrent {
			event.applyModel(projection, model)
		}
	}
	transition := store.ReversibleStatusTransition{
		SourceContract: event.source.ContractVersion, SourceRevision: event.source.Revision, SourceUnitID: event.sourceUnit,
		Event: store.StatusChangeEvent{
			ChatSessionID: sid, RegistryID: definition.ID, StatusKey: bodyTrackingStatusKey, OwnerScope: reversibleStateOwnerScope, OwnerID: owner,
			EventKind: event.kind, PreviousValueJSON: event.previous.ValueJSON, NewValueJSON: mustCompactJSON(projection), EvidenceJSON: mustCompactJSON(proof),
			SourceTurn: event.turn, StoryClockJSON: reversibleObservationStoryClockJSON(mapFromAny(event.observation["observed_at"])),
			EventState: "history_only", CreatedAt: now,
		},
	}
	if isCurrent {
		transition.Event.EventState = "recorded"
		transition.CurrentValue = &store.StatusCurrentValue{
			ChatSessionID: sid, RegistryID: definition.ID, StatusKey: bodyTrackingStatusKey, OwnerScope: reversibleStateOwnerScope, OwnerID: owner, OwnerLabel: event.character.CharacterName,
			ValueKind: "object", ValueJSON: transition.Event.NewValueJSON, EvidenceJSON: transition.Event.EvidenceJSON,
			SourceTurn: event.turn, WriteState: "current", CreatedAt: now, UpdatedAt: now,
		}
	}
	result.Attempted++
	saved, err := atomicStore.ApplyReversibleStatusTransition(ctx, transition)
	if errors.Is(err, store.ErrStatusProjectionStale) && isCurrent {
		// Match the existing reversible owner: an intervening later source
		// changes current projection eligibility, not the observed history.
		isCurrent = false
		proof["current_projection"] = false
		proof["resolution_status"] = "concurrent_newer_projection_history_only"
		transition.CurrentValue = nil
		transition.Event.EvidenceJSON = mustCompactJSON(proof)
		transition.Event.EventState = "history_only"
		saved, err = atomicStore.ApplyReversibleStatusTransition(ctx, transition)
	}
	if err != nil {
		result.addBodyError("ApplyReversibleStatusTransition(body_tracking): ", err)
		return
	}
	if !saved.Replayed {
		result.PhysicalConditions++
		result.NarrativeStateEvents++
		if isCurrent {
			result.NarrativeCurrentStates++
		}
	}
}

// describe completes the observation with whom it is about and where it comes from.
func (event *bodyEvent) describe(observedAt any) {
	observation := event.observation
	observation["semantic_event_key"], observation["character_id"] = event.semanticKey, event.character.EntityID
	observation["origin_entity_id"] = extractionFirstNonEmpty(event.character.OriginEntityID, event.character.EntityID)
	observation["observed_at"] = observedAt
	observation["source"] = map[string]any{"source_revision": event.source.Revision, "source_unit_id": event.sourceUnit, "source_turn": event.turn, "evidence_excerpt": event.excerpt, "direct_evidence_ids": event.evidenceIDs}
	if event.kind == "pregnancy_confirmed" {
		event.observation = bodyPregnancyConfirmedTerm(event.character, observation, parseJSONMap(event.previous.ValueJSON))
	}
}

// proof is what is kept with a change to show what it rests on.
func (event *bodyEvent) proof(isCurrent bool) map[string]any {
	return map[string]any{
		"contract_version": bodyTrackingStateContract, "source": "critic.body_events", "source_contract": event.source.ContractVersion,
		"source_revision": event.source.Revision, "source_unit_id": event.sourceUnit, "logical_turn_id": event.source.LogicalTurnID, "source_turn": event.turn,
		"subject_entity_id": event.character.EntityID, "origin_entity_id": event.observation["origin_entity_id"], "semantic_event_key": event.semanticKey,
		"evidence_excerpt": event.excerpt, "direct_evidence_ids": event.evidenceIDs, "history_observation": event.observation, "current_projection": isCurrent,
	}
}

// applyModel puts what the model makes of an exposure into the current state.
func (event *bodyEvent) applyModel(projection, model map[string]any) {
	history, observation := event.history, event.observation
	projection["latest_model_result"] = model
	selected := mapFromAny(model["selected_pregnancy"])
	prior := mapFromAny(projection["modeled_pregnancy"])
	priorEnded := bodyPregnancyTermReading(bodyPregnancyTerm(event.character, prior, true), mapFromAny(observation["occurred_at"]))["stage"] == "modeled_birth_completed"
	sameEvent := len(prior) > 0 && stringFromMap(prior, "semantic_event_key") == event.semanticKey
	if sameEvent {
		delete(projection, "modeled_pregnancy")
	}
	if len(selected) > 0 && (sameEvent || len(prior) == 0 || priorEnded || bodyPregnancyCandidateBefore(selected, prior)) {
		projection["modeled_pregnancy"] = selected
	}
	if current := mapFromAny(projection["modeled_pregnancy"]); len(current) > 0 {
		current["paternity"] = bodyTrackingModelPaternity(parseJSONMap(mustCompactJSON(current)), history, observation, model)
	}
	// A confirmation may have inherited this model association. Refresh that
	// association on source correction; explicit parentage has no model key.
	pregnancy := mapFromAny(projection["pregnancy"])
	parentage := mapFromAny(pregnancy["paternity"])
	if key := stringFromMap(parentage, "model_event_key"); key != "" && (key == event.semanticKey || key == stringFromMap(mapFromAny(projection["modeled_pregnancy"]), "semantic_event_key")) {
		linked := mapFromAny(projection["modeled_pregnancy"])["paternity"]
		if linked == nil {
			linked = map[string]any{"status": "unknown", "knowledge": "not_inferred", "visibility": "private"}
		}
		pregnancy["paternity"] = linked
		if fact := mapFromAny(mapFromAny(projection["observed_facts"])["pregnancy_confirmed"]); len(fact) > 0 {
			fact["paternity"] = linked
		}
	}
}
