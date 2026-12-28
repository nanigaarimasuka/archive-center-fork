package httpapi

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The critic's support must be the one that building and measuring the whole
// input for every candidate gives; referenceCriticAuxiliaryBudget does that.
func TestCriticAuxiliaryBudgetMatchesWholeInputMeasurement(t *testing.T) {
	words := []string{"검은", "성문", "열쇠를", "열쇠", "가방에", "a<b", "Tower", "tower", "rain", "약속", "비밀은", "비밀", "\u2028줄", "\"quote\"", "강가에서", "강가"}
	selectedKinds := map[string]bool{}
	for seed := int64(1); seed <= 300; seed++ {
		r := rand.New(rand.NewSource(seed))
		text := func(n int) string {
			out := make([]string, 1+r.Intn(n))
			for i := range out {
				out[i] = words[r.Intn(len(words))]
			}
			return strings.Join(out, " ")
		}
		reference := func() map[string]any {
			ref := map[string]any{"subject": words[r.Intn(4)], "state_slot": words[r.Intn(3)]}
			for _, field := range []string{"lifecycle_key", "title", "transition", "status", "value", "description", "remaining_obligations", "claim_scope", "perspective_owner"} {
				switch r.Intn(5) {
				case 0:
					ref[field] = text(3)
				case 1:
					ref[field] = words[r.Intn(3)]
				case 2:
					if field == "value" || field == "remaining_obligations" {
						ref[field] = []any{text(2), float64(r.Intn(9)), nil}
					}
				}
			}
			return ref
		}
		memories, context := []map[string]any{}, []map[string]any{}
		if r.Intn(3) > 0 {
			context = append(context, map[string]any{"source": "previous_canonical_turn", "role": "user", "content": text(8)})
		}
		for i := 0; i < r.Intn(30); i++ {
			turn := 1 + r.Intn(20)
			memory := map[string]any{"source": "mariadb_memory", "id": int64(1 + r.Intn(25)), "turn_index": turn, "support_only": true}
			if r.Intn(8) > 0 {
				memory["summary"] = text(12)
			}
			for _, lane := range criticReferenceLanes {
				refs := []any{}
				for j := 0; j < r.Intn(4); j++ {
					refs = append(refs, reference())
				}
				if len(refs) > 0 {
					memory[lane] = refs
				}
			}
			memories = append(memories, memory)
			if r.Intn(2) == 0 {
				context = append(context, map[string]any{"source": "relevant_memory_source_turn", "turn_index": turn, "role": "assistant", "content": text(20)})
			}
		}
		ledger := map[string]any{"language": map[string]any{"source": text(2)}}
		switch r.Intn(5) {
		case 0:
			ledger = nil
		case 1:
			ledger["body_tracking"] = map[string]any{"entries": []any{text(3)}}
		case 2:
			ledger["reference_cards"] = map[string]any{"old": text(3)}
		}
		if ledger != nil {
			items := []any{}
			for i := 0; i < r.Intn(6); i++ {
				items = append(items, map[string]any{"id": fmt.Sprint(i), "lane": text(1), "summary": text(9)})
			}
			ledger["items"] = items
			if r.Intn(2) == 0 {
				ledger["character_names"] = []any{map[string]any{"name": text(1), "aliases": []string{text(1)}}}
			}
		}
		rules := []map[string]any{}
		for i := 0; i < r.Intn(4); i++ {
			rules = append(rules, map[string]any{"scope": []string{"root", "location"}[r.Intn(2)], "scope_name": text(1), "key": text(1), "value": text(6)})
		}
		query := text(10)
		policy := completeTurnCriticInputPolicy{Source: "test", AuxiliaryMaxChars: r.Intn(6000) - 200}
		// Both build on the maps they are given, so each has its own copy.
		clone := func(value, into any) {
			raw, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, into); err != nil {
				t.Fatal(err)
			}
		}
		run := func(apply func([]map[string]any, []map[string]any, map[string]any, []map[string]any, string, completeTurnCriticInputPolicy) ([]map[string]any, map[string]any, map[string]any)) []any {
			var c, m, w []map[string]any
			var l map[string]any
			clone(context, &c)
			clone(memories, &m)
			clone(ledger, &l)
			clone(rules, &w)
			gotContext, gotLedger, gotTrace := apply(c, m, l, w, query, policy)
			return []any{gotContext, gotLedger, gotTrace}
		}
		want, got := run(referenceCriticAuxiliaryBudget), run(applyCompleteTurnCriticAuxiliaryBudget)
		if !reflect.DeepEqual(want, got) {
			wantJSON, _ := json.Marshal(want)
			gotJSON, _ := json.Marshal(got)
			t.Fatalf("seed %d\nwant %s\ngot  %s", seed, wantJSON, gotJSON)
		}
		for _, item := range got[2].(map[string]any)["selected"].([]map[string]any) {
			selectedKinds[item["kind"].(string)] = true
		}
	}
	if len(selectedKinds) != 6 {
		t.Fatalf("the inputs must reach every kind of candidate: %v", selectedKinds)
	}
}

func TestSubjectMentionsMatchesWordByWordSearch(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	words := []string{"성문", "성문을", "열쇠", "열쇠는", "Tower", "tower", "a-b", "x"}
	for i := 0; i < 3000; i++ {
		text := func(n int) string {
			out := make([]string, r.Intn(n))
			for i := range out {
				out[i] = words[r.Intn(len(words))]
			}
			return strings.Join(out, " ")
		}
		query, subject := text(9), text(4)
		parts, queryWords, want := subjectWords(subject), subjectWords(query), false
		for start := 0; len(parts) > 0 && start+len(parts) <= len(queryWords); start++ {
			match := true
			for offset, part := range parts {
				match = match && slices.Contains(prepareTurnRecallTermForms(queryWords[start+offset]), part)
			}
			want = want || match
		}
		if got := newSubjectMentions(query).has(subject); got != want {
			t.Fatalf("%q in %q: got %v want %v", subject, query, got, want)
		}
		if got, want := tokenSimilarityTo(query)(subject), simpleTokenSimilarity(query, subject); got != want {
			t.Fatalf("similarity of %q and %q: got %v want %v", query, subject, got, want)
		}
	}
}

func TestCriticNameQueryMatchesTheSurfaceSearch(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	words := []string{"성문", "성문을", "성문지기", "강가", "강가에서", "Tower", "towers", "é", "éa", "abé", "ab", "-_", "비 밀", "a", "가"}
	matched := [2]int{}
	for i := 0; i < 5000; i++ {
		text := func(n int) string {
			out := make([]string, r.Intn(n))
			for i := range out {
				out[i] = words[r.Intn(len(words))]
			}
			return strings.Join(out, " ")
		}
		query, surface := text(8), text(4)
		want := prepareTurnPrioritySurfaceMatches(query, surface)
		within := false
		for _, term := range prepareTurnRecallTerms(query) {
			within = within || prepareTurnRecallContainsAnchor(surface, term)
		}
		mentioned := newCriticNameQuery(query)
		if got := mentioned.names(surface); got != want {
			t.Fatalf("%q names %q: got %v want %v", query, surface, got, want)
		}
		if got := mentioned.hasTermWithin(surface); got != within {
			t.Fatalf("a word of %q within %q: got %v want %v", query, surface, got, within)
		}
		if want {
			matched[0]++
		} else {
			matched[1]++
		}
	}
	if matched[0] < 100 || matched[1] < 100 {
		t.Fatalf("both answers must occur: %v", matched)
	}
}

func TestCompleteTurnResponseCriticTraceKeepsDebugDetail(t *testing.T) {
	trace := map[string]any{"provider_call_budget_ledger": map[string]any{"calls": 1}, "context_selection": map[string]any{
		"memory_selection": map[string]any{"scored": 1}, "warnings": []string{},
		"auxiliary_input": map[string]any{"selected": []any{1}, "excluded": []any{2}, "selected_count": 1, "excluded_count": 1},
	}}
	request := httptest.NewRequest("POST", "/complete-turn", nil)
	if got := completeTurnResponseCriticTrace(request, trace); !reflect.DeepEqual(got, trace) {
		t.Fatalf("debug response changed: %v", got)
	}
	request.Header.Set(clientDebugHeader, "0")
	want := map[string]any{"provider_call_budget_ledger": map[string]any{"calls": 1}, "context_selection": map[string]any{
		"warnings": []string{}, "auxiliary_input": map[string]any{"selected_count": 1, "excluded_count": 1},
	}}
	if got := completeTurnResponseCriticTrace(request, trace); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	if completeTurnResponseCriticTrace(request, nil) != nil {
		t.Fatal("no trace must stay no trace")
	}
}

func referenceCriticAuxiliaryBudget(
	contextMessages []map[string]any,
	relevantMemories []map[string]any,
	archiveLedger map[string]any,
	activeWorldRules []map[string]any,
	query string,
	policy completeTurnCriticInputPolicy,
) ([]map[string]any, map[string]any, map[string]any) {
	mandatoryContext := []map[string]any{}
	sourcePairs := map[int][]map[string]any{}
	selectionQuery := strings.TrimSpace(query)
	for _, message := range contextMessages {
		source := stringFromMap(message, "source")
		if source == "previous_canonical_turn" {
			mandatoryContext = append(mandatoryContext, message)
			selectionQuery = strings.TrimSpace(selectionQuery + "\n" + stringFromMap(message, "content"))
			continue
		}
		if source == "relevant_memory_source_turn" {
			turn := intFromAny(message["turn_index"], 0)
			if turn > 0 {
				sourcePairs[turn] = append(sourcePairs[turn], message)
			}
		}
	}

	ledgerBase := cloneMapAny(archiveLedger)
	if ledgerBase == nil {
		ledgerBase = map[string]any{}
	}
	ledgerItems := []map[string]any{}
	if typedItems, ok := ledgerBase["items"].([]map[string]any); ok {
		ledgerItems = append(ledgerItems, typedItems...)
	} else {
		for _, raw := range sliceFromAny(ledgerBase["items"]) {
			if item := mapFromAny(raw); len(item) > 0 {
				ledgerItems = append(ledgerItems, item)
			}
		}
	}
	delete(ledgerBase, "items")
	delete(ledgerBase, "relevant_turn_memories")
	delete(ledgerBase, "active_world_rules")
	characterNames := sliceFromAny(ledgerBase["character_names"])
	delete(ledgerBase, "character_names")

	candidates := []completeTurnCriticAuxiliaryCandidate{}
	excluded := []map[string]any{}
	order := 0
	pairAdded := map[int]bool{}
	referenceIdentity := func(ref map[string]any) string {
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
	// A reference is an identity, not one copy per historical memory. Keep its
	// latest recorded wording from the already-read public candidates. This is
	// support-only history, not a promotion to canonical current state.
	latestReferences := map[string]map[string]any{}
	referenceTurns := map[string]map[int]bool{}
	for _, memory := range relevantMemories {
		for _, lane := range []string{"recorded_state_claims", "recorded_pending_threads"} {
			for _, raw := range sliceFromAny(memory[lane]) {
				ref := mapFromAny(raw)
				identity := referenceIdentity(ref)
				previous := latestReferences[identity]
				turn := intFromAny(memory["turn_index"], 0)
				if referenceTurns[identity] == nil {
					referenceTurns[identity] = map[int]bool{}
				}
				referenceTurns[identity][turn] = true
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
				latestReferences[identity] = card
			}
		}
	}
	if len(characterNames) > 0 {
		// Keep the related name set together so budget selection cannot turn
		// a shared alias into an apparently unique person by dropping its peer.
		candidates = append(candidates, completeTurnCriticAuxiliaryCandidate{
			Kind: "character_names", ID: "related_characters", Order: order,
			Value: map[string]any{"entries": characterNames},
		})
		order++
	}
	seenReferences := map[string]int{}
	for _, memory := range relevantMemories {
		turn := intFromAny(memory["turn_index"], 0)
		summary := stringFromMap(memory, "summary")
		relevance := simpleTokenSimilarity(selectionQuery, summary)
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
		candidates = append(candidates, completeTurnCriticAuxiliaryCandidate{
			Kind: "relevant_memory", ID: memoryID, Order: order,
			Relevance: relevance, TurnIndex: turn, Value: supportMemory,
		})
		order++
		// An existing identity is a complete reference in its own right. Do not
		// tie delivery of its key to fitting the whole historical summary.
		// These candidates use the same relevance ordering and measured budget.
		seenMemoryReferences := map[string]bool{}
		for _, lane := range []string{"recorded_state_claims", "recorded_pending_threads"} {
			for _, raw := range sliceFromAny(memory[lane]) {
				original := mapFromAny(raw)
				identity := referenceIdentity(original)
				if seenMemoryReferences[identity] {
					continue
				}
				text := strings.Join([]string{stringFromMap(original, "subject"), stringFromMap(original, "title"), stringFromMap(original, "value"), stringFromMap(original, "description")}, " ")
				if !prepareTurnRequestFirstRelevant(selectionQuery, selectionQuery, text) {
					continue
				}
				seenMemoryReferences[identity] = true
				// The compact bundle uses the same existing reference relevance
				// result; saved space does not admit unrelated sibling references.
				supportMemory[lane] = append(sliceFromAny(supportMemory[lane]), original)
				referenceRelevance := simpleTokenSimilarity(selectionQuery, text)
				if index, exists := seenReferences[identity]; exists {
					// Preserve the best position the same identity already had in the
					// existing ordering, without queuing another copy of its card.
					if referenceRelevance > candidates[index].Relevance {
						candidates[index].Relevance = referenceRelevance
					}
					continue
				}
				seenReferences[identity] = len(candidates)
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
				candidates = append(candidates, completeTurnCriticAuxiliaryCandidate{
					Kind: "relevant_memory_reference", ID: memoryID + "/" + identity, Order: order,
					Relevance: referenceRelevance, TurnIndex: turn, Value: support,
				})
				order++
			}
		}
		if !pairAdded[turn] && len(sourcePairs[turn]) > 0 {
			candidates = append(candidates, completeTurnCriticAuxiliaryCandidate{
				Kind: "relevant_memory_source_turn", ID: fmt.Sprint(turn), Order: order,
				Relevance: relevance, TurnIndex: turn, Messages: sourcePairs[turn],
			})
			order++
			pairAdded[turn] = true
		}
	}
	for _, item := range ledgerItems {
		summary := stringFromMap(item, "summary")
		lane := stringFromMap(item, "lane")
		id := extractionFirstNonEmpty(stringFromMap(item, "id"), fmt.Sprint(order))
		related := prepareTurnRequestFirstRelevant(selectionQuery, selectionQuery, summary, lane)
		if !related {
			excluded = append(excluded, map[string]any{
				"kind": "critic_archive_ledger", "id": id, "reason": "not_related_to_current_or_previous_turn",
			})
			continue
		}
		candidates = append(candidates, completeTurnCriticAuxiliaryCandidate{
			Kind: "critic_archive_ledger", ID: id, Order: order,
			Relevance: simpleTokenSimilarity(selectionQuery, summary), Value: item,
		})
		order++
	}
	for _, rule := range activeWorldRules {
		scope := strings.ToLower(strings.TrimSpace(stringFromMap(rule, "scope")))
		persistent := scope == "root" || scope == "global"
		encoded, _ := json.Marshal(rule)
		text := string(encoded)
		id := extractionFirstNonEmpty(stringFromMap(rule, "key"), fmt.Sprint(order))
		related := persistent || prepareTurnRequestFirstRelevant(
			selectionQuery, selectionQuery, text, stringFromMap(rule, "scope_name"), stringFromMap(rule, "key"),
		)
		if !related {
			excluded = append(excluded, map[string]any{
				"kind": "active_world_rule", "id": id, "reason": "not_related_to_current_or_previous_turn",
			})
			continue
		}
		candidates = append(candidates, completeTurnCriticAuxiliaryCandidate{
			Kind: "active_world_rule", ID: id, Order: order,
			Relevance: simpleTokenSimilarity(selectionQuery, text), Persistent: persistent, Value: rule,
		})
		order++
	}

	slices.SortStableFunc(candidates, func(a, b completeTurnCriticAuxiliaryCandidate) int {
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

	selectedContext := append([]map[string]any(nil), mandatoryContext...)
	selectedAuxiliaryContext := []map[string]any{}
	selectedMemories := []map[string]any{}
	selectMemory := func(candidate completeTurnCriticAuxiliaryCandidate) {
		for i, existing := range selectedMemories {
			if fmt.Sprint(existing["id"]) != fmt.Sprint(candidate.Value["id"]) ||
				intFromAny(existing["turn_index"], 0) != candidate.TurnIndex {
				continue
			}
			if candidate.Kind == "relevant_memory" {
				selectedMemories[i] = candidate.Value
				return
			}
			merged := cloneMapAny(existing)
			for _, lane := range []string{"recorded_state_claims", "recorded_pending_threads"} {
				refs := append([]any(nil), sliceFromAny(existing[lane])...)
				for _, incoming := range sliceFromAny(candidate.Value[lane]) {
					found := false
					for _, present := range refs {
						if referenceIdentity(mapFromAny(present)) == referenceIdentity(mapFromAny(incoming)) {
							found = true
							break
						}
					}
					if !found {
						refs = append(refs, incoming)
					}
				}
				if len(refs) > 0 {
					merged[lane] = refs
				}
			}
			selectedMemories[i] = merged
			return
		}
		selectedMemories = append(selectedMemories, candidate.Value)
	}
	selectedLedgerItems := []any{}
	selectedWorldRules := []map[string]any{}
	selectedCharacterNames := []any{}
	selectedMemoryTurns := map[int]bool{}
	selected := []map[string]any{}
	truncated := []map[string]any{}
	buildLedger := func() map[string]any {
		if len(selectedLedgerItems) == 0 && len(selectedMemories) == 0 && len(selectedWorldRules) == 0 && len(selectedCharacterNames) == 0 && len(mapFromAny(ledgerBase["body_tracking"])) == 0 {
			return nil
		}
		out := cloneMapAny(ledgerBase)
		if out == nil {
			out = map[string]any{}
		}
		out["items"] = append([]any(nil), selectedLedgerItems...)
		if len(selectedCharacterNames) > 0 {
			out["character_names"] = selectedCharacterNames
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
						identity := referenceIdentity(mapFromAny(raw))
						if !seen[identity] {
							card := cloneMapAny(latestReferences[identity])
							if stringFromMap(card, "title") == stringFromMap(card, "subject") {
								delete(card, "title")
							}
							if stringFromMap(card, "description") == stringFromMap(card, "value") {
								delete(card, "description")
							}
							cards = append(cards, card)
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
				for _, field := range []string{"lifecycle_key", "subject", "state_slot", "value", "transition", "title", "status", "description", "remaining_obligations", "claim_scope", "perspective_owner", "memory_id", "source_turn"} {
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
		if len(selectedWorldRules) > 0 {
			items := make([]any, 0, len(selectedWorldRules))
			for _, item := range selectedWorldRules {
				items = append(items, item)
			}
			out["active_world_rules"] = items
		}
		return out
	}
	measure := func() int {
		empty, _ := json.Marshal(map[string]any{"context_messages": []map[string]any{}, "archive_ledger": nil})
		payload, _ := json.Marshal(map[string]any{
			"context_messages": selectedAuxiliaryContext,
			"archive_ledger":   buildLedger(),
		})
		chars := len([]rune(string(payload))) - len([]rune(string(empty)))
		if chars < 0 {
			return 0
		}
		return chars
	}
	budget := policy.AuxiliaryMaxChars
	if budget < 0 {
		budget = 0
	}
	used := measure()
	baseChars := used
	for _, candidate := range candidates {
		if candidate.Kind == "relevant_memory_source_turn" && !selectedMemoryTurns[candidate.TurnIndex] {
			excluded = append(excluded, map[string]any{
				"kind": candidate.Kind, "id": candidate.ID, "reason": "related_memory_not_selected",
			})
			continue
		}
		before := used
		var previousMemories []map[string]any
		if candidate.Kind == "relevant_memory" || candidate.Kind == "relevant_memory_reference" {
			previousMemories = append([]map[string]any(nil), selectedMemories...)
		}
		switch candidate.Kind {
		case "character_names":
			selectedCharacterNames = sliceFromAny(candidate.Value["entries"])
		case "relevant_memory", "relevant_memory_reference":
			selectMemory(candidate)
		case "relevant_memory_source_turn":
			selectedAuxiliaryContext = append(selectedAuxiliaryContext, candidate.Messages...)
		case "critic_archive_ledger":
			selectedLedgerItems = append(selectedLedgerItems, candidate.Value)
		case "active_world_rule":
			selectedWorldRules = append(selectedWorldRules, candidate.Value)
		}
		used = measure()
		if used > budget {
			attemptedChars := used - before
			switch candidate.Kind {
			case "character_names":
				selectedCharacterNames = nil
			case "relevant_memory", "relevant_memory_reference":
				selectedMemories = previousMemories
			case "relevant_memory_source_turn":
				selectedAuxiliaryContext = selectedAuxiliaryContext[:len(selectedAuxiliaryContext)-len(candidate.Messages)]
			case "critic_archive_ledger":
				selectedLedgerItems = selectedLedgerItems[:len(selectedLedgerItems)-1]
			case "active_world_rule":
				selectedWorldRules = selectedWorldRules[:len(selectedWorldRules)-1]
			}
			used = before
			excluded = append(excluded, map[string]any{
				"kind": candidate.Kind, "id": candidate.ID, "reason": "auxiliary_input_budget_exhausted",
				"candidate_chars": maxInt(attemptedChars, 0),
			})
			continue
		}
		if candidate.Kind == "relevant_memory" {
			selectedMemoryTurns[candidate.TurnIndex] = true
		}
		selected = append(selected, map[string]any{
			"kind": candidate.Kind, "id": candidate.ID, "chars": used - before,
			"relevance": candidate.Relevance,
		})
	}
	selectedContext = append(selectedContext, selectedAuxiliaryContext...)
	trace := map[string]any{
		"contract_version":                       "critic_input_selection.v1",
		"budget_source":                          policy.Source,
		"configured_context_chars":               policy.ConfiguredChars,
		"ledger_budget_chars":                    policy.LedgerChars,
		"auxiliary_budget_chars":                 budget,
		"auxiliary_base_chars":                   baseChars,
		"auxiliary_selected_chars":               used,
		"auxiliary_remaining_chars":              maxInt(budget-used, 0),
		"selected":                               selected,
		"excluded":                               excluded,
		"truncated":                              truncated,
		"selected_count":                         len(selected),
		"excluded_count":                         len(excluded),
		"truncated_count":                        len(truncated),
		"partial_item_truncation":                false,
		"current_turn_bounded":                   false,
		"previous_turn_bounded":                  false,
		"selection_query_includes_previous_turn": len(mandatoryContext) > 0,
	}
	ledger := buildLedger()
	covered := map[string]bool{}
	for _, memory := range selectedMemories {
		for _, lane := range []string{"recorded_state_claims", "recorded_pending_threads"} {
			for _, raw := range sliceFromAny(memory[lane]) {
				covered[referenceIdentity(mapFromAny(raw))] = true
			}
		}
	}
	// Structural identity support is separate from the optional reference cards.
	// It neither competes for their budget nor asserts which attribute changed.
	// The inputs are the same already-read PUBLIC projections as the cards.
	beforeIndex := mustCompactJSON(ledger)
	index, indexTrace := buildCompleteTurnCriticIdentityIndex(latestReferences, referenceTurns, covered, query, selectionQuery, ledger, budget)
	if index != nil {
		if ledger == nil {
			ledger = map[string]any{}
		}
		ledger["existing_identity_index"] = index
	}
	indexChars := len([]rune(mustCompactJSON(ledger))) - len([]rune(beforeIndex))
	trace["identity_index_chars"] = indexChars
	trace["identity_index_budget_class"] = "structural_identity_support"
	trace["identity_index_budget_chars"] = budget
	trace["identity_index_selection"] = indexTrace
	trace["total_support_chars"] = used + indexChars
	return selectedContext, ledger, trace
}
