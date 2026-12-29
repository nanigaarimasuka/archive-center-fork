package httpapi

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// saveReversibleStatesFromExtraction saves the changing states (bodies,
// conditions) a turn's critic proposed, each as an event, and as the subject's
// current state when the proposal may change it.
func (s *Server) saveReversibleStatesFromExtraction(
	ctx context.Context,
	sid string,
	turnIndex int,
	extraction map[string]any,
	content string,
	evidence []store.DirectEvidence,
	identities *entityIdentityProjection,
	now time.Time,
	result *artifactSaveResult,
) {
	if s == nil || s.Store == nil || result == nil {
		return
	}
	proposals := normalizeReversibleStateProposals(extraction["reversible_states"])
	if len(proposals) == 0 {
		return
	}
	atomicStore, ok := s.Store.(store.ReversibleStatusTransitionStore)
	if !ok {
		result.addSkipReason("reversible_states", "atomic_reversible_status_store_unavailable", map[string]any{"items": len(proposals)})
		return
	}
	source, accepted := storyClockSourceMetadata(ctx, sid, turnIndex, content)
	if !accepted {
		result.addSkipReason("reversible_states", "accepted_source_required", nil)
		return
	}
	save := &reversibleStateSave{
		ctx: ctx, store: s.Store, atomicStore: atomicStore, sid: sid, turnIndex: turnIndex,
		extraction: extraction, content: content, evidence: evidence, identities: identities,
		source: source, observationContext: reversibleObservationContext(ctx, s.Store, sid),
		now: now, result: result,
	}
	for index, proposal := range proposals {
		p := save.read(index, proposal)
		if p.findSubject() && p.readCurrent() && p.isNew() && p.readProjection() {
			p.decide()
			if p.currentAllowed {
				p.applyToProjection()
			}
			p.save()
		}
	}
}

// reversibleStateSave is what the proposals of one turn have in common.
type reversibleStateSave struct {
	ctx                context.Context
	store              store.Store
	atomicStore        store.ReversibleStatusTransitionStore
	sid                string
	turnIndex          int
	extraction         map[string]any
	content            string
	evidence           []store.DirectEvidence
	identities         *entityIdentityProjection
	source             entityIdentitySourceContext
	observationContext map[string]any
	now                time.Time
	result             *artifactSaveResult
}

func (save *reversibleStateSave) skip(reason string, detail any) bool {
	save.result.addSkipReason("reversible_states", reason, detail)
	return false
}

// reversibleStateItem is one proposal on its way into the store. Its steps
// report whether it can still be saved.
type reversibleStateItem struct {
	*reversibleStateSave
	index       int
	proposal    map[string]any
	observation map[string]any
	domain      string
	statusKey   string
	slot        string
	transition  string
	excerpt     string
	evidenceIDs []int64

	subject            *entityIdentityOccurrence
	ownerID            string
	ownerEligible      bool // the owner is known well enough to change its current state
	ownerResolution    string
	previous           store.StatusCurrentValue
	newerSameLabelTurn int
	sourceUnitID       string
	definition         store.StatusSchemaDefinition

	projection   map[string]any
	slots        map[string]any // of the projection
	previousJSON string

	currentAllowed   bool
	resolutionStatus string
}

func (save *reversibleStateSave) read(index int, proposal map[string]any) *reversibleStateItem {
	p := &reversibleStateItem{
		reversibleStateSave: save, index: index, proposal: proposal,
		observation: save.observationContext,
		domain:      extractionStringFromAny(proposal["domain"]),
		slot:        strings.TrimSpace(extractionStringFromAny(proposal["state_slot"])),
		transition:  extractionStringFromAny(proposal["transition"]),
		excerpt:     sanitizeEvidenceExcerptForTurn(extractionStringFromAny(proposal["evidence_excerpt"]), save.content),
		evidenceIDs: []int64{},
	}
	if explicit := mapFromAny(proposal["observed_at"]); len(explicit) > 0 {
		p.observation = explicit
	}
	p.statusKey = reversibleStateDomains[p.domain]
	proposal["evidence_excerpt"] = p.excerpt
	if p.excerpt != "" {
		p.evidenceIDs = storyClockMatchingEvidenceIDs(save.evidence, save.sid, save.turnIndex, p.excerpt)
	}
	return p
}

func (p *reversibleStateItem) findSubject() bool {
	name := extractionStringFromAny(p.proposal["subject_name"])
	subject, reason := reversibleStateSubject(p.identities, p.domain, name)
	if subject == nil {
		return p.skip(reason, map[string]any{"index": p.index, "subject_name": name})
	}
	p.subject = subject
	if err := validateReversibleValidityRange(mapFromAny(p.proposal["validity"])); err != nil {
		return p.skip("validity_range_reversed", map[string]any{"index": p.index})
	}
	return true
}

// readCurrent finds the state's owner and what is current of it.
func (p *reversibleStateItem) readCurrent() bool {
	values, err := p.atomicStore.ListReversibleStatusCurrentValues(p.ctx, p.sid, reversibleStateOwnerScope, []string{p.statusKey})
	if err != nil {
		return p.skip("current_projection_read_failed", err.Error())
	}
	p.ownerID, p.ownerEligible, p.ownerResolution = reversibleStateOwnerID(p.ctx, p.store, p.sid, p.subject, p.transition, values)
	for _, candidate := range values {
		if candidate.OwnerID == p.ownerID {
			p.previous = candidate
		}
		if comparableEntityKey(candidate.OwnerLabel) == comparableEntityKey(p.subject.Name) {
			p.newerSameLabelTurn = max(p.newerSameLabelTurn, candidate.SourceTurn)
		}
	}
	return true
}

// isNew reports whether the proposal is not saved yet. Exact replay follows
// the accepted source occurrence identity. The proposal ordinal keeps multiple
// same-slot observations from the same accepted source distinct without
// inventing evidence.
func (p *reversibleStateItem) isNew() bool {
	p.sourceUnitID = reversibleStateSourceUnitID(p.source.Revision, p.domain, p.subject.StableEntityID, p.slot, p.index)
	_, err := p.atomicStore.GetReversibleStatusEventBySourceUnit(p.ctx, p.sid, p.source.Revision, p.sourceUnitID)
	if err == nil {
		return p.skipReplay()
	}
	if !errors.Is(err, store.ErrNotFound) {
		return p.skip("source_unit_lookup_failed", err.Error())
	}
	return true
}

func (p *reversibleStateItem) skipReplay() bool {
	return p.skip("source_unit_replay_idempotent", map[string]any{"source_unit_id": p.sourceUnitID})
}

func (p *reversibleStateItem) readProjection() bool {
	definition, ok := ensureReversibleStateDefinition(p.ctx, p.store, p.sid, p.domain, p.now, p.result)
	if !ok {
		return false
	}
	projection, err := reversibleProjectionFromCurrent(p.previous, p.domain, p.ownerID, p.subject.Name)
	if err != nil {
		return p.skip("current_projection_malformed", err.Error())
	}
	p.definition, p.projection, p.previousJSON = definition, projection, mustCompactJSON(projection)
	p.slots = mapFromAny(projection["slots"])
	if len(stringsFromAny(p.proposal["source_fields"])) == 0 {
		if fields := stringsFromAny(mapFromAny(p.slots[p.slot])["source_fields"]); len(fields) > 0 {
			p.proposal["source_fields"] = fields
		}
	}
	return true
}

// decide tells whether the proposal changes the current state. Otherwise it
// is kept as history only, and the status says why.
func (p *reversibleStateItem) decide() {
	claimEligible, claimResolution := reversibleStateCurrentClaimEligibility(p.extraction, p.proposal, p.excerpt)
	is := func(field, value string) bool { return extractionStringFromAny(p.proposal[field]) == value }
	_, priorSlotExists := p.slots[p.slot]
	switch {
	case !p.ownerEligible:
		p.resolutionStatus = p.ownerResolution
	case !claimEligible:
		p.resolutionStatus = claimResolution
	case !is("visibility", "public") || is("sensitivity", "reproductive"):
		p.resolutionStatus = "private_or_sensitive_history_only"
	case p.newerSameLabelTurn > p.turnIndex:
		p.resolutionStatus = "older_turn_same_label_history_only"
	case !priorSlotExists && (p.transition == "change" || p.transition == "recover" || p.transition == "clear"):
		p.resolutionStatus = "prior_slot_missing_history_only"
	case p.previous.SourceTurn > p.turnIndex:
		p.resolutionStatus = "older_turn_historical_only"
	case !is("scene_scope", "current"):
		p.resolutionStatus = "non_current_scene_history_only"
	case !is("authority", "canonical_in_fiction"):
		p.resolutionStatus = "noncanonical_authority_history_only"
	case !is("assertion_kind", "literal"):
		p.resolutionStatus = "nonliteral_assertion_history_only"
	default:
		p.currentAllowed, p.resolutionStatus = true, p.ownerResolution
	}
}

// applyToProjection puts the proposed state into the projection's slot, or
// empties the slot.
func (p *reversibleStateItem) applyToProjection() {
	if p.transition == "set" || p.transition == "change" {
		value := storyClockJSONMap(mapFromAny(p.proposal["value"]))
		if p.domain == "body" {
			value["contract_version"] = characterBodyStateVersion
		}
		slot := map[string]any{
			"state_slot":  p.slot,
			"value":       value,
			"validity":    reversibleStateValidity(mapFromAny(p.proposal["validity"]), p.observation),
			"visibility":  p.proposal["visibility"],
			"sensitivity": p.proposal["sensitivity"],
			"source": map[string]any{
				"source_revision":             p.source.Revision,
				"source_unit_id":              p.sourceUnitID,
				"source_turn":                 p.turnIndex,
				"direct_evidence_ids":         p.evidenceIDs,
				"evidence_excerpt":            p.excerpt,
				"source_entity_occurrence_id": p.subject.StableEntityID,
				"subject_owner_id":            p.ownerID,
			},
		}
		if fields := stringsFromAny(p.proposal["source_fields"]); len(fields) > 0 {
			slot["source_fields"] = fields
		}
		for _, key := range []string{"occurrence_time", "observed_at", "temporal_context", "relative_expression", "relative"} {
			if value, exists := p.proposal[key]; exists {
				slot[key] = value
			}
		}
		p.slots[p.slot] = slot
	} else {
		delete(p.slots, p.slot)
	}
	p.projection["slots"] = p.slots
	p.projection["source_turn"] = p.turnIndex
}

func (p *reversibleStateItem) evidencePayload() map[string]any {
	payload := map[string]any{
		"contract_version":     reversibleStateContractVersion,
		"source":               "critic.reversible_states",
		"source_turn":          p.turnIndex,
		"source_revision":      p.source.Revision,
		"source_unit_id":       p.sourceUnitID,
		"source_entity_id":     p.subject.StableEntityID,
		"subject_owner_id":     p.ownerID,
		"logical_turn_id":      p.source.LogicalTurnID,
		"source_message_id":    p.source.MessageID,
		"source_generation_id": p.source.GenerationID,
		"content_hash":         p.source.ContentHash,
		"direct_evidence_ids":  p.evidenceIDs,
		"evidence_excerpt":     p.excerpt,
		"current_projection":   p.currentAllowed,
		"history_observation":  p.proposal,
		"observed_at":          p.observation,
	}
	if p.resolutionStatus != "" {
		payload["resolution_status"] = p.resolutionStatus
	}
	return payload
}

// save stores the event, with the new current state if there is one. When a
// newer state was stored meanwhile, the event is kept as history.
func (p *reversibleStateItem) save() {
	p.result.Attempted++
	saved, err := p.apply()
	if errors.Is(err, store.ErrStatusProjectionStale) && p.currentAllowed {
		p.currentAllowed, p.resolutionStatus = false, "concurrent_newer_projection_history_only"
		saved, err = p.apply()
	}
	if err != nil {
		p.result.Errors++
		p.result.ErrorDetails = append(p.result.ErrorDetails, "ApplyReversibleStatusTransition("+p.statusKey+"): "+err.Error())
		return
	}
	if saved.Replayed {
		p.skipReplay()
		return
	}
	p.result.NarrativeStateEvents++
	if p.currentAllowed {
		p.result.NarrativeCurrentStates++
	}
	switch p.domain {
	case "body":
		p.result.PhysicalConditions++
	case "entity_condition":
		p.result.EntityConditions++
	}
}

func (p *reversibleStateItem) apply() (store.ReversibleStatusTransitionResult, error) {
	projectionJSON, evidenceJSON := mustCompactJSON(p.projection), mustCompactJSON(p.evidencePayload())
	transition := store.ReversibleStatusTransition{
		SourceContract: p.source.ContractVersion,
		SourceRevision: p.source.Revision,
		SourceUnitID:   p.sourceUnitID,
		Event: store.StatusChangeEvent{
			ChatSessionID:     p.sid,
			RegistryID:        p.definition.ID,
			StatusKey:         p.statusKey,
			OwnerScope:        reversibleStateOwnerScope,
			OwnerID:           p.ownerID,
			EventKind:         p.transition,
			PreviousValueJSON: p.previousJSON,
			NewValueJSON:      projectionJSON,
			EvidenceJSON:      evidenceJSON,
			SourceTurn:        p.turnIndex,
			StoryClockJSON:    reversibleObservationStoryClockJSON(p.observation),
			EventState:        "history_only",
			CreatedAt:         p.now,
		},
	}
	if p.currentAllowed {
		transition.Event.EventState = "recorded"
		transition.CurrentValue = &store.StatusCurrentValue{
			ChatSessionID: p.sid,
			RegistryID:    p.definition.ID,
			StatusKey:     p.statusKey,
			OwnerScope:    reversibleStateOwnerScope,
			OwnerID:       p.ownerID,
			OwnerLabel:    p.subject.Name,
			ValueKind:     "object",
			ValueJSON:     projectionJSON,
			EvidenceJSON:  evidenceJSON,
			SourceTurn:    p.turnIndex,
			WriteState:    "current",
			CreatedAt:     p.now,
			UpdatedAt:     p.now,
		}
	}
	return p.atomicStore.ApplyReversibleStatusTransition(p.ctx, transition)
}
