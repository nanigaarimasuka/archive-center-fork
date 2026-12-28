package httpapi

import (
	"sort"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// memoryLaneSelection picks the memories for a turn: vector hits first, then what the stored text says about the input, then recent and important ones.
type memoryLaneSelection struct {
	// The request.
	memories                       []store.Memory
	vectorHydrationMemories        []store.Memory
	query                          string
	topK                           int
	vectorShadow                   map[string]any
	prepared                       *prepareTurnRequestPreparation
	directlyReferencedEntityGroups [][]string

	// From readCandidates.
	vectorLimit                      int
	directlyReferencedEntities       []string
	storedSceneEntities              []string
	directEntitiesOutsideStoredScene []string
	clean                            []store.Memory
	candidateLimit                   int
	queryPresent                     bool
	maxTurn                          int
	minTurn                          int
	avgImportance                    float64

	// From noteProtected.
	out                                     prepareTurnMemoryLaneSelection
	protectedCandidateMemories              map[string]bool
	protectedSelectedCount                  int
	candidateLimitRejected                  int
	actualMemorySelectedCount               int
	actualMemoryVectorSelectedCount         int
	actualMemoryRelevantRefillSelectedCount int
	actualMemoryDeepRefillSelectedCount     int
	actualMemoryRecentRefillSelectedCount   int
	exactPhraseSelectedCount                int
	lexicalSelectedCount                    int

	// From takeVectorHits.
	vectorCandidateLimit  int
	vectorActualReady     bool
	coveredDirectEntities map[string]bool

	// From scoreMemories.
	scored                    []scoredMemory
	relevantCandidates        int
	exactPhraseCandidates     int
	lexicalCandidates         int
	lexicalRejectedCandidates int
}

// readCandidates gathers the named entities and the memories that have a summary.
func (sel *memoryLaneSelection) readCandidates() {
	sel.vectorLimit = prepareTurnRecallLimit(sel.topK)
	sel.directlyReferencedEntities = []string{}
	if len(sel.directlyReferencedEntityGroups) > 0 {
		sel.directlyReferencedEntities = sel.directlyReferencedEntityGroups[0]
	}
	sel.storedSceneEntities = []string{}
	if len(sel.directlyReferencedEntityGroups) > 1 {
		sel.storedSceneEntities = sel.directlyReferencedEntityGroups[1]
	}
	sel.directEntitiesOutsideStoredScene = []string{}
	for _, entity := range sel.directlyReferencedEntities {
		if !prepareTurnRelationshipNameInList(entity, sel.storedSceneEntities) {
			sel.directEntitiesOutsideStoredScene = append(sel.directEntitiesOutsideStoredScene, entity)
		}
	}
	sel.clean = make([]store.Memory, 0, len(sel.memories))
	for _, item := range sel.memories {
		if strings.TrimSpace(sel.prepared.summary(item)) == "" {
			continue
		}
		sel.clean = append(sel.clean, item)
	}
	// Read every already-materialized MariaDB candidate. Relevance and the final
	// Go-owned character budget decide delivery; an arbitrary row ceiling must
	// not make a long session forget older eligible memories.
	sel.candidateLimit = len(sel.clean)
	sel.query = strings.TrimSpace(sel.query)
	sel.queryPresent = sel.query != ""
	sel.maxTurn = 0
	sel.minTurn = 0
	importanceTotal := 0.0
	importanceSeen := 0
	for _, item := range sel.clean {
		if item.TurnIndex > 0 {
			if sel.minTurn == 0 || item.TurnIndex < sel.minTurn {
				sel.minTurn = item.TurnIndex
			}
			if item.TurnIndex > sel.maxTurn {
				sel.maxTurn = item.TurnIndex
			}
		}
		if item.Importance > 0 {
			importanceTotal += item.Importance
			importanceSeen++
		}
	}
	sel.avgImportance = 0.0
	if importanceSeen > 0 {
		sel.avgImportance = importanceTotal / float64(importanceSeen)
	}
}

// noteProtected prepares the answer and marks the protected memories.
func (sel *memoryLaneSelection) noteProtected() {
	sel.out = prepareTurnMemoryLaneSelection{
		DirectlyReferenced: append([]string(nil), sel.directlyReferencedEntities...),
		VectorScores:       map[string]float64{},
		RelevantScores:     map[string]float64{},
		Trace: map[string]any{
			"version":                     "r3.recall_lanes.v1",
			"top_k_definition":            "vector_memory_search_limit_only",
			"top_k_memory_target":         sel.vectorLimit,
			"candidate_safety_limit":      sel.candidateLimit,
			"vector_memory_policy":        "chromadb_hits_hydrated_to_mariadb_memory_before_injection",
			"relevant_memory_limit":       "final_category_char_budget",
			"deep_memory_policy":          "importance_only_when_no_current_query",
			"input_memory_count":          len(sel.memories),
			"eligible_memory_count":       len(sel.clean),
			"recent_order":                "ranked_recency_tiebreak_for_non_relevant_memory",
			"relevant_order":              "query_overlap_first_then_importance_then_recency",
			"deep_order":                  "ranked_non_relevant_high_importance_support",
			"selection_policy":            "query_relevance_then_recent_fallback; old_importance_alone_cannot_outrank_current_scene",
			"query_present":               sel.queryPresent,
			"input_rewrite_applied":       false,
			"raw_user_input_preserved":    true,
			"long_gap_policy":             "widen_by_lanes_not_by_replacing_user_input",
			"selection_reason_visibility": true,
		},
	}
	protectedAliasCanonical, protectedAmbiguousAliases := prepareTurnProtectedAliasResolution(sel.clean)
	sel.out.ProtectedAliasCanonical = protectedAliasCanonical
	sel.out.ProtectedAmbiguousAlias = protectedAmbiguousAliases
	sel.protectedCandidateMemories = map[string]bool{}
	for _, item := range sel.clean {
		if !sel.prepared.guard(item).Active {
			continue
		}
		key := prepareTurnMemoryLaneKey(item)
		sel.protectedCandidateMemories[key] = true
		sel.out.ProtectedCandidates = append(sel.out.ProtectedCandidates, item)
	}
	sel.protectedSelectedCount = 0
	sel.candidateLimitRejected = 0
	sel.actualMemorySelectedCount = 0
	sel.actualMemoryVectorSelectedCount = 0
	sel.actualMemoryRelevantRefillSelectedCount = 0
	sel.actualMemoryDeepRefillSelectedCount = 0
	sel.actualMemoryRecentRefillSelectedCount = 0
	sel.exactPhraseSelectedCount = 0
	sel.lexicalSelectedCount = 0
}

// acceptProtectedCoverage reports whether a memory still fits, and whether it is a protected one.
//

func (sel *memoryLaneSelection) acceptProtectedCoverage(item store.Memory) (bool, bool) {
	if !sel.prepared.guard(item).Active {
		return true, false
	}
	memoryKey := prepareTurnMemoryLaneKey(item)
	if !sel.protectedCandidateMemories[memoryKey] {
		sel.protectedCandidateMemories[memoryKey] = true
		sel.out.ProtectedCandidates = append(sel.out.ProtectedCandidates, item)
	}
	if sel.protectedSelectedCount >= sel.candidateLimit {
		sel.candidateLimitRejected++
		return false, true
	}
	return true, true
}

// takeVectorHits takes the memories the vector search found.
func (sel *memoryLaneSelection) takeVectorHits() {
	sel.vectorCandidateLimit = len(prepareTurnVectorMemorySearchResultMaps(sel.vectorShadow))
	if sel.vectorCandidateLimit <= 0 {
		sel.vectorCandidateLimit = sel.vectorLimit
	}
	vectorHydration := prepareTurnHydrateVectorMemoryHits(sel.vectorHydrationMemories, sel.vectorShadow, sel.vectorCandidateLimit)
	vectorRecallReady := prepareTurnVectorRecallReady(vectorHydration.Trace)
	vectorRecallAttempted := prepareTurnVectorSearchAttempted(sel.vectorShadow)
	vectorScopeRejected := 0
	for _, item := range vectorHydration.Items {
		protected := sel.prepared.guard(item).Active
		if sel.queryPresent && !protected && len(sel.directEntitiesOutsideStoredScene) > 0 &&
			len(prepareTurnMemoryCharacterAnchors(item)) > 0 &&
			len(sel.prepared.entityMatches(item, sel.directEntitiesOutsideStoredScene)) == 0 {
			vectorScopeRejected++
			continue
		}
		accepted, protected := sel.acceptProtectedCoverage(item)
		if !accepted {
			continue
		}
		if !protected && sel.actualMemorySelectedCount >= sel.candidateLimit {
			sel.candidateLimitRejected++
			continue
		}
		sel.out.VectorRelevant = append(sel.out.VectorRelevant, item)
		if protected {
			sel.protectedSelectedCount++
		} else {
			sel.actualMemorySelectedCount++
			sel.actualMemoryVectorSelectedCount++
		}
		key := prepareTurnMemoryLaneKey(item)
		if score := vectorHydration.Scores[key]; score > 0 {
			sel.out.VectorScores[key] = score
		}
	}
	sel.out.Trace["vector_recall"] = vectorHydration.Trace
	sel.out.Trace["vector_recall_ready"] = vectorRecallReady
	sel.out.Trace["vector_recall_attempted"] = vectorRecallAttempted
	sel.out.Trace["vector_scope_rejected_count"] = vectorScopeRejected
	sel.vectorActualReady = vectorRecallReady && sel.actualMemoryVectorSelectedCount > 0
	sel.out.Trace["lexical_fill_enabled"] = sel.actualMemorySelectedCount < sel.candidateLimit
	sel.coveredDirectEntities = map[string]bool{}
}

// finalizeActualMemoryRefillTrace notes how the memories were filled up.
//

func (sel *memoryLaneSelection) finalizeActualMemoryRefillTrace() {
	refillSelected := sel.actualMemoryRelevantRefillSelectedCount + sel.actualMemoryDeepRefillSelectedCount + sel.actualMemoryRecentRefillSelectedCount
	directCoverageGap := maxInt(len(sel.directlyReferencedEntities)-len(sel.coveredDirectEntities), 0)
	sel.out.Trace["actual_memory_candidate_safety_limit"] = sel.candidateLimit
	sel.out.Trace["actual_memory_target_kind"] = "no_fill_target_final_category_budget_owns_delivery"
	sel.out.Trace["actual_memory_vector_selected"] = sel.actualMemoryVectorSelectedCount
	sel.out.Trace["actual_memory_relevant_refill_selected"] = sel.actualMemoryRelevantRefillSelectedCount
	sel.out.Trace["actual_memory_deep_refill_selected"] = sel.actualMemoryDeepRefillSelectedCount
	sel.out.Trace["actual_memory_recent_refill_selected"] = sel.actualMemoryRecentRefillSelectedCount
	sel.out.Trace["actual_memory_refill_selected"] = refillSelected
	sel.out.Trace["actual_memory_refill_gap"] = directCoverageGap
	sel.out.Trace["protected_candidates_consume_actual_memory_target"] = false
	sel.out.Trace["actual_memory_refill_policy"] = "vector_actual_then_evidence_linked_mariadb; no_target_fill; unused_budget_remains_empty"
	sel.out.Trace["vector_candidate_limit"] = sel.vectorCandidateLimit
	sel.out.Trace["vector_candidate_policy"] = "materialize_returned_vector_hits_then_mariadb_canonical_refill"
	sel.out.Trace["actual_memory_refill_gap_stage"] = "selector_candidate_coverage_before_render_and_final_budget"
	sel.out.Trace["candidate_safety_limit_reached"] = sel.candidateLimitRejected > 0
	sel.out.Trace["candidate_safety_truncated"] = sel.candidateLimitRejected > 0
	sel.out.Trace["candidate_safety_rejected_count"] = sel.candidateLimitRejected
}

// scoreMemories rates how well each memory fits the input.
func (sel *memoryLaneSelection) scoreMemories() {
	sel.scored = []scoredMemory{}
	sel.relevantCandidates = 0
	sel.exactPhraseCandidates = 0
	sel.lexicalCandidates = 0
	sel.lexicalRejectedCandidates = 0
	matcher := sel.prepared.recallMatcher(sel.query)
	independentMatchers := []func(store.Memory) prepareTurnRecallEvidence{}
	for _, raw := range sliceFromAny(sel.vectorShadow["recall_query_texts"]) {
		independentMatchers = append(independentMatchers, sel.prepared.recallMatcher(extractionStringFromAny(raw)))
	}
	queryTermCount := len(prepareTurnRecallTerms(sel.query))
	eligible := []int{} // of scored
	for _, item := range sel.clean {
		key := prepareTurnMemoryLaneKey(item)
		evidence := prepareTurnRecallEvidence{}
		if sel.queryPresent {
			evidence = matcher(item)
			var terms *memorySearchTextSet
			for _, match := range independentMatchers {
				independent := match(item)
				if independent.Eligible {
					evidence.Eligible = true
					evidence.ExactPhrase = evidence.ExactPhrase || independent.ExactPhrase
					evidence.LexicalOverlap = evidence.LexicalOverlap || independent.LexicalOverlap
					if terms == nil {
						terms = newMemorySearchTextSet(evidence.OverlapTerms)
					}
					for _, term := range independent.OverlapTerms {
						terms.add(term)
					}
				}
			}
			if terms != nil {
				evidence.OverlapTerms = terms.items
			}
			if evidence.Eligible {
				eligible = append(eligible, len(sel.scored))
				sel.relevantCandidates++
			} else {
				sel.lexicalRejectedCandidates++
			}
			if evidence.ExactPhrase {
				sel.exactPhraseCandidates++
			} else if evidence.LexicalOverlap {
				sel.lexicalCandidates++
			}
		}
		recency := 0.0
		if item.TurnIndex > 0 {
			if sel.maxTurn > sel.minTurn {
				recency = float64(item.TurnIndex-sel.minTurn) / float64(sel.maxTurn-sel.minTurn)
			} else {
				recency = 1
			}
		}
		sel.scored = append(sel.scored, scoredMemory{
			item:       item,
			key:        key,
			evidence:   evidence,
			importance: item.Importance,
			recency:    recency,
		})
	}

	relevances := sel.prepared.similaritiesOf(sel.query, len(eligible), func(i int) store.Memory { return sel.scored[eligible[i]].item })
	for i, at := range eligible {
		candidate := &sel.scored[at]
		candidate.relevance = relevances[i]
		if candidate.relevance == 0 {
			candidate.relevance = float64(len(candidate.evidence.OverlapTerms)) / float64(maxInt(queryTermCount, 1))
		}
	}

	sort.SliceStable(sel.scored, func(i, j int) bool {
		ia := sel.scored[i]
		ja := sel.scored[j]
		if sel.queryPresent {
			if ia.evidence.ExactPhrase != ja.evidence.ExactPhrase {
				return ia.evidence.ExactPhrase
			}
			ir := ia.relevance > 0
			jr := ja.relevance > 0
			if ir != jr {
				return ir
			}
			if ia.relevance != ja.relevance {
				return ia.relevance > ja.relevance
			}
			if !ir && !jr {
				if ia.recency != ja.recency {
					return ia.recency > ja.recency
				}
				if ia.item.TurnIndex != ja.item.TurnIndex {
					return ia.item.TurnIndex > ja.item.TurnIndex
				}
			}
		}
		if ia.importance != ja.importance {
			return ia.importance > ja.importance
		}
		if ia.recency != ja.recency {
			return ia.recency > ja.recency
		}
		if ia.item.TurnIndex != ja.item.TurnIndex {
			return ia.item.TurnIndex > ja.item.TurnIndex
		}
		return ia.item.ID > ja.item.ID
	})
}

// selectCandidate takes a scored memory into its lane.
//

func (sel *memoryLaneSelection) selectCandidate(candidate scoredMemory) bool {
	if prepareTurnMemoryAlreadySelected(sel.out, candidate.item) {
		return false
	}
	protectedCandidate := sel.prepared.guard(candidate.item).Active
	if sel.queryPresent && !candidate.evidence.Eligible && !protectedCandidate {
		return false
	}
	accepted, protected := sel.acceptProtectedCoverage(candidate.item)
	if !accepted {
		return false
	}
	if !protected && sel.actualMemorySelectedCount >= sel.candidateLimit {
		sel.candidateLimitRejected++
		return false
	}
	if protected {
		sel.protectedSelectedCount++
	} else {
		sel.actualMemorySelectedCount++
	}
	if protected && sel.queryPresent && !candidate.evidence.Eligible {
		sel.out.Relevant = append(sel.out.Relevant, candidate.item)
		return true
	}
	if candidate.evidence.Eligible {
		sel.out.Relevant = append(sel.out.Relevant, candidate.item)
		sel.out.RelevantScores[candidate.key] = candidate.relevance
		if candidate.evidence.ExactPhrase {
			sel.exactPhraseSelectedCount++
		} else if candidate.evidence.LexicalOverlap {
			sel.lexicalSelectedCount++
		}
		if !protected {
			sel.actualMemoryRelevantRefillSelectedCount++
		}
		return true
	}
	if !sel.queryPresent && sel.avgImportance > 0 && candidate.importance >= sel.avgImportance {
		sel.out.Deep = append(sel.out.Deep, candidate.item)
		if !protected {
			sel.actualMemoryDeepRefillSelectedCount++
		}
		return true
	}
	if !sel.queryPresent {
		sel.out.Recent = append(sel.out.Recent, candidate.item)
		if !protected {
			sel.actualMemoryRecentRefillSelectedCount++
		}
		return true
	}
	return false
}

// markDirectCoverage notes which of the named entities a memory covers.
//

func (sel *memoryLaneSelection) markDirectCoverage(item store.Memory) {
	for _, entity := range sel.prepared.entityMatches(item, sel.directlyReferencedEntities) {
		sel.coveredDirectEntities[normalizePrepareTurnEntityNeedle(entity)] = true
	}
}

// fillLanes takes the best rated memories.
func (sel *memoryLaneSelection) fillLanes() {
	currentPairEntities := append(append([]string{}, sel.directlyReferencedEntities...), sel.storedSceneEntities...)
	coveredDirectPairEntities := map[string]bool{}
	for _, item := range sel.out.VectorRelevant {
		if !sel.prepared.guard(item).Active {
			sel.markDirectCoverage(item)
			matches := sel.prepared.entityMatches(item, currentPairEntities)
			if len(matches) >= 2 {
				for _, entity := range sel.directlyReferencedEntities {
					if prepareTurnRelationshipNameInList(entity, matches) {
						coveredDirectPairEntities[normalizePrepareTurnEntityNeedle(entity)] = true
					}
				}
			}
		}
	}
	if sel.queryPresent {
		for _, entity := range sel.directlyReferencedEntities {
			entityKey := normalizePrepareTurnEntityNeedle(entity)
			if entityKey == "" || coveredDirectPairEntities[entityKey] {
				continue
			}
			pairSelected := false
			for _, candidate := range sel.scored {
				matches := sel.prepared.entityMatches(candidate.item, currentPairEntities)
				if len(matches) < 2 ||
					!prepareTurnRelationshipNameInList(entity, matches) ||
					sel.prepared.guard(candidate.item).Active {
					continue
				}
				candidate.evidence.Eligible = true
				if prepareTurnMemoryAlreadySelected(sel.out, candidate.item) || sel.selectCandidate(candidate) {
					sel.markDirectCoverage(candidate.item)
					pairSelected = true
					break
				}
			}
			if pairSelected || sel.coveredDirectEntities[entityKey] {
				continue
			}
			for _, candidate := range sel.scored {
				if !candidate.evidence.Eligible || sel.prepared.guard(candidate.item).Active {
					continue
				}
				matches := sel.prepared.entityMatches(candidate.item, sel.directlyReferencedEntities)
				if !prepareTurnRelationshipNameInList(entity, matches) {
					continue
				}
				if sel.selectCandidate(candidate) {
					sel.markDirectCoverage(candidate.item)
					break
				}
			}
		}
	}
	for _, candidate := range sel.scored {
		if sel.selectCandidate(candidate) {
			sel.markDirectCoverage(candidate.item)
		}
	}
}

// recordTrace notes the counts.
func (sel *memoryLaneSelection) recordTrace() {
	sel.out.Trace["general_lexical_refill_skipped_after_vector_success"] = false
	sel.out.Trace["general_lexical_evaluated_with_vector_success"] = sel.vectorActualReady
	sel.out.Trace["vector_selected"] = len(sel.out.VectorRelevant)
	sel.out.Trace["recent_selected"] = len(sel.out.Recent)
	sel.out.Trace["relevant_selected"] = len(sel.out.Relevant)
	sel.out.Trace["deep_selected"] = len(sel.out.Deep)
	sel.out.Trace["selected_total"] = prepareTurnSelectedMemoryCount(sel.out)
	sel.out.Trace["relevant_candidates"] = sel.relevantCandidates
	sel.out.Trace["exact_phrase_candidate_count"] = sel.exactPhraseCandidates
	sel.out.Trace["exact_phrase_selected_count"] = sel.exactPhraseSelectedCount
	sel.out.Trace["lexical_candidate_count"] = sel.lexicalCandidates
	sel.out.Trace["lexical_selected_count"] = sel.lexicalSelectedCount
	sel.out.Trace["lexical_rejected_candidate_count"] = sel.lexicalRejectedCandidates
	sel.out.Trace["query_present_recent_fill_disabled"] = sel.queryPresent
	sel.out.Trace["average_importance"] = sel.avgImportance
	sel.out.Trace["relevant_degraded_reason"] = nilIfEmpty(relevantDegradedReason(sel.query, len(sel.out.Relevant), sel.relevantCandidates))
	sel.out.Trace["protected_duplicate_candidate_count"] = 0
	sel.out.Trace["protected_duplicate_candidates"] = []map[string]any{}
	sel.out.Trace["protected_coverage_key_count"] = 0
	sel.out.Trace["protected_selector_dedupe_policy"] = "defer_exact_source_scope_grouping_to_final_render"
	sel.out.Trace["actual_memory_selected"] = sel.actualMemorySelectedCount
	sel.out.Trace["protected_guard_selected"] = sel.protectedSelectedCount
	sel.out.Trace["protected_guard_candidate_safety_limit"] = sel.candidateLimit
	sel.out.Trace["direct_entity_requested_count"] = len(sel.directlyReferencedEntities)
	sel.out.Trace["direct_entity_outside_stored_scene_count"] = len(sel.directEntitiesOutsideStoredScene)
	sel.out.Trace["direct_entity_memory_covered_count"] = len(sel.coveredDirectEntities)
	sel.finalizeActualMemoryRefillTrace()
}
