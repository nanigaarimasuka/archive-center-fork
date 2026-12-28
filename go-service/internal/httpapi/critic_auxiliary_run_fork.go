package httpapi

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// criticAuxiliarySelection chooses which memories, ledger items and world rules
// the critic reads beside the turn itself.
type criticAuxiliarySelection struct {
	// The request.
	contextMessages  []map[string]any
	relevantMemories []map[string]any
	archiveLedger    map[string]any
	activeWorldRules []map[string]any
	query            string
	policy           completeTurnCriticInputPolicy

	// From readContext.
	mandatoryContext []map[string]any
	sourcePairs      map[int][]map[string]any
	selectionQuery   string
	ledgerBase       map[string]any
	ledgerItems      []map[string]any
	characterNames   []any

	// From collectReferences.
	similarity       func(string) float64
	candidates       []completeTurnCriticAuxiliaryCandidate
	excluded         []map[string]any
	order            int
	pairAdded        map[int]bool
	latestReferences map[string]map[string]any
	referenceTurns   map[string]map[int]bool

	// From choose.
	selectedContext          []map[string]any
	selectedAuxiliaryContext []map[string]any
	memorySelection          *criticMemorySelection
	selectedLedgerItems      []any
	selectedWorldRules       []map[string]any
	selectedCharacterNames   []any
	selected                 []map[string]any
	truncated                []map[string]any
	budget                   int
	used                     int
	baseChars                int
}

// readContext separates the previous turn from the optional context.
func (run *criticAuxiliarySelection) readContext() {
	run.mandatoryContext = []map[string]any{}
	run.sourcePairs = map[int][]map[string]any{}
	run.selectionQuery = strings.TrimSpace(run.query)
	for _, message := range run.contextMessages {
		source := stringFromMap(message, "source")
		if source == "previous_canonical_turn" {
			run.mandatoryContext = append(run.mandatoryContext, message)
			run.selectionQuery = strings.TrimSpace(run.selectionQuery + "\n" + stringFromMap(message, "content"))
			continue
		}
		if source == "relevant_memory_source_turn" {
			turn := intFromAny(message["turn_index"], 0)
			if turn > 0 {
				run.sourcePairs[turn] = append(run.sourcePairs[turn], message)
			}
		}
	}

	run.ledgerBase = cloneMapAny(run.archiveLedger)
	if run.ledgerBase == nil {
		run.ledgerBase = map[string]any{}
	}
	run.ledgerItems = []map[string]any{}
	if typedItems, ok := run.ledgerBase["items"].([]map[string]any); ok {
		run.ledgerItems = append(run.ledgerItems, typedItems...)
	} else {
		for _, raw := range sliceFromAny(run.ledgerBase["items"]) {
			if item := mapFromAny(raw); len(item) > 0 {
				run.ledgerItems = append(run.ledgerItems, item)
			}
		}
	}
	delete(run.ledgerBase, "items")
	delete(run.ledgerBase, "relevant_turn_memories")
	delete(run.ledgerBase, "active_world_rules")
	run.characterNames = sliceFromAny(run.ledgerBase["character_names"])
	delete(run.ledgerBase, "character_names")
}

// referenceIdentity tells which state or thread a reference is about.
//

func (run *criticAuxiliarySelection) referenceIdentity(ref map[string]any) string {
	scope := ""
	claimScope := normalizeNarrativeClaimScope(stringFromMap(ref, "claim_scope"))
	if claimScope != "objective" || stringFromMap(ref, "perspective_owner") != "" {
		scope = mustCompactJSON([]string{claimScope, stringFromMap(ref, "perspective_owner")})
	}
	if key := stringFromMap(ref, "lifecycle_key"); key != "" {
		return "lifecycle:" + key + scope
	}
	return mustCompactJSON([]string{stringFromMap(ref, "subject"), stringFromMap(ref, "state_slot"), stringFromMap(ref, "title")}) + scope
}

// collectReferences finds the latest wording of every state and thread.
func (run *criticAuxiliarySelection) collectReferences() {
	run.similarity = tokenSimilarityTo(run.selectionQuery)
	run.candidates = []completeTurnCriticAuxiliaryCandidate{}
	run.excluded = []map[string]any{}
	run.pairAdded = map[int]bool{}

	// A reference is an identity, not one copy per historical memory. Keep its
	// latest recorded wording from the already-read public candidates. This is
	// support-only history, not a promotion to canonical current state.
	run.latestReferences = map[string]map[string]any{}
	run.referenceTurns = map[string]map[int]bool{}
	for _, memory := range run.relevantMemories {
		for _, lane := range []string{"recorded_state_claims", "recorded_pending_threads"} {
			for _, raw := range sliceFromAny(memory[lane]) {
				ref := mapFromAny(raw)
				identity := run.referenceIdentity(ref)
				previous := run.latestReferences[identity]
				turn := intFromAny(memory["turn_index"], 0)
				if run.referenceTurns[identity] == nil {
					run.referenceTurns[identity] = map[int]bool{}
				}
				run.referenceTurns[identity][turn] = true
				previousTurn := intFromAny(previous["source_turn"], 0)
				if previous != nil && turn < previousTurn {
					continue
				}
				if previous != nil && turn == previousTurn && intFromAny(memory["id"], 0) < intFromAny(previous["memory_id"], 0) {
					continue
				}
				if previous != nil && turn == previousTurn && fmt.Sprint(previous["memory_id"]) == fmt.Sprint(memory["id"]) {
					// Companion state/thread fields describe the same observation.
					for key, value := range ref {
						if _, exists := previous[key]; !exists {
							previous[key] = value
						}
					}
					continue
				}
				card := cloneMapAny(ref)
				card["memory_id"], card["source_turn"] = memory["id"], turn
				run.latestReferences[identity] = card
			}
		}
	}
}

// referenceText is what a reference is compared with the turn by.
//

func (run *criticAuxiliarySelection) referenceText(ref map[string]any) string {
	return strings.Join([]string{stringFromMap(ref, "subject"), stringFromMap(ref, "title"), stringFromMap(ref, "value"), stringFromMap(ref, "description")}, " ")
}

// addMemories lists names, memories and their references as candidates.
func (run *criticAuxiliarySelection) addMemories() {
	if len(run.characterNames) > 0 {
		// Keep the related name set together so budget selection cannot turn
		// a shared alias into an apparently unique person by dropping its peer.
		run.candidates = append(run.candidates, completeTurnCriticAuxiliaryCandidate{
			Kind: "character_names", ID: "related_characters", Order: run.order,
			Value: map[string]any{"entries": run.characterNames},
		})
		run.order++
	}

	referenceTexts := []string{}
	for _, memory := range run.relevantMemories {
		for _, lane := range criticReferenceLanes {
			for _, raw := range sliceFromAny(memory[lane]) {
				referenceTexts = append(referenceTexts, run.referenceText(mapFromAny(raw)))
			}
		}
	}
	relatedText := requestRelevanceOfTexts(run.selectionQuery, referenceTexts)
	seenReferences := map[string]int{}
	for _, memory := range run.relevantMemories {
		turn := intFromAny(memory["turn_index"], 0)
		summary := stringFromMap(memory, "summary")
		relevance := run.similarity(summary)
		memoryID := fmt.Sprint(memory["id"])
		// Keep the existing memory relevance and its state/thread bundle, but
		// render structured support as cards instead of repeating the broad prose.
		// Unstructured memories retain their whole-summary path.
		supportMemory := memory
		if len(sliceFromAny(memory["recorded_state_claims"])) > 0 || len(sliceFromAny(memory["recorded_pending_threads"])) > 0 {
			supportMemory = cloneMapAny(memory)
			delete(supportMemory, "summary")
			delete(supportMemory, "recorded_state_claims")
			delete(supportMemory, "recorded_pending_threads")
		}
		run.candidates = append(run.candidates, completeTurnCriticAuxiliaryCandidate{
			Kind: "relevant_memory", ID: memoryID, Order: run.order,
			Relevance: relevance, TurnIndex: turn, Value: supportMemory,
		})
		run.order++
		// An existing identity is a complete reference in its own right. Do not
		// tie delivery of its key to fitting the whole historical summary.
		// These candidates use the same relevance ordering and measured budget.
		seenMemoryReferences := map[string]bool{}
		for _, lane := range []string{"recorded_state_claims", "recorded_pending_threads"} {
			for _, raw := range sliceFromAny(memory[lane]) {
				original := mapFromAny(raw)
				identity := run.referenceIdentity(original)
				if seenMemoryReferences[identity] {
					continue
				}
				text := run.referenceText(original)
				if !relatedText[text] {
					continue
				}
				seenMemoryReferences[identity] = true
				// The compact bundle uses the same existing reference relevance
				// result; saved space does not admit unrelated sibling references.
				supportMemory[lane] = append(sliceFromAny(supportMemory[lane]), original)
				referenceRelevance := run.similarity(text)
				if index, exists := seenReferences[identity]; exists {
					// Preserve the best position the same identity already had in the
					// existing ordering, without queuing another copy of its card.
					if referenceRelevance > run.candidates[index].Relevance {
						run.candidates[index].Relevance = referenceRelevance
					}
					continue
				}
				seenReferences[identity] = len(run.candidates)
				ref := map[string]any{}
				for _, key := range []string{"subject", "state_slot", "lifecycle_key", "title", "transition", "status", "value", "description", "remaining_obligations", "claim_scope", "perspective_owner"} {
					if value, ok := original[key]; ok {
						ref[key] = value
					}
				}
				support := map[string]any{lane: []any{ref}}
				for _, key := range []string{"source", "id", "turn_index", "support_only"} {
					support[key] = memory[key]
				}
				run.candidates = append(run.candidates, completeTurnCriticAuxiliaryCandidate{
					Kind: "relevant_memory_reference", ID: memoryID + "/" + identity, Order: run.order,
					Relevance: referenceRelevance, TurnIndex: turn, Value: support,
				})
				run.order++
			}
		}
		if !run.pairAdded[turn] && len(run.sourcePairs[turn]) > 0 {
			run.candidates = append(run.candidates, completeTurnCriticAuxiliaryCandidate{
				Kind: "relevant_memory_source_turn", ID: fmt.Sprint(turn), Order: run.order,
				Relevance: relevance, TurnIndex: turn, Messages: run.sourcePairs[turn],
			})
			run.order++
			run.pairAdded[turn] = true
		}
	}
}

// addLedgerAndRules lists related ledger items and world rules as candidates.
func (run *criticAuxiliarySelection) addLedgerAndRules() {
	for _, item := range run.ledgerItems {
		summary := stringFromMap(item, "summary")
		lane := stringFromMap(item, "lane")
		id := extractionFirstNonEmpty(stringFromMap(item, "id"), fmt.Sprint(run.order))
		related := prepareTurnRequestFirstRelevant(run.selectionQuery, run.selectionQuery, summary, lane)
		if !related {
			run.excluded = append(run.excluded, map[string]any{
				"kind": "critic_archive_ledger", "id": id, "reason": "not_related_to_current_or_previous_turn",
			})
			continue
		}
		run.candidates = append(run.candidates, completeTurnCriticAuxiliaryCandidate{
			Kind: "critic_archive_ledger", ID: id, Order: run.order,
			Relevance: run.similarity(summary), Value: item,
		})
		run.order++
	}
	type checkedRule struct {
		persistent, related bool
		relevance           float64
	}
	checkedRules := make([]checkedRule, len(run.activeWorldRules))
	prepareTurnParallelFor(len(run.activeWorldRules), func(i int) {
		rule := run.activeWorldRules[i]
		scope := strings.ToLower(strings.TrimSpace(stringFromMap(rule, "scope")))
		persistent := scope == "root" || scope == "global"
		encoded, _ := json.Marshal(rule)
		text := string(encoded)
		related := persistent || prepareTurnRequestFirstRelevant(
			run.selectionQuery, run.selectionQuery, text, stringFromMap(rule, "scope_name"), stringFromMap(rule, "key"),
		)
		checkedRules[i] = checkedRule{persistent: persistent, related: related}
		if related {
			checkedRules[i].relevance = run.similarity(text)
		}
	})
	for i, rule := range run.activeWorldRules {
		checked := checkedRules[i]
		id := extractionFirstNonEmpty(stringFromMap(rule, "key"), fmt.Sprint(run.order))
		if !checked.related {
			run.excluded = append(run.excluded, map[string]any{
				"kind": "active_world_rule", "id": id, "reason": "not_related_to_current_or_previous_turn",
			})
			continue
		}
		run.candidates = append(run.candidates, completeTurnCriticAuxiliaryCandidate{
			Kind: "active_world_rule", ID: id, Order: run.order,
			Relevance: checked.relevance, Persistent: checked.persistent, Value: rule,
		})
		run.order++
	}
}

// sortCandidates puts the most relevant candidates first.
func (run *criticAuxiliarySelection) sortCandidates() {
	slices.SortStableFunc(run.candidates, func(a, b completeTurnCriticAuxiliaryCandidate) int {
		if (a.Kind == "character_names") != (b.Kind == "character_names") {
			if a.Kind == "character_names" {
				return -1
			}
			return 1
		}
		aRelevant := a.Relevance > 0
		bRelevant := b.Relevance > 0
		if aRelevant != bRelevant {
			if aRelevant {
				return -1
			}
			return 1
		}
		if a.Relevance != b.Relevance {
			if a.Relevance > b.Relevance {
				return -1
			}
			return 1
		}
		if a.Persistent != b.Persistent {
			if a.Persistent {
				return -1
			}
			return 1
		}
		if a.Order < b.Order {
			return -1
		}
		if a.Order > b.Order {
			return 1
		}
		return 0
	})
}

// buildLedger writes the chosen items as the critic's ledger.
//

func (run *criticAuxiliarySelection) buildLedger() map[string]any {
	selectedMemories := run.memorySelection.values()
	if len(run.selectedLedgerItems) == 0 && len(selectedMemories) == 0 && len(run.selectedWorldRules) == 0 && len(run.selectedCharacterNames) == 0 && len(mapFromAny(run.ledgerBase["body_tracking"])) == 0 {
		return nil
	}
	out := cloneMapAny(run.ledgerBase)
	if out == nil {
		out = map[string]any{}
	}
	out["items"] = append([]any(nil), run.selectedLedgerItems...)
	if len(run.selectedCharacterNames) > 0 {
		out["character_names"] = run.selectedCharacterNames
	}
	if len(selectedMemories) > 0 {
		items := make([]any, 0, len(selectedMemories))
		cards := []map[string]any{}
		seen := map[string]bool{}
		for _, item := range selectedMemories {
			summary := cloneMapAny(item)
			for _, lane := range []string{"recorded_state_claims", "recorded_pending_threads"} {
				delete(summary, lane)
				for _, raw := range sliceFromAny(item[lane]) {
					identity := run.referenceIdentity(mapFromAny(raw))
					if !seen[identity] {
						cards = append(cards, criticReferenceCard(run.latestReferences[identity]))
						seen[identity] = true
					}
				}
			}
			if stringFromMap(summary, "summary") != "" {
				items = append(items, summary)
			}
		}
		if len(items) > 0 {
			out["relevant_turn_memories"] = items
		}
		if len(cards) > 0 {
			// Share field names once; retain whole values, conditions and source
			// coordinates. No prose truncation or generated paraphrase is used.
			fields := []string{}
			for _, field := range criticReferenceCardFields {
				for _, card := range cards {
					if _, exists := card[field]; exists {
						fields = append(fields, field)
						break
					}
				}
			}
			rows := make([]any, 0, len(cards))
			for _, card := range cards {
				row := make([]any, len(fields))
				for i, field := range fields {
					row[i] = card[field]
				}
				rows = append(rows, row)
			}
			out["reference_cards"] = map[string]any{"fields": fields, "rows": rows}
		}
	}
	if len(run.selectedWorldRules) > 0 {
		items := make([]any, 0, len(run.selectedWorldRules))
		for _, item := range run.selectedWorldRules {
			items = append(items, item)
		}
		out["active_world_rules"] = items
	}
	return out
}

// choose takes candidates as long as they fit into the budget.
func (run *criticAuxiliarySelection) choose() {
	run.selectedContext = append([]map[string]any(nil), run.mandatoryContext...)
	run.selectedAuxiliaryContext = []map[string]any{}
	run.memorySelection = newCriticMemorySelection(run.referenceIdentity, run.latestReferences)
	length := newCriticAuxiliaryLength(run.ledgerBase, run.memorySelection)
	run.selectedLedgerItems = []any{}
	run.selectedWorldRules = []map[string]any{}
	run.selectedCharacterNames = []any{}
	selectedMemoryTurns := map[int]bool{}
	run.selected = []map[string]any{}
	run.truncated = []map[string]any{}

	run.budget = run.policy.AuxiliaryMaxChars
	if run.budget < 0 {
		run.budget = 0
	}
	// The length of the JSON that buildLedger and the context would give.
	run.used = length.total()
	run.baseChars = run.used
	for _, candidate := range run.candidates {
		if candidate.Kind == "relevant_memory_source_turn" && !selectedMemoryTurns[candidate.TurnIndex] {
			run.excluded = append(run.excluded, map[string]any{
				"kind": candidate.Kind, "id": candidate.ID, "reason": "related_memory_not_selected",
			})
			continue
		}
		before := run.used
		var undo func()
		switch candidate.Kind {
		case "character_names":
			run.selectedCharacterNames = sliceFromAny(candidate.Value["entries"])
			length.characterNames = jsonCharCount(run.selectedCharacterNames)
			undo = func() { run.selectedCharacterNames, length.characterNames = nil, 0 }
		case "relevant_memory", "relevant_memory_reference":
			undo = run.memorySelection.add(candidate)
		case "relevant_memory_source_turn":
			previous := length.context
			for _, message := range candidate.Messages {
				length.context.add(1, jsonCharCount(message))
			}
			run.selectedAuxiliaryContext = append(run.selectedAuxiliaryContext, candidate.Messages...)
			undo = func() {
				run.selectedAuxiliaryContext = run.selectedAuxiliaryContext[:len(run.selectedAuxiliaryContext)-len(candidate.Messages)]
				length.context = previous
			}
		case "critic_archive_ledger":
			previous := length.ledgerItems
			length.ledgerItems.add(1, jsonCharCount(candidate.Value))
			run.selectedLedgerItems = append(run.selectedLedgerItems, candidate.Value)
			undo = func() {
				run.selectedLedgerItems = run.selectedLedgerItems[:len(run.selectedLedgerItems)-1]
				length.ledgerItems = previous
			}
		case "active_world_rule":
			previous := length.worldRules
			length.worldRules.add(1, jsonCharCount(candidate.Value))
			run.selectedWorldRules = append(run.selectedWorldRules, candidate.Value)
			undo = func() {
				run.selectedWorldRules = run.selectedWorldRules[:len(run.selectedWorldRules)-1]
				length.worldRules = previous
			}
		}
		run.used = length.total()
		if run.used > run.budget {
			attemptedChars := run.used - before
			undo()
			run.used = before
			run.excluded = append(run.excluded, map[string]any{
				"kind": candidate.Kind, "id": candidate.ID, "reason": "auxiliary_input_budget_exhausted",
				"candidate_chars": maxInt(attemptedChars, 0),
			})
			continue
		}
		if candidate.Kind == "relevant_memory" {
			selectedMemoryTurns[candidate.TurnIndex] = true
		}
		run.selected = append(run.selected, map[string]any{
			"kind": candidate.Kind, "id": candidate.ID, "chars": run.used - before,
			"relevance": candidate.Relevance,
		})
	}
}

// answer adds the index of known identities and describes the choice.
func (run *criticAuxiliarySelection) answer() ([]map[string]any, map[string]any, map[string]any) {
	run.selectedContext = append(run.selectedContext, run.selectedAuxiliaryContext...)
	trace := map[string]any{
		"contract_version":                       "critic_input_selection.v1",
		"budget_source":                          run.policy.Source,
		"configured_context_chars":               run.policy.ConfiguredChars,
		"ledger_budget_chars":                    run.policy.LedgerChars,
		"auxiliary_budget_chars":                 run.budget,
		"auxiliary_base_chars":                   run.baseChars,
		"auxiliary_selected_chars":               run.used,
		"auxiliary_remaining_chars":              maxInt(run.budget-run.used, 0),
		"selected":                               run.selected,
		"excluded":                               run.excluded,
		"truncated":                              run.truncated,
		"selected_count":                         len(run.selected),
		"excluded_count":                         len(run.excluded),
		"truncated_count":                        len(run.truncated),
		"partial_item_truncation":                false,
		"current_turn_bounded":                   false,
		"previous_turn_bounded":                  false,
		"selection_query_includes_previous_turn": len(run.mandatoryContext) > 0,
	}
	ledger := run.buildLedger()
	covered := map[string]bool{}
	for _, memory := range run.memorySelection.values() {
		for _, lane := range []string{"recorded_state_claims", "recorded_pending_threads"} {
			for _, raw := range sliceFromAny(memory[lane]) {
				covered[run.referenceIdentity(mapFromAny(raw))] = true
			}
		}
	}
	// Structural identity support is separate from the optional reference cards.
	// It neither competes for their budget nor asserts which attribute changed.
	// The inputs are the same already-read PUBLIC projections as the cards.
	beforeIndex := mustCompactJSON(ledger)
	index, indexTrace := buildCompleteTurnCriticIdentityIndex(run.latestReferences, run.referenceTurns, covered, run.query, run.selectionQuery, ledger, run.budget)
	if index != nil {
		if ledger == nil {
			ledger = map[string]any{}
		}
		ledger["existing_identity_index"] = index
	}
	indexChars := len([]rune(mustCompactJSON(ledger))) - len([]rune(beforeIndex))
	trace["identity_index_chars"] = indexChars
	trace["identity_index_budget_class"] = "structural_identity_support"
	trace["identity_index_budget_chars"] = run.budget
	trace["identity_index_selection"] = indexTrace
	trace["total_support_chars"] = run.used + indexChars
	return run.selectedContext, ledger, trace
}
