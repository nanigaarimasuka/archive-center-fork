package httpapi

import (
	"fmt"
	"strings"
)

// factDelivery is one fact on its way into the memory text of a lane.
type factDelivery struct {
	run       *prepareTurnDelivery
	candidate *prepareTurnPriorityMemoryCandidate
	lane      string // the lane whose budget it uses
	ref       string // how the recommending AI names it
	line      string // the plain line; empty until needed for a row with a reading
	row       prepareTurnMemoryReadingRow
	guidance  []string // reading instructions its source needs
	edit      prepareTurnMemoryReadingEdit
	laneChars int // the size of the lane with the fact
	delta     int // what the fact adds to the whole
}

// appendFact adds a fact if it fits.
func (run *prepareTurnDelivery) appendFact(index int) {
	candidate := &run.resolved[index]
	if reason := run.factNotWanted(candidate); reason != "" {
		candidate.SelectionStatus, candidate.SelectionReason = "deferred", reason
		return
	}
	if !run.borrowing {
		run.quotaEligible[candidate.Lane]++
	}
	fact := &factDelivery{run: run, candidate: candidate, lane: run.budgetLane(*candidate)}
	fact.buildRow()
	fact.referToSummary()
	if reason := fact.fit(); reason != "" {
		candidate.SelectionStatus, candidate.SelectionReason = "deferred", reason
		return
	}
	fact.attachIdentityMetadata()
	fact.deliver()
}

// factNotWanted says why a fact is left out before its size matters.
func (run *prepareTurnDelivery) factNotWanted(candidate *prepareTurnPriorityMemoryCandidate) string {
	preprocessing := run.out.Preprocessing
	if !multiAgentWants(preprocessing, candidate.Lane, candidate.CanonicalFactID, false) {
		if preprocessing.usesAI(candidate.Lane) {
			return "ai_not_selected"
		}
		return "go_baseline_not_selected"
	}
	if preprocessing != nil {
		return ""
	}
	reason := ""
	switch key := run.collapsedText(candidate.CompleteText); {
	case run.authorityExactKeys[key]:
		reason = "authority_exact_duplicate"
	case run.selectedTurnSummaryExactKeys[key]:
		reason = "turn_summary_exact_duplicate"
	}
	if reason != "" && run.hasUndeliveredCurrentState(candidate.Minimum) {
		return ""
	}
	return reason
}

// buildRow describes the fact for the layout of its lane. A fact with a
// reading is previewed from its parts, so its long line is written only when
// it is delivered, and then once, with all its prefixes.
func (f *factDelivery) buildRow() {
	run, candidate, form := f.run, f.candidate, f.candidate.Minimum
	refPrefix, turnPrefix := run.linePrefixes(candidate)
	prefix := refPrefix + turnPrefix
	var order int
	if form != nil && form.partsText {
		candidate.RenderedText = ""
		candidate.renderedPrefix, candidate.renderedLazy = prefix, true
		order = run.rememberLineOrder(f.lane, prepareTurnLineKey{text: prefix, form: form})
	} else {
		f.line = "- " + prefix + prepareTurnMemoryReadingText(*candidate)
		candidate.RenderedText, candidate.renderedLazy = f.line[len("- "):], false
		order = run.rememberLineOrder(f.lane, prepareTurnLineKey{text: f.line})
	}
	f.guidance = run.guidanceForCandidate(candidate)
	if run.out.Preprocessing.usesAI(candidate.Lane) {
		f.ref = run.preprocessingRefs[candidate.CanonicalFactID]
	}
	var parts []*prepareTurnMemoryFormPart
	if form != nil {
		parts = run.deliveryParts(form)
	}
	f.row = prepareTurnMemoryCandidateRowWithParts(*candidate, order, f.ref, f.line, parts)
	if form != nil && run.distinctDeliveryParts[form] {
		f.row.distinctParts = parts
	}
}

// referToSummary keeps the selected fact and its interpretation addressable,
// but reuses an already delivered original from this exact stored source.
// Linked state and additional qualifiers remain independent reading material.
func (f *factDelivery) referToSummary() {
	run, candidate := f.run, f.candidate
	summary := run.selectedSummariesBySource[candidate.SourceRef]
	if summary == nil || strings.TrimSpace(summary.CompleteText) != strings.TrimSpace(candidate.CompleteText) {
		return
	}
	remaining := []*prepareTurnMemoryFormPart{}
	for _, part := range f.row.Parts {
		if strings.HasPrefix(part.Key, "@") || !strings.Contains(summary.CompleteText, part.Text) {
			remaining = append(remaining, part)
		}
	}
	if candidate.Minimum != nil && len(remaining) == len(f.row.Parts) {
		return
	}
	original := fmt.Sprintf("turn %d summary", summary.SourceTurn)
	if summaryRef := run.preprocessingRefs[summary.SummaryID]; run.out.Preprocessing.usesAI("event_recent") && summaryRef != "" {
		original = "[" + summaryRef + "]"
	}
	f.row.Group = "summary-reference:" + candidate.CanonicalFactID
	f.row.Header, f.row.Ref = prepareTurnMemorySourceHeading(*candidate, true), f.ref
	f.row.Parts = append([]*prepareTurnMemoryFormPart{{Key: "/@original", Text: "Original already included in " + original + "."}}, remaining...)
}

// fit measures the lane with the fact, and says which budget it breaks. The
// selection of the AI is delivered even when it does.
func (f *factDelivery) fit() string {
	run, preprocessing := f.run, f.run.out.Preprocessing
	budgeted := preprocessing == nil || preprocessing.JevReview != nil || preprocessing.usesJev(f.candidate.Lane) || f.lane == "body_tracking"
	if budgeted {
		f.row.room = run.readingRoom(f.lane, f.guidance)
	}
	reason := f.measure(f.row)
	f.row.room = nil
	if !budgeted {
		return ""
	}
	return reason
}

func (f *factDelivery) measure(row prepareTurnMemoryReadingRow) (reason string) {
	f.edit = f.run.layoutFor(f.lane).preview(row)
	f.laneChars = f.run.appendedChars(f.lane, f.edit.delta, f.guidance)
	f.delta, reason = f.run.budgetReason(f.lane, f.laneChars)
	return reason
}

// attachIdentityMetadata adds what is known about the identity of the entity
// to its first delivered fact, if that fits too.
func (f *factDelivery) attachIdentityMetadata() {
	run, candidate := f.run, f.candidate
	if f.lane == "body_tracking" || candidate.EntityKey == "" || run.identityMetadataApplied[candidate.EntityKey] {
		return
	}
	indexes := run.identityMetadataByEntity[candidate.EntityKey]
	texts, seen := []string{}, map[string]bool{}
	for _, index := range indexes {
		text := strings.TrimSpace(run.identityMetadata[index].Text)
		if key := collapseTextKey(text); text != "" && !seen[key] {
			seen[key] = true
			texts = append(texts, text)
		}
	}
	if len(texts) == 0 {
		return
	}
	metadata := "identity_metadata: " + strings.Join(texts, "; ")
	text := candidate.renderedText() + " | " + metadata
	enriched := *f
	enriched.line = "- " + text
	enriched.row.Plain = enriched.line
	if candidate.Minimum != nil {
		enriched.row.Parts = append(append([]*prepareTurnMemoryFormPart(nil), f.row.Parts...), &prepareTurnMemoryFormPart{Key: "identity_metadata", Text: metadata})
	}
	if enriched.measure(enriched.row) != "" {
		return
	}
	*f = enriched
	candidate.RenderedText, candidate.renderedLazy = text, false
	candidate.IdentityMetadata = texts
	run.identityMetadataApplied[candidate.EntityKey] = true
	for _, index := range indexes {
		entry := &run.identityMetadata[index]
		entry.SelectionStatus, entry.SelectionReason = "attached", "selected_fact_identity_support"
		entry.AttachedFactID = candidate.CanonicalFactID
	}
}

// deliver writes the fact into its lane.
func (f *factDelivery) deliver() {
	run, candidate := f.run, f.candidate
	if len(f.guidance) > 0 {
		run.guidanceByLane[f.lane] = append(run.guidanceByLane[f.lane], f.guidance...)
		run.guidanceSourceApplied[candidate.SourceTable] = true
	}
	if candidate.renderedLazy {
		f.line = "- " + candidate.renderedText()
		candidate.renderedLazy = false
	}
	run.selected[f.lane] = append(run.selected[f.lane], f.line)
	candidate.RenderedText = strings.TrimPrefix(run.layoutFor(f.lane).apply(f.edit), "- ")
	if candidate.Minimum != nil {
		candidate.DeliveredContextRefs = append([]string(nil), candidate.Minimum.Refs...)
	}
	run.priorityExactKeys[run.collapsedText(candidate.CompleteText)] = true
	run.usedGlobal += f.delta
	run.usedByLane[f.lane] = f.laneChars
	run.priorityFactSelected++
	run.quotaSelected[candidate.Lane]++
	candidate.SelectionStatus, candidate.SelectionReason = "selected", "lane_priority_rank"
	if run.out.Preprocessing.usesAI(candidate.Lane) {
		candidate.SelectionReason = "ai_recommendation"
	}
}
