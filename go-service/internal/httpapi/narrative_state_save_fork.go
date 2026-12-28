package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// narrativeStateSave writes what one turn says about goals, promises, relations and
// other narrative states: the current value of each and an event for each change.
type narrativeStateSave struct {
	s          *Server
	ctx        context.Context
	sid        string
	turnIndex  int
	extraction map[string]any
	content    string
	evidence   []store.DirectEvidence
	now        time.Time
	result     *artifactSaveResult

	sourceRevision string
	sourceContract string
	currentStore   store.StatusCurrentValueStore
	lifecycle      store.StatusLifecycleStore
	definition     store.StatusSchemaDefinition

	// What is stored already.
	currentByOwner     map[string]store.StatusCurrentValue
	threads            []store.PendingThread
	existingEvents     []store.StatusChangeEvent
	observationContext map[string]any
	previousSources    []string

	explicitClaims      map[string]narrativeStateClaim
	acceptedTransitions map[string]bool // owners this turn has a claim for already
}

// narrativeClaimSave takes one claim from the critic's words to the stored state.
type narrativeClaimSave struct {
	*narrativeStateSave
	claim                narrativeStateClaim
	ownerID              string
	legacyLifecycleInput bool // from the older pending/resolved thread lists
	evidenceTurn         int
	goalLifecycle        bool

	// The state stored before this turn.
	previous           store.StatusCurrentValue
	previousPayload    map[string]any
	previousEventJSON  string
	previousValue      string
	previousTransition string

	suppliedKnowledgeScope      map[string]any
	suppliedKnowledgeBoundaries []any

	// How the claim differs from it.
	knowledgeScopeChanged   bool
	descriptionPayload      map[string]any
	incomingClosing         bool
	sameValue               bool
	progressEvidenceChanged bool
	knowledgeMetadataUpdate bool
	preserveClosedPhase     bool
}

func (r *narrativeStateSave) saveClaim(claim narrativeStateClaim) {
	c := narrativeClaimSave{narrativeStateSave: r, claim: claim, ownerID: narrativeStateOwnerID(claim), previousPayload: map[string]any{}}
	c.legacyLifecycleInput = claim.SourceKind == "pending_threads" || claim.SourceKind == "resolved_threads"
	if c.legacyLifecycleInput && r.acceptedTransitions[c.ownerID] {
		// A legacy item accompanying an accepted transition describes that
		// same projection; it is not another write decision or failure route.
		return
	}
	if !c.groundInText() || !c.readPrevious() {
		return
	}
	if c.goalLifecycle {
		c.inheritKnowledge()
	}
	c.compareKnowledge()
	if !c.bringsNews() || !c.mayReplace() {
		return
	}
	r.acceptedTransitions[c.ownerID] = true
	c.updatePendingThread()
	c.store(c.payloads())
}

// groundInText finds the quoted evidence in the text of this turn or the one before.
// False: the claim is not backed well enough to be saved.
func (c *narrativeClaimSave) groundInText() bool {
	originalExcerpt := c.claim.EvidenceExcerpt
	c.claim.EvidenceExcerpt = narrativeStateEvidenceExcerpt(originalExcerpt, c.content, false)
	c.evidenceTurn = c.turnIndex
	if c.claim.EvidenceExcerpt == "" {
		for _, source := range c.previousSources {
			if found := narrativeStateEvidenceExcerpt(originalExcerpt, source, true); found != "" {
				c.claim.EvidenceExcerpt, c.evidenceTurn = found, c.turnIndex-1
				break
			}
		}
	}
	if c.claim.EvidenceExcerpt == "" && !c.legacyLifecycleInput {
		c.result.addSkipReason("narrative_state", "evidence_excerpt_not_grounded", map[string]any{"subject": c.claim.Subject, "state_slot": c.claim.StateSlot})
		return false
	}
	// These are state-owned copies, not mutations of the extraction consumed
	// by the other shared evidence callers. Do not retain the model's quote
	// in nested state metadata after matching it to a different source span.
	c.claim.LifecycleDetails = cloneMapAny(c.claim.LifecycleDetails)
	for _, key := range []string{"evidence_excerpt", "evidence"} {
		if _, supplied := c.claim.LifecycleDetails[key]; supplied {
			if c.claim.EvidenceExcerpt == "" {
				delete(c.claim.LifecycleDetails, key)
			} else {
				c.claim.LifecycleDetails[key] = c.claim.EvidenceExcerpt
			}
		}
	}
	c.goalLifecycle = narrativeClaimIsLifecycle(c.claim)
	if c.goalLifecycle && c.claim.Confidence < narrativeStateMinimumConfidence && !c.legacyLifecycleInput {
		c.result.addSkipReason("narrative_state", "low_confidence_current_state_change", map[string]any{
			"subject": c.claim.Subject, "state_slot": c.claim.StateSlot, "confidence": c.claim.Confidence,
		})
		return false
	}
	return true
}

// readPrevious loads the stored state of the same owner. False: that state is newer.
func (c *narrativeClaimSave) readPrevious() bool {
	c.previous = c.currentByOwner[c.ownerID]
	_ = json.Unmarshal([]byte(strings.TrimSpace(c.previous.ValueJSON)), &c.previousPayload)
	c.previousEventJSON = c.previous.ValueJSON
	if c.claim.PendingThread != nil && narrativePendingSnapshot(c.previousPayload) == nil {
		for _, thread := range c.threads {
			if thread.ThreadKey == c.claim.PendingThread.ThreadKey {
				priorPayload := parseJSONMap(c.previous.ValueJSON)
				priorPayload["pending_thread"] = thread
				c.previousEventJSON = mustCompactJSON(priorPayload)
				break
			}
		}
	}
	c.previousValue = strings.TrimSpace(extractionStringFromAny(c.previousPayload["value"]))
	if store.StatusCurrentObservationTurn(c.previous) > c.turnIndex && c.turnIndex > 0 {
		c.result.addSkipReason("narrative_state", "older_turn_cannot_replace_current_state", map[string]any{"subject": c.claim.Subject, "state_slot": c.claim.StateSlot, "current_turn": store.StatusCurrentObservationTurn(c.previous), "incoming_turn": c.turnIndex})
		return false
	}
	c.previousTransition = normalizeNarrativeTransition(extractionStringFromAny(c.previousPayload["transition"]))
	return true
}

// inheritKnowledge keeps who knows about the goal when the claim does not say it.
func (c *narrativeClaimSave) inheritKnowledge() {
	if c.claim.PendingThread != nil && len(mapFromAny(c.claim.LifecycleDetails["knowledge_scope"])) == 0 {
		pendingMetadata := parseJSONMap(c.claim.PendingThread.HookMetadataJSON)
		for _, key := range []string{"knowledge_scope", "knowledge_source", "knowledge_boundaries"} {
			if _, supplied := c.claim.LifecycleDetails[key]; !supplied {
				if value, exists := pendingMetadata[key]; exists {
					c.claim.LifecycleDetails[key] = value
				}
			}
		}
	}
	retainExactGoalKnowledgeMetadata(c.claim.LifecycleDetails, c.extraction, c.content, c.evidence, c.sid, c.evidenceTurn, c.sourceRevision, c.claim.EvidenceExcerpt)
	// Explicit fact attribution supplies current scope just as a claim does.
	// Capture it before historical metadata is inherited below.
	c.suppliedKnowledgeScope = mapFromAny(c.claim.LifecycleDetails["knowledge_scope"])
	c.suppliedKnowledgeBoundaries = sliceFromAny(c.claim.LifecycleDetails["knowledge_boundaries"])
	// The existing lifecycle owner is the continuity edge. Retain scope
	// before comparing details so its retention is not new progress.
	priorDetails := cloneMapAny(mapFromAny(c.previousPayload["lifecycle_details"]))
	if priorThread := narrativePendingSnapshot(c.previousPayload); priorThread != nil {
		priorMetadata := parseJSONMap(priorThread.HookMetadataJSON)
		for _, key := range []string{"knowledge_scope", "knowledge_source", "knowledge_boundaries"} {
			if _, exists := priorDetails[key]; !exists {
				if value, supplied := priorMetadata[key]; supplied {
					priorDetails[key] = value
				}
			}
		}
	}
	if len(mapFromAny(c.claim.LifecycleDetails["knowledge_scope"])) == 0 {
		for _, key := range []string{"knowledge_scope", "knowledge_source"} {
			if value, exists := priorDetails[key]; exists {
				c.claim.LifecycleDetails[key] = value
			}
		}
	}
	if len(sliceFromAny(c.claim.LifecycleDetails["knowledge_boundaries"])) == 0 {
		if value, exists := priorDetails["knowledge_boundaries"]; exists {
			c.claim.LifecycleDetails["knowledge_boundaries"] = value
		}
	}
}

// compareKnowledge notes a changed set of knowers and a changed description.
func (c *narrativeClaimSave) compareKnowledge() {
	if !c.goalLifecycle {
		c.suppliedKnowledgeScope = mapFromAny(c.claim.LifecycleDetails["knowledge_scope"])
	}
	c.knowledgeScopeChanged = len(c.suppliedKnowledgeScope) > 0 && mustCompactJSON(c.suppliedKnowledgeScope) != mustCompactJSON(mapFromAny(c.previousPayload["lifecycle_details"])["knowledge_scope"])
	// Separately attributed facts can change without assigning this goal a
	// single set of knowers. Persist those supplied updates through the same
	// metadata-only path, preserving a closed goal's recorded lifecycle.
	c.knowledgeScopeChanged = c.knowledgeScopeChanged || len(c.suppliedKnowledgeBoundaries) > 0 && narrativeKnowledgeBoundaryScopes(c.suppliedKnowledgeBoundaries) != narrativeKnowledgeBoundaryScopes(mapFromAny(c.previousPayload["lifecycle_details"])["knowledge_boundaries"])
	if narrativeLifecycleProjectionStatus(c.previousTransition) == "open" {
		var explicit *narrativeStateClaim
		if candidate, ok := c.explicitClaims[c.ownerID]; ok {
			explicit = &candidate
		}
		c.descriptionPayload = narrativePendingDescriptionUpdate(c.claim, c.previousPayload, explicit, c.existingEvents, c.turnIndex, c.now)
	}
}

// bringsNews reports whether the claim says something the stored state does not.
func (c *narrativeClaimSave) bringsNews() bool {
	c.incomingClosing = narrativeLifecycleProjectionStatus(c.claim.Transition) != "open"
	c.sameValue = c.previousValue != "" && normalizeArtifactDedupeText(c.previousValue) == normalizeArtifactDedupeText(c.claim.Value)
	c.progressEvidenceChanged = c.goalLifecycle && (c.claim.Transition == "progress" || c.claim.Transition == "partial" || c.claim.Transition == "modify" || c.claim.Transition == "missed" || c.claim.Transition == "refused" || c.claim.Transition == "impossible") &&
		(mustCompactJSON(c.previousPayload["lifecycle_details"]) != mustCompactJSON(c.claim.LifecycleDetails) ||
			stringFromMap(parseJSONMap(c.previous.EvidenceJSON), "evidence_excerpt") != c.claim.EvidenceExcerpt)
	if c.descriptionPayload == nil && c.sameValue && !c.knowledgeScopeChanged && (!c.goalLifecycle || (c.previousTransition == c.claim.Transition && !c.progressEvidenceChanged) || c.claim.Transition == "set" || c.claim.Transition == "reaffirm" || c.claim.Transition == "uncertain") {
		c.result.addSkipReason("narrative_state", "exact_current_value_reaffirmed", map[string]any{"subject": c.claim.Subject, "state_slot": c.claim.StateSlot, "value": c.claim.Value})
		return false
	}
	c.knowledgeMetadataUpdate = false
	if c.goalLifecycle && c.sameValue && c.knowledgeScopeChanged {
		switch c.claim.Transition {
		case "set", "reaffirm", "uncertain", "reveal":
			c.knowledgeMetadataUpdate = true
		default:
			c.knowledgeMetadataUpdate = c.previousTransition == c.claim.Transition && !c.progressEvidenceChanged
		}
	}
	c.preserveClosedPhase = c.knowledgeMetadataUpdate && narrativeLifecycleProjectionStatus(c.previousTransition) != "open"
	if c.preserveClosedPhase {
		// Disclosure changes knowledge metadata, not this goal's closed phase.
		// Keep the recorded decision while saving the newly supplied scope.
		c.claim.Value, c.claim.Transition = c.previousValue, c.previousTransition
		c.claim.LifecycleDetails["value"], c.claim.LifecycleDetails["transition"] = c.previousValue, c.previousTransition
	}
	return true
}

// mayReplace reports whether this kind of transition may replace the stored state.
func (c *narrativeClaimSave) mayReplace() bool {
	if c.descriptionPayload == nil && c.previousValue != "" && c.goalLifecycle && !c.knowledgeMetadataUpdate {
		confirmedReplacement := false
		switch c.claim.Transition {
		case "change", "reversal", "recovery", "correction", "reveal", "resolve", "clear",
			"defer", "abandon", "complete", "supersede", "reopen", "resume", "progress", "partial", "cancel", "modify", "pause", "missed", "refused", "impossible":
			confirmedReplacement = true
		}
		if !confirmedReplacement {
			c.result.addSkipReason("narrative_state", "non_final_transition_cannot_replace_current_state", map[string]any{
				"subject": c.claim.Subject, "state_slot": c.claim.StateSlot, "transition": c.claim.Transition,
			})
			return false
		}
		previousClosed := narrativeLifecycleProjectionStatus(c.previousTransition) != "open"
		explicitReactivation := c.claim.Transition == "reopen" ||
			c.claim.Transition == "resume" ||
			c.claim.Transition == "correction" ||
			c.claim.Transition == "reversal"
		if previousClosed && !c.incomingClosing && !explicitReactivation {
			c.result.addSkipReason("narrative_state", "closed_state_requires_explicit_reactivation_transition", map[string]any{
				"subject": c.claim.Subject, "state_slot": c.claim.StateSlot,
				"current_transition": c.previousTransition, "incoming_transition": c.claim.Transition,
			})
			return false
		}
	}
	return true
}

// updatePendingThread carries the thread that belongs to the state over to its new phase.
func (c *narrativeClaimSave) updatePendingThread() {
	if len(c.claim.SourceFields) == 0 {
		c.claim.SourceFields = stringsFromAny(c.previousPayload["source_fields"])
	}
	if c.claim.PendingThread == nil {
		c.claim.PendingThread = narrativePendingSnapshot(c.previousPayload)
	}
	if c.claim.PendingThread != nil {
		thread := *c.claim.PendingThread
		if predecessor := narrativePendingSnapshot(c.previousPayload); predecessor != nil {
			if c.preserveClosedPhase {
				thread = *predecessor
			} else {
				thread.CreatedTurn, thread.CreatedAt = predecessor.CreatedTurn, predecessor.CreatedAt
			}
		}
		thread.Status = narrativeLifecycleProjectionStatus(c.claim.Transition)
		thread.SourceTurn, thread.LastSeenTurn, thread.UpdatedAt = c.turnIndex, c.turnIndex, c.now
		if !c.preserveClosedPhase {
			thread.ResolvedTurn = 0
			if thread.Status == "resolved" {
				thread.ResolvedTurn = c.turnIndex
				thread.ResolutionNote = c.claim.Value
			}
		}
		metadata := parseJSONMap(thread.HookMetadataJSON)
		details := parseJSONMap(thread.DetailsJSON)
		for _, key := range []string{"knowledge_scope", "knowledge_source", "knowledge_boundaries"} {
			if value, exists := c.claim.LifecycleDetails[key]; exists {
				metadata[key], details[key] = value, value
			}
		}
		for _, fields := range []map[string]any{metadata, details} {
			for _, key := range []string{"evidence_excerpt", "evidence"} {
				if _, supplied := fields[key]; supplied {
					if c.claim.EvidenceExcerpt == "" {
						delete(fields, key)
					} else {
						fields[key] = c.claim.EvidenceExcerpt
					}
				}
			}
		}
		thread.DetailsJSON = mustCompactJSON(details)
		metadata["status"], metadata["transition"], metadata["value"] = thread.Status, c.claim.Transition, c.claim.Value
		metadata["source_turn"] = c.turnIndex
		if len(c.claim.LifecycleDetails) > 0 {
			metadata["lifecycle_details"] = c.claim.LifecycleDetails
		}
		thread.HookMetadataJSON = mustCompactJSON(metadata)
		c.claim.PendingThread = &thread
	}
}

// payloads builds the stored value and the evidence for it.
func (c *narrativeClaimSave) payloads() (valuePayload, evidencePayload map[string]any) {
	evidenceIDs := narrativeStateMatchingEvidenceIDs(c.evidence, c.evidenceTurn, c.claim.EvidenceExcerpt)
	valuePayload = narrativeStateValuePayload(c.claim, c.previousValue, c.turnIndex)
	if c.descriptionPayload != nil {
		valuePayload = c.descriptionPayload
	}
	if _, explicit := valuePayload["observed_at"]; !explicit {
		valuePayload["observed_at"] = c.observationContext
	}
	evidencePayload = narrativeStateEvidencePayload(c.claim, evidenceIDs, c.turnIndex, c.sourceRevision)
	evidencePayload["evidence_source_turn"] = c.evidenceTurn
	if c.descriptionPayload != nil {
		evidencePayload["descriptive_update"] = true
		if c.claim.EvidenceExcerpt == "" {
			priorEvidence := parseJSONMap(c.previous.EvidenceJSON)
			for _, key := range []string{"evidence_excerpt", "direct_evidence_ids"} {
				evidencePayload[key] = priorEvidence[key]
			}
			evidencePayload["evidence_source_turn"] = intFromAny(priorEvidence["evidence_source_turn"], intFromAny(priorEvidence["source_turn"], c.previous.SourceTurn))
		}
		provenance := mapFromAny(valuePayload["field_provenance"])
		if provenance == nil {
			provenance = map[string]any{"contract_version": "narrative_field_provenance.v1", "fields": map[string]any{}}
		}
		fields := mapFromAny(provenance["fields"])
		if fields == nil {
			fields = map[string]any{}
		}
		fields["/pending_thread/description"] = map[string]any{"source_turn": c.turnIndex, "source_revision": c.sourceRevision, "observed_at": c.observationContext}
		provenance["fields"] = fields
		valuePayload["field_provenance"] = provenance
	}
	evidencePayload["source_unit_id"] = fmt.Sprintf("narrative:%s:%s:%d:%d", c.ownerID, c.claim.SourceKind, c.claim.SourceIndex, c.turnIndex)
	return valuePayload, evidencePayload
}

// rows builds the current value and the event that records the change.
func (c *narrativeClaimSave) rows(valuePayload, evidencePayload map[string]any) (currentValue store.StatusCurrentValue, event store.StatusChangeEvent) {
	currentValue = store.StatusCurrentValue{
		ChatSessionID: c.sid,
		RegistryID:    c.definition.ID,
		StatusKey:     narrativeStateStatusKey,
		OwnerScope:    narrativeStateOwnerScope(c.claim),
		OwnerID:       c.ownerID,
		OwnerLabel:    narrativeStateOwnerLabel(c.claim),
		ValueKind:     "note",
		ValueJSON:     mustCompactJSON(valuePayload),
		EvidenceJSON:  mustCompactJSON(evidencePayload),
		SourceTurn:    c.turnIndex,
		WriteState:    "current",
		CreatedAt:     c.now,
		UpdatedAt:     c.now,
	}
	eventKind := "set"
	if c.previousValue != "" {
		eventKind = "change"
	}
	event = store.StatusChangeEvent{
		ChatSessionID:     c.sid,
		RegistryID:        c.definition.ID,
		StatusKey:         narrativeStateStatusKey,
		OwnerScope:        narrativeStateOwnerScope(c.claim),
		OwnerID:           c.ownerID,
		EventKind:         eventKind,
		PreviousValueJSON: c.previousEventJSON,
		NewValueJSON:      currentValue.ValueJSON,
		EvidenceJSON:      currentValue.EvidenceJSON,
		SourceTurn:        c.turnIndex,
		StoryClockJSON:    reversibleObservationStoryClockJSON(mapFromAny(valuePayload["observed_at"])),
		EventState:        "recorded",
		CreatedAt:         c.now,
	}
	return currentValue, event
}

// store writes the state and its event, in one step where the store can do that.
func (c *narrativeClaimSave) store(valuePayload, evidencePayload map[string]any) {
	c.result.Attempted++
	currentValue, event := c.rows(valuePayload, evidencePayload)
	atomicStore, atomicOK := c.s.Store.(store.ReversibleStatusTransitionStore)
	if atomicOK && c.sourceRevision != "" && c.sourceContract == completeTurnSourceAcceptanceContract {
		saved, err := atomicStore.ApplyReversibleStatusTransition(c.ctx, store.ReversibleStatusTransition{
			SourceContract: c.sourceContract, SourceRevision: c.sourceRevision,
			SourceUnitID: extractionStringFromAny(evidencePayload["source_unit_id"]), CurrentValue: &currentValue, Event: event,
		})
		if err != nil {
			c.result.Errors++
			c.result.ErrorDetails = append(c.result.ErrorDetails, "ApplyReversibleStatusTransition(narrative_state): "+err.Error())
			return
		}
		if !saved.Replayed {
			c.result.NarrativeCurrentStates++
			c.result.NarrativeStateEvents++
			if c.claim.PendingThread != nil {
				c.result.PendingThreads++
			}
		}
		c.currentByOwner[c.ownerID] = saved.CurrentValue
	} else {
		// Existing unversioned/import callers retain their established write path.
		saved, err := c.currentStore.SaveStatusCurrentValue(c.ctx, currentValue)
		if err != nil {
			c.result.Errors++
			c.result.ErrorDetails = append(c.result.ErrorDetails, "SaveStatusCurrentValue(narrative_state): "+err.Error())
			return
		}
		c.result.NarrativeCurrentStates++
		c.result.Attempted++
		event.StatusValueID = saved.ID
		if _, err := c.lifecycle.SaveStatusChangeEvent(c.ctx, event); err != nil {
			c.result.Errors++
			c.result.ErrorDetails = append(c.result.ErrorDetails, "SaveStatusChangeEvent(narrative_state): "+err.Error())
		} else {
			c.result.NarrativeStateEvents++
		}
		c.currentByOwner[c.ownerID] = saved
	}
}

// saveEvent records one thing that happened, unless it is recorded already.
func (r *narrativeStateSave) saveEvent(index int, raw any) {
	item := mapFromAny(raw)
	evidenceExcerpt := sanitizeEvidenceExcerptForTurn(extractionFirstNonEmpty(stringFromMap(item, "evidence_excerpt"), stringFromMap(item, "evidence")), r.content)
	summary := strings.TrimSpace(extractionFirstNonEmpty(stringFromMap(item, "summary"), stringFromMap(item, "event")))
	if summary == "" || evidenceExcerpt == "" {
		return
	}
	ownerID := fmt.Sprintf("event:%d:%d", r.turnIndex, index)
	payload := map[string]any{"contract_version": narrativeStateContractVersion, "summary": summary, "event_type": stringFromMap(item, "event_type"), "participants": item["participants"], "source_turn": r.turnIndex}
	payload["observed_at"] = r.observationContext
	for _, key := range []string{"observed_at", "occurrence_time", "temporal_context", "relative_expression", "relative"} {
		if value, exists := item[key]; exists {
			payload[key] = value
		}
	}
	evidencePayload := map[string]any{"contract_version": narrativeStateContractVersion, "source": "critic.narrative_events", "source_index": index, "source_turn": r.turnIndex, "evidence_excerpt": evidenceExcerpt, "direct_evidence_ids": narrativeStateMatchingEvidenceIDs(r.evidence, r.turnIndex, evidenceExcerpt)}
	if r.sourceRevision != "" {
		evidencePayload["source_revision"] = r.sourceRevision
	}
	duplicate := false
	for _, existing := range r.existingEvents {
		if existing.OwnerID == ownerID && existing.SourceTurn == r.turnIndex && normalizeArtifactDedupeText(existing.NewValueJSON) == normalizeArtifactDedupeText(mustCompactJSON(payload)) {
			duplicate = true
			break
		}
	}
	if duplicate {
		r.result.addSkipReason("narrative_events", "exact_event_replay_skipped", map[string]any{"turn": r.turnIndex, "index": index})
		return
	}
	r.result.Attempted++
	_, err := r.lifecycle.SaveStatusChangeEvent(r.ctx, store.StatusChangeEvent{ChatSessionID: r.sid, RegistryID: r.definition.ID, StatusKey: narrativeStateStatusKey, OwnerScope: "session", OwnerID: ownerID, EventKind: "event_observed", NewValueJSON: mustCompactJSON(payload), EvidenceJSON: mustCompactJSON(evidencePayload), SourceTurn: r.turnIndex, StoryClockJSON: reversibleObservationStoryClockJSON(mapFromAny(payload["observed_at"])), EventState: "recorded", CreatedAt: r.now})
	if err == nil {
		r.result.NarrativeStateEvents++
	} else {
		r.result.Errors++
		r.result.ErrorDetails = append(r.result.ErrorDetails, "SaveStatusChangeEvent(narrative_event): "+err.Error())
	}
}
