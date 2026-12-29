package httpapi

import (
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

const prepareTurnLorebookHeader = "[Archive Center — Lorebook Reference]"

// finalizePrepareTurnLorebookReference chooses which of the found lorebook
// entries are delivered: those the AI chose, or else the most relevant ones
// that the request does not hold yet, as far as the budget goes.
func finalizePrepareTurnLorebookReference(
	result *prepareTurnLorebookReferenceResult,
	rawUserInput string,
	messages []map[string]any,
	deliveredContextTexts []string,
	injectionEnabled bool,
	budgetChars int,
) {
	if result == nil || result.Mode != prepareTurnLorebookModeReferenceAssist || result.Status == "unavailable" {
		return
	}
	if result.ScopeStatus != "observed" {
		result.Status = "deferred"
		result.ReasonCode = "lorebook_reference_scope_not_fully_observed"
		return
	}
	if len(result.candidates) == 0 {
		return
	}
	result.BudgetChars = max(budgetChars, 0)
	run := newPrepareTurnLorebookSelection(result)
	run.groupCandidates(prepareTurnLorebookObservedTexts(rawUserInput, messages, deliveredContextTexts))
	if !run.ai {
		run.keepMostRelevant()
	}
	result.SelectedCount = len(run.groups)
	if len(run.groups) > 0 {
		lines := make([]string, len(run.groups))
		for i, group := range run.groups {
			lines[i] = "- " + group.text
		}
		result.SelectedChars = prepareTurnLorebookChars(lines)
	}
	switch {
	case len(run.groups) == 0:
		result.Status, result.ReasonCode = "empty", run.emptyReason()
	case !injectionEnabled:
		run.deferAll("lorebook_reference_injection_disabled", "deferred_injection_disabled")
	case result.BudgetChars == 0:
		result.BudgetDeferredCount = len(run.groups)
		run.deferAll("lorebook_reference_budget_zero", "deferred_budget_zero")
	default:
		run.deliver()
	}
}

// prepareTurnLorebookObservedText is a text the model gets anyway, normalized.
type prepareTurnLorebookObservedText struct {
	source string
	text   string
}

func prepareTurnLorebookObservedTexts(rawUserInput string, messages []map[string]any, delivered []string) []prepareTurnLorebookObservedText {
	observed := make([]prepareTurnLorebookObservedText, 0, len(messages)+len(delivered)+1)
	add := func(source, text string) {
		if text = normalizePrepareTurnLorebookText(text); text != "" {
			observed = append(observed, prepareTurnLorebookObservedText{source, text})
		}
	}
	add("current_user_input", rawUserInput)
	for _, message := range messages {
		add("risu_request_message", extractionStringFromAny(message["content"]))
	}
	for _, text := range delivered {
		add("archive_center_delivery", text)
	}
	return observed
}

// prepareTurnLorebookPresenceSource is where the normalized content is already
// there for the model, or empty.
func prepareTurnLorebookPresenceSource(content string, observed []prepareTurnLorebookObservedText) string {
	if content != "" {
		for _, item := range observed {
			if strings.Contains(item.text, content) {
				return item.source
			}
		}
	}
	return ""
}

// prepareTurnLorebookChars is the length of the reference with these lines.
func prepareTurnLorebookChars(lines []string) int {
	return utf8.RuneCountInString(prepareTurnLorebookHeader + "\n" + strings.Join(lines, "\n"))
}

// prepareTurnLorebookGroup is the candidates with the same content.
type prepareTurnLorebookGroup struct {
	text           string
	sourceRefs     []string
	candidates     []int
	keyMatched     bool
	contextOverlap int
}

type prepareTurnLorebookSelection struct {
	result *prepareTurnLorebookReferenceResult
	ai     bool           // the references were chosen before
	ranks  map[string]int // the chosen references' order
	groups []prepareTurnLorebookGroup
}

func newPrepareTurnLorebookSelection(result *prepareTurnLorebookReferenceResult) *prepareTurnLorebookSelection {
	run := &prepareTurnLorebookSelection{result: result, ai: result.preprocessingRefs != nil, ranks: map[string]int{}}
	result.SelectionSource = "go_default"
	if !run.ai {
		return run
	}
	result.SelectionSource = "ai"
	if result.preprocessingRanked {
		result.SelectionSource = "jev"
	}
	for rank, ref := range *result.preprocessingRefs {
		if _, exists := run.ranks[ref]; !exists {
			run.ranks[ref] = rank
		}
	}
	return run
}

// candidateOrder is the candidates' own order, with the chosen ones first in
// the order they were chosen.
func (run *prepareTurnLorebookSelection) candidateOrder() []int {
	order := make([]int, len(run.result.candidates))
	for i := range order {
		order[i] = i
	}
	if run.ai {
		sort.SliceStable(order, func(i, j int) bool {
			left, leftSelected := run.ranks[run.result.candidates[order[i]].EntryRef]
			right, rightSelected := run.ranks[run.result.candidates[order[j]].EntryRef]
			if leftSelected != rightSelected {
				return leftSelected
			}
			return left < right
		})
	}
	return order
}

// groupCandidates leaves out what was not chosen, is there already or does not
// fit the scene, and puts entries of the same content together.
func (run *prepareTurnLorebookSelection) groupCandidates(observed []prepareTurnLorebookObservedText) {
	result := run.result
	lines := []string{}
	groupOf := map[string]int{} // by content
	exclude := func(candidate int, disposition, source string) {
		result.DeferredCount++
		setPrepareTurnLorebookCandidateDisposition(result, candidate, disposition, source, false)
	}
	for _, index := range run.candidateOrder() {
		candidate := &result.candidates[index]
		text := strings.TrimSpace(candidate.Entry.Content)
		if text == "" {
			setPrepareTurnLorebookCandidateDisposition(result, index, "deferred_empty_content", "", false)
			continue
		}
		lines = append(lines, "- "+text)
		if _, selected := run.ranks[candidate.EntryRef]; run.ai && !selected {
			exclude(index, "excluded_ai_not_selected", "")
			continue
		}
		normalized := normalizePrepareTurnLorebookText(text)
		if source := prepareTurnLorebookPresenceSource(normalized, observed); source != "" {
			result.AlreadyPresentCount++
			exclude(index, "excluded_already_present", source)
			continue
		}
		keyMatched := len(candidate.MatchedKeys) > 0
		if !run.ai && !keyMatched && candidate.ContextOverlap == 0 {
			result.NoContextMatchCount++
			exclude(index, "excluded_no_context_match", "")
			continue
		}
		if at, exists := groupOf[normalized]; exists {
			group := &run.groups[at]
			group.sourceRefs = appendUniqueStringValues(group.sourceRefs, candidate.EntryRef)
			group.candidates = append(group.candidates, index)
			group.keyMatched = group.keyMatched || keyMatched
			group.contextOverlap = max(group.contextOverlap, candidate.ContextOverlap)
			result.CoalescedContentCount++
			continue
		}
		groupOf[normalized] = len(run.groups)
		run.groups = append(run.groups, prepareTurnLorebookGroup{
			text: text, sourceRefs: []string{candidate.EntryRef}, candidates: []int{index},
			keyMatched: keyMatched, contextOverlap: candidate.ContextOverlap,
		})
	}
	if len(lines) > 0 {
		result.CandidateChars = prepareTurnLorebookChars(lines)
	}
}

// keepMostRelevant sorts the groups and keeps those whose key was matched, or
// if there are none, those that share the most with the scene.
func (run *prepareTurnLorebookSelection) keepMostRelevant() {
	ordinal := func(group *prepareTurnLorebookGroup) int {
		return run.result.candidates[group.candidates[0]].Entry.EntryOrdinal
	}
	sort.SliceStable(run.groups, func(i, j int) bool {
		left, right := &run.groups[i], &run.groups[j]
		if left.keyMatched != right.keyMatched {
			return left.keyMatched
		}
		if left.contextOverlap != right.contextOverlap {
			return left.contextOverlap > right.contextOverlap
		}
		return ordinal(left) < ordinal(right)
	})
	anyKeyMatched, strongest := false, 0
	for _, group := range run.groups {
		anyKeyMatched = anyKeyMatched || group.keyMatched
		strongest = max(strongest, group.contextOverlap)
	}
	run.groups = slices.DeleteFunc(run.groups, func(group prepareTurnLorebookGroup) bool {
		if group.keyMatched || (!anyKeyMatched && group.contextOverlap == strongest) {
			return false
		}
		run.deferGroup(group, "excluded_below_relevance_frontier")
		return true
	})
}

func (run *prepareTurnLorebookSelection) deferGroup(group prepareTurnLorebookGroup, disposition string) {
	run.result.DeferredCount++
	for _, candidate := range group.candidates {
		setPrepareTurnLorebookCandidateDisposition(run.result, candidate, disposition, "", false)
	}
}

func (run *prepareTurnLorebookSelection) deferAll(reason, disposition string) {
	run.result.Status, run.result.ReasonCode = "deferred", reason
	for _, group := range run.groups {
		run.deferGroup(group, disposition)
	}
}

func (run *prepareTurnLorebookSelection) emptyReason() string {
	switch {
	case run.ai && len(run.ranks) == 0:
		return "lorebook_ai_selected_empty"
	case run.result.AlreadyPresentCount > 0 && run.result.NoContextMatchCount == 0:
		return "lorebook_relevant_context_already_present"
	case run.result.NoContextMatchCount > 0:
		return "lorebook_no_missing_context_match"
	}
	return "lorebook_no_candidates"
}

// deliver puts the groups that fit the budget into the reference. What an AI
// chose without ranking is delivered whole.
func (run *prepareTurnLorebookSelection) deliver() {
	result := run.result
	used, lines, budgetDeferred := 0, []string{}, 0
	for _, group := range run.groups {
		line := "- " + group.text
		additional := utf8.RuneCountInString(line) + 1 // with its line break
		if len(lines) == 0 {
			additional += utf8.RuneCountInString(prepareTurnLorebookHeader)
		}
		if used+additional > result.BudgetChars && (!run.ai || result.preprocessingRanked) {
			budgetDeferred++
			run.deferGroup(group, "deferred_budget_exhausted")
			continue
		}
		used += additional
		lines = append(lines, line)
		result.delivered = append(result.delivered, prepareTurnLorebookDeliveredItem{
			Text:       group.text,
			SourceRefs: append([]string(nil), group.sourceRefs...),
		})
		disposition := "delivered"
		for _, candidate := range group.candidates {
			if always := result.candidates[candidate].Entry.AlwaysActive; always != nil && *always {
				result.AlwaysActiveDeliveryCount++
			}
			setPrepareTurnLorebookCandidateDisposition(result, candidate, disposition, "", true)
			disposition = "delivered_shared_content"
		}
	}
	result.UsedChars, result.DeliveryChars = used, used
	result.DeliveryCount = len(result.delivered)
	result.BudgetDeferredCount = budgetDeferred
	if len(lines) == 0 {
		result.Status, result.ReasonCode = "deferred", "lorebook_reference_budget_exhausted"
		return
	}
	result.deliveryText = prepareTurnLorebookHeader + "\n" + strings.Join(lines, "\n")
	result.Status, result.ReasonCode = "ready", "lorebook_reference_delivered"
}
