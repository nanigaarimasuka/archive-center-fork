package httpapi

import (
	"crypto/sha256"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// prepareTurnDelivery chooses which of the ranked memories fit into the budgets
// of their groups, and renders them.
type prepareTurnDelivery struct {
	// The request.
	out              *prepareTurnInjectionAssembly
	maxChars         int
	maxItems         int
	budgetMode       string
	budgets          map[string]int
	selection        prepareTurnMemorySelectionContext
	resolved         []prepareTurnPriorityMemoryCandidate
	turnSummaries    []prepareTurnPriorityTurnSummaryCandidate
	superseded       []prepareTurnPriorityMemoryCandidate
	identityMetadata []prepareTurnPriorityIdentityMetadata

	// From setBudgets.
	deliveryCap              int
	bodyCap                  int
	secretCap                int
	deliveryOrder            []string
	query                    string
	querySource              string
	querySet                 []string
	semanticFacts            []prepareTurnPrioritySemanticFact
	laneCaps                 map[string]int
	configuredLaneBudgets    map[string]int
	directItems              []string
	laneReservations         map[string]int
	identityMetadataByEntity map[string][]int

	// From startSelection.
	selected                 map[string][]string
	layouts                  map[string]*prepareTurnMemoryReadingLayout
	currentParts             map[prepareTurnMemoryPartIdentity]bool
	currentLookup            *prepareTurnCurrentPartLookup
	deliveryPartsByForm      map[*prepareTurnMemoryForm][]*prepareTurnMemoryFormPart
	deliveredParts           map[*prepareTurnMemoryFormPart]*prepareTurnMemoryFormPart
	distinctDeliveryParts    map[*prepareTurnMemoryForm]bool
	usedGlobal               int
	usedByLane               map[string]int
	authoritySelected        int
	authorityCandidateCount  int
	authorityCandidateChars  int
	authorityDeferredReasons map[string]int
	authorityExactKeys       map[string]bool
	authorityLaneKeys        map[string]bool
	selectedProtectedFacts   map[string]bool
	protectedFactDuplicates  int
	priorityExactKeys        map[string]bool
	borrowing                bool
	protectedHasGuard        bool
	lineOrder                map[string]map[prepareTurnLineKey]int
	collapsedTexts           map[prepareTurnTextStorage]string
	authorityRelevance       func(string) float64
	hasAuthorityTerms        bool
	sceneOwner               func(string) bool
	secretCandidates         int
	secretCandidateChars     int
	secretUnrelated          int
	secretBudgetDeferred     int

	// From selectAuthority.
	directRemaining []string

	// From groupCandidates.
	priorityFactSelected         int
	turnSummarySelected          int
	quotaEligible                map[string]int
	quotaSelected                map[string]int
	quotaDeferredByLimit         map[string]int
	guidanceByLane               map[string][]string
	guidanceSourceApplied        map[string]bool
	selectedTurnSummaryExactKeys map[string]bool
	selectedSummariesBySource    map[string]*prepareTurnPriorityTurnSummaryCandidate
	preprocessingRefs            map[string]string
	identityMetadataApplied      map[string]bool
	groups                       map[string][]prepareTurnDeliveryItem
	keys                         []string
	summaryRelevance             []float64

	// From renderGroups.
	prioritySelected int
	classes          []map[string]any
	bodyText         string
	mainParts        []string
	classEligible    map[string]int
	finalText        string
	secretUsed       int
	secretBudget     map[string]any

	// From describeItems.
	finalHash                 string
	priorityItems             []map[string]any
	selectedFactIDs           []string
	deliveredContextFactIDs   []string
	exclusionReasons          map[string]int
	priorityCandidateChars    int
	bodyCandidateChars        int
	bodySelectedCount         int
	projectionCounts          map[string]int
	turnSummaryItems          []map[string]any
	selectedTurnSummaryIDs    []string
	turnSummaryCandidateChars int
	identityMetadataItems     []map[string]any
	identityMetadataAttached  int
}

// budgetLane is the group whose budget the candidate uses.
//

func (run *prepareTurnDelivery) budgetLane(candidate prepareTurnPriorityMemoryCandidate) string {
	if run.bodyCap > 0 && strings.HasPrefix(candidate.ProjectionSource, "body_tracking:") {
		return "body_tracking"
	}
	return candidate.Lane
}

// setBudgets works out the space of every group.
func (run *prepareTurnDelivery) setBudgets() {
	run.deliveryCap = maxInt(run.maxChars, 0)
	run.bodyCap = run.out.BodyTrackingBudgetChars
	run.secretCap = run.out.ProtectedSecretBudgetChars
	if run.secretCap <= 0 {
		run.secretCap = prepareTurnProtectedBudgetBaseChars
	}
	run.deliveryOrder = append([]string(nil), prepareTurnMemoryDeliveryOrder...)
	if run.bodyCap > 0 {
		run.deliveryOrder = append(run.deliveryOrder, "body_tracking")
	}

	if run.maxItems < 1 {
		run.maxItems = 1
	}
	run.query = strings.TrimSpace(run.selection.Query)
	run.querySource = strings.TrimSpace(run.selection.QuerySource)
	run.querySet = prepareTurnPriorityQuerySetFromAny(run.selection.QuerySet)
	if run.querySource == "" {
		run.querySource = "assembly_context"
	}
	run.semanticFacts = append([]prepareTurnPrioritySemanticFact(nil), run.selection.SemanticFacts...)
	if run.out.Preprocessing != nil {
		run.resolved, run.turnSummaries = clonePrepareTurnPriorityCandidatePool(run.out.Preprocessing.Candidates, run.out.Preprocessing.Summaries)
		multiAgentOrderCandidates(run.out.Preprocessing, run.resolved, run.turnSummaries)
	}
	run.laneCaps, run.configuredLaneBudgets = prepareTurnPriorityDeliveryCaps(run.deliveryCap, run.budgetMode, run.budgets)
	run.directItems = prepareTurnDropRawTurnEvidence(run.out, prepareTurnDeliveryItems(run.out.LatestDirectEvidenceText, run.out.DirectEvidenceText, run.out.ScopedVerbatimText, run.out.ContinuityCorrectionText))
	secretSeparatorReservation := 0
	if len(run.resolved)+len(run.turnSummaries)+len(run.directItems) > 0 {
		secretSeparatorReservation = 2
	}
	// A standalone protected section has no joining separator. Keep the existing
	// reservation when other delivery candidates can produce another section.
	run.laneCaps["protected_secret"] = maxInt(run.secretCap-secretSeparatorReservation, 0)
	// Reserve the measured separator inside the extra budget. Main memory never
	// borrows this space and body readings never consume the main allocation.
	if run.bodyCap > 0 {
		run.laneCaps["body_tracking"] = maxInt(run.bodyCap-2, 0)
	}
	run.laneReservations = map[string]int{}
	for lane, cap := range run.laneCaps {
		run.laneReservations[lane] = cap
	}
	run.identityMetadataByEntity = map[string][]int{}
	for index := range run.identityMetadata {
		if run.identityMetadata[index].EntityKey != "" {
			run.identityMetadataByEntity[run.identityMetadata[index].EntityKey] = append(run.identityMetadataByEntity[run.identityMetadata[index].EntityKey], index)
		}
	}
}

// deliveryParts are the parts a form is delivered with.
//

func (run *prepareTurnDelivery) deliveryParts(form *prepareTurnMemoryForm) []*prepareTurnMemoryFormPart {
	parts, ok := run.deliveryPartsByForm[form]
	if !ok {
		var distinct func() bool
		parts, distinct = form.delivery(run.deliveredParts)
		run.deliveryPartsByForm[form] = parts
		run.distinctDeliveryParts[form] = distinct()
	}
	return parts
}

// primeDeliveryParts prepares the parts of every candidate.
//
// Nearly every candidate's row is previewed; comparing the parts of their
// forms is most of that work and independent of the others.
func (run *prepareTurnDelivery) primeDeliveryParts() {
	forms, checks := []*prepareTurnMemoryForm{}, []func() bool{}
	add := func(form *prepareTurnMemoryForm) {
		if _, known := run.deliveryPartsByForm[form]; form != nil && !known {
			var check func() bool
			run.deliveryPartsByForm[form], check = form.delivery(run.deliveredParts)
			forms, checks = append(forms, form), append(checks, check)
		}
	}
	for index := range run.resolved {
		add(run.resolved[index].Minimum)
	}
	for index := range run.turnSummaries {
		add(run.turnSummaries[index].Minimum)
	}
	distinct := make([]bool, len(forms))
	prepareTurnParallelFor(len(forms), func(i int) { distinct[i] = checks[i]() })
	for i, form := range forms {
		run.distinctDeliveryParts[form] = distinct[i]
	}
}

// hasUndeliveredCurrentState tells whether the form holds a current state that no
// chosen row delivers yet.
//

func (run *prepareTurnDelivery) hasUndeliveredCurrentState(form *prepareTurnMemoryForm) bool {
	if form != nil {
		for _, part := range run.deliveryParts(form) {
			if strings.HasPrefix(part.Key, "@current/") && !run.currentParts[prepareTurnMemoryPartIdentity{part.Key, part.Text}] {
				return true
			}
		}
	}
	return false
}

// layoutFor is the reading layout of a group.
//

func (run *prepareTurnDelivery) layoutFor(lane string) *prepareTurnMemoryReadingLayout {
	if run.layouts[lane] == nil {
		run.layouts[lane] = &prepareTurnMemoryReadingLayout{currentParts: run.currentParts, currentLookup: run.currentLookup}
	}
	return run.layouts[lane]
}

// rememberLineOrder is the place a line keeps in its group.
//

func (run *prepareTurnDelivery) rememberLineOrder(lane string, line prepareTurnLineKey) int {
	if run.lineOrder[lane] == nil {
		run.lineOrder[lane] = map[prepareTurnLineKey]int{}
	}
	order, exists := run.lineOrder[lane][line]
	if !exists {
		order = len(run.lineOrder[lane])
		run.lineOrder[lane][line] = order
	}
	return order
}

// collapsedText is the text's key for finding equal texts.
//

func (run *prepareTurnDelivery) collapsedText(text string) string {
	stored := prepareTurnStorageOf(text)
	key, ok := run.collapsedTexts[stored]
	if !ok {
		key = collapseTextKey(text)
		run.collapsedTexts[stored] = key
	}
	return key
}

// appendedChars is the group's size once a line is added.
//
// Adding a line cannot change the already selected lines. Count only the
// additions; render each complete section once after selection, not for
// every candidate. Headers, trimmed lines and separators match the renderer.
func (run *prepareTurnDelivery) appendedChars(lane string, readingDelta int, guidance []string) int {
	count := run.usedByLane[lane] + readingDelta
	add := func(text string) {
		if text = strings.TrimSpace(text); text != "" {
			count += 1 + len([]rune(text))
		}
	}
	for _, text := range guidance {
		add(text)
	}
	if run.usedByLane[lane] == 0 && count > 0 {
		count += len([]rune("[" + prepareTurnMemoryDeliveryTitles[lane] + "]"))
		if lane == "protected_secret" && run.protectedHasGuard {
			count += 1 + len([]rune(strings.TrimSpace(prepareTurnProtectedCardGuard)))
		}
	}
	return count
}

// budgetReason is what a new group size adds to the total, and why it may not.
//

func (run *prepareTurnDelivery) budgetReason(lane string, newChars int) (int, string) {
	delta := newChars - run.usedByLane[lane]
	mainUsed := run.usedGlobal - run.usedByLane["body_tracking"] - run.usedByLane["protected_secret"]
	independent := lane == "body_tracking" || lane == "protected_secret"
	if !independent && run.usedByLane[lane] == 0 && newChars > 0 && mainUsed > 0 {
		delta += 2
	}
	if newChars > run.laneCaps[lane] {
		if lane == "protected_secret" {
			return delta, "protected_secret_char_budget_reached"
		}
		if lane == "body_tracking" {
			return delta, "body_tracking_char_budget_reached"
		}
		return delta, "memory_lane_char_budget_reached"
	}
	if !independent && mainUsed+delta > run.deliveryCap {
		return delta, "memory_char_budget_reached"
	}
	return delta, ""
}

// readingRoom leaves room for one more row.
//
// readingRoom is how much a row can add before budgetReason defers it, so
// that its preview can stop there.
func (run *prepareTurnDelivery) readingRoom(lane string, guidance []string) *int {
	used := run.appendedChars(lane, 1, guidance) - 1
	room := run.laneCaps[lane] - used
	if lane != "body_tracking" && lane != "protected_secret" {
		delta, _ := run.budgetReason(lane, used+1)
		mainUsed := run.usedGlobal - run.usedByLane["body_tracking"] - run.usedByLane["protected_secret"]
		room = min(room, run.deliveryCap-mainUsed-(delta-1))
	}
	return &room
}

// startSelection starts with nothing chosen.
func (run *prepareTurnDelivery) startSelection() {
	run.selected = map[string][]string{}
	run.layouts = map[string]*prepareTurnMemoryReadingLayout{}
	run.currentParts = map[prepareTurnMemoryPartIdentity]bool{}
	run.currentLookup = newPrepareTurnCurrentPartLookup()
	// A form's delivery parts depend only on the form, which is not changed
	// while rendering; rows read them without changing them.
	run.deliveryPartsByForm = map[*prepareTurnMemoryForm][]*prepareTurnMemoryFormPart{}
	run.deliveredParts = map[*prepareTurnMemoryFormPart]*prepareTurnMemoryFormPart{}
	run.distinctDeliveryParts = map[*prepareTurnMemoryForm]bool{}

	run.usedGlobal = 0
	run.usedByLane = map[string]int{}
	run.authorityDeferredReasons = map[string]int{}
	run.authorityExactKeys = map[string]bool{}
	run.authorityLaneKeys = map[string]bool{}
	run.selectedProtectedFacts = map[string]bool{}
	run.out.protectedKnownDuplicates = map[string]bool{}
	run.priorityExactKeys = map[string]bool{}
	run.protectedHasGuard = strings.Contains(run.out.ProtectedMemoryText, prepareTurnProtectedCardGuard)
	// A later budget pass must not change the original reading/selection order.
	run.lineOrder = map[string]map[prepareTurnLineKey]int{}

	// The same complete texts are collapsed several times per candidate.
	run.collapsedTexts = map[prepareTurnTextStorage]string{}

	// Rank authority content with one match per card word; ordinary candidate
	// scoring and the current-query/assembly-query choice remain unchanged.
	authorityQuery := run.query
	if len(run.querySet) > 0 {
		authorityQuery = run.querySet[0]
	}
	run.authorityRelevance = prepareTurnAuthorityRelevanceScorer(authorityQuery)
	run.hasAuthorityTerms = len(prepareTurnRecallTerms(normalizePrepareTurnEntityNeedle(authorityQuery))) > 0
	sceneEntities := append(stringsFromAny(run.out.Counts["directly_referenced_entities"]), stringsFromAny(run.out.Counts["stored_active_scene_entities"])...)
	// Sorting asks about the same few cards many times.
	run.sceneOwner = memoizedStringCheck(func(card string) bool {
		for _, field := range strings.Split(card, ";") {
			key, value, ok := strings.Cut(strings.TrimSpace(field), "=")
			if ok && (key == "owner" || key == "subject") {
				for _, name := range strings.Split(value, ",") {
					person := comparableEntityKey(prepareTurnCanonicalSurface(name, run.out.PriorityEntityAliases))
					for _, entity := range sceneEntities {
						if person != "" && person == comparableEntityKey(prepareTurnCanonicalSurface(entity, run.out.PriorityEntityAliases)) {
							return true
						}
					}
				}
				if prepareTurnAnyOwnerTokenMatches(prepareTurnOwnerTokens(value, value), strings.Join(append(sceneEntities, authorityQuery), "\n")) {
					return true
				}
			}
		}
		return false
	})
	run.secretCandidates, run.secretCandidateChars, run.secretUnrelated, run.secretBudgetDeferred = 0, 0, 0, 0
}

// appendAuthority chooses quotations or protected cards and returns those that did
// not fit.
//

func (run *prepareTurnDelivery) appendAuthority(lane string, items []string, preserveDistinctSourceOccurrences bool) []string {
	relevance := make(map[string]float64, len(items))
	subjectRelevance := make(map[string]float64, len(items))
	for _, item := range items {
		relevance[item] = run.authorityRelevance(item)
		for _, field := range strings.Split(item, ";") {
			if key, value, ok := strings.Cut(strings.TrimSpace(field), "="); ok && key == "subject" {
				subjectRelevance[item] = run.authorityRelevance(value)
				break
			}
		}
	}
	// Rank the recorded fact subject before its full content, then use scene
	// identity and observed row score for ties. No score formula or admission
	// condition changes. Direct evidence keeps its recall
	// order: the 24-scene live run showed lexical re-ranking displaced the
	// latest relevant quotes with older lines (test.27 lost 5 such facts).
	// Existing row scores break card-relevance ties; stable ties and
	// scoreless cards retain their original order, also on borrowing.
	sort.SliceStable(items, func(i, j int) bool {
		if lane != "protected_secret" {
			return false
		}
		if subjectRelevance[items[i]] != subjectRelevance[items[j]] {
			return subjectRelevance[items[i]] > subjectRelevance[items[j]]
		}
		if relevance[items[i]] != relevance[items[j]] {
			return relevance[items[i]] > relevance[items[j]]
		}
		if run.sceneOwner(items[i]) != run.sceneOwner(items[j]) {
			return run.sceneOwner(items[i])
		}
		left, leftOK := run.out.authoritySelectionScores[items[i]]
		right, rightOK := run.out.authoritySelectionScores[items[j]]
		if leftOK != rightOK {
			return leftOK
		}
		return left > right
	})
	deferred := []string{}
	factOccurrences := map[string]int{}
	for _, item := range items {
		factKey := ""
		if lane == "protected_secret" {
			keys := run.out.protectedFactKeys[item]
			occurrence := factOccurrences[item]
			factOccurrences[item]++
			if occurrence < len(keys) {
				factKey = keys[occurrence]
			}
		}
		exactKey := collapseTextKey(prepareTurnPriorityCleanLine(item))
		laneKey := lane + "\x1f" + exactKey
		if exactKey == "" || (!preserveDistinctSourceOccurrences && run.authorityLaneKeys[laneKey]) {
			if run.borrowing && exactKey != "" {
				run.authorityDeferredReasons["authority_exact_duplicate"]++
			}
			continue
		}
		if !run.borrowing {
			run.authorityCandidateCount++
			run.authorityCandidateChars += len([]rune(item))
		}
		if lane == "protected_secret" {
			run.secretCandidates++
			run.secretCandidateChars += len([]rune(item))
			if factKey != "" && run.selectedProtectedFacts[factKey] {
				run.protectedFactDuplicates++
				run.authorityDeferredReasons["same_source_protected_secret"]++
				if strings.HasPrefix(item, "- known |") {
					run.out.protectedKnownDuplicates[item] = true
				}
				continue
			}
			// Scene-owner/subject and content matches are alternative evidence
			// of relevance. An empty query is not a content match.
			if !run.sceneOwner(item) && (!run.hasAuthorityTerms || relevance[item] <= 0) {
				run.secretUnrelated++
				run.authorityDeferredReasons["protected_secret_not_scene_related"]++
				continue
			}
		}
		if run.borrowing && !preserveDistinctSourceOccurrences && run.priorityExactKeys[exactKey] {
			run.authorityDeferredReasons["authority_exact_duplicate"]++
			continue
		}
		rendered := item
		if lane == "protected_secret" {
			rendered = strings.ReplaceAll(item, prepareTurnProtectedCardGuard, "")
		}
		order := run.rememberLineOrder(lane, prepareTurnLineKey{text: rendered})
		edit := run.layoutFor(lane).preview(prepareTurnMemoryReadingRow{Order: order, Plain: rendered})
		newChars := run.appendedChars(lane, edit.delta, nil)
		delta, reason := run.budgetReason(lane, newChars)
		if reason != "" {
			deferred = append(deferred, item)
			if lane == "protected_secret" {
				run.secretBudgetDeferred++
			}
			if lane == "protected_secret" || run.budgetMode == "custom" || run.borrowing {
				run.authorityDeferredReasons[reason]++
			}
			continue
		}
		run.selected[lane] = append(run.selected[lane], rendered)
		run.layoutFor(lane).apply(edit)
		run.usedGlobal += delta
		run.usedByLane[lane] = newChars
		run.authoritySelected++
		run.authorityLaneKeys[laneKey] = true
		run.authorityExactKeys[exactKey] = true
		if factKey != "" {
			run.selectedProtectedFacts[factKey] = true
		}
	}
	return deferred
}

// selectAuthority chooses quotations and protected cards before anything else.
func (run *prepareTurnDelivery) selectAuthority() {
	run.directRemaining = run.appendAuthority("direct_evidence", run.directItems, false)
	// Repeated owner/kind/subject facts use the latest recorded boundary in the
	// grouping owner. Other facts and identity occurrences remain
	// authority material outside the optional-memory K competition.
	run.appendAuthority("protected_secret", prepareTurnDeliveryItems(run.out.ProtectedMemoryText), true)
}

// guidanceForCandidate are the reading instructions the candidate's source needs and
// that were not given yet.
//

func (run *prepareTurnDelivery) guidanceForCandidate(candidate *prepareTurnPriorityMemoryCandidate) []string {
	if candidate == nil || run.guidanceSourceApplied[candidate.SourceTable] {
		return nil
	}
	var sourceText string
	switch candidate.SourceTable {
	case "persona_memory_entries":
		sourceText = run.out.PersonaText
	case "protagonist_entity_memories":
		sourceText = run.out.CharacterPrivateText
	default:
		return nil
	}
	lines := []string{}
	for _, item := range prepareTurnDeliveryItems(sourceText) {
		if !strings.HasPrefix(strings.TrimSpace(item), "-") {
			lines = append(lines, item)
		}
	}
	return lines
}

// renderLaneItems puts the instructions of a group before its lines.
//

func (run *prepareTurnDelivery) renderLaneItems(lane string, items []string, extraGuidance []string) []string {
	combined := append([]string{}, run.guidanceByLane[lane]...)
	if lane == "protected_secret" && run.protectedHasGuard && len(items) > 0 {
		combined = append(combined, strings.TrimSpace(prepareTurnProtectedCardGuard))
	}
	combined = append(combined, extraGuidance...)
	return append(combined, items...)
}

// appendSummary adds a turn summary if it fits.
//

func (run *prepareTurnDelivery) appendSummary(index int) {
	summary := &run.turnSummaries[index]
	aiSelected := run.out.Preprocessing.usesAI("event_recent")
	if !multiAgentWants(run.out.Preprocessing, "event_recent", summary.SummaryID, true) {
		summary.SelectionStatus, summary.SelectionReason = "deferred", "ai_not_selected"
		if !aiSelected {
			summary.SelectionReason = "go_baseline_not_selected"
		}
		return
	}
	if run.out.Preprocessing == nil && run.authorityExactKeys[collapseTextKey(summary.CompleteText)] && !run.hasUndeliveredCurrentState(summary.Minimum) {
		summary.SelectionStatus = "deferred"
		summary.SelectionReason = "authority_exact_duplicate"
		return
	}
	if !run.borrowing {
		run.quotaEligible["turn_summary"]++
	}
	line := "- " + summary.CompleteText
	if summary.SourceTurn > 0 {
		line = fmt.Sprintf("- [turn %d] %s", summary.SourceTurn, summary.CompleteText)
	}
	if ref := run.preprocessingRefs[summary.SummaryID]; aiSelected && ref != "" {
		line = "- [" + ref + "] " + strings.TrimPrefix(line, "- ")
	}
	lane := "event_recent"
	order := run.rememberLineOrder(lane, prepareTurnLineKey{text: line})
	row := prepareTurnMemoryReadingRow{Order: order, Plain: line}
	if summary.Minimum != nil {
		form := summary.Minimum
		row.Group, row.Header, row.Parts, row.Ref = form.Group, fmt.Sprintf("[source turn %d]", summary.SourceTurn), run.deliveryParts(form), run.preprocessingRefs[summary.SummaryID]
		if run.distinctDeliveryParts[form] {
			row.distinctParts = row.Parts
		}
	}
	// Review-mode budgeting belongs to the request, even when a role keeps
	// its original recommendation after an unavailable Jev response.
	budgeted := run.out.Preprocessing == nil || run.out.Preprocessing.JevReview != nil || run.out.Preprocessing.usesJev("event_recent")
	if budgeted {
		row.room = run.readingRoom(lane, nil)
	}
	edit := run.layoutFor(lane).preview(row)
	newChars := run.appendedChars(lane, edit.delta, nil)
	delta, reason := run.budgetReason(lane, newChars)
	if reason != "" && budgeted {
		summary.SelectionStatus = "deferred"
		summary.SelectionReason = reason
		return
	}
	run.selected[lane] = append(run.selected[lane], line)
	run.layoutFor(lane).apply(edit)
	summary.RenderedText = strings.TrimPrefix(line, "- ")
	run.usedGlobal += delta
	run.usedByLane[lane] = newChars
	run.turnSummarySelected++
	run.quotaSelected["turn_summary"]++
	run.selectedTurnSummaryExactKeys[collapseTextKey(summary.CompleteText)] = true
	run.selectedSummariesBySource[summary.SourceRef] = summary
	run.priorityExactKeys[collapseTextKey(summary.CompleteText)] = true
	summary.SelectionStatus = "selected"
	summary.SelectionReason = "turn_summary_priority_rank"
	if aiSelected {
		summary.SelectionReason = "ai_recommendation"
	}
}

// linePrefixes are the reference and the source turn before a line.
//

func (run *prepareTurnDelivery) linePrefixes(candidate *prepareTurnPriorityMemoryCandidate) (refPrefix, turnPrefix string) {
	if candidate.SourceTurn > 0 {
		turnPrefix = "[source turn " + strconv.Itoa(candidate.SourceTurn) + "] "
		if candidate.SourceTable == "character_states" && !strings.HasSuffix(candidate.ProjectionSource, ":field_provenance") {
			turnPrefix = "[state snapshot turn " + strconv.Itoa(candidate.SourceTurn) + "; fields may be older] "
		}
	}
	if ref := run.preprocessingRefs[candidate.CanonicalFactID]; ref != "" && run.out.Preprocessing.usesAI(candidate.Lane) {
		refPrefix = "[" + ref + "] "
	}
	return refPrefix, turnPrefix
}

// appendFact adds a fact if it fits.
//

func (run *prepareTurnDelivery) appendFact(index int) {
	candidate := &run.resolved[index]
	lane := run.budgetLane(*candidate)
	aiSelected := run.out.Preprocessing.usesAI(candidate.Lane)
	if !multiAgentWants(run.out.Preprocessing, candidate.Lane, candidate.CanonicalFactID, false) {
		candidate.SelectionStatus, candidate.SelectionReason = "deferred", "ai_not_selected"
		if !aiSelected {
			candidate.SelectionReason = "go_baseline_not_selected"
		}
		return
	}
	if run.out.Preprocessing == nil && run.authorityExactKeys[run.collapsedText(candidate.CompleteText)] && !run.hasUndeliveredCurrentState(candidate.Minimum) {
		candidate.SelectionStatus = "deferred"
		candidate.SelectionReason = "authority_exact_duplicate"
		return
	}
	if run.out.Preprocessing == nil && run.selectedTurnSummaryExactKeys[run.collapsedText(candidate.CompleteText)] && !run.hasUndeliveredCurrentState(candidate.Minimum) {
		candidate.SelectionStatus = "deferred"
		candidate.SelectionReason = "turn_summary_exact_duplicate"
		return
	}
	if !run.borrowing {
		run.quotaEligible[candidate.Lane]++
	}
	// The long reading text is copied once, with all its prefixes.
	refPrefix, turnPrefix := run.linePrefixes(candidate)
	// A row with a reading is previewed from its parts, so its line is
	// rendered only when the candidate is delivered.
	line := ""
	var order int
	if candidate.Minimum != nil && candidate.Minimum.partsText {
		candidate.RenderedText = ""
		candidate.renderedPrefix, candidate.renderedLazy = refPrefix+turnPrefix, true
		order = run.rememberLineOrder(lane, prepareTurnLineKey{text: refPrefix + turnPrefix, form: candidate.Minimum})
	} else {
		line = "- " + refPrefix + turnPrefix + prepareTurnMemoryReadingText(*candidate)
		candidate.RenderedText = line[len("- "):]
		candidate.renderedLazy = false
		order = run.rememberLineOrder(lane, prepareTurnLineKey{text: line})
	}
	renderLine := func() {
		if candidate.renderedLazy {
			candidate.RenderedText, candidate.renderedLazy = candidate.renderedText(), false
			line = "- " + candidate.RenderedText
		}
	}
	extraGuidance := run.guidanceForCandidate(candidate)
	ref := ""
	if aiSelected {
		ref = run.preprocessingRefs[candidate.CanonicalFactID]
	}
	var rowParts []*prepareTurnMemoryFormPart
	if candidate.Minimum != nil {
		rowParts = run.deliveryParts(candidate.Minimum)
	}
	row := prepareTurnMemoryCandidateRowWithParts(*candidate, order, ref, line, rowParts)
	if candidate.Minimum != nil && run.distinctDeliveryParts[candidate.Minimum] {
		row.distinctParts = rowParts
	}
	// Keep the selected fact and its interpretation addressable, but reuse
	// an already delivered original from this exact stored source. Linked
	// state and additional qualifiers remain independent reading material.
	if summary := run.selectedSummariesBySource[candidate.SourceRef]; summary != nil && strings.TrimSpace(summary.CompleteText) == strings.TrimSpace(candidate.CompleteText) {
		remaining := []*prepareTurnMemoryFormPart{}
		for _, part := range row.Parts {
			if strings.HasPrefix(part.Key, "@") || !strings.Contains(summary.CompleteText, part.Text) {
				remaining = append(remaining, part)
			}
		}
		if candidate.Minimum == nil || len(remaining) != len(row.Parts) {
			original := fmt.Sprintf("turn %d summary", summary.SourceTurn)
			if summaryRef := run.preprocessingRefs[summary.SummaryID]; run.out.Preprocessing.usesAI("event_recent") && summaryRef != "" {
				original = "[" + summaryRef + "]"
			}
			row.Group = "summary-reference:" + candidate.CanonicalFactID
			row.Header, row.Ref = prepareTurnMemorySourceHeading(*candidate, true), ref
			row.Parts = append([]*prepareTurnMemoryFormPart{{Key: "/@original", Text: "Original already included in " + original + "."}}, remaining...)
		}
	}
	budgeted := run.out.Preprocessing == nil || run.out.Preprocessing.JevReview != nil || run.out.Preprocessing.usesJev(candidate.Lane) || lane == "body_tracking"
	if budgeted {
		row.room = run.readingRoom(lane, extraGuidance)
	}
	edit := run.layoutFor(lane).preview(row)
	row.room = nil
	newChars := run.appendedChars(lane, edit.delta, extraGuidance)
	delta, reason := run.budgetReason(lane, newChars)
	if reason != "" && budgeted {
		candidate.SelectionStatus = "deferred"
		candidate.SelectionReason = reason
		return
	}
	if lane != "body_tracking" && candidate.EntityKey != "" && !run.identityMetadataApplied[candidate.EntityKey] {
		metadataIndexes := run.identityMetadataByEntity[candidate.EntityKey]
		metadataText := []string{}
		seenMetadata := map[string]bool{}
		for _, metadataIndex := range metadataIndexes {
			text := strings.TrimSpace(run.identityMetadata[metadataIndex].Text)
			key := collapseTextKey(text)
			if text == "" || seenMetadata[key] {
				continue
			}
			seenMetadata[key] = true
			metadataText = append(metadataText, text)
		}
		if len(metadataText) > 0 {
			enrichedText := candidate.renderedText() + " | identity_metadata: " + strings.Join(metadataText, "; ")
			enrichedRow := row
			enrichedRow.Plain = "- " + enrichedText
			if candidate.Minimum != nil {
				enrichedRow.Parts = append(append([]*prepareTurnMemoryFormPart(nil), row.Parts...), &prepareTurnMemoryFormPart{Key: "identity_metadata", Text: "identity_metadata: " + strings.Join(metadataText, "; ")})
			}
			enrichedEdit := run.layoutFor(lane).preview(enrichedRow)
			enrichedChars := run.appendedChars(lane, enrichedEdit.delta, extraGuidance)
			enrichedDelta, enrichedReason := run.budgetReason(lane, enrichedChars)
			if enrichedReason == "" {
				candidate.RenderedText, candidate.renderedLazy = enrichedText, false
				candidate.IdentityMetadata = append([]string(nil), metadataText...)
				line = "- " + enrichedText
				newChars = enrichedChars
				delta = enrichedDelta
				edit = enrichedEdit
				run.identityMetadataApplied[candidate.EntityKey] = true
				for _, metadataIndex := range metadataIndexes {
					run.identityMetadata[metadataIndex].SelectionStatus = "attached"
					run.identityMetadata[metadataIndex].SelectionReason = "selected_fact_identity_support"
					run.identityMetadata[metadataIndex].AttachedFactID = candidate.CanonicalFactID
				}
			}
		}
	}
	if len(extraGuidance) > 0 {
		run.guidanceByLane[lane] = append(run.guidanceByLane[lane], extraGuidance...)
		run.guidanceSourceApplied[candidate.SourceTable] = true
	}
	renderLine()
	run.selected[lane] = append(run.selected[lane], line)
	candidate.RenderedText = strings.TrimPrefix(run.layoutFor(lane).apply(edit), "- ")
	if candidate.Minimum != nil {
		candidate.DeliveredContextRefs = append([]string(nil), candidate.Minimum.Refs...)
	}
	run.priorityExactKeys[run.collapsedText(candidate.CompleteText)] = true
	run.usedGlobal += delta
	run.usedByLane[lane] = newChars
	run.priorityFactSelected++
	run.quotaSelected[candidate.Lane]++
	candidate.SelectionStatus = "selected"
	candidate.SelectionReason = "lane_priority_rank"
	if aiSelected {
		candidate.SelectionReason = "ai_recommendation"
	}
}

// appendItem adds a summary or a fact, on the second pass only what waited for space.
//

func (run *prepareTurnDelivery) appendItem(item prepareTurnDeliveryItem) {
	if run.borrowing {
		reason := ""
		if item.summary {
			reason = run.turnSummaries[item.index].SelectionReason
		} else {
			reason = run.resolved[item.index].SelectionReason
		}
		// Retry only the entries waiting for character space. Already selected
		// rows and the existing AI/deduplication decisions are not reconsidered.
		if reason != "memory_lane_char_budget_reached" && reason != "memory_char_budget_reached" {
			return
		}
	}
	if item.summary {
		run.appendSummary(item.index)
	} else {
		run.appendFact(item.index)
	}
}

// groupCandidates sorts the summaries and facts into their groups.
func (run *prepareTurnDelivery) groupCandidates() {
	run.priorityFactSelected = 0
	run.turnSummarySelected = 0
	run.quotaEligible = map[string]int{}
	run.quotaSelected = map[string]int{}
	run.quotaDeferredByLimit = map[string]int{}
	run.guidanceByLane = map[string][]string{}
	run.guidanceSourceApplied = map[string]bool{}

	run.selectedTurnSummaryExactKeys = map[string]bool{}
	run.selectedSummariesBySource = map[string]*prepareTurnPriorityTurnSummaryCandidate{}
	run.preprocessingRefs = multiAgentSelectionReferences(run.out.Preprocessing)

	run.identityMetadataApplied = map[string]bool{}

	// Give every populated group its core turn before any group's overflow.
	// K is a priority target, not a second delivery ceiling after the budget.

	run.groups = map[string][]prepareTurnDeliveryItem{}
	for index, summary := range run.turnSummaries {
		run.groups["turn_summary"] = append(run.groups["turn_summary"], prepareTurnDeliveryItem{index, true, summary.FinalScore})
	}
	for index, candidate := range run.resolved {
		run.groups[candidate.Lane] = append(run.groups[candidate.Lane], prepareTurnDeliveryItem{index, false, candidate.FinalScore})
	}
	run.keys = append([]string{"turn_summary"}, multiAgentRoles...)

	run.summaryRelevance = prepareTurnOverflowSummaryRelevance(run.resolved, run.turnSummaries)
}

// overflowBelowFloor defers an item that is not relevant enough to use spare space.
//

func (run *prepareTurnDelivery) overflowBelowFloor(item prepareTurnDeliveryItem) bool {
	if item.summary {
		summary := &run.turnSummaries[item.index]
		if summary.SelectionStatus != "" || !prepareTurnOverflowBelowFloor(run.out, "event_recent", "event_recent", "memories", run.summaryRelevance[item.index]) {
			return false
		}
		summary.SelectionStatus, summary.SelectionReason = "deferred", "below_relevance_floor"
		return true
	}
	candidate := &run.resolved[item.index]
	if candidate.SelectionStatus != "" || !prepareTurnOverflowBelowFloor(run.out, candidate.Lane, run.budgetLane(*candidate), candidate.SourceTable, candidate.Relevance) {
		return false
	}
	candidate.SelectionStatus, candidate.SelectionReason = "deferred", "below_relevance_floor"
	return true
}

// selectPriorityItems adds the best items of every group, then the rest by score.
//

func (run *prepareTurnDelivery) selectPriorityItems() {
	coreRounds := 0
	for _, key := range run.keys {
		coreRounds = maxInt(coreRounds, minInt(run.maxItems, len(run.groups[key])))
	}
	for rank := 0; rank < coreRounds; rank++ {
		for _, key := range run.keys {
			if rank < len(run.groups[key]) {
				run.appendItem(run.groups[key][rank])
			}
		}
	}
	// Merge the remaining group heads by score. Each group keeps its existing
	// order, including an AI's explicit order even when its scores differ.
	positions := map[string]int{}
	for _, key := range run.keys {
		positions[key] = minInt(run.maxItems, len(run.groups[key]))
	}
	for {
		nextKey := ""
		for _, key := range run.keys {
			position := positions[key]
			if position < len(run.groups[key]) && (nextKey == "" || run.groups[key][position].score > run.groups[nextKey][positions[nextKey]].score) {
				nextKey = key
			}
		}
		if nextKey == "" {
			break
		}
		item := run.groups[nextKey][positions[nextKey]]
		positions[nextKey]++
		if !run.borrowing && run.overflowBelowFloor(item) {
			continue
		}
		run.appendItem(item)
	}
}

// fillBudgets chooses the items, first within the groups' budgets and then in the
// space left over.
func (run *prepareTurnDelivery) fillBudgets() {
	run.primeDeliveryParts()
	run.selectPriorityItems()
	if run.budgetMode != "custom" {
		run.borrowing = true
		for lane := range run.laneCaps {
			if lane != "body_tracking" && lane != "protected_secret" {
				run.laneCaps[lane] = run.deliveryCap
			}
		}
		run.selectPriorityItems()
		// Additional quotations use space left after the ordinary memory pass;
		// their initial share was already available before that pass.
		run.appendAuthority("direct_evidence", run.directRemaining, false)
	}
	byFactID := map[string]int{}
	for i := range run.resolved {
		byFactID[run.resolved[i].CanonicalFactID] = i
	}
	for lane, layout := range run.layouts {
		run.selected[lane] = layout.texts()
		for _, row := range layout.rows {
			if row.FactID != "" {
				run.resolved[byFactID[row.FactID]].RenderedText = strings.TrimPrefix(row.rendered, "- ")
			}
		}
	}
}

// renderGroups writes the text of the groups and describes each.
func (run *prepareTurnDelivery) renderGroups() {
	run.prioritySelected = run.priorityFactSelected + run.turnSummarySelected

	run.classes = []map[string]any{}
	parts := []string{}
	var secretText string
	run.bodyText, secretText = "", ""
	run.mainParts = []string{}
	run.classEligible = map[string]int{}
	classDeferred := map[string]int{}
	run.classEligible["event_recent"] += len(run.turnSummaries)
	for _, summary := range run.turnSummaries {
		if summary.SelectionStatus != "selected" {
			classDeferred["event_recent"]++
		}
	}
	for _, candidate := range run.resolved {
		run.classEligible[run.budgetLane(candidate)]++
		if candidate.SelectionStatus != "selected" {
			classDeferred[run.budgetLane(candidate)]++
		}
	}
	for _, candidate := range run.superseded {
		run.classEligible[run.budgetLane(candidate)]++
		classDeferred[run.budgetLane(candidate)]++
	}
	for _, lane := range run.deliveryOrder {
		text := makePrepareTurnSection("["+prepareTurnMemoryDeliveryTitles[lane]+"]", run.renderLaneItems(lane, run.selected[lane], nil))
		if lane == "body_tracking" {
			run.bodyText = text
		} else if lane == "protected_secret" {
			secretText = text
			run.classEligible[lane] = run.secretCandidates
			classDeferred[lane] = run.secretUnrelated + run.secretBudgetDeferred
		} else if text != "" {
			run.mainParts = append(run.mainParts, text)
		}
		selectionPolicy := "independent_lane_priority_score"
		if lane == "direct_evidence" || lane == "protected_secret" {
			selectionPolicy = "authority_exempt"
		} else if run.out.Preprocessing.usesJev(lane) {
			selectionPolicy = "jev_ranking_with_go_budget"
		} else if run.out.Preprocessing.usesAI(lane) {
			selectionPolicy = "ai_recommendation_order"
		} else if run.out.Preprocessing != nil {
			selectionPolicy = "go_baseline_selection"
		}
		if text != "" {
			parts = append(parts, text)
		}
		run.classes = append(run.classes, map[string]any{
			"key": lane, "title": prepareTurnMemoryDeliveryTitles[lane],
			"used_chars": run.usedByLane[lane], "eligible_count": run.classEligible[lane],
			"selected_count": len(run.selected[lane]), "deferred_count": classDeferred[lane],
			"selection_policy":     selectionPolicy,
			"budget_overrun_chars": maxInt(run.usedByLane[lane]-run.laneCaps[lane], 0),
			"reserved_chars":       run.laneReservations[lane], "configured_reserved_chars": run.configuredLaneBudgets[lane],
			"borrowed_chars": maxInt(run.usedByLane[lane]-run.laneReservations[lane], 0),
			"unused_chars":   maxInt(run.laneReservations[lane]-run.usedByLane[lane], 0), "text": nilIfEmpty(text),
		})
	}
	run.finalText = strings.Join(parts, "\n\n")
	run.secretUsed = len([]rune(secretText))
	secretSeparator := 0
	if run.secretUsed > 0 && len(parts) > 1 {
		secretSeparator = 2
	}
	run.secretUsed += secretSeparator
	run.secretBudget = map[string]any{
		"default_chars": prepareTurnProtectedBudgetBaseChars, "configured_chars": run.out.ProtectedSecretBudgetChars,
		"cap_chars": run.secretCap, "used_chars": run.secretUsed, "text_chars": len([]rune(secretText)), "separator_chars": secretSeparator,
		"candidate_count": run.secretCandidates, "candidate_chars": maxInt(run.secretCandidateChars, run.secretUsed),
		"selected_count": len(run.selected["protected_secret"]), "excluded_count": run.secretUnrelated + run.secretBudgetDeferred,
		"unrelated_count": run.secretUnrelated, "budget_deferred_count": run.secretBudgetDeferred,
		"same_source_duplicate_count": run.protectedFactDuplicates,
		"final_text":                  secretText, "relationship_to_main": "independent_additive_non_borrowing",
	}
	run.secretBudget["display_summary"] = fmt.Sprintf("비밀 별도 예산: %d/%d자 · 제외 카드: %d (내용 일치 없음 %d / 예산 %d)", run.secretUsed, run.secretCap, run.secretUnrelated+run.secretBudgetDeferred, run.secretUnrelated, run.secretBudgetDeferred)
	for _, class := range run.classes {
		if stringFromMap(class, "key") == "protected_secret" {
			class["borrowed_chars"] = 0
			class["reserved_chars"] = run.secretCap
			class["budget_summary"] = run.secretBudget["display_summary"]
		}
	}
}

// describeItems lists every candidate with why it was chosen or not.
func (run *prepareTurnDelivery) describeItems() {
	run.finalHash = fmt.Sprintf("%x", sha256.Sum256([]byte(run.finalText)))
	run.priorityItems = make([]map[string]any, 0, len(run.resolved)+len(run.superseded))
	run.selectedFactIDs = []string{}
	run.deliveredContextFactIDs = []string{}
	deliveredContextSeen := map[string]bool{}
	run.exclusionReasons = map[string]int{}
	run.bodyCandidateChars, run.bodySelectedCount = 0, 0
	run.projectionCounts = map[string]int{}
	resolvedItems := make([]map[string]any, len(run.resolved))
	prepareTurnParallelFor(len(run.resolved), func(i int) {
		exposeText := run.resolved[i].SourceTable != "protagonist_entity_memories" || run.resolved[i].SelectionStatus == "selected"
		resolvedItems[i] = run.out.preparation.candidateMap(run.resolved[i], exposeText)
	})
	for index, candidate := range run.resolved {
		if run.budgetLane(candidate) == "body_tracking" {
			run.bodyCandidateChars += candidate.Chars
			if candidate.SelectionStatus == "selected" {
				run.bodySelectedCount++
			}
		}
		run.priorityCandidateChars += candidate.Chars
		run.projectionCounts[candidate.ProjectionSource]++
		item := resolvedItems[index]
		item["delivery_lane"] = run.budgetLane(candidate)
		run.priorityItems = append(run.priorityItems, item)
		if candidate.SelectionStatus == "selected" {
			run.selectedFactIDs = append(run.selectedFactIDs, candidate.CanonicalFactID)
			for _, id := range candidate.DeliveredContextRefs {
				if !deliveredContextSeen[id] {
					deliveredContextSeen[id] = true
					run.deliveredContextFactIDs = append(run.deliveredContextFactIDs, id)
				}
			}
		} else if candidate.SelectionReason != "" {
			run.exclusionReasons[candidate.SelectionReason]++
		}
	}
	for _, candidate := range run.superseded {
		run.priorityCandidateChars += candidate.Chars
		run.projectionCounts[candidate.ProjectionSource]++
		exposeText := candidate.SourceTable != "protagonist_entity_memories"
		run.priorityItems = append(run.priorityItems, run.out.preparation.candidateMap(candidate, exposeText))
		run.exclusionReasons[candidate.SelectionReason]++
	}
	run.turnSummaryItems = make([]map[string]any, 0, len(run.turnSummaries))
	run.selectedTurnSummaryIDs = []string{}
	for _, summary := range run.turnSummaries {
		run.turnSummaryCandidateChars += summary.Chars
		run.turnSummaryItems = append(run.turnSummaryItems, prepareTurnPrioritySummaryMap(summary))
		if summary.SelectionStatus == "selected" {
			run.selectedTurnSummaryIDs = append(run.selectedTurnSummaryIDs, summary.SummaryID)
		} else if summary.SelectionReason != "" {
			run.exclusionReasons[summary.SelectionReason]++
		}
	}
	for reason, count := range run.authorityDeferredReasons {
		run.exclusionReasons[reason] += count
	}
	run.identityMetadataItems = make([]map[string]any, 0, len(run.identityMetadata))
	for _, metadata := range run.identityMetadata {
		if metadata.SelectionStatus == "attached" {
			run.identityMetadataAttached++
		}
		run.identityMetadataItems = append(run.identityMetadataItems, map[string]any{
			"text": metadata.Text, "entity_key": metadata.EntityKey,
			"source_table": metadata.SourceTable, "source_ref": metadata.SourceRef,
			"status": metadata.SelectionStatus, "reason": metadata.SelectionReason,
			"attached_fact_id": nilIfEmpty(metadata.AttachedFactID),
		})
	}
}

// plan counts it all up.
func (run *prepareTurnDelivery) plan() map[string]any {
	totalCandidateCount := len(run.turnSummaries) + len(run.resolved) + len(run.superseded) + run.authorityCandidateCount
	totalSelectedCount := run.prioritySelected + run.authoritySelected
	totalCandidateChars := maxInt(run.turnSummaryCandidateChars+run.priorityCandidateChars+run.authorityCandidateChars, len([]rune(run.finalText)))
	relevanceQueryCount := len(run.querySet)
	if relevanceQueryCount == 0 && run.query != "" {
		relevanceQueryCount = 1
	}
	quotaDeferredByBudget := map[string]int{}
	for _, summary := range run.turnSummaries {
		if summary.SelectionReason == "memory_char_budget_reached" || summary.SelectionReason == "memory_lane_char_budget_reached" {
			quotaDeferredByBudget["turn_summary"]++
		}
	}
	for _, candidate := range run.resolved {
		if candidate.SelectionReason == "memory_char_budget_reached" || candidate.SelectionReason == "memory_lane_char_budget_reached" {
			quotaDeferredByBudget[candidate.Lane]++
		}
	}
	quotaGroups := []map[string]any{}
	quotaCapacity := 0
	quotaKeys := append([]string{"turn_summary"}, prepareTurnMemoryDeliveryOrder...)
	for _, key := range quotaKeys {
		if key == "direct_evidence" || key == "protected_secret" {
			continue
		}
		eligible := run.quotaEligible[key]
		capacity := minInt(run.maxItems, eligible)
		quotaCapacity += capacity
		quotaGroups = append(quotaGroups, map[string]any{
			"key": key, "requested_max_items": run.maxItems, "core_priority_target": run.maxItems, "eligible_count": eligible,
			"selected_count": run.quotaSelected[key], "deferred_by_limit_count": run.quotaDeferredByLimit[key],
			"deferred_by_budget_count": quotaDeferredByBudget[key],
			"unused_slots":             maxInt(capacity-run.quotaSelected[key], 0),
		})
	}
	deferredByLimitCount := 0
	priorityEligibleCount := 0
	for _, count := range run.quotaDeferredByLimit {
		deferredByLimitCount += count
	}
	for key, count := range run.quotaEligible {
		if key != "direct_evidence" && key != "protected_secret" {
			priorityEligibleCount += count
		}
	}
	return map[string]any{
		"contract_version":     prepareTurnPriorityMemoryPlanVersion,
		"preprocessing":        run.out.Preprocessing,
		"budget_overrun_chars": maxInt(len([]rune(strings.Join(run.mainParts, "\n\n")))-run.deliveryCap, 0) + maxInt(run.secretUsed-run.secretCap, 0) + maxInt(len([]rune(run.bodyText))-run.bodyCap, 0),
		"status":               "ready", "mode": run.budgetMode, "owner": "go",
		"score_version":      prepareTurnPriorityMemoryScoreVersion,
		"score_formula":      "relevance*0.60+importance*0.25+turn_distance_recency*0.15+continuity_bonus+structured_bias",
		"final_budget_owner": "go_priority_memory_delivery_plan",
		"global_cap_chars":   run.maxChars + run.bodyCap + run.secretCap, "delivery_cap_chars": run.deliveryCap + run.bodyCap + run.secretCap,
		"main_memory_cap_chars":            run.maxChars,
		"main_memory_text":                 strings.Join(run.mainParts, "\n\n"),
		"protected_secret_budget":          run.secretBudget,
		"body_tracking_budget":             map[string]any{"cap_chars": run.bodyCap, "used_chars": run.usedByLane["body_tracking"], "candidate_count": run.classEligible["body_tracking"], "candidate_chars": maxInt(run.bodyCandidateChars, run.usedByLane["body_tracking"]), "selected_count": run.bodySelectedCount, "final_text": run.bodyText, "relationship_to_main": "independent_additive_non_borrowing"},
		"priority_memory_max_items":        run.maxItems,
		"priority_candidate_count":         len(run.turnSummaries) + len(run.resolved) + len(run.superseded),
		"priority_resolved_count":          len(run.resolved),
		"priority_selected_count":          run.prioritySelected,
		"priority_fact_selected_count":     run.priorityFactSelected,
		"turn_summary_candidate_count":     len(run.turnSummaries),
		"turn_summary_selected_count":      run.turnSummarySelected,
		"authority_exempt_selected_count":  run.authoritySelected,
		"candidate_count":                  totalCandidateCount,
		"candidate_chars":                  totalCandidateChars,
		"candidate_unit":                   "complete_turn_summary+atomic_fact",
		"fact_seed_count":                  len(run.out.PriorityFactSeeds),
		"projection_counts":                run.projectionCounts,
		"relevance_query_source":           run.querySource,
		"relevance_query_count":            relevanceQueryCount,
		"semantic_fact_vector_count":       len(run.semanticFacts),
		"semantic_fact_vector_trace":       run.selection.PreciseVectorTrace,
		"recency_policy":                   "rp_turn_distance_half_life_32_floor_0.20",
		"importance_decay_policy":          "stored_importance_preserved_recency_separate",
		"structured_bias_policy":           "speaker_0.04_location_0.05_storyline_0.06_cap_0.12_score_only",
		"lifecycle_ranking_policy":         "diagnostic_only_not_scored",
		"identity_metadata_count":          len(run.identityMetadata),
		"identity_metadata_attached_count": run.identityMetadataAttached,
		"identity_metadata_items":          run.identityMetadataItems,
		"selected_count":                   totalSelectedCount,
		"selected_chars":                   len([]rune(run.finalText)),
		"final_delivery_count":             totalSelectedCount,
		"final_delivery_chars":             len([]rune(run.finalText)),
		"excluded_count":                   totalCandidateCount - totalSelectedCount,
		"exclusion_reasons":                run.exclusionReasons,
		"used_chars":                       len([]rune(run.finalText)), "order": run.deliveryOrder,
		"selection_order":                   "core_round_robin_then_remaining_score_within_character_budgets",
		"priority_k_semantics":              "core_priority_target_per_group_not_delivery_maximum",
		"low_score_backfill_after_k":        true,
		"unused_k_transfer_between_groups":  false,
		"configured_lane_budgets":           run.configuredLaneBudgets,
		"effective_lane_caps":               run.laneCaps,
		"initial_lane_reservations":         run.laneReservations,
		"automatic_class_reservations":      run.budgetMode != "custom",
		"source_rows_mutated":               false,
		"request_scoped_current_resolution": true,
		"visibility_handling":               "existing_source_scope_carried_per_fact_without_new_rejection_gate",
		"priority_items":                    run.priorityItems,
		"selected_fact_ids":                 run.selectedFactIDs,
		"delivered_context_fact_ids":        run.deliveredContextFactIDs,
		"context_score_policy":              "minimum_source_context_then_current_query_2_to_1_with_precise_floor",
		"turn_summary_items":                run.turnSummaryItems,
		"selected_turn_summary_ids":         run.selectedTurnSummaryIDs,
		"final_text_sha256":                 run.finalHash,
		"rendering_hash":                    run.finalHash,
		"classes":                           run.classes,
		"final_text":                        nilIfEmpty(run.finalText),
		"core_objective_memory": map[string]any{
			"contract_version": "core_priority_memory_delivery.v4",
			"status":           "active", "requested_max_items": run.maxItems, "core_priority_target": run.maxItems,
			"eligible_distinct_count": priorityEligibleCount, "delivered_count": run.prioritySelected,
			"deferred_by_limit_count":  deferredByLimitCount,
			"deferred_by_budget_count": run.exclusionReasons["memory_char_budget_reached"] + run.exclusionReasons["memory_lane_char_budget_reached"],
			"missing_to_limit":         maxInt(quotaCapacity-run.prioritySelected, 0),
			"garbage_fill":             false, "top_k_reinterpreted": false,
			"counted_lane":            "complete_turn_summaries_and_each_scored_fact_lane_independently",
			"quota_groups":            quotaGroups,
			"item_count_exempt_lanes": []string{"direct_evidence", "protected_secret"},
		},
		"historical_chat_authority_policy": "previous_logical_turn_owned_by_input_context_not_direct_evidence",
		"recent_raw_turn_delivery":         "excluded_from_final_memory_delivery",
		"raw_chat_fallback_delivery":       "diagnostic_only_excluded_from_final_memory_delivery",
	}
}
