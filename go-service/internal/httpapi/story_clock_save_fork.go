package httpapi

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// saveStoryClockFromExtraction records what the turn says about the time in the
// story, and makes it the current time when that can be told from it.
func (s *Server) saveStoryClockFromExtraction(ctx context.Context, sid string, turnIndex int, extraction map[string]any, content string, evidence []store.DirectEvidence, now time.Time, result *artifactSaveResult) {
	if s == nil || s.Store == nil || result == nil {
		return
	}
	proposal := normalizeStoryClockProposal(extraction["story_clock"])
	if len(proposal) == 0 {
		return
	}
	excerpt := sanitizeEvidenceExcerptForTurn(extractionStringFromAny(proposal["evidence_excerpt"]), content)
	proposal["evidence_excerpt"] = excerpt
	source, accepted := storyClockSourceMetadata(ctx, sid, turnIndex, content)
	if !accepted {
		result.addSkipReason("story_clock", "accepted_source_required", nil)
		return
	}
	currentStore, currentOK := s.Store.(store.StatusCurrentValueStore)
	atomicStore, atomicOK := s.Store.(store.ReversibleStatusTransitionStore)
	if !currentOK || !atomicOK {
		result.addSkipReason("story_clock", "atomic_status_transition_unavailable", nil)
		return
	}
	definition, ok := s.ensureStoryClockDefinition(ctx, sid, now, result)
	if !ok {
		return
	}
	currentValues, err := currentStore.ListStatusCurrentValues(ctx, sid, storyClockOwnerScope, storyClockOwnerID, storyClockStatusKey, 1)
	if err != nil {
		result.addSkipReason("story_clock", "current_clock_read_failed", err.Error())
		return
	}
	save := storyClockSave{
		sid: sid, turnIndex: turnIndex, now: now, registryID: definition.ID, source: source, proposal: proposal,
		transition: extractionStringFromAny(proposal["transition"]), evidenceIDs: []int64{}, previous: storyClockCurrentValue(currentValues),
	}
	if strings.TrimSpace(excerpt) != "" {
		save.evidenceIDs = storyClockMatchingEvidenceIDs(evidence, sid, turnIndex, strings.TrimSpace(excerpt))
	}

	resolved, unresolvedReason := storyClockResolvedCurrent(proposal, save.previous)
	if save.previous.SourceTurn > turnIndex && turnIndex > 0 {
		resolved, unresolvedReason = nil, storyClockOlderTurn
		result.addSkipReason("story_clock", "older_turn_cannot_replace_current_clock", map[string]any{"current_turn": save.previous.SourceTurn, "incoming_turn": turnIndex})
	}
	var change store.ReversibleStatusTransition
	if len(resolved) > 0 {
		change = save.asCurrent(resolved, unresolvedReason)
	} else {
		change = save.historyOnly(unresolvedReason)
	}
	result.Attempted++
	saved, err := atomicStore.ApplyReversibleStatusTransition(ctx, change)
	if errors.Is(err, store.ErrStatusProjectionStale) && change.CurrentValue != nil {
		// The read above did not see a newer clock that the write found: its
		// source was replaced and not yet rebuilt, as while a repair rebuilds
		// an edited later turn. The turn is then older than the current clock,
		// so it is recorded the way an older turn is, as history only.
		result.addSkipReason("story_clock", "older_turn_cannot_replace_current_clock", map[string]any{"incoming_turn": turnIndex, "found_at_write": true})
		change = save.historyOnly(storyClockOlderTurn)
		saved, err = atomicStore.ApplyReversibleStatusTransition(ctx, change)
	}
	if err != nil {
		result.Errors++
		result.ErrorDetails = append(result.ErrorDetails, "ApplyReversibleStatusTransition(story_clock): "+err.Error())
		return
	}
	if saved.Replayed {
		result.addSkipReason("story_clock", "source_replay_idempotent", map[string]any{"source_revision": source.Revision})
		return
	}
	if change.CurrentValue != nil {
		result.NarrativeCurrentStates++
	}
	result.NarrativeStateEvents++
}

const storyClockOlderTurn = "older_turn_historical_only"

type storyClockSave struct {
	sid         string
	turnIndex   int
	now         time.Time
	registryID  int64
	source      entityIdentitySourceContext
	proposal    map[string]any
	transition  string
	evidenceIDs []int64
	previous    store.StatusCurrentValue
}

// historyOnly records what the turn says and leaves the current time alone.
func (save *storyClockSave) historyOnly(reason string) store.ReversibleStatusTransition {
	state := "unresolved"
	if reason == "non_current_scene_scope" || reason == storyClockOlderTurn {
		state = "recorded"
	}
	return save.change("source:"+save.source.Revision, "observation_recorded", state, mustCompactJSON(save.proposal), save.evidence(false, reason))
}

// asCurrent makes resolved the current time.
func (save *storyClockSave) asCurrent(resolved map[string]any, reason string) store.ReversibleStatusTransition {
	resolved["source_turn"] = save.turnIndex
	kind := "set"
	if save.previous.ID > 0 {
		kind = "change"
		resolved["correction_lineage"] = map[string]any{
			"transition":               save.transition,
			"previous_status_value_id": save.previous.ID,
			"previous_source_turn":     save.previous.SourceTurn,
			"previous_source_revision": extractionStringFromAny(parseJSONMap(save.previous.EvidenceJSON)["source_revision"]),
		}
	}
	switch save.transition {
	case "correction", "advance", "supersede":
		kind = save.transition
	}
	value, evidence := mustCompactJSON(resolved), save.evidence(true, reason)
	change := save.change(storyClockOwnerID, kind, "recorded", value, evidence)
	change.CurrentValue = &store.StatusCurrentValue{
		ChatSessionID: save.sid,
		RegistryID:    save.registryID,
		StatusKey:     storyClockStatusKey,
		OwnerScope:    storyClockOwnerScope,
		OwnerID:       storyClockOwnerID,
		OwnerLabel:    "Current story clock",
		ValueKind:     "object",
		ValueJSON:     value,
		EvidenceJSON:  evidence,
		SourceTurn:    save.turnIndex,
		WriteState:    "current",
		CreatedAt:     save.now,
		UpdatedAt:     save.now,
	}
	return change
}

func (save *storyClockSave) sourceUnitID() string { return "story_clock:" + save.source.Revision }

func (save *storyClockSave) evidence(current bool, reason string) string {
	payload := storyClockEvidencePayload(save.source, save.turnIndex, save.proposal, save.evidenceIDs)
	payload["source_unit_id"] = save.sourceUnitID()
	payload["current_projection"] = current
	if reason != "" {
		payload["resolution_status"] = reason
	}
	return mustCompactJSON(payload)
}

func (save *storyClockSave) change(ownerID, kind, state, value, evidence string) store.ReversibleStatusTransition {
	if save.transition == "retract" {
		kind, state = "retract", "retracted"
	}
	return store.ReversibleStatusTransition{
		SourceContract: save.source.ContractVersion,
		SourceRevision: save.source.Revision,
		SourceUnitID:   save.sourceUnitID(),
		Event: store.StatusChangeEvent{
			ChatSessionID:     save.sid,
			RegistryID:        save.registryID,
			StatusKey:         storyClockStatusKey,
			OwnerScope:        storyClockOwnerScope,
			OwnerID:           ownerID,
			EventKind:         kind,
			PreviousValueJSON: save.previous.ValueJSON,
			NewValueJSON:      value,
			EvidenceJSON:      evidence,
			SourceTurn:        save.turnIndex,
			StoryClockJSON:    value,
			EventState:        state,
			CreatedAt:         save.now,
		},
	}
}
