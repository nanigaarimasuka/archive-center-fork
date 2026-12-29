package httpapi

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// readRows collects the rows the started reads bring and reads the rest. It
// writes nothing and asks no model.
func (run *prepareTurnRun) readRows() {
	run.prioritySemanticTrace = map[string]any{
		"contract_version": "prepare_turn.precise_fact_vector_hydration.v1",
		"status":           "unavailable", "reason": "general_precise_memory_reader_unavailable",
		"score_owner": "precise_memory_unit_vector_similarity",
	}
	var characterMemoryElapsed time.Duration
	run.characterMemoryReadContext, _, characterMemoryElapsed = run.reads.characterMemory.wait()
	run.measurement.record("db.character_memory_context", 1, characterMemoryElapsed)

	run.readErrs = []error{}
	run.materializationTrace = map[string]any{
		"contract_version":                "prepare_turn.materialization_trace.v1",
		"history_scope":                   map[bool]string{true: "before_current_logical_turn", false: "full_session"}[run.currentTurnFence > 0],
		"history_from_turn":               0,
		"history_to_turn":                 max(run.currentTurnFence-1, 0),
		"current_logical_turn":            run.turnIndex,
		"current_logical_turn_resolution": run.currentLogicalTurnTrace,
		"range_store_used":                false,
		"bounded_history_store":           false,
		"vector_memory_include_count":     len(run.vectorMemoryIDs),
		"vector_evidence_include_count":   len(run.vectorEvidenceIDs),
		"worldline_history_scope":         prepareTurnHistoryScopeTrace(run.historyScope),
	}
	run.storeReadsStartedAt = time.Now()
	if run.s.Store != nil {
		evidence := run.startEvidenceRead()
		run.readPreciseUnits()
		run.readHistoryRows(evidence)
		run.readStoryRows()
		run.readPersonaMemories()
		run.readPrivateMemories()
		run.readStatusValues()
	}
	// Everything these held is in the rows now; memory assembly still waits for
	// the recall lookup.
	run.reads = prepareTurnReads{recall: run.reads.recall}
	run.vectorRecall = prepareTurnVectorRecallResult{}
}

// readCounted counts a read that worked and tells whether it did.
func (run *prepareTurnRun) readCounted(err error, harmless ...error) bool {
	if err == nil {
		run.readsOK++
		return true
	}
	run.readFailed(err, harmless...)
	return false
}

// readFailed keeps the error of a read, unless the store does not offer that
// read or the error is harmless.
func (run *prepareTurnRun) readFailed(err error, harmless ...error) {
	if err == nil || errors.Is(err, store.ErrNotEnabled) ||
		slices.ContainsFunc(harmless, func(target error) bool { return errors.Is(err, target) }) {
		return
	}
	run.readErrs = append(run.readErrs, err)
}

// takePrepareTurnRead puts the rows of a started read into the run if it worked.
func takePrepareTurnRead[T any](run *prepareTurnRun, name string, read *prepareTurnPrefetch[T], into *T, harmless ...error) error {
	rows, err := prepareTurnRecordPrefetchedRead(run.measurement, name, read)
	if run.readCounted(err, harmless...) {
		*into = rows
	}
	return err
}

// startEvidenceRead starts the one read that needs the vector search's result.
func (run *prepareTurnRun) startEvidenceRead() *prepareTurnPrefetch[[]store.DirectEvidence] {
	ctx := run.r.Context()
	ranged, ok := run.s.Store.(store.PrepareTurnRangeStore)
	return startPrepareTurnPrefetch(func() ([]store.DirectEvidence, error) {
		if !ok {
			return run.s.Store.ListEvidence(ctx, run.sid)
		}
		return listPrepareTurnHistoryEvidence(ctx, ranged, run.historyScope.Segments, run.vectorEvidenceIDs)
	})
}

// readPreciseUnits reads the single facts: those the vector search found, the
// open interactions, and what the point of view character knows.
func (run *prepareTurnRun) readPreciseUnits() {
	if reader, ok := run.s.Store.(store.GeneralVectorPreciseMemoryReader); ok {
		run.prioritySemanticFacts, run.prioritySemanticTrace = prepareTurnHydratePreciseMemoryVectorFacts(
			run.r.Context(), reader, run.vectorRecall, run.historyScope, run.priorityPreciseUnits,
		)
		run.prioritySemanticTrace["candidate_snapshot"] = run.priorityPreciseCandidateTrace
		if status := strings.TrimSpace(extractionStringFromAny(run.prioritySemanticTrace["status"])); status == "ready" || status == "partial" {
			run.readsOK++
		}
	}
	if _, ok := run.s.Store.(store.ActiveInteractionMemoryReader); ok {
		takePrepareTurnRead(run, "db.ListActiveInteractionMemoryUnits", run.reads.interaction, &run.activeInteractionUnits, store.ErrNotFound)
	}
	if strings.TrimSpace(extractionStringFromAny(run.perspectiveContext["current_pov_entity_id"])) == "" {
		return
	}
	if _, ok := run.s.Store.(store.CharacterPerspectiveMemoryReader); ok {
		takePrepareTurnRead(run, "db.ListCharacterPerspectiveMemoryUnits", run.reads.perspective, &run.characterPerspectiveUnits, store.ErrNotFound)
	}
}

// readHistoryRows takes the rows of the turns before this one. Rows that come
// with an error are kept.
func (run *prepareTurnRun) readHistoryRows(evidence *prepareTurnPrefetch[[]store.DirectEvidence]) {
	_, ranged := run.s.Store.(store.PrepareTurnRangeStore)
	run.materializationTrace["range_store_used"] = ranged
	kgRead, evidenceRead := "db.ListKGTriples", "db.ListEvidence"
	if ranged {
		kgRead, evidenceRead = "db.listPrepareTurnHistoryKGTriples", "db.listPrepareTurnHistoryEvidence"
		run.memories, run.memoryReadErr = prepareTurnRecordPrefetchedRead(run.measurement, "db.listPrepareTurnHistoryMemories", run.reads.memories)
	} else {
		run.memories, run.memoryReadErr = prepareTurnMeasureRead(run.measurement, "db.ListMemories", func() ([]store.Memory, error) {
			return run.s.Store.ListMemories(run.r.Context(), run.sid, 0, 0)
		})
	}
	run.readCounted(run.memoryReadErr)
	run.kgTriples, run.kgReadErr = prepareTurnRecordPrefetchedRead(run.measurement, kgRead, run.reads.kg)
	run.readCounted(run.kgReadErr)
	var err error
	run.evidence, err = prepareTurnRecordPrefetchedRead(run.measurement, evidenceRead, evidence)
	run.readCounted(err)
	takePrepareTurnRead(run, "db.listPrepareTurnHistoryChatLogs", run.reads.chatLogs, &run.chatLogs)
}

// readStoryRows takes the summaries and states of the story.
func (run *prepareTurnRun) readStoryRows() {
	_, ranged := run.s.Store.(store.PrepareTurnRangeStore)
	activeRead, canonicalRead := "db.ListActiveStates", "db.ListCanonicalStateLayers"
	if ranged {
		activeRead, canonicalRead = "db.ListActiveStatesRange", "db.ListCanonicalStateLayersRange"
	}
	takePrepareTurnRead(run, "db.GetResumePack", run.reads.resumePack, &run.resumePack, store.ErrNotFound)
	takePrepareTurnRead(run, "db.ListStorylines", run.reads.storylines, &run.storylines)
	takePrepareTurnRead(run, "db.ListWorldRules", run.reads.worldRules, &run.worldRules)
	run.charStates, run.characterStateReadErr = prepareTurnRecordPrefetchedRead(run.measurement, run.reads.characterStatesName, run.reads.characterStates)
	run.readCounted(run.characterStateReadErr)
	run.pendingThreadReadErr = takePrepareTurnRead(run, "db.ListPendingThreads", run.reads.pendingThreads, &run.pendingThreads)
	var err error
	run.activeStates, err = prepareTurnRecordPrefetchedRead(run.measurement, activeRead, run.reads.activeStates)
	run.readCounted(err)
	run.canonicalLayers, run.canonicalStateReadErr = prepareTurnRecordPrefetchedRead(run.measurement, canonicalRead, run.reads.canonicalLayers)
	run.readCounted(run.canonicalStateReadErr)
	takePrepareTurnRead(run, "db.ListEpisodeSummaries", run.reads.episodeSummaries, &run.episodeSums)
}

// readPersonaMemories takes the attached persona memories and sets those apart
// that only one character knows.
func (run *prepareTurnRun) readPersonaMemories() {
	if _, ok := run.s.Store.(store.PersonaCapsuleStore); !ok {
		return
	}
	var entries []store.PersonaMemoryEntry
	if takePrepareTurnRead(run, "db.ListAttachedPersonaMemoryEntries", run.reads.personaEntries, &entries) != nil {
		return
	}
	for _, entry := range entries {
		if personaMemoryEntryIsCharacterPrivate(entry) {
			run.characterPrivateMemories = append(run.characterPrivateMemories, personaMemoryEntryAsCharacterPrivateMemory(entry, run.sid))
		} else {
			run.personaEntries = append(run.personaEntries, entry)
		}
	}
	run.attachedCharacterPrivateMemoryCount = len(run.characterPrivateMemories)
}

// readPrivateMemories reads the private memories of the characters in the scene.
func (run *prepareTurnRun) readPrivateMemories() {
	reader, ok := run.s.Store.(store.ProtagonistEntityMemoryStore)
	if !ok {
		return
	}
	filter := store.ProtagonistEntityMemoryFilter{
		OwnerEntityRole:     "npc",
		OwnerVisibility:     "owner_private",
		SourceChatSessionID: run.sid,
		OwnerEntityKeys:     run.privateMemoryOwnerKeys(),
	}
	memories, err := prepareTurnMeasureRead(run.measurement, "db.ListProtagonistEntityMemories", func() ([]store.ProtagonistEntityMemory, error) {
		return reader.ListProtagonistEntityMemories(run.r.Context(), filter)
	})
	if err != nil {
		run.readFailed(err)
		return
	}
	run.characterPrivateMemories = append(run.characterPrivateMemories, memories...)
	if len(memories) > 0 {
		run.readsOK++
	}
}

// privateMemoryOwnerKeys are the owners of private memories that the input, the
// scene or the point of view names.
func (run *prepareTurnRun) privateMemoryOwnerKeys() (keys []string) {
	if _, ok := run.s.Store.(store.ProtagonistEntityMemoryOwnerIndexStore); !ok {
		return nil
	}
	owners, err := prepareTurnRecordPrefetchedRead(run.measurement, "db.ListProtagonistEntityMemoryOwners", run.reads.entityOwners)
	if err != nil {
		run.readFailed(err)
		return nil
	}
	identities := make([]store.ProtagonistEntityMemory, 0, len(owners))
	for _, owner := range owners {
		identities = append(identities, store.ProtagonistEntityMemory{
			OwnerEntityKey: owner.OwnerEntityKey, OwnerEntityName: owner.OwnerEntityName,
		})
	}
	aliases := buildPrepareTurnEntityIdentityAliases(run.r.Context(), run.s.Store, run.sid, run.charStates, identities)
	scene := buildPrepareTurnRecollectionContext(run.rawUserInput, run.memories, run.activeStates, run.canonicalLayers, run.pendingThreads, run.chatLogs)
	query := prepareTurnEntityScopeQuery(
		run.rawUserInput,
		nonEmptyStrings(strings.Split(scene.currentEntities, "\n")),
		nonEmptyStrings([]string{
			scene.currentAssistantContext,
			scene.previousEventSummary,
			extractionStringFromAny(run.perspectiveContext["current_pov"]),
		}),
	)
	for _, owner := range prepareTurnDirectEntityMemoryOwnersWithAliases(query, owners, aliases) {
		if key := strings.TrimSpace(owner.OwnerEntityKey); key != "" {
			keys = append(keys, key)
		}
	}
	return keys
}

// readStatusValues takes the current values: the narrative ones, the story
// clock, and the states that can change back.
func (run *prepareTurnRun) readStatusValues() {
	if _, ok := run.s.Store.(store.StatusCurrentValueStore); ok {
		takePrepareTurnRead(run, "db.ListStatusCurrentValues.narrative", run.reads.narrativeValues, &run.narrativeCurrentValues)
		if values := run.takeSparseValues("db.ListStatusCurrentValues.clock", run.reads.clockValues); values != nil {
			run.storyClockCurrentValues = values
		}
	}
	if _, ok := run.s.Store.(store.ReversibleStatusTransitionStore); ok {
		for _, value := range run.takeSparseValues("db.ListReversibleStatusCurrentValues", run.reads.reversibleValues) {
			if value.StatusKey == bodyTrackingStatusKey {
				run.bodyTrackingCurrentValues = append(run.bodyTrackingCurrentValues, value)
			} else {
				run.reversibleCurrentValues = append(run.reversibleCurrentValues, value)
			}
		}
	}
}

// takeSparseValues takes values most sessions do not have: the read counts only
// when it brought some.
func (run *prepareTurnRun) takeSparseValues(name string, read *prepareTurnPrefetch[[]store.StatusCurrentValue]) []store.StatusCurrentValue {
	values, err := prepareTurnRecordPrefetchedRead(run.measurement, name, read)
	if err != nil {
		run.readFailed(err)
		return nil
	}
	if len(values) > 0 {
		run.readsOK++
	}
	return values
}
