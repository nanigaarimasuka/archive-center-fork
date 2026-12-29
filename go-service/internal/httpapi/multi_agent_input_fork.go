package httpapi

import (
	"maps"
	"math"
	"sort"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/dto"
)

// multiAgentInput is what one role of the memory selection reads: its own
// candidates, evidence its question found elsewhere, and how to answer.
func multiAgentInput(role string, facts []prepareTurnPriorityMemoryCandidate, summaries []prepareTurnPriorityTurnSummaryCandidate, req dto.PrepareTurnRequest, cfg multiAgentSettings, capChars, maxItems int, laneCaps map[string]int, context ...map[string]any) map[string]any {
	run := &multiAgentInputRun{role: role, req: req, cfg: cfg, inputCap: cfg.CandidateChars, summaries: summaries}
	if run.inputCap <= 0 {
		run.inputCap = 64000
	}
	if len(context) > 0 {
		run.readContext(context[0])
	}
	if run.refs == nil {
		run.refs = multiAgentReferences(facts, summaries, run.lore, nil)
	}
	run.orderFacts(facts)
	run.groupItems()
	run.choose()
	input := run.input()
	input["budgets"] = run.budgets(capChars, maxItems, laneCaps[role])
	return input
}

// The items of a role are in four groups. Selection stays in the first two.
// The other groups are reading evidence found by this role's own question,
// within the same input budget.
const (
	multiAgentOwnFacts = iota
	multiAgentOwnTexts // turn summaries, or the lorebook of the world role
	multiAgentFoundFacts
	multiAgentFoundSummaries
	multiAgentGroupCount
)

type multiAgentInputRun struct {
	role      string
	req       dto.PrepareTurnRequest
	cfg       multiAgentSettings
	inputCap  int
	facts     []prepareTurnPriorityMemoryCandidate
	summaries []prepareTurnPriorityTurnSummaryCandidate

	context               map[string]any
	refs                  map[string]string
	searchEvidenceRanks   map[string]float64
	knownCurrentRelevance map[string]float64
	lore                  []map[string]any
	loreBudget            int

	groups  [multiAgentGroupCount][]multiAgentInputItem
	chosen  [multiAgentGroupCount][]map[string]any
	chars   int
	omitted int
}

func (run *multiAgentInputRun) readContext(context map[string]any) {
	run.context = context
	run.refs, _ = context["candidate_refs"].(map[string]string)
	run.searchEvidenceRanks, _ = context["search_evidence_ranks"].(map[string]float64)
	run.knownCurrentRelevance, _ = context["current_relevance_by_text"].(map[string]float64)
	if run.role == "world_state" {
		run.lore, _ = context["lorebook_candidates"].([]map[string]any)
		run.loreBudget = intFromAny(context["lorebook_budget_chars"], 0)
	}
}

// orderFacts puts the facts in reading order. It reorders only this reading
// copy; source scores and final selection retain their existing owners.
func (run *multiAgentInputRun) orderFacts(facts []prepareTurnPriorityMemoryCandidate) {
	run.facts = append([]prepareTurnPriorityMemoryCandidate(nil), facts...)
	if currentInput := strings.TrimSpace(stringPtrValue(run.req.RawUserInput, "")); currentInput != "" && run.searchEvidenceRanks == nil {
		readingScore := run.readingScores(currentInput)
		sort.SliceStable(run.facts, func(i, j int) bool {
			return readingScore[run.facts[i].CanonicalFactID] > readingScore[run.facts[j].CanonicalFactID]
		})
	}
	// Offer each complete source context before another detail of that same
	// context. Supplemental evidence ranks and retained selections apply below.
	contextDepth, depths := map[string]int{}, map[string]int{}
	for _, c := range run.facts {
		key := c.CanonicalFactID
		if c.Minimum != nil {
			key = c.Minimum.Group
		}
		depths[c.CanonicalFactID] = contextDepth[key]
		contextDepth[key]++
	}
	sort.SliceStable(run.facts, func(i, j int) bool {
		return depths[run.facts[i].CanonicalFactID] < depths[run.facts[j].CanonicalFactID]
	})
}

// readingScores balances the current input with recalled context for the first
// reading, without weakening a precise semantic match.
func (run *multiAgentInputRun) readingScores(currentInput string) map[string]float64 {
	scoreCurrent := prepareTurnPriorityRelevanceScorer(nil, currentInput)
	currentRelevance := func(text string) float64 {
		if value, ok := run.knownCurrentRelevance[text]; ok {
			return value
		}
		return scoreCurrent(text)
	}
	scores := map[string]float64{}
	for _, c := range run.facts {
		current := currentRelevance(c.CompleteText)
		if c.Minimum != nil {
			current = math.Max(current, currentRelevance(c.Minimum.Meaning))
		}
		relevance := (current + c.Relevance) / 2
		if c.SemanticUnitID != "" {
			relevance = math.Max(relevance, c.Relevance)
		}
		scores[c.CanonicalFactID] = prepareTurnPriorityScore(relevance, c.Importance, c.Recency, c.ContinuityBonus, c.StructuredBias)
	}
	return scores
}

// groupItems sorts the facts, summaries and lorebook entries into the groups.
// A fact's item is built only when it is chosen: most are not, and each
// carries its whole reading.
func (run *multiAgentInputRun) groupItems() {
	add := func(group int, item multiAgentInputItem) { run.groups[group] = append(run.groups[group], item) }
	for _, c := range run.facts {
		if c.Lane == run.role {
			add(multiAgentOwnFacts, multiAgentLazyFactItem(c, run.refs))
		} else if _, matched := run.searchEvidenceRanks[c.CanonicalFactID]; matched && multiAgentPublicEvidence(c) {
			add(multiAgentFoundFacts, multiAgentLazyFactItem(c, run.refs))
		}
	}
	for _, c := range run.summaries {
		if run.role == "event_recent" {
			add(multiAgentOwnTexts, run.summaryItem(c))
		} else if _, matched := run.searchEvidenceRanks[c.SummaryID]; matched {
			add(multiAgentFoundSummaries, run.summaryItem(c))
		}
	}
	for _, found := range [][]multiAgentInputItem{run.groups[multiAgentFoundFacts], run.groups[multiAgentFoundSummaries]} {
		sort.SliceStable(found, func(i, j int) bool {
			return run.searchEvidenceRanks[found[i].id] > run.searchEvidenceRanks[found[j].id]
		})
	}
	for _, c := range run.lore {
		item := maps.Clone(c)
		if item == nil {
			item = map[string]any{}
		}
		item["ref"] = run.refs[extractionStringFromAny(c["id"])]
		if label := extractionStringFromAny(c["label"]); label != "" {
			item["label"] = extractionStringFromAny(item["ref"]) + " · " + label
		}
		add(multiAgentOwnTexts, multiAgentEagerItem(item))
	}
}

// summaryItem is a turn summary as read. Summaries already come from the
// scoped public-memory projection.
func (run *multiAgentInputRun) summaryItem(c prepareTurnPriorityTurnSummaryCandidate) multiAgentInputItem {
	text := c.CompleteText
	if c.Minimum != nil {
		text = c.Minimum.text()
	}
	item := map[string]any{"ref": run.refs[c.SummaryID], "id": c.SummaryID, "source_ref": c.SourceRef, "text": text, "source_turn": c.SourceTurn}
	if len(c.KnowledgeBoundaries) > 0 {
		item["knowledge_boundaries"] = c.KnowledgeBoundaries
	}
	return multiAgentEagerItem(item)
}

// groupLimits shares the input budget among the groups that have items, each
// getting room for its shortest item if all of those fit.
func (run *multiAgentInputRun) groupLimits() (limits [multiAgentGroupCount]int) {
	var minimum [multiAgentGroupCount]int
	remainingGroups, minimumTotal := 0, 0
	for g, items := range run.groups {
		if len(items) > 0 {
			remainingGroups++
			minimum[g] = run.inputCap + 1
			for _, item := range items {
				minimum[g] = min(minimum[g], item.chars)
			}
			minimumTotal += minimum[g]
		}
	}
	remaining, remainingMinimum := run.inputCap, minimumTotal
	for g, items := range run.groups {
		if len(items) == 0 {
			continue
		}
		remainingMinimum -= minimum[g]
		limits[g] = remaining / remainingGroups
		if minimumTotal <= run.inputCap {
			limits[g] = min(max(limits[g], minimum[g]), remaining-remainingMinimum)
		}
		remaining -= limits[g]
		remainingGroups--
	}
	return limits
}

// choose takes the items that fit: first what was chosen before, then each
// group within its limit, then whatever still fits the whole budget.
func (run *multiAgentInputRun) choose() {
	limits := run.groupLimits()
	var selected [multiAgentGroupCount][]bool
	var used [multiAgentGroupCount]int
	take := func(g, i int) {
		n := run.groups[g][i].chars
		selected[g][i], used[g], run.chars = true, used[g]+n, run.chars+n
	}
	retained, _ := run.context["retained_ids"].(map[string]bool)
	for g, items := range run.groups {
		selected[g] = make([]bool, len(items))
		// These sources already fitted the first packet. A changed group split
		// in the supplement cannot remove an editor's earlier selections.
		for i, item := range items {
			if retained[item.id] {
				take(g, i)
			}
		}
	}
	for g, items := range run.groups {
		for i, item := range items {
			if !selected[g][i] && used[g]+item.chars <= limits[g] && run.chars+item.chars <= run.inputCap {
				take(g, i)
			}
		}
	}
	for g, items := range run.groups {
		if g == multiAgentOwnTexts && run.role == "world_state" && boolFromAny(run.context["supplemental_lore_review"]) {
			continue
		}
		for i, item := range items {
			if !selected[g][i] && run.chars+item.chars <= run.inputCap {
				take(g, i)
			}
		}
	}
	for g, items := range run.groups {
		run.chosen[g] = []map[string]any{}
		for i, item := range items {
			if selected[g][i] {
				run.chosen[g] = append(run.chosen[g], item.get())
			} else {
				run.omitted++
			}
		}
	}
}

func (run *multiAgentInputRun) input() map[string]any {
	summaryItems := []map[string]any{}
	if run.role == "event_recent" {
		summaryItems = run.chosen[multiAgentOwnTexts]
	}
	recent := prepareTurnRecentConversationQueries(run.req.Messages, prepareTurnRecentConversationReferenceLimit(run.req.Settings))
	input := map[string]any{
		"contract_version":        multiAgentContract,
		"role":                    run.role,
		"current_input":           stringPtrValue(run.req.RawUserInput, ""),
		"recent_conversation":     recent,
		"candidates":              run.chosen[multiAgentOwnFacts],
		"turn_summaries":          summaryItems,
		"input_candidate_chars":   run.chars,
		"omitted_candidate_count": run.omitted,
		"role_keys":               multiAgentRoles,
		"selectable_refs":         run.selectableRefs(),
		"public_handoff_refs":     run.publicRefs(),
		"candidate_counts":        run.counts(len(summaryItems)),
		"reference_format":        run.referenceFormat(),
	}
	if note := run.context["story_time_note"]; note != nil {
		input["story_time_note"] = note
	}
	if reading, ok := run.context["recent_conversation_reading"]; ok {
		input["recent_conversation_reading"] = reading
	}
	if run.cfg.Enabled {
		// LLM editors retain the configured original conversations for revision.
		// Jev-only reading keeps its existing compact projection.
		input["recent_conversation_reading"] = recent
		input["recent_context_policy"] = "full_configured"
	}
	if run.searchEvidenceRanks != nil {
		input["search_evidence"] = append(run.chosen[multiAgentFoundFacts], run.chosen[multiAgentFoundSummaries]...)
	}
	if run.lore != nil {
		input["lorebook_candidates"] = run.chosen[multiAgentOwnTexts]
	}
	return input
}

func (run *multiAgentInputRun) budgets(capChars, maxItems, laneChars int) map[string]any {
	budgets := map[string]any{
		"candidate_chars":                run.inputCap,
		"max_items_per_group":            nil,
		"core_priority_target_per_group": maxItems,
		"search_queries":                 1,
		"analysis_rounds":                2,
	}
	if run.cfg.Enabled {
		budgets["go_baseline_lane_chars"], budgets["go_baseline_delivery_chars"] = laneChars, capChars
		budgets["delivery_policy"] = "editor_ordered_evidence"
	} else {
		budgets["lane_chars"], budgets["global_delivery_chars"] = laneChars, capChars
	}
	if run.lore != nil {
		budgets["lorebook_delivery_chars"] = run.loreBudget
	}
	return budgets
}

// selectableRefs are the references the role may answer with.
func (run *multiAgentInputRun) selectableRefs() map[string][]string {
	refs := map[string][]string{"selected_ids": {}, "selected_summary_ids": {}, "selected_lorebook_refs": {}}
	add := func(key string, items []map[string]any) {
		for _, item := range items {
			refs[key] = append(refs[key], extractionStringFromAny(item["ref"]))
		}
	}
	add("selected_ids", run.chosen[multiAgentOwnFacts])
	if run.role == "world_state" {
		add("selected_lorebook_refs", run.chosen[multiAgentOwnTexts])
	} else {
		add("selected_summary_ids", run.chosen[multiAgentOwnTexts])
	}
	return refs
}

// publicRefs are the references the role may hand to another role.
func (run *multiAgentInputRun) publicRefs() []string {
	public := map[string]bool{}
	for _, c := range run.facts {
		public[c.CanonicalFactID] = multiAgentPublicEvidence(c)
	}
	refs := []string{}
	for _, group := range []int{multiAgentOwnFacts, multiAgentFoundFacts} {
		for _, item := range run.chosen[group] {
			if public[extractionStringFromAny(item["id"])] {
				refs = append(refs, extractionStringFromAny(item["ref"]))
			}
		}
	}
	return refs
}

func (run *multiAgentInputRun) counts(summariesSupplied int) map[string]int {
	counts := map[string]int{
		"facts_available":          len(run.groups[multiAgentOwnFacts]),
		"facts_supplied":           len(run.chosen[multiAgentOwnFacts]),
		"turn_summaries_available": 0,
		"turn_summaries_supplied":  summariesSupplied,
		"lorebook_available":       len(run.lore),
		"lorebook_supplied":        0,
	}
	if run.role == "event_recent" {
		counts["turn_summaries_available"] = len(run.groups[multiAgentOwnTexts])
	}
	if run.searchEvidenceRanks != nil {
		counts["search_facts_available"], counts["search_facts_supplied"] = len(run.groups[multiAgentFoundFacts]), len(run.chosen[multiAgentFoundFacts])
		counts["search_summaries_available"], counts["search_summaries_supplied"] = len(run.groups[multiAgentFoundSummaries]), len(run.chosen[multiAgentFoundSummaries])
	}
	if run.lore != nil {
		counts["lorebook_supplied"] = len(run.chosen[multiAgentOwnTexts])
	}
	return counts
}

// referenceFormat explains the input's fields and references to the role. It
// describes existing provenance independently of editable task prompts.
func (run *multiAgentInputRun) referenceFormat() map[string]any {
	format := map[string]any{
		"selected_ids":         "F refs from candidates",
		"selected_summary_ids": "S refs from turn_summaries (event_recent)",
		"reasons":              "Keys use the selected ref. One brief sentence gives the scene connection or relevant change; the exact evidence is supplied separately.",
		"related_requests":     "Send refs from your public_handoff_refs; reason asks the target role to examine its own evidence. Do not use the recipient's refs as the evidence you are sending.",
		"canonical_ids":        "Exact supplied full IDs are also accepted; refs remain stable in this request.",
		"selection_budget":     "core_priority_target_per_group is a priority target, not a maximum item count. Preserve whole supporting details within lane_chars and global_delivery_chars; max_items_per_group is null. Each reference names its original source/value, including different observations of the same state field.",
		"minimum_context":      "Candidate text includes its minimum source context before selection. context_refs are facts read with it, not additional AI choices. minimum_chars includes its source heading; shared context is counted once when contiguous. An independent supplement is selectable only when listed in the matching selectable_refs array for this role; search_evidence and related_evidence remain reading support. Keep scope, direction, negation and conditions together; old recollections are not present-world facts.",
		// A character-state row is a merged snapshot, not a per-field event
		// timestamp.
		"source_turn":         "Conversation turn of the source observation; story/event time is stated in its text when available. Character field readings identify their observation separately from the containing cumulative snapshot update. A snapshot update does not date each field. Linked current state and evidence qualify the retained historical value. Zero means the source observation turn is unknown.",
		"recent_conversation": "Latest completed conversations, newest first, up to settings.recent_conversation_reference_count; each Text includes the observed user input and assistant response when available. current_input is supplied separately.",
	}
	if run.cfg.Enabled {
		format["reasons"] = "Use selected refs as keys. Explain the evidence-backed connection, observed change, qualifying condition or attributed uncertainty as fully as needed. Simple facts need no extra explanation."
		format["selection_budget"] = "candidate_chars is the reading allocation. go_baseline_* describes ordinary Go delivery for comparison, not a cap on LLM editor selections. Preserve sufficient whole evidence, conditions and source-linked changes in your chosen order. Reasons are additional attributed interpretation. Independent lorebook/body allocations still apply."
	}
	if run.searchEvidenceRanks != nil {
		format["search_evidence"] = "Public evidence matched by your own search_results questions, for interpreting your assigned candidates. These F/S refs retain original source text and turn; selectable lists remain candidates, turn_summaries and lorebook_candidates. Explain observed changes in your selection reasons."
	}
	if run.lore != nil {
		format["selected_lorebook_refs"] = "Copy the L ref beside the chosen entry's label and text. [] means no Archive Center lorebook reference is needed; omit when not assessed. This selection is independent from selected_ids."
	}
	return format
}
