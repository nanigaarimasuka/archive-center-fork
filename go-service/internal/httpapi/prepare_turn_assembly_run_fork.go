package httpapi

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"

	archivebridge "github.com/risulongmemory/archive-center-go/internal/archive"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// prepareTurnAssembly turns the rows read for a turn into the sections of memory
// text. Every step adds its sections to out.
type prepareTurnAssembly struct {
	// The request.
	input prepareTurnAssemblyInput

	// From takeInput.
	memories                        []store.Memory
	kgTriples                       []store.KGTriple
	evidence                        []store.DirectEvidence
	chatLogs                        []store.ChatLog
	storylines                      []store.Storyline
	worldRules                      []store.WorldRule
	charStates                      []store.CharacterState
	pendingThreads                  []store.PendingThread
	canonicalLayers                 []store.CanonicalStateLayer
	episodeSums                     []store.EpisodeSummary
	resumePack                      *store.ResumePack
	personaEntries                  []store.PersonaMemoryEntry
	characterPrivateMemories        []store.ProtagonistEntityMemory
	topK                            int
	maxChars                        int
	rawUserInput                    string
	profile                         string
	vectorShadow                    map[string]any
	languageContext                 map[string]any
	perspectiveInput                *prepareTurnAssemblyPerspective
	selectionContext                prepareTurnMemorySelectionContext
	canonicalMemories               []store.Memory
	common                          *prepareTurnAssemblyCommon
	preparation                     *prepareTurnRequestPreparation
	generalMemories                 []store.Memory
	publicProjectionTrace           map[string]any
	recallLimit                     int
	perspectiveContext              map[string]any
	perspectiveCandidateText        string
	perspectiveCandidateCount       int
	interactionPublicCandidateText  string
	interactionGuardedCandidateText string
	interactionCandidateCount       int
	characterMemoryReadContext      map[string]any
	entityIdentityAliases           map[string]any
	evidenceInputCount              int
	perspectiveBlockedEvidenceIDs   map[int64]bool
	evidenceHydrationSource         []store.DirectEvidence
	narrativeCurrentValues          []store.StatusCurrentValue
	activeStates                    []store.ActiveState

	// From startOutput.
	out                         prepareTurnInjectionAssembly
	protectedPerspectiveContext map[string]any

	// From buildQueries.
	recollectionContext       prepareTurnRecollectionContext
	entityScope               prepareTurnRequestEntityScope
	objectiveEntityNames      []string
	memoryQuery               string
	priorityMemoryQuery       string
	priorityMemoryQuerySource string
	priorityMemoryQuerySet    []string
	relationshipQuery         string
	rawSupportQuery           string
	objectiveQuery            string
	worldQuery                string
	goalQuery                 string
	protectedSelection        prepareTurnMemoryLaneSelection

	// From addMemories.
	memorySelection      prepareTurnMemoryLaneSelection
	memoryLines          []string
	actualMemoryLines    []string
	protectedMemoryLines []string
	artifactHydration    prepareTurnVectorArtifactHydration

	// From addKnowledge.
	fragmentStart           prepareTurnFactFragmentOffset
	kgLines                 []string
	kgClosedDropped         int
	kgIrrelevantDropped     int
	kgSingleEndpointDropped int
	directEvidenceLines     []string
	fallbackLines           []string

	// From addStorylines.
	storylinesForInjection     []store.Storyline
	storylineLines             []string
	storylineIrrelevantDropped int

	// From addWorldRules.
	beforeWorld                 prepareTurnFactFragment
	worldRulesForInjection      []store.WorldRule
	worldRuleLines              []string
	selectedWorldRuleSignatures map[string]bool
	worldRuleIrrelevantDropped  int
	worldRulePersistentSelected int

	// From addCharacters.
	charLines                              []string
	charRelationshipLines                  []string
	characterIrrelevantDropped             int
	characterRelationshipIrrelevantDropped int
	typedVoiceProjectionDeferred           int
	fieldStoryClock                        map[string]any
	currentEntityNames                     []string
	currentSceneEntityNames                []string

	// From addPendingThreads.
	beforePending               prepareTurnFactFragment
	pendingLines                []string
	pendingIrrelevantDropped    int
	pendingPinnedActiveSelected int
	pendingSuppressedDropped    int

	// From addSummaries.
	episodeLines             []string
	episodeIrrelevantDropped int
	beforeHierarchy          prepareTurnFactFragment
	hierarchyEscalation      prepareTurnHierarchyEscalation

	// From addCurrentStates.
	beforeCanon                     prepareTurnFactFragment
	canonLines                      []string
	canonRelationshipLines          []string
	canonFiltered                   int
	canonIrrelevant                 int
	canonRelationshipIrrelevant     int
	canonCharacterRosterOnlyDropped int
	canonTypeCounts                 map[string]int

	// From prepareSourceContext.
	currentStatePlansMu sync.Mutex
	currentStatePlans   []*prepareTurnCurrentStatePlan

	// From setDeliveryBudget.
	deliveryBudgetContext prepareTurnMemorySelectionContext
}

// takeInput takes the rows and settings of the request.
func (run *prepareTurnAssembly) takeInput() {
	run.input.Measurement.add("input.memories", len(run.input.Memories))
	run.input.Measurement.add("input.chat_rows", len(run.input.ChatLogs))
	if run.input.knowledgeIndex == nil {
		// Every boundary carry in this request reads the same immutable sources.
		run.input.knowledgeIndex = &prepareTurnKnowledgeIndexCache{}
		// Build it beside the lane selection; the first carry waits for it.
		go prepareTurnKnowledgeIndexFor(run.input)
	}
	run.memories, run.kgTriples, run.evidence, run.chatLogs = run.input.Memories, run.input.Triples, run.input.Evidence, run.input.ChatLogs
	run.storylines, run.worldRules, run.charStates = run.input.Storylines, run.input.WorldRules, run.input.CharacterStates
	run.pendingThreads, run.canonicalLayers, run.episodeSums = run.input.PendingThreads, run.input.CanonicalLayers, run.input.EpisodeSummaries
	run.resumePack, run.personaEntries, run.characterPrivateMemories = run.input.ResumePack, run.input.PersonaEntries, run.input.CharacterPrivateMemories
	run.topK, run.maxChars, run.rawUserInput, run.profile = run.input.TopK, run.input.MaxChars, run.input.UserInput, run.input.Profile
	run.vectorShadow, run.languageContext = run.input.VectorTrace, run.input.LanguageContext
	run.perspectiveInput = run.input.Perspective
	run.selectionContext = prepareTurnMemorySelectionContext{}
	if run.perspectiveInput != nil {
		run.selectionContext = run.perspectiveInput.Selection
	}

	run.topK = prepareTurnRecallLimit(run.topK)
	run.maxChars = prepareTurnTextBudget(run.maxChars)
	run.canonicalMemories = run.memories
	run.common = run.input.Common
	if run.common == nil {
		run.common = prepareTurnCommonAssemblySources(run.input)
	}
	preparationSpan := run.input.Measurement.start("assembly.request_preparation")
	run.preparation = newPrepareTurnRequestPreparation(run.common)
	run.preparation.metrics = run.input.Measurement
	run.preparation.leanItems = run.input.LeanItems
	preparationSpan.end()
	run.generalMemories, run.publicProjectionTrace = run.common.GeneralMemories, run.common.PublicTrace
	run.recallLimit = len(run.memories) + len(run.kgTriples) + len(run.evidence) + len(run.chatLogs) + len(run.storylines) + len(run.worldRules) + len(run.charStates) + len(run.pendingThreads) + len(run.canonicalLayers) + len(run.episodeSums) + len(run.personaEntries) + len(run.characterPrivateMemories)
	run.languageContext = normalizeCompleteTurnLanguageContext(run.languageContext)
	run.perspectiveContext = map[string]any(nil)
	run.characterMemoryReadContext = map[string]any(nil)
	run.entityIdentityAliases = map[string]any(nil)
	if run.perspectiveInput != nil {
		run.perspectiveContext = normalizePrepareTurnPerspectiveContext(run.perspectiveInput.Public)
		run.perspectiveCandidateText = strings.TrimSpace(run.perspectiveInput.CharacterText)
		run.perspectiveCandidateCount = run.perspectiveInput.CharacterCount
		run.interactionPublicCandidateText = strings.TrimSpace(run.perspectiveInput.InteractionPublicText)
		run.interactionGuardedCandidateText = strings.TrimSpace(run.perspectiveInput.InteractionGuardedText)
		run.interactionCandidateCount = run.perspectiveInput.InteractionCount
		run.characterMemoryReadContext = run.perspectiveInput.CharacterMemory
		run.entityIdentityAliases = run.perspectiveInput.EntityAliases
	}

	run.evidenceInputCount = len(run.evidence)
	run.evidence, run.perspectiveBlockedEvidenceIDs = run.common.Evidence, run.common.BlockedEvidence
	run.evidenceHydrationSource = append([]store.DirectEvidence{}, run.evidence...)

	if run.perspectiveInput != nil {
		run.narrativeCurrentValues, run.activeStates = run.perspectiveInput.NarrativeValues, run.perspectiveInput.ActiveStates
	}
}

// waitForKnowledgeIndex keeps the assembly from returning while the index is
// still being built from its sources.
func (run *prepareTurnAssembly) waitForKnowledgeIndex() { prepareTurnKnowledgeIndexFor(run.input) }

// startOutput starts the output with the number of rows of each kind.
func (run *prepareTurnAssembly) startOutput() {
	run.out = prepareTurnInjectionAssembly{
		ProtectedSecretBudgetChars: run.input.ProtectedSecretBudgetChars,
		rawTurnsInRequestFrom:      run.input.RawTurnsInRequestFrom,
		overflowMinRelevance:       run.input.OverflowMinRelevance,
		preparation:                run.preparation,
		singleSelection:            run.input.SingleSelection,
		LanguageContext:            run.languageContext,
		PerspectiveContext:         run.perspectiveContext,
		PriorityEntityAliases:      run.entityIdentityAliases,
		Counts: map[string]any{
			"memory_count":                         len(run.memories),
			"kg_count":                             len(run.kgTriples),
			"fallback_chat_log_count":              len(run.chatLogs),
			"evidence_input_count":                 run.evidenceInputCount,
			"evidence_count":                       len(run.evidence),
			"perspective_evidence_filtered_count":  run.evidenceInputCount - len(run.evidenceHydrationSource),
			"storyline_count":                      len(run.storylines),
			"world_rule_count":                     len(run.worldRules),
			"character_state_count":                len(run.charStates),
			"pending_thread_count":                 len(run.pendingThreads),
			"canonical_layer_count":                len(run.canonicalLayers),
			"episode_summary_count":                len(run.episodeSums),
			"persona_recollection_count":           len(run.personaEntries),
			"character_private_recollection_count": len(run.characterPrivateMemories),
			"scoped_verbatim_support_count":        0,
			"top_k_memory_target":                  run.topK,
			"support_candidate_limit":              run.recallLimit,
			"support_candidate_limit_source":       "processing_safety_bound_independent_of_top_k_and_final_delivery",
			"top_k_definition":                     "vector_memory_search_limit_only",
		},
	}
	run.protectedPerspectiveContext = prepareTurnProtectedPerspectiveContext(run.perspectiveContext, run.canonicalMemories, run.charStates, run.entityIdentityAliases)
	for key, value := range run.publicProjectionTrace {
		run.out.Counts[key] = value
	}
}

// buildQueries works out who is present and what each kind of row is searched for.
func (run *prepareTurnAssembly) buildQueries() {
	run.memories = run.generalMemories
	run.recollectionContext = buildPrepareTurnRecollectionContext(run.rawUserInput, run.memories, run.activeStates, run.canonicalLayers, run.pendingThreads, run.chatLogs)
	guardRecollectionContext := buildPrepareTurnRecollectionContext(run.rawUserInput, run.canonicalMemories, run.activeStates, run.canonicalLayers, run.pendingThreads, run.chatLogs)
	run.recollectionContext.previousEventGuardSummary = guardRecollectionContext.previousEventGuardSummary
	knownCharacterNames := run.common.KnownNames
	run.entityScope = buildPrepareTurnRequestEntityScopeWithAliases(
		run.rawUserInput,
		run.recollectionContext.currentEntities,
		knownCharacterNames,
		run.entityIdentityAliases,
		run.recollectionContext.currentAssistantContext,
		extractionStringFromAny(run.perspectiveContext["current_pov"]),
	)
	run.objectiveEntityNames = run.entityScope.Scene
	objectiveEntitySource := "stored_active_scene_state"
	if len(run.objectiveEntityNames) == 0 {
		objectiveEntitySource = "unobserved_no_objective_state_delivery"
	}
	run.memoryQuery = prepareTurnEventMemoryQuery(run.recollectionContext, run.entityScope.Direct)
	run.priorityMemoryQuery = strings.TrimSpace(run.selectionContext.Query)
	run.priorityMemoryQuerySource = strings.TrimSpace(run.selectionContext.QuerySource)
	run.priorityMemoryQuerySet = prepareTurnPriorityQuerySetFromAny(run.selectionContext.QuerySet)
	if run.priorityMemoryQuery == "" {
		run.priorityMemoryQuery = prepareTurnPriorityContextQuery(
			run.rawUserInput,
			run.recollectionContext.currentAssistantContext,
			run.entityScope.Direct,
			run.entityScope.Scene,
		)
		run.priorityMemoryQuerySource = "assembly_context"
		run.priorityMemoryQuerySet = []string{run.priorityMemoryQuery}
	}
	run.out.MemoryRecallQuery = run.memoryQuery
	run.out.Counts["recall_query_sources"] = []string{"current_user_input", "directly_referenced_entities", "relevant_previous_stored_event_summary"}
	run.out.Counts["directly_referenced_entities"] = run.entityScope.Direct
	run.out.Counts["stored_active_scene_entities"] = run.entityScope.Scene
	run.out.Counts["accepted_recent_context_entities"] = run.entityScope.Scene
	run.out.Counts["objective_entity_source"] = objectiveEntitySource
	previousAssistantRawUsedForSearch := strings.Contains(run.priorityMemoryQuerySource, "recent_conversation_turns")
	run.out.Counts["previous_assistant_raw_used_for_search"] = previousAssistantRawUsedForSearch
	run.out.Counts["previous_assistant_used_for_entity_scope_only"] = false
	run.out.Counts["previous_assistant_used_for_priority_fact_affinity"] = previousAssistantRawUsedForSearch || run.priorityMemoryQuerySource == "continuity_query"
	run.out.Counts["priority_relevance_query_source"] = run.priorityMemoryQuerySource
	run.out.Counts["previous_assistant_raw_delivery_owner"] = "input_context_only"
	run.out.Counts["current_scene_state_turn"] = run.recollectionContext.currentSceneTurn
	run.out.Counts["latest_assistant_turn"] = run.recollectionContext.latestAssistantTurn
	run.out.Counts["current_scene_state_is_current"] = run.recollectionContext.currentSceneIsCurrent
	// Each support lane owns its request-scoped evidence. A prior event may help
	// retrieve event memory, but cannot activate state, relationship, world,
	// evidence, or goal lanes.
	run.relationshipQuery = prepareTurnEntityScopeQuery(run.rawUserInput, run.entityScope.Direct, run.entityScope.Scene)
	run.rawSupportQuery = prepareTurnEntityScopeQuery(run.rawUserInput, run.entityScope.Direct)
	run.objectiveQuery = strings.TrimSpace(strings.Join(nonEmptyStrings([]string{
		run.recollectionContext.currentSceneStates,
		strings.Join(run.objectiveEntityNames, "\n"),
	}), "\n"))
	run.worldQuery = strings.TrimSpace(strings.Join(nonEmptyStrings([]string{
		run.rawUserInput,
		run.recollectionContext.currentSceneStates,
		strings.Join(run.entityScope.Scene, "\n"),
	}), "\n"))
	run.goalQuery = prepareTurnEntityScopeQuery(run.rawUserInput, run.entityScope.Direct, run.entityScope.Scene)
	run.protectedSelection = prepareTurnMemoryLaneSelection{
		ProtectedAliasCanonical: map[string]string{},
		ProtectedAmbiguousAlias: map[string]bool{},
		Trace:                   map[string]any{},
	}
	run.protectedSelection.ProtectedAliasCanonical, run.protectedSelection.ProtectedAmbiguousAlias = prepareTurnProtectedAliasResolution(run.canonicalMemories)
	for _, item := range run.canonicalMemories {
		if !prepareTurnProtectedMemoryGuard(item).Active {
			continue
		}
		run.protectedSelection.ProtectedCandidates = append(run.protectedSelection.ProtectedCandidates, item)
		run.protectedSelection.ProtectedSelected = append(run.protectedSelection.ProtectedSelected, item)
	}
	run.protectedSelection = filterPrepareTurnProtectedMemoryLaneSelection(run.protectedSelection, run.recollectionContext, run.protectedPerspectiveContext)
}

// projectMemory adds the memories that match the queries and the protected cards.
//

func (run *prepareTurnAssembly) projectMemory(out *prepareTurnInjectionAssembly, vectorShadow map[string]any, priorityMemoryQuerySet []string) (prepareTurnMemoryLaneSelection, []string, []string, []string, prepareTurnVectorArtifactHydration) {
	// Each query remains independently usable for lexical candidate admission.
	// Copy request-local metadata: supplemental assemblies may share the base map.
	recallShadow := make(map[string]any, len(vectorShadow)+1)
	for key, value := range vectorShadow {
		recallShadow[key] = value
	}
	recallQueries := []any{run.rawUserInput}
	if run.priorityMemoryQuerySource != "assembly_context" {
		for _, text := range priorityMemoryQuerySet {
			recallQueries = append(recallQueries, text)
		}
	}
	recallShadow["recall_query_texts"] = recallQueries
	vectorShadow = recallShadow
	memorySelection := selectPrepareTurnMemoryLanesWithPreparedRecall(run.memories, run.canonicalMemories, run.memoryQuery, run.topK, vectorShadow, run.preparation, run.entityScope.Direct, run.entityScope.Scene)
	memorySelection = filterPrepareTurnProtectedMemoryLaneSelection(memorySelection, run.recollectionContext, run.protectedPerspectiveContext)
	memorySelection.ProtectedSelected = run.protectedSelection.ProtectedSelected
	memorySelection.ProtectedCandidates = run.protectedSelection.ProtectedCandidates
	memorySelection.ProtectedAliasCanonical, memorySelection.ProtectedAmbiguousAlias = prepareTurnProtectedAliasResolution(run.canonicalMemories, run.entityIdentityAliases)
	for _, key := range []string{
		"protected_memory_before_filter",
		"protected_memory_after_filter",
		"protected_memory_dropped_count",
		"protected_memory_gate",
		"protected_memory_dropped",
	} {
		memorySelection.Trace[key] = run.protectedSelection.Trace[key]
	}
	memorySelection.Trace["protected_guard_selected"] = len(memorySelection.ProtectedSelected)
	memorySelection.Trace["protected_guard_candidate_safety_limit"] = len(run.protectedSelection.ProtectedCandidates)
	exactPhraseSelected := 0
	lexicalSelected := 0
	for _, item := range memorySelection.Relevant {
		evidence := run.preparation.recallMatcher(run.memoryQuery)(item)
		if evidence.ExactPhrase {
			exactPhraseSelected++
		} else if evidence.LexicalOverlap {
			lexicalSelected++
		}
	}
	memorySelection.Trace["exact_phrase_selected_count"] = exactPhraseSelected
	memorySelection.Trace["lexical_selected_count"] = lexicalSelected
	out.ContinuityCorrectionText, out.Counts["continuity_correction"] = buildNarrativeContinuityCorrection(
		run.narrativeCurrentValues,
		run.rawUserInput,
		run.chatLogs,
		run.activeStates,
		memorySelection,
		run.recallLimit,
	)
	appendPrepareTurnPriorityMemoryFactSeeds(out, memorySelection, vectorShadow)
	memoryLines, memoryLanguageTrace := prepareTurnMemoryLaneLinesPrepared(memorySelection, run.languageContext, run.canonicalMemories, run.preparation, run.protectedPerspectiveContext)
	actualMemoryLines := stringsFromAny(memoryLanguageTrace["actual_lines"])
	protectedMemoryLines := stringsFromAny(memoryLanguageTrace["protected_lines"])
	if run.perspectiveInput != nil {
		attachCharacterPerspectiveProtectedFactKeys(out, memorySelection, run.canonicalMemories, memoryLanguageTrace, run.perspectiveInput.CharacterProtectedUnits, run.perspectiveContext, run.preparation)
	}
	out.MemoryDeliveryLineage = buildPrepareTurnMemoryDeliveryLineage(memorySelection, memoryLanguageTrace)
	if out.authoritySelectionScores == nil {
		out.authoritySelectionScores = map[string]float64{}
	}
	for line, score := range memoryLanguageTrace["authority_selection_scores"].(map[string]float64) {
		out.authoritySelectionScores[line] = score
	}
	for k, v := range prepareTurnMemoryLaneProtectedCounts(memorySelection, run.protectedPerspectiveContext, run.preparation) {
		out.Counts[k] = v
	}
	out.Counts["memory_injected_line_count"] = len(actualMemoryLines)
	out.Counts["protected_memory_injected_line_count"] = len(protectedMemoryLines)
	out.Counts["memory_final_render_duplicate_count"] = intFromAny(memoryLanguageTrace["final_render_duplicate_count"], 0)
	out.Counts["protected_perspective_recognized"] = len(run.protectedPerspectiveContext) > 0
	if len(run.perspectiveContext) > 0 && len(run.protectedPerspectiveContext) == 0 {
		out.Counts["protected_perspective_ignored_reason"] = "current_pov_not_recognized_as_character"
	}
	artifactHydration := prepareTurnHydrateVectorArtifactHits(
		run.evidenceHydrationSource, run.worldRules, vectorShadow, run.recallLimit, run.perspectiveBlockedEvidenceIDs,
	)
	out.LanguageInjectionTrace = buildPrepareTurnLanguageInjectionTrace(run.languageContext, memoryLanguageTrace)
	out.MemoryText = makePrepareTurnSection("[Memory]", memoryLines)
	out.ActualMemoryText = makePrepareTurnSection("[Memory]", actualMemoryLines)
	perspectiveRecollectionLines := map[string]bool{}
	if run.perspectiveInput != nil {
		seeds := run.perspectiveInput.CharacterSeeds
		out.PriorityFactSeeds = append(out.PriorityFactSeeds, seeds...)
		for _, seed := range seeds {
			perspectiveRecollectionLines[seed.Fact.Text] = true
		}
	}
	if run.perspectiveCandidateText != "" {
		for _, line := range strings.Split(run.perspectiveCandidateText, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || line == "[Character Perspective]" {
				continue
			}
			if perspectiveRecollectionLines[strings.TrimPrefix(line, "- ")] {
				continue
			}
			protectedMemoryLines = append(protectedMemoryLines, line)
		}
		out.Counts["character_perspective_candidate_count"] = run.perspectiveCandidateCount
		out.Counts["protected_memory_injected_line_count"] = len(protectedMemoryLines)
	}
	if run.interactionGuardedCandidateText != "" {
		protectedMemoryLines = append(protectedMemoryLines, prepareTurnDeliveryItems(run.interactionGuardedCandidateText)...)
		out.Counts["active_interaction_candidate_count"] = run.interactionCandidateCount
		out.Counts["protected_memory_injected_line_count"] = len(protectedMemoryLines)
	}
	out.ProtectedMemoryText = makePrepareTurnSection("[Protected Memory Guidance]", protectedMemoryLines)

	return memorySelection, memoryLines, actualMemoryLines, protectedMemoryLines, artifactHydration
}

// addMemories adds memories and protected cards.
func (run *prepareTurnAssembly) addMemories() {
	run.memorySelection, run.memoryLines, run.actualMemoryLines, run.protectedMemoryLines, run.artifactHydration = run.projectMemory(&run.out, run.vectorShadow, run.priorityMemoryQuerySet)
}

// addKnowledge adds known relations and quotations.
func (run *prepareTurnAssembly) addKnowledge() {
	run.fragmentStart = prepareTurnFactFragmentStart(&run.out)
	run.kgLines = make([]string, 0, minInt(len(run.kgTriples), run.recallLimit))
	kgReferenceTurn := prepareTurnMaxObservedTurn(run.chatLogs, nil)
	for _, record := range run.common.KGRelations {
		t := record.SourceRow.(store.KGTriple)
		if len(run.kgLines) >= run.recallLimit {
			break
		}
		if kgReferenceTurn > 0 && ((t.ValidTo > 0 && t.ValidTo < kgReferenceTurn) || (t.ValidFrom > 0 && t.ValidFrom > kgReferenceTurn)) {
			run.kgClosedDropped++
			continue
		}
		link := record.Frames[0].Links[0]
		relation := strings.TrimSpace(fmt.Sprintf("%s --%s--> %s", link.From.Text, link.Predicate, link.To.Text))
		if relation == "-->" {
			continue
		}
		eligible, reason := prepareTurnKGRecallEligible(run.relationshipQuery, t)
		if !eligible {
			run.kgIrrelevantDropped++
			if reason == "single_endpoint_only" {
				run.kgSingleEndpointDropped++
			}
			continue
		}
		sourceTurn := "unrecorded"
		if t.SourceTurn > 0 {
			sourceTurn = strconv.Itoa(t.SourceTurn)
		}
		validFrom := "unrecorded"
		if t.ValidFrom > 0 {
			validFrom = strconv.Itoa(t.ValidFrom)
		}
		validTo := "end_unrecorded"
		if t.ValidTo > 0 {
			validTo = strconv.Itoa(t.ValidTo)
		}
		line := fmt.Sprintf(
			"- [source_turn=%s; valid=%s..%s] %s",
			sourceTurn, validFrom, validTo, relation,
		)
		run.kgLines = append(run.kgLines, line)
		seedStart := len(run.out.PriorityFactSeeds)
		appendPrepareTurnPrioritySourceMetadata(&run.out, "subjective_relationship", "kg_triples", "auxiliary", line,
			prepareTurnPriorityStoredOccurrence("kg_triples", t.ID, ""),
			prepareTurnPriorityStoredRowID(t.ID), t.SourceTurn, 0, false, "general", "", nil)
		periodStart, periodEnd := "start unrecorded", "end unrecorded"
		if t.ValidFrom > 0 {
			periodStart = fmt.Sprintf("turn %d", t.ValidFrom)
		}
		if t.ValidTo > 0 {
			periodEnd = fmt.Sprintf("turn %d", t.ValidTo)
		}
		for i := seedStart; i < len(run.out.PriorityFactSeeds); i++ {
			fact := &run.out.PriorityFactSeeds[i].Fact
			fact.attachReadingParts(&prepareTurnMemoryPart{
				Key: "@relation_validity", Label: "relation validity",
				Value: periodStart + " to " + periodEnd + "; historical support, not current-state authority; an unrecorded end does not establish ongoing validity",
			})
		}
	}
	run.out.KGText = makePrepareTurnSection("[Knowledge Graph Support History; context only, not current-state authority; end_unrecorded means no closing turn recorded]", run.kgLines)

	run.directEvidenceLines = make([]string, 0, len(run.artifactHydration.Evidence))
	for _, ev := range run.artifactHydration.Evidence {
		text := compactPrepareTurnLine(ev.EvidenceText, 0)
		if text == "" {
			continue
		}
		meta := []string{"vector"}
		if ev.TurnAnchor > 0 {
			meta = append(meta, fmt.Sprintf("turn %d", ev.TurnAnchor))
		} else if ev.SourceTurnEnd > 0 {
			meta = append(meta, fmt.Sprintf("turn %d", ev.SourceTurnEnd))
		}
		line := fmt.Sprintf("- [%s] %s", strings.Join(meta, ", "), text)
		line = prepareTurnCarryDirectKnowledgeLine(line, ev, run.input)
		run.directEvidenceLines = append(run.directEvidenceLines, line)
		if score, ok := run.artifactHydration.EvidenceScores[ev.ID]; ok {
			run.out.authoritySelectionScores[line] = score
		}
	}
	run.out.DirectEvidenceText = makePrepareTurnSection("[Direct Evidence]", run.directEvidenceLines)

	run.fallbackLines = []string{}
	run.out.FallbackText = ""
	run.out.Counts["raw_chat_fallback_enabled"] = false
	run.out.Counts["raw_chat_fallback_reason"] = "chat_logs_have_no_public_memory_projection_use_input_context"
}

// addStorylines adds the storylines that matter to the scene.
func (run *prepareTurnAssembly) addStorylines() {
	run.storylinesForInjection = collapsePrepareTurnStorylines(run.storylines)
	run.storylineLines = make([]string, 0, minInt(len(run.storylinesForInjection), run.recallLimit))
	for _, sl := range run.storylinesForInjection {
		if len(run.storylineLines) >= run.recallLimit {
			break
		}
		desc := strings.TrimSpace(sl.CurrentContext)
		if desc == "" {
			desc = strings.TrimSpace(sl.Name)
		}
		desc = compactPrepareTurnLine(desc, 0)
		if desc != "" {
			if !prepareTurnRequestFirstRelevant(run.rawSupportQuery, run.goalQuery, desc) {
				run.storylineIrrelevantDropped++
				continue
			}
			line := "- " + desc
			run.storylineLines = append(run.storylineLines, line)
			importance := sl.Confidence
			importancePresent := sl.Confidence > 0
			if sl.Pinned || sl.UserCorrected {
				importance = 1
				importancePresent = true
			}
			appendPrepareTurnPrioritySourceMetadata(&run.out, "unresolved_goal", "storylines", "auxiliary", line,
				prepareTurnPriorityStoredOccurrence("storylines", sl.ID, ""),
				prepareTurnPriorityStoredRowID(sl.ID), maxInt(sl.LastEvidenceTurn, sl.LastTurn), importance, importancePresent, "general", "", nil)
		}
	}
	run.out.StorylineText = makePrepareTurnSection("[Storylines]", run.storylineLines)
}

// worldRuleValueJSON is a rule's value in a comparable form.
//

func (run *prepareTurnAssembly) worldRuleValueJSON(raw any) string {
	switch value := raw.(type) {
	case nil:
		return ""
	case string:
		value = strings.TrimSpace(value)
		if value == "" {
			return ""
		}
		return mustCompactJSON(run.preparation.payload(value))
	default:
		return mustCompactJSON(value)
	}
}

// worldRuleSignature identifies a world rule.
//

func (run *prepareTurnAssembly) worldRuleSignature(sessionID, scope, scopeName, category, key, valueJSON string) string {
	sessionID = strings.TrimSpace(sessionID)
	key = strings.TrimSpace(key)
	valueJSON = strings.TrimSpace(valueJSON)
	if sessionID == "" || key == "" || valueJSON == "" {
		return ""
	}
	scope = store.NormalizeWorldRuleScope(extractionFirstNonEmpty(scope, "root"))
	category = extractionFirstNonEmpty(strings.TrimSpace(category), "custom")
	return strings.Join([]string{
		sessionID,
		scope,
		strings.TrimSpace(scopeName),
		category,
		key,
		valueJSON,
	}, "\x1f")
}

// worldStateRuleSignature identifies the rule a stored world state repeats.
//

func (run *prepareTurnAssembly) worldStateRuleSignature(sessionID string, raw any) string {
	rule := mapFromAny(raw)
	if len(rule) == 0 {
		return ""
	}
	key := extractionFirstNonEmpty(stringFromMap(rule, "key"), stringFromMap(rule, "name"))
	var valueJSON string
	if value, ok := rule["value"]; ok {
		valueJSON = run.worldRuleValueJSON(value)
	} else if value, ok := rule["value_json"]; ok {
		valueJSON = run.worldRuleValueJSON(value)
	}
	return run.worldRuleSignature(
		sessionID,
		stringFromMap(rule, "scope"),
		stringFromMap(rule, "scope_name"),
		stringFromMap(rule, "category"),
		key,
		valueJSON,
	)
}

// projectWorld adds the world rules that apply.
//

func (run *prepareTurnAssembly) projectWorld(out *prepareTurnInjectionAssembly, artifactHydration prepareTurnVectorArtifactHydration) ([]store.WorldRule, []string, map[string]bool, int, int) {
	worldRulesForInjection := collapsePrepareTurnWorldRules(mergePrepareTurnWorldRulesForInjection(artifactHydration.WorldRules, run.worldRules))
	hydratedWorldRuleIDs := make(map[int64]bool, len(artifactHydration.WorldRules))
	for _, wr := range artifactHydration.WorldRules {
		if wr.ID > 0 {
			hydratedWorldRuleIDs[wr.ID] = true
		}
	}
	currentSceneWorldTerms := prepareTurnDistinctiveRecallTerms(run.recollectionContext.currentSceneStates, run.entityScope.Scene...)
	prioritizedWorldRules := make([]store.WorldRule, 0, len(worldRulesForInjection))
	for _, wr := range worldRulesForInjection {
		scope := strings.ToLower(strings.TrimSpace(wr.Scope))
		if wr.Pinned || scope == "root" || scope == "global" {
			prioritizedWorldRules = append(prioritizedWorldRules, wr)
		}
	}
	for _, wr := range worldRulesForInjection {
		scope := strings.ToLower(strings.TrimSpace(wr.Scope))
		if wr.Pinned || scope == "root" || scope == "global" {
			continue
		}
		prioritizedWorldRules = append(prioritizedWorldRules, wr)
	}
	worldRuleLines := make([]string, 0, minInt(len(worldRulesForInjection), run.recallLimit))
	selectedWorldRuleSignatures := map[string]bool{}
	worldRuleIrrelevantDropped := 0
	worldRulePersistentSelected := 0
	for _, wr := range prioritizedWorldRules {
		if len(worldRuleLines) >= run.recallLimit {
			break
		}
		desc := strings.TrimSpace(wr.Key)
		if desc == "" {
			desc = strings.TrimSpace(wr.Scope)
		}
		if value := run.preparation.surface(wr.ValueJSON); value != "" {
			desc = strings.TrimSpace(desc + ": " + value)
		}
		if desc != "" {
			worldAnchors := []string{wr.ScopeName, wr.Key}
			scope := strings.ToLower(strings.TrimSpace(wr.Scope))
			persistent := wr.Pinned || scope == "root" || scope == "global"
			sceneScoped := scope == "location" || scope == "region" || scope == "area" || scope == "place"
			relevant := persistent || (wr.ID > 0 && hydratedWorldRuleIDs[wr.ID])
			currentEntityBindings := 0
			descNeedle := normalizePrepareTurnEntityNeedle(desc)
			for _, entityName := range run.entityScope.Scene {
				if strings.TrimSpace(entityName) != "" && strings.Contains(descNeedle, run.preparation.entityNeedle(entityName)) {
					currentEntityBindings++
				}
			}
			if !relevant && currentEntityBindings > 1 {
				relevant = true
			}
			if !relevant && sceneScoped {
				relevant = strings.TrimSpace(wr.ScopeName) != "" &&
					prepareTurnRecallContainsAnchor(run.worldQuery, wr.ScopeName)
			}
			if !relevant && len(currentSceneWorldTerms) > 0 {
				relevant = prepareTurnDistinctiveRecallOverlapCount(currentSceneWorldTerms, desc) > 0
			}
			if !relevant && !sceneScoped {
				relevant = prepareTurnRequestFirstRelevant(run.rawSupportQuery, run.worldQuery, desc, worldAnchors...)
			}
			if !relevant {
				worldRuleIrrelevantDropped++
				continue
			}
			if persistent {
				worldRulePersistentSelected++
			}
			line := "- " + desc
			worldRuleLines = append(worldRuleLines, line)
			importance := 0.0
			importancePresent := false
			if wr.Pinned || wr.UserCorrected {
				importance = 1
				importancePresent = true
			}
			seedStart := len(out.PriorityFactSeeds)
			appendPrepareTurnPrioritySourceMetadata(out, "world_state", "world_rules", "required", line,
				prepareTurnPriorityStoredOccurrence("world_rules", wr.ID, ""),
				prepareTurnPriorityStoredRowID(wr.ID), wr.SourceTurn, importance, importancePresent, "general", "", nil)
			prepareTurnAttachWorldScope(out, seedStart, wr.Key, wr.Scope, wr.ScopeName)
			if signature := run.worldRuleSignature(
				wr.ChatSessionID,
				wr.Scope,
				wr.ScopeName,
				wr.Category,
				wr.Key,
				run.worldRuleValueJSON(wr.ValueJSON),
			); signature != "" {
				selectedWorldRuleSignatures[signature] = true
			}
		}
	}
	out.WorldRulesText = makePrepareTurnSection("[World Rules]", worldRuleLines)

	return worldRulesForInjection, worldRuleLines, selectedWorldRuleSignatures, worldRuleIrrelevantDropped, worldRulePersistentSelected
}

// addWorldRules adds world rules.
func (run *prepareTurnAssembly) addWorldRules() {
	run.beforeWorld = run.fragmentStart.capture(&run.out)

	run.worldRulesForInjection, run.worldRuleLines, run.selectedWorldRuleSignatures, run.worldRuleIrrelevantDropped, run.worldRulePersistentSelected = run.projectWorld(&run.out, run.artifactHydration)
}

// addCharacters adds the characters' states and relationships.
func (run *prepareTurnAssembly) addCharacters() {
	run.fragmentStart = prepareTurnFactFragmentStart(&run.out)
	run.charLines = make([]string, 0, len(run.charStates))
	charObjectiveLines := make([]string, 0, len(run.charStates))
	run.charRelationshipLines = make([]string, 0, len(run.charStates))
	type characterCandidate struct {
		state             store.CharacterState
		name              string
		stateText         string
		relationships     string
		speechStyle       string
		detail            string
		sceneActive       bool
		directMentionRank int
		supportOverlap    int
		sourceOrder       int
	}
	characterCandidates := make([]characterCandidate, 0, len(run.charStates))
	var reversibleValues []store.StatusCurrentValue

	if run.perspectiveInput != nil {
		reversibleValues, run.fieldStoryClock = run.perspectiveInput.ReversibleValues, run.perspectiveInput.StoryClock
	}
	fieldCurrentReadings := prepareTurnCharacterFieldCurrentReadings(run.narrativeCurrentValues, reversibleValues, run.fieldStoryClock)
	run.currentEntityNames = run.entityScope.Known
	currentEntityAliases := prepareTurnExplicitAliasLists(run.entityIdentityAliases)
	run.currentSceneEntityNames = run.entityScope.Scene
	for sourceOrder, cs := range run.charStates {
		name := strings.TrimSpace(cs.CharacterName)
		sceneActive := prepareTurnRelationshipNameInList(name, run.objectiveEntityNames)
		state := ""
		speechStyle := ""
		if sceneActive {
			// Existing character-state rows remain a read-only compatibility
			// surface until source-backed rebuild has materialized their
			// reversible fields. New writes no longer put reversible current
			// values in this legacy projection.
			state = prepareTurnSurfaceText(sanitizeLegacyReversibleMap(parseSurfacePayload(cs.StatusJSON)))
			speechPayload := parseSurfacePayload(cs.SpeechStyleJSON)
			manualPrinciples := store.CharacterManualVoicePrinciples(cs)
			if speechMap := mapFromAny(speechPayload); extractionStringFromAny(speechMap["contract_version"]) == voiceBehaviorProjectionContractVersion || speechMap["manual_overrides"] != nil || len(manualPrinciples) > 0 {
				// 3.9-D owns durable modeling. 3.9-E will own scoped,
				// privacy-aware delivery; the legacy character surface must not
				// become a parallel injection path for the typed projection.
				run.typedVoiceProjectionDeferred++
				// Explicit operator settings have no story-source revision. Use
				// the existing manual character surface and its budget; automatic
				// principles still use the scoped typed delivery owner.
				manual := map[string]any{}
				for key, value := range mapFromAny(speechMap["manual_overrides"]) {
					manual[key] = value
				}
				if len(manualPrinciples) > 0 {
					manual["principles"] = manualPrinciples
				}
				if len(manual) > 0 {
					speechStyle = "manual_override=" + prepareTurnSurfaceText(manual)
				}
			} else {
				speechStyle = prepareTurnSurfaceText(speechPayload)
			}
		}
		relationships, relationshipDropped := prepareTurnRelevantRelationshipSurface(cs.RelationshipsJSON, name, run.rawUserInput, run.currentSceneEntityNames, run.currentEntityNames)
		run.characterRelationshipIrrelevantDropped += relationshipDropped
		parts := []string{}
		if state != "" {
			parts = append(parts, "state="+state)
		}
		if speechStyle != "" {
			parts = append(parts, "speech_style="+speechStyle)
		}
		if relationships != "" {
			parts = append(parts, "relationships="+relationships)
		}
		detail := compactPrepareTurnLine(strings.Join(parts, "; "), 0)
		if name == "" && detail == "" {
			continue
		}
		directMentionRank := prepareTurnDirectEntityMentionRank(run.rawUserInput, name, currentEntityAliases)
		if !sceneActive && relationships == "" {
			run.characterIrrelevantDropped++
			continue
		}
		characterCandidates = append(characterCandidates, characterCandidate{
			state:             cs,
			name:              name,
			stateText:         state,
			relationships:     relationships,
			speechStyle:       speechStyle,
			detail:            detail,
			sceneActive:       sceneActive,
			directMentionRank: directMentionRank,
			supportOverlap:    prepareTurnRecallOverlapCount(run.relationshipQuery, name+" "+detail),
			sourceOrder:       sourceOrder,
		})
	}
	sort.SliceStable(characterCandidates, func(i, j int) bool {
		left, right := characterCandidates[i], characterCandidates[j]
		if left.directMentionRank != right.directMentionRank {
			return left.directMentionRank > right.directMentionRank
		}
		if left.supportOverlap != right.supportOverlap {
			return left.supportOverlap > right.supportOverlap
		}
		if left.state.TurnIndex != right.state.TurnIndex {
			return left.state.TurnIndex > right.state.TurnIndex
		}
		return left.sourceOrder < right.sourceOrder
	})
	for _, candidate := range characterCandidates {
		name := candidate.name
		state := candidate.stateText
		relationships := candidate.relationships
		speechStyle := candidate.speechStyle
		detail := candidate.detail
		charLine := fmt.Sprintf("- %s: %s", name, detail)
		run.charLines = append(run.charLines, charLine)
		objectiveParts := []string{}
		if state != "" {
			objectiveParts = append(objectiveParts, "state="+state)
		}
		if speechStyle != "" {
			objectiveParts = append(objectiveParts, "speech_style="+speechStyle)
		}
		if candidate.sceneActive {
			if objective := compactPrepareTurnLine(strings.Join(objectiveParts, "; "), 0); objective != "" {
				line := fmt.Sprintf("- %s: %s", name, objective)
				charObjectiveLines = append(charObjectiveLines, line)
				seedStart := len(run.out.PriorityFactSeeds)
				appendPrepareTurnPrioritySourceMetadata(&run.out, "character_objective", "character_states", "required", line,
					prepareTurnPriorityStoredOccurrence("character_states", candidate.state.ID, "objective"),
					prepareTurnPriorityStoredRowID(candidate.state.ID), candidate.state.TurnIndex, 0, false, "general", "", nil)
				prepareTurnAttachCharacterFieldContext(&run.out, seedStart, candidate.state, fieldCurrentReadings)
			}
		}
		if relationships != "" {
			line := fmt.Sprintf("- %s: relationships=%s", name, compactPrepareTurnLine(relationships, 0))
			run.charRelationshipLines = append(run.charRelationshipLines, line)
			seedStart := len(run.out.PriorityFactSeeds)
			appendPrepareTurnPrioritySourceMetadata(&run.out, "subjective_relationship", "character_states", "required", line,
				prepareTurnPriorityStoredOccurrence("character_states", candidate.state.ID, "relationship"),
				prepareTurnPriorityStoredRowID(candidate.state.ID), candidate.state.TurnIndex, 0, false, "perspective_scoped", name, []string{name})
			prepareTurnAttachCharacterFieldContext(&run.out, seedStart, candidate.state, fieldCurrentReadings)
		}
	}
	run.out.CharacterMemorySupport = buildPrepareTurnCharacterMemorySupport(
		extractionStringFromAny(run.characterMemoryReadContext["chat_session_id"]),
		run.charStates,
		run.entityScope,
		run.perspectiveContext,
		run.characterMemoryReadContext,
	)
	for _, raw := range outputFidelityLineageSlice(run.out.CharacterMemorySupport["eligible_items"]) {
		item := mapFromAny(raw)
		line := strings.TrimSpace(stringFromMap(item, "text"))
		switch stringFromMap(item, "class") {
		case "character_objective":
			charObjectiveLines = append(charObjectiveLines, line)
		case "subjective_relationship":
			run.charRelationshipLines = append(run.charRelationshipLines, line)
		default:
			continue
		}
		prepareTurnAppendCharacterMemorySource(&run.out, item)
	}
	if run.perspectiveInput != nil && run.perspectiveInput.BodyTracking != nil {
		bodyNames := make([]string, 0, len(run.perspectiveInput.BodyTracking.Config.Characters))
		for _, character := range run.perspectiveInput.BodyTracking.Config.Characters {
			bodyNames = append(bodyNames, character.CharacterName)
		}
		bodyScope := buildPrepareTurnRequestEntityScopeWithAliases(run.rawUserInput, run.recollectionContext.currentEntities, bodyNames, run.entityIdentityAliases, run.recollectionContext.currentAssistantContext, extractionStringFromAny(run.perspectiveContext["current_pov"]))
		prepareTurnAppendBodyTracking(&run.out, run.perspectiveInput.BodyTracking, bodyScope, run.perspectiveContext, run.fieldStoryClock)
	}
	run.out.CharacterText = makePrepareTurnSection("[Characters]", run.charLines)
	run.out.CharacterObjectiveText = makePrepareTurnSection("[Character Objective States]", charObjectiveLines)
	if run.interactionPublicCandidateText != "" {
		interactionSources := map[string]map[string]any{}
		if run.perspectiveInput != nil {
			for _, raw := range run.perspectiveInput.InteractionItems {
				item := mapFromAny(raw)
				interactionSources[strings.TrimSpace(stringFromMap(item, "line"))] = item
			}
		}
		for _, line := range prepareTurnDeliveryItems(run.interactionPublicCandidateText) {
			run.charRelationshipLines = append(run.charRelationshipLines, line)
			item := interactionSources[strings.TrimSpace(line)]
			sourceTable, visibility := "character_states", "source_scoped"
			var rowID any
			if id := stringFromMap(item, "unit_id"); id != "" {
				sourceTable, rowID = "precise_memory_units", id
				visibility = stringFromMap(item, "visibility")
			}
			seedStart := len(run.out.PriorityFactSeeds)
			appendPrepareTurnPrioritySourceMetadata(&run.out, "subjective_relationship", sourceTable, "required", line,
				stringFromMap(item, "source_ref"), rowID, intFromAny(item["source_turn"], 0), 0, false,
				visibility, stringFromMap(item, "perspective_owner"), stringsFromAny(item["allowed_viewers"]))
			for i := seedStart; i < len(run.out.PriorityFactSeeds); i++ {
				seed := &run.out.PriorityFactSeeds[i]
				seed.RenderedSourceTable = "character_states"
				seed.Fact = prepareTurnAttachWholeSourceContext([]prepareTurnPriorityMemoryFact{seed.Fact}, seed.Fact.SourcePath, seed.Fact.Text)[0]
				seed.Fact.TemporalContext = mapFromAny(item["temporal_context"])
			}
		}
		run.out.Counts["active_interaction_candidate_count"] = run.interactionCandidateCount
	}
	run.out.CharacterRelationshipText = makePrepareTurnSection("[Character Relationships]", run.charRelationshipLines)
}

// projectPending adds the open threads.
//

func (run *prepareTurnAssembly) projectPending(out *prepareTurnInjectionAssembly, selectionContext prepareTurnMemorySelectionContext) ([]string, int, int, int) {
	pendingLines := make([]string, 0, minInt(len(run.pendingThreads), run.recallLimit))
	pendingIrrelevantDropped := 0
	pendingPinnedActiveSelected := 0
	pendingSuppressedDropped := 0
	// Use the already configured Host conversation query set before candidate
	// scoring. Otherwise an implicit "continue" loses the named ongoing goal
	// before either ordinary selection or the optional specialist can see it.
	pendingQuery := strings.TrimSpace(run.goalQuery + "\n" + strings.Join(selectionContext.QuerySet, "\n"))
	for _, record := range run.common.ThreadRelations {
		pt := record.SourceRow.(store.PendingThread)
		if len(pendingLines) >= run.recallLimit {
			break
		}
		if pt.Suppressed {
			pendingSuppressedDropped++
			continue
		}
		rawDescription := strings.TrimSpace(pt.Description)
		desc := compactPrepareTurnLine(rawDescription, 0)
		status := strings.TrimSpace(pt.Status)
		if status != "" && desc != "" {
			desc = compactPrepareTurnLine("status="+status+"; "+desc, 0)
		}
		if desc != "" {
			pinnedActive := pt.Pinned && strings.EqualFold(status, "open")
			if !pinnedActive && !prepareTurnRequestFirstRelevant(run.rawSupportQuery, pendingQuery, desc) {
				pendingIrrelevantDropped++
				continue
			}
			line := "- " + desc
			pendingLines = append(pendingLines, line)
			importance := float64(pt.Priority)
			importancePresent := pt.Priority > 0
			if pt.Pinned || pt.UserCorrected {
				importance = 1
				importancePresent = true
			}
			seedStart := len(out.PriorityFactSeeds)
			appendPrepareTurnPrioritySourceMetadata(out, "unresolved_goal", "pending_threads", "required", line,
				prepareTurnPriorityStoredOccurrence("pending_threads", pt.ID, ""),
				prepareTurnPriorityStoredRowID(pt.ID), maxInt(pt.SourceTurn, maxInt(pt.CreatedTurn, pt.LastSeenTurn)), importance, importancePresent, "general", "", nil)
			// Keep the stored identity so the current-state reading owner can
			// attach progress and evidence without rewriting historical text.
			lifecycleKey := normalizeNarrativeLifecycleKey(stringFromMap(parseJSONMapShared(pt.HookMetadataJSON), "lifecycle_key"))
			for i := seedStart; i < len(out.PriorityFactSeeds); i++ {
				out.PriorityFactSeeds[i].Fact.LifecycleKey = lifecycleKey
				var clock map[string]any
				if run.perspectiveInput != nil {
					clock = run.perspectiveInput.StoryClock
				}
				prepareTurnAttachCommitmentRelation(&out.PriorityFactSeeds[i].Fact, record, clock)
			}
			if pinnedActive {
				pendingPinnedActiveSelected++
			}
		}
	}
	out.PendingThreadText = makePrepareTurnSection("[Pending Threads]", pendingLines)

	return pendingLines, pendingIrrelevantDropped, pendingPinnedActiveSelected, pendingSuppressedDropped
}

// addPendingThreads adds open threads.
func (run *prepareTurnAssembly) addPendingThreads() {
	run.beforePending = run.fragmentStart.capture(&run.out)

	run.pendingLines, run.pendingIrrelevantDropped, run.pendingPinnedActiveSelected, run.pendingSuppressedDropped = run.projectPending(&run.out, run.selectionContext)
}

// projectHierarchy adds the chapter, arc and saga summaries.
//

func (run *prepareTurnAssembly) projectHierarchy(out *prepareTurnInjectionAssembly, memorySelection prepareTurnMemoryLaneSelection) prepareTurnHierarchyEscalation {
	hierarchyEscalation := buildPrepareTurnHierarchyEscalation(run.resumePack, run.chatLogs, memorySelection, run.rawUserInput, run.profile)
	out.ChapterText = hierarchyEscalation.ChapterText
	out.ArcText = hierarchyEscalation.ArcText
	out.SagaText = hierarchyEscalation.SagaText
	if run.resumePack != nil && run.resumePack.Chapter != nil && strings.TrimSpace(out.ChapterText) != "" {
		for _, line := range prepareTurnDeliveryItems(out.ChapterText) {
			appendPrepareTurnPrioritySourceMetadata(out, "event_recent", "chapter_summaries", "auxiliary", line,
				prepareTurnPriorityStoredOccurrence("chapter_summaries", run.resumePack.Chapter.ID, ""),
				prepareTurnPriorityStoredRowID(run.resumePack.Chapter.ID), run.resumePack.Chapter.ToTurn, 0, false, "general", "", nil)
		}
	}
	if run.resumePack != nil && run.resumePack.Arc != nil && strings.TrimSpace(out.ArcText) != "" {
		for _, line := range prepareTurnDeliveryItems(out.ArcText) {
			appendPrepareTurnPrioritySourceMetadata(out, "event_recent", "arc_summaries", "auxiliary", line,
				prepareTurnPriorityStoredOccurrence("arc_summaries", run.resumePack.Arc.ID, ""),
				prepareTurnPriorityStoredRowID(run.resumePack.Arc.ID), run.resumePack.Arc.ToTurn, 0, false, "general", "", nil)
		}
	}
	if run.resumePack != nil && run.resumePack.Saga != nil && strings.TrimSpace(out.SagaText) != "" {
		for _, line := range prepareTurnDeliveryItems(out.SagaText) {
			appendPrepareTurnPrioritySourceMetadata(out, "event_recent", "saga_digests", "auxiliary", line,
				prepareTurnPriorityStoredOccurrence("saga_digests", run.resumePack.Saga.ID, ""),
				prepareTurnPriorityStoredRowID(run.resumePack.Saga.ID), run.resumePack.Saga.ToTurn, 0, false, "general", "", nil)
		}
	}
	return hierarchyEscalation
}

// addSummaries adds the summaries of episodes, chapters and arcs.
func (run *prepareTurnAssembly) addSummaries() {
	run.fragmentStart = prepareTurnFactFragmentStart(&run.out)
	run.episodeLines = make([]string, 0, minInt(len(run.episodeSums), run.recallLimit))
	for _, es := range run.episodeSums {
		if len(run.episodeLines) >= run.recallLimit {
			break
		}
		summary := compactPrepareTurnLine(es.SummaryText, 0)
		if summary == "" {
			summary = fmt.Sprintf("Episode %d-%d", es.FromTurn, es.ToTurn)
		}
		if anchors := episodeDenseAnchorPreview(es, summary, 0); anchors != "" {
			summary = compactPrepareTurnLine(summary+"; "+anchors, 0)
		}
		if !prepareTurnSupportRecallEligible(run.memoryQuery, summary) {
			run.episodeIrrelevantDropped++
			continue
		}
		line := fmt.Sprintf("- turns %d-%d: %s", es.FromTurn, es.ToTurn, summary)
		run.episodeLines = append(run.episodeLines, line)
		appendPrepareTurnPrioritySourceMetadata(&run.out, "event_recent", "episode_summaries", "auxiliary", line,
			prepareTurnPriorityStoredOccurrence("episode_summaries", es.ID, ""),
			prepareTurnPriorityStoredRowID(es.ID), es.ToTurn, 0, false, "general", "", nil)
	}
	run.out.EpisodeText = makePrepareTurnSection("[Episode Summaries]", run.episodeLines)
	run.beforeHierarchy = run.fragmentStart.capture(&run.out)

	run.hierarchyEscalation = run.projectHierarchy(&run.out, run.memorySelection)
}

// addRecollections adds what single characters remember, and the latest quotations.
func (run *prepareTurnAssembly) addRecollections() {
	run.fragmentStart = prepareTurnFactFragmentStart(&run.out)
	run.out.PersonaText = buildPersonaRecollectionText(run.personaEntries, run.maxChars)
	run.out.CharacterPrivateText = buildCharacterPrivateRecollectionText(run.characterPrivateMemories, run.maxChars)
	// A recollection's source scene can be dated by an already loaded exact
	// session/turn source. Never borrow another session's same-numbered turn,
	// the current clock, or an unrelated event date from that source summary.
	type recollectionTimeSource struct {
		session string
		turn    int
	}
	recollectionTimes := map[recollectionTimeSource]map[string]any{}
	for _, entry := range run.characterPrivateMemories {
		recollectionTimes[recollectionTimeSource{entry.SourceChatSessionID, entry.SourceTurn}] = nil
	}
	for _, memory := range run.input.Memories {
		key := recollectionTimeSource{memory.ChatSessionID, memory.TurnIndex}
		if _, needed := recollectionTimes[key]; !needed {
			continue
		}
		observed := mapFromAny(mapFromAny(parseJSONMapShared(memory.SummaryJSON)["temporal_context"])["observed_at"])
		if len(observed) > 0 {
			recollectionTimes[key] = map[string]any{"observed_at": observed}
		}
	}
	for _, entry := range run.personaEntries {
		line := personaRecollectionEntryLine(entry, run.maxChars)
		if line == "" {
			continue
		}
		seedStart := len(run.out.PriorityFactSeeds)
		appendPrepareTurnPrioritySourceMetadata(&run.out, "subjective_relationship", "persona_memory_entries", "auxiliary", line,
			prepareTurnPriorityStoredOccurrence("persona_memory_entries", entry.ID, ""),
			prepareTurnPriorityStoredRowID(entry.ID), entry.SourceTurn, entry.Importance10, entry.Importance10 > 0, "protagonist_private", "protagonist", []string{"protagonist"})
		// Retain the existing protected-hint policy; its raw evidence is not an
		// additional public reading surface. Ordinary recollections keep context.
		if !personaRecollectionSecretGuardActive([]store.PersonaMemoryEntry{entry}) {
			prepareTurnAttachRecollectionContext(&run.out, seedStart, entry.MemoryText, entry.EvidenceExcerpt)
		}
	}
	for _, entry := range run.characterPrivateMemories {
		line := characterPrivateRecollectionEntryLine(entry, run.maxChars)
		if line == "" {
			continue
		}
		owner := prepareTurnMemoryOwnerLabel(entry.OwnerEntityKey, entry.OwnerEntityName)
		visibility := strings.TrimSpace(entry.OwnerVisibility)
		if visibility == "" {
			visibility = "owner_private"
		}
		seedStart := len(run.out.PriorityFactSeeds)
		appendPrepareTurnPrioritySourceMetadata(&run.out, "subjective_relationship", "protagonist_entity_memories", "required", line,
			prepareTurnPriorityStoredOccurrence("protagonist_entity_memories", entry.ID, ""),
			prepareTurnPriorityStoredRowID(entry.ID), entry.SourceTurn, entry.Importance10, entry.Importance10 > 0, visibility, owner, []string{owner})
		for i := seedStart; i < len(run.out.PriorityFactSeeds); i++ {
			run.out.PriorityFactSeeds[i].Fact.TemporalContext = recollectionTimes[recollectionTimeSource{entry.SourceChatSessionID, entry.SourceTurn}]
		}
	}

	if latest := latestPrepareTurnEvidence(run.evidence); latest != nil {
		run.out.LatestDirectEvidenceText = fmt.Sprintf("- [source turn %d] %s", latest.TurnAnchor, compactPrepareTurnLine(latest.EvidenceText, 0))
	}
	run.out.RecentRawTurnText = recentPrepareTurnRawTurn(run.chatLogs)
	run.out.ScopedVerbatimSupport = archivebridge.BuildScopedVerbatimSupport(run.evidence)
	run.out.ScopedVerbatimText = run.out.ScopedVerbatimSupport.Text
}

// projectCanon adds the current states of characters, relationships and the world.
//

func (run *prepareTurnAssembly) projectCanon(out *prepareTurnInjectionAssembly, selectedWorldRuleSignatures map[string]bool) ([]string, []string, int, int, int, int, map[string]int) {
	canonLines := make([]string, 0, minInt(len(run.canonicalLayers), run.recallLimit))
	canonEventLines := []string{}
	canonCharacterLines := []string{}
	canonRelationshipLines := []string{}
	canonWorldLines := []string{}
	canonFiltered := 0
	canonIrrelevant := 0
	canonRelationshipIrrelevant := 0
	canonCharacterRosterOnlyDropped := 0
	canonTypeCounts := map[string]int{}
	canonicalObservedTurn := func(layer store.CanonicalStateLayer) int {
		return maxInt(layer.TurnIndex, maxInt(layer.SourceTurn, layer.LastVerifiedTurn))
	}
	latestObservedStateTurn := map[string]int{}
	for _, layer := range run.canonicalLayers {
		if !canonicalLayerEligibleForCurrentTruth(layer) {
			continue
		}
		layerType := strings.TrimSpace(layer.LayerType)
		if layerType != "scene_state" && layerType != "world_state" {
			continue
		}
		latestObservedStateTurn[layerType] = maxInt(latestObservedStateTurn[layerType], canonicalObservedTurn(layer))
	}
	stateLayerLabel := func(layerType string, layer store.CanonicalStateLayer) string {
		observedTurn := canonicalObservedTurn(layer)
		if observedTurn <= 0 {
			return layerType
		}
		status := "historical"
		if observedTurn == latestObservedStateTurn[layerType] {
			status = "latest_observed"
		}
		return fmt.Sprintf("%s [%s turn=%d]", layerType, status, observedTurn)
	}
	for _, cl := range run.canonicalLayers {
		if len(canonLines) >= run.recallLimit {
			break
		}
		if !canonicalLayerEligibleForCurrentTruth(cl) {
			canonFiltered++
			continue
		}
		content := run.preparation.surface(cl.Content)
		if content == "" {
			continue
		}
		layer := strings.TrimSpace(cl.LayerType)
		if layer == "" {
			layer = "state"
		}
		if layer == "relationship_state" {
			filtered, dropped := prepareTurnRelevantCanonicalRelationshipSurface(cl.Content, run.rawUserInput, run.currentSceneEntityNames, run.currentEntityNames)
			canonRelationshipIrrelevant += dropped
			if filtered == "" {
				canonIrrelevant++
				continue
			}
			line := fmt.Sprintf("- %s: %s", layer, filtered)
			canonLines = append(canonLines, line)
			canonRelationshipLines = append(canonRelationshipLines, line)
			appendPrepareTurnPrioritySourceMetadata(out, "subjective_relationship", "canonical_state_layers", "required", line,
				prepareTurnPriorityStoredOccurrence("canonical_state_layers", cl.ID, "relationship"),
				prepareTurnPriorityStoredRowID(cl.ID), canonicalObservedTurn(cl), cl.Confidence, cl.Confidence > 0, "source_scoped", "", nil)
			canonTypeCounts[layer]++
			continue
		}
		selectedLayer := false
		switch layer {
		case "entity_state":
			if cl.TurnIndex > 0 && run.recollectionContext.latestAssistantTurn > 0 && cl.TurnIndex < run.recollectionContext.latestAssistantTurn {
				canonIrrelevant++
				continue
			}
			entity := run.preparation.sourceMap(cl.Content)
			if len(entity) == 0 {
				canonIrrelevant++
				continue
			}
			appendCanonicalSubset := func(target *[]string, lane, rawQuery, fallbackQuery string, subset map[string]any) {
				if len(subset) == 0 {
					return
				}
				encoded, _ := json.Marshal(subset)
				text := compactPrepareTurnLine(string(encoded), 0)
				if text == "" || !prepareTurnRequestFirstRelevant(rawQuery, fallbackQuery, text) {
					return
				}
				line := "- entity_state: " + text
				*target = append(*target, line)
				canonLines = append(canonLines, line)
				appendPrepareTurnPrioritySourceMetadata(out, lane, "canonical_state_layers", "required", line,
					prepareTurnPriorityStoredOccurrence("canonical_state_layers", cl.ID, "entity"),
					prepareTurnPriorityStoredRowID(cl.ID), canonicalObservedTurn(cl), cl.Confidence, cl.Confidence > 0, "general", "", nil)
				selectedLayer = true
			}
			if value, ok := entity["events"]; ok {
				appendCanonicalSubset(&canonEventLines, "event_recent", run.memoryQuery, "", map[string]any{"events": value})
			}
			if characters, ok := entity["characters"]; ok {
				if filtered, ok := prepareTurnCanonicalCharactersForScene(characters, run.objectiveEntityNames); ok {
					appendCanonicalSubset(&canonCharacterLines, "character_objective", run.objectiveQuery, "", map[string]any{"characters": filtered})
				} else {
					canonCharacterRosterOnlyDropped++
				}
			}
			worldSubset := map[string]any{}
			for _, key := range []string{"background", "items"} {
				if value, ok := entity[key]; ok {
					worldSubset[key] = value
				}
			}
			appendCanonicalSubset(&canonWorldLines, "world_state", run.rawSupportQuery, run.worldQuery, worldSubset)
		case "scene_state":
			if cl.TurnIndex > 0 && run.recollectionContext.latestAssistantTurn > 0 && cl.TurnIndex < run.recollectionContext.latestAssistantTurn {
				canonIrrelevant++
				continue
			}
			content = prepareTurnSceneStateWithoutUnresolvedThreads(cl.Content)
			if content == "" {
				canonIrrelevant++
				continue
			}
			if prepareTurnRequestFirstRelevant(run.rawSupportQuery, run.worldQuery, content) {
				line := fmt.Sprintf("- %s: %s", stateLayerLabel(layer, cl), content)
				canonLines = append(canonLines, line)
				canonWorldLines = append(canonWorldLines, line)
				appendPrepareTurnPrioritySourceMetadata(out, "world_state", "canonical_state_layers", "required", line,
					prepareTurnPriorityStoredOccurrence("canonical_state_layers", cl.ID, layer),
					prepareTurnPriorityStoredRowID(cl.ID), canonicalObservedTurn(cl), cl.Confidence, cl.Confidence > 0, "general", "", nil)
				selectedLayer = true
			}
		case "unresolved_threads":
			canonIrrelevant++
			continue
		case "world_state":
			if state := maps.Clone(mapFromAny(run.preparation.payload(cl.Content))); len(state) > 0 {
				if rawRules, ok := state["rules"]; ok {
					keptRules := make([]any, 0, len(sliceFromAny(rawRules)))
					for _, rawRule := range sliceFromAny(rawRules) {
						signature := run.worldStateRuleSignature(cl.ChatSessionID, rawRule)
						if signature != "" && selectedWorldRuleSignatures[signature] {
							continue
						}
						keptRules = append(keptRules, rawRule)
					}
					if len(keptRules) == 0 {
						delete(state, "rules")
					} else {
						state["rules"] = keptRules
					}
				}
				hasStateContent := false
				for key, value := range state {
					switch key {
					case "version", "confidence", "verification":
						continue
					}
					if hasMeaningfulPayload(value) {
						hasStateContent = true
						break
					}
				}
				if hasStateContent {
					content = prepareTurnSurfaceText(state)
				} else {
					content = ""
				}
			}
			if prepareTurnRequestFirstRelevant(run.rawSupportQuery, run.worldQuery, content) {
				line := fmt.Sprintf("- %s: %s", stateLayerLabel(layer, cl), content)
				canonLines = append(canonLines, line)
				canonWorldLines = append(canonWorldLines, line)
				appendPrepareTurnPrioritySourceMetadata(out, "world_state", "canonical_state_layers", "required", line,
					prepareTurnPriorityStoredOccurrence("canonical_state_layers", cl.ID, layer),
					prepareTurnPriorityStoredRowID(cl.ID), canonicalObservedTurn(cl), cl.Confidence, cl.Confidence > 0, "general", "", nil)
				selectedLayer = true
			}
		default:
			// Canonical current-state layers are already truth-filtered. One exact
			// request/scene term is sufficient here; the stricter historical-memory
			// threshold would discard concise location/state facts.
			if prepareTurnDistinctiveRecallOverlapCount(prepareTurnDistinctiveRecallTerms(strings.TrimSpace(run.rawSupportQuery+"\n"+run.worldQuery)), content) > 0 {
				line := fmt.Sprintf("- %s: %s", layer, content)
				canonLines = append(canonLines, line)
				canonWorldLines = append(canonWorldLines, line)
				appendPrepareTurnPrioritySourceMetadata(out, "world_state", "canonical_state_layers", "required", line,
					prepareTurnPriorityStoredOccurrence("canonical_state_layers", cl.ID, layer),
					prepareTurnPriorityStoredRowID(cl.ID), canonicalObservedTurn(cl), cl.Confidence, cl.Confidence > 0, "general", "", nil)
				selectedLayer = true
			}
		}
		if !selectedLayer {
			canonIrrelevant++
			continue
		}
		canonTypeCounts[layer]++
	}
	out.CanonText = makePrepareTurnSection("[Canonical State]", canonLines)
	out.CanonEventText = makePrepareTurnSection("[Canonical Events]", canonEventLines)
	out.CanonCharacterText = makePrepareTurnSection("[Canonical Character States]", canonCharacterLines)
	out.CanonRelationshipText = makePrepareTurnSection("[Canonical Relationships]", canonRelationshipLines)
	out.CanonWorldText = makePrepareTurnSection("[Canonical World States]", canonWorldLines)
	return canonLines, canonRelationshipLines, canonFiltered, canonIrrelevant, canonRelationshipIrrelevant, canonCharacterRosterOnlyDropped, canonTypeCounts
}

// addCurrentStates adds the current states and the story clock.
func (run *prepareTurnAssembly) addCurrentStates() {
	run.beforeCanon = run.fragmentStart.capture(&run.out)

	run.canonLines, run.canonRelationshipLines, run.canonFiltered, run.canonIrrelevant, run.canonRelationshipIrrelevant, run.canonCharacterRosterOnlyDropped, run.canonTypeCounts = run.projectCanon(&run.out, run.selectedWorldRuleSignatures)
	subjectiveRelationshipActive := false
	for _, text := range []string{
		run.out.CharacterPrivateText,
		run.out.CharacterRelationshipText,
		run.out.PersonaText,
		run.out.CanonRelationshipText,
		run.out.KGText,
	} {
		if strings.TrimSpace(text) != "" {
			subjectiveRelationshipActive = true
			break
		}
	}
	run.out.Counts["subjective_relationship_lane_active"] = subjectiveRelationshipActive
	if subjectiveRelationshipActive {
		run.out.Counts["subjective_relationship_lane_reason"] = "request_or_current_scene_evidence_selected"
	} else {
		run.out.Counts["subjective_relationship_lane_reason"] = "no_request_or_current_scene_evidence_selected"
	}

	prepareTurnAttachLastConfirmedClock(&run.out, run.fieldStoryClock)
}

// currentStatePlan is the plan for showing current states under one alias map.
// It depends on the states, the clock and the aliases, and is built once per map.
//

func (run *prepareTurnAssembly) currentStatePlan(aliases map[string]any) *prepareTurnCurrentStatePlan {
	run.currentStatePlansMu.Lock()
	defer run.currentStatePlansMu.Unlock()
	for _, plan := range run.currentStatePlans {
		if reflect.ValueOf(plan.aliases).UnsafePointer() == reflect.ValueOf(aliases).UnsafePointer() {
			return plan
		}
	}
	plan := newPrepareTurnCurrentStatePlan(run.narrativeCurrentValues, aliases, run.fieldStoryClock)
	run.currentStatePlans = append(run.currentStatePlans, plan)
	return plan
}

// prepareSourceContext lets a later step add what is known about the chosen rows'
// sources: when they happened and whether they still hold.
func (run *prepareTurnAssembly) prepareSourceContext() {
	// Lifecycle readings depend only on the states and the clock.
	var temporalParts prepareTurnTemporalParts
	var lifecycleReadingsOnce sync.Once
	var lifecycleReadings map[string][]*prepareTurnMemoryPart
	// So do the closed threads and the superseded memories.
	var closedThreadsOnce sync.Once
	var closedThreads *prepareTurnClosedThreadSet
	var supersessionsOnce sync.Once
	var supersessions map[int64][]prepareTurnSupersession
	run.out.attachSourceContext = func(target *prepareTurnInjectionAssembly) {
		lifecycleReadingsOnce.Do(func() {
			lifecycleReadings = prepareTurnLifecycleReadings(run.narrativeCurrentValues, run.fieldStoryClock)
		})
		prepareTurnAttachLifecycleReadings(target, lifecycleReadings)
		closedThreadsOnce.Do(func() { closedThreads = prepareTurnClosedThreads(run.input.ResolvedThreads) })
		prepareTurnAttachResolvedThreadContext(target, closedThreads)
		supersessionsOnce.Do(func() { supersessions = prepareTurnSupersessions(run.input.Memories) })
		prepareTurnAttachSupersededMemoryContext(target, supersessions)
		prepareTurnAttachCurrentStatePlan(target, run.currentStatePlan(target.PriorityEntityAliases))
		prepareTurnAttachTemporalContextWith(target, run.fieldStoryClock, &temporalParts)
		prepareTurnCarryKnowledgeBoundaries(target, run.input)
	}
}

// prepareSupplement lets a later step search again with other queries.
func (run *prepareTurnAssembly) prepareSupplement() {
	// This template contains immutable request sources, not a previous query's
	// selected candidate pool. Each question receives its own score/lineage maps.
	template := run.out
	template.Counts = clonePrepareTurnProjectionCounts(run.out.Counts)
	template.PriorityFactSeeds, template.PrioritySourceMetadata = nil, nil
	run.out.supplementProjection = func(shadow map[string]any, selection prepareTurnMemorySelectionContext) prepareTurnInjectionAssembly {
		projected := template
		projected.Counts = clonePrepareTurnProjectionCounts(template.Counts)
		queries := prepareTurnProjectionQuerySet(selection, run.priorityMemoryQuery)
		selected, _, _, _, hydrated := run.projectMemory(&projected, shadow, queries)
		run.beforeWorld.appendTo(&projected)
		_, _, signatures, _, _ := run.projectWorld(&projected, hydrated)
		run.beforePending.appendTo(&projected)
		run.projectPending(&projected, selection)
		run.beforeHierarchy.appendTo(&projected)
		run.projectHierarchy(&projected, selected)
		run.beforeCanon.appendTo(&projected)
		run.projectCanon(&projected, signatures)
		projected.attachSourceContext(&projected)
		if selection.PriorityEnabled {
			prepareTurnResolvePrioritySourcePool(&projected, run.priorityMemoryQuery, queries, selection.CurrentTurn, selection.SemanticFacts)
		}
		return projected
	}
}

// setDeliveryBudget settles the budgets and queries of the selection.
func (run *prepareTurnAssembly) setDeliveryBudget() {
	run.deliveryBudgetContext = run.selectionContext
	run.deliveryBudgetContext.BudgetMode, run.deliveryBudgetContext.Budgets = run.input.BudgetMode, run.input.Budgets
	run.deliveryBudgetContext.Query, run.deliveryBudgetContext.QuerySource = run.priorityMemoryQuery, run.priorityMemoryQuerySource
	run.deliveryBudgetContext.QuerySet = run.priorityMemoryQuerySet
	run.out.attachSourceContext(&run.out)
}

// releaseSources lets go of everything that was only needed to choose and write
// the text.
func (out *prepareTurnInjectionAssembly) releaseSources() {
	out.preparation, out.supplementProjection, out.attachSourceContext = nil, nil, nil
	out.priorityCandidates, out.priorityTurnSummaries = nil, nil
	out.prioritySuperseded, out.priorityIdentityMetadata = nil, nil
	out.authoritySelectionScores, out.protectedFactKeys = nil, nil
	out.PriorityFactSeeds, out.PrioritySourceMetadata = nil, nil
}

// finish hands over the output and forgets it: the functions kept with the
// output hold on to run.
func (run *prepareTurnAssembly) finish() prepareTurnInjectionAssembly {
	out := run.out
	run.out = prepareTurnInjectionAssembly{}
	return out
}

// deliver chooses what fits and joins the sections.
func (run *prepareTurnAssembly) deliver() {
	if !run.deliveryBudgetContext.PriorityEnabled {
		prepareTurnCarryLegacyKnowledgeSections(&run.out)
	}
	run.out.MemoryDeliveryPlan = buildPrepareTurnMemoryDeliveryPlan(&run.out, run.maxChars, run.deliveryBudgetContext)
	run.out.MemoryDeliveryLineage = finalizePrepareTurnMemoryDeliveryLineage(run.out.MemoryDeliveryLineage, run.out.MemoryDeliveryPlan)
	run.out.CharacterMemorySupport = finalizePrepareTurnCharacterMemorySupport(run.out.CharacterMemorySupport, run.out.MemoryDeliveryPlan)

	addPrepareTurnBlock(&run.out, "memory", "store.memories", run.out.MemoryText, len(run.memoryLines), run.maxChars)
	addPrepareTurnBlock(&run.out, "kg", "store.kg_triples", run.out.KGText, len(run.kgLines), run.maxChars)
	addPrepareTurnBlock(&run.out, "direct_evidence", "store.direct_evidence_records", run.out.DirectEvidenceText, len(run.directEvidenceLines), run.maxChars)
	addPrepareTurnBlock(&run.out, "fallback", "store.chat_logs", run.out.FallbackText, len(run.fallbackLines), run.maxChars)
	addPrepareTurnBlock(&run.out, "episode", "store.episode_summaries", run.out.EpisodeText, len(run.episodeLines), run.maxChars)
	addPrepareTurnBlock(&run.out, "chapter", "store.chapter_summaries", run.out.ChapterText, boolToInt(strings.TrimSpace(run.out.ChapterText) != ""), run.maxChars)
	addPrepareTurnBlock(&run.out, "arc", "store.arc_summaries", run.out.ArcText, boolToInt(strings.TrimSpace(run.out.ArcText) != ""), run.maxChars)
	addPrepareTurnBlock(&run.out, "saga", "store.saga_digests", run.out.SagaText, boolToInt(strings.TrimSpace(run.out.SagaText) != ""), run.maxChars)
	addPrepareTurnBlock(&run.out, "storyline", "store.storylines", run.out.StorylineText, len(run.storylineLines), run.maxChars)
	addPrepareTurnBlock(&run.out, "world_rules", "store.world_rules", run.out.WorldRulesText, len(run.worldRuleLines), run.maxChars)
	addPrepareTurnBlock(&run.out, "character", "store.character_states", run.out.CharacterText, len(run.charLines), run.maxChars)
	addPrepareTurnBlock(&run.out, "pending_thread", "store.pending_threads", run.out.PendingThreadText, len(run.pendingLines), run.maxChars)
	addPrepareTurnBlock(&run.out, "canonical_state_layer", "store.canonical_state_layers", run.out.CanonText, len(run.canonLines), run.maxChars)
	addPrepareTurnBlock(&run.out, "persona_recollection", "store.persona_memory_entries", run.out.PersonaText, len(run.personaEntries), run.maxChars)
	addPrepareTurnBlock(&run.out, "character_private_recollection", "store.protagonist_entity_memories", run.out.CharacterPrivateText, len(run.characterPrivateMemories), run.maxChars)
	addPrepareTurnBlock(&run.out, "continuity_correction", "store.status_current_values", run.out.ContinuityCorrectionText, intFromAny(mapFromAny(run.out.Counts["continuity_correction"])["selected_count"], 0), run.maxChars)

	parts := make([]string, 0, len(run.out.Blocks))
	for _, block := range run.out.Blocks {
		if strings.TrimSpace(block.Text) != "" {
			parts = append(parts, block.Text)
		}
	}
	// This assembled text remains a diagnostic/legacy fallback. The actual host
	// adapter uses MemoryDeliveryPlan.final_text whenever the plan is present,
	// so only the Go-owned category plan decides final transmitted quantity.
	run.out.Text = strings.Join(parts, "\n")
	if len([]rune(run.out.Text)) > run.maxChars {
		run.out.Text = truncateRunes(run.out.Text, run.maxChars)
		run.out.Truncated = true
		run.out.Trimmed = append(run.out.Trimmed, map[string]any{
			"label":  "overall",
			"reason": "diagnostic_fallback_max_injection_chars",
			"budget": run.maxChars,
		})
	}
}

// countResults counts what was found, chosen and left out.
func (run *prepareTurnAssembly) countResults() {
	run.out.Counts["memory_bound"] = len(run.memoryLines)
	run.out.Counts["memory_count"] = len(run.memoryLines)
	run.out.Counts["top_k_memory_target"] = run.topK
	run.out.Counts["support_candidate_limit"] = run.recallLimit
	run.out.Counts["support_candidate_limit_source"] = "processing_safety_bound_independent_of_top_k_and_final_delivery"
	run.out.Counts["top_k_definition"] = "vector_memory_search_limit_only"
	run.out.Counts["priority_memory_max_items"] = run.deliveryBudgetContext.MaxItems
	run.out.Counts["priority_memory_enabled"] = run.deliveryBudgetContext.PriorityEnabled
	run.out.Counts["recent_memory_bound"] = len(run.memorySelection.Recent)
	run.out.Counts["vector_memory_bound"] = len(run.memorySelection.VectorRelevant)
	run.out.Counts["relevant_memory_bound"] = len(run.memorySelection.Relevant)
	run.out.Counts["deep_memory_bound"] = len(run.memorySelection.Deep)
	run.out.Counts["memory_recall_lane_policy"] = run.memorySelection.Trace
	mergePrepareTurnMemoryLaneCounters(run.out.Counts, run.memorySelection, strings.TrimSpace(run.out.MemoryText) != "")
	mergePrepareTurnVectorArtifactCounters(run.out.Counts, run.artifactHydration, strings.TrimSpace(run.out.DirectEvidenceText) != "", len(run.directEvidenceLines), len(run.worldRuleLines))
	run.out.Counts["retrieval_methods"] = map[string]any{
		"exact_phrase": map[string]any{
			"status":          "ready",
			"candidate_count": intFromAny(run.memorySelection.Trace["exact_phrase_candidate_count"], 0),
			"selected_count":  intFromAny(run.memorySelection.Trace["exact_phrase_selected_count"], 0),
		},
		"lexical": map[string]any{
			"status":          "ready",
			"candidate_count": intFromAny(run.memorySelection.Trace["lexical_candidate_count"], 0),
			"selected_count":  intFromAny(run.memorySelection.Trace["lexical_selected_count"], 0),
		},
		"vector": prepareTurnVectorRetrievalMethodStatus(run.vectorShadow, len(run.memorySelection.VectorRelevant)),
		"relationship": map[string]any{
			"status":           "ready",
			"source_row_count": len(run.kgTriples) + len(run.charStates) + len(run.canonicalLayers),
			"selected_count":   len(run.kgLines) + len(run.charRelationshipLines) + len(run.canonRelationshipLines),
		},
		"unresolved_thread": map[string]any{
			"status":          "ready",
			"candidate_count": len(run.pendingThreads),
			"selected_count":  len(run.pendingLines),
		},
	}
	run.out.Counts["language_aware_injection"] = run.out.LanguageInjectionTrace
	if memoryTrace := mapFromAny(run.out.LanguageInjectionTrace["memory_language_trace"]); len(memoryTrace) > 0 {
		run.out.Counts["memory_summary_language_match"] = intFromAny(memoryTrace["memory_summary_language_match"], 0)
		run.out.Counts["memory_summary_language_mismatch"] = intFromAny(memoryTrace["memory_summary_language_mismatch"], 0)
		run.out.Counts["raw_evidence_attached_count"] = intFromAny(memoryTrace["raw_evidence_attached_count"], 0)
	}
	run.out.Counts["kg_bound"] = len(run.kgLines)
	run.out.Counts["kg_closed_or_not_yet_valid_dropped"] = run.kgClosedDropped
	run.out.Counts["kg_irrelevant_dropped"] = run.kgIrrelevantDropped
	run.out.Counts["kg_single_endpoint_only_dropped"] = run.kgSingleEndpointDropped
	run.out.Counts["storyline_irrelevant_dropped"] = run.storylineIrrelevantDropped
	run.out.Counts["world_rule_irrelevant_dropped"] = run.worldRuleIrrelevantDropped
	run.out.Counts["world_rule_persistent_selected"] = run.worldRulePersistentSelected
	run.out.Counts["character_state_irrelevant_dropped"] = run.characterIrrelevantDropped
	run.out.Counts["character_state_candidate_capped"] = 0
	run.out.Counts["character_state_count_cap"] = nil
	run.out.Counts["character_state_relevance_before_cap"] = true
	run.out.Counts["character_state_current_input_priority"] = true
	run.out.Counts["character_state_reviewed_identity_alias_priority"] = true
	run.out.Counts["character_relationship_irrelevant_dropped"] = run.characterRelationshipIrrelevantDropped
	run.out.Counts["typed_voice_projection_deferred_to_3_9_e"] = run.typedVoiceProjectionDeferred
	run.out.Counts["character_memory_delivery"] = run.out.CharacterMemorySupport
	run.out.Counts["pending_thread_irrelevant_dropped"] = run.pendingIrrelevantDropped
	run.out.Counts["pending_thread_pinned_active_selected"] = run.pendingPinnedActiveSelected
	run.out.Counts["pending_thread_suppressed_dropped"] = run.pendingSuppressedDropped
	run.out.Counts["episode_irrelevant_dropped"] = run.episodeIrrelevantDropped
	run.out.Counts["direct_evidence_bound"] = len(run.directEvidenceLines)

	run.out.Counts["fallback_bound"] = len(run.fallbackLines)
	run.out.Counts["fallback_count"] = len(run.fallbackLines)
	run.out.Counts["episode_bound"] = len(run.episodeLines)
	run.out.Counts["episode_delivered"] = strings.TrimSpace(run.out.EpisodeText) != ""
	run.out.Counts["chapter_delivered"] = strings.TrimSpace(run.out.ChapterText) != ""
	run.out.Counts["arc_delivered"] = strings.TrimSpace(run.out.ArcText) != ""
	run.out.Counts["saga_delivered"] = strings.TrimSpace(run.out.SagaText) != ""
	run.out.Counts["chapter_chars"] = len([]rune(strings.TrimSpace(run.out.ChapterText)))
	run.out.Counts["arc_chars"] = len([]rune(strings.TrimSpace(run.out.ArcText)))
	run.out.Counts["saga_chars"] = len([]rune(strings.TrimSpace(run.out.SagaText)))
	run.out.Counts["hierarchy_escalation"] = run.hierarchyEscalation.Trace
	run.out.Counts["persona_recollection_bound"] = len(run.personaEntries)
	run.out.Counts["persona_recollection_support_only"] = len(run.personaEntries) > 0
	run.out.Counts["character_private_recollection_bound"] = len(run.characterPrivateMemories)
	run.out.Counts["character_private_recollection_private_lane"] = len(run.characterPrivateMemories) > 0
	run.out.Counts["subjective_recollection_count_cap"] = nil
	run.out.Counts["subjective_recollection_final_boundary"] = "semantic_scope_relevance_privacy_then_subjective_relationship_char_budget"
	run.out.Counts["scoped_verbatim_support_count"] = run.out.ScopedVerbatimSupport.Count
	run.out.Counts["verbatim_support_active"] = run.out.ScopedVerbatimSupport.Active
	run.out.Counts["canonical_state_layers_filtered_count"] = run.canonFiltered
	run.out.Counts["canonical_state_layers_irrelevant_count"] = run.canonIrrelevant
	run.out.Counts["canonical_relationship_irrelevant_dropped"] = run.canonRelationshipIrrelevant
	run.out.Counts["canonical_state_relationship_layers_count"] = run.canonTypeCounts["relationship_state"]
	run.out.Counts["canonical_state_world_layers_count"] = run.canonTypeCounts["world_state"]
	run.out.Counts["canonical_state_scene_layers_count"] = run.canonTypeCounts["scene_state"]
	run.out.Counts["canonical_state_entity_layers_count"] = run.canonTypeCounts["entity_state"]
	run.out.Counts["canonical_character_roster_only_dropped"] = run.canonCharacterRosterOnlyDropped
	run.out.Counts["storyline_collapsed_count"] = maxInt(len(run.storylines)-len(run.storylinesForInjection), 0)
	run.out.Counts["world_rule_collapsed_count"] = maxInt(len(run.worldRules)-len(run.worldRulesForInjection), 0)
	run.out.Counts["block_count"] = len(run.out.Blocks)
	run.out.Counts["total_chars"] = len([]rune(run.out.Text))
	fallbackReason := "raw_chat_fallback_removed_use_input_context"
	if len(run.actualMemoryLines)+len(run.protectedMemoryLines) > 0 {
		fallbackReason = "memory_sufficient"
	}
	run.out.BudgetDecisions = map[string]any{
		"policy_version":                              "rmg07.prepare_turn.bundle.v1",
		"max_injection_chars":                         run.maxChars,
		"final_budget_owner":                          extractionFirstNonEmpty(extractionStringFromAny(run.out.MemoryDeliveryPlan["final_budget_owner"]), "go_memory_delivery_plan"),
		"memory_delivery_plan":                        run.out.MemoryDeliveryPlan,
		"fallback_chat_log_included":                  strings.TrimSpace(run.out.FallbackText) != "",
		"fallback_reason":                             fallbackReason,
		"verbatim_support_active":                     run.out.ScopedVerbatimSupport.Active,
		"verbatim_support_policy_version":             run.out.ScopedVerbatimSupport.PolicyVersion,
		"section_count":                               len(run.out.Blocks),
		"trimmed_count":                               len(run.out.Trimmed),
		"status_vocabulary":                           []string{"off", "skeleton", "partial", "ready", "degraded"},
		"canonical_state_hard_floor_enabled":          true,
		"persona_recollection_support_only":           len(run.personaEntries) > 0,
		"persona_recollection_priority":               "below_current_user_input_direct_evidence_and_canonical_state",
		"character_private_recollection_private_lane": len(run.characterPrivateMemories) > 0,
		"character_private_recollection_visibility":   "owner_private_not_player_visible_by_default",
		"hierarchy_escalation":                        run.hierarchyEscalation.Trace,
		"hierarchy_priority":                          "support_only_below_current_user_direct_evidence_and_canonical_state",
		"t1a_enforced_ready":                          true,
		"t1a_transition":                              "policy_only_to_enforced_shadow",
	}
	var documents []map[string]any
	if run.input.Documents != nil {
		documents = run.input.Documents()
	}
	bd := buildBudgetDecisions(documents, run.maxChars, run.recallLimit)
	for k, v := range bd {
		run.out.BudgetDecisions[k] = v
	}
	run.out.Counts["relationship_first_budget"] = map[string]any{
		"version":          "p80a.v1",
		"status":           "shadow_only",
		"structure":        "relationship_first",
		"long_tier_cap":    2400,
		"ultra_tier_cap":   1800,
		"extreme_tier_cap": 1200,
		"reason":           "relationship_first_budget_structure_for_long_tier_profiles",
	}
}
