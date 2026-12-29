package httpapi

import (
	"slices"
	"sort"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// buildReferenceCoverageInjectionItems picks at most limit entries of the
// reference library for the scene: those found by search, their relations,
// and entries that are needed because the chat does not cover them yet.
func buildReferenceCoverageInjectionItems(bindings []store.SessionReferenceBinding, scopes map[string]referenceRecallScope, selected, relationCompanions []referenceRecallItem, fieldIndex referenceCoverageFieldIndexSummary, limit int) ([]referenceInjectionItem, referenceCoverageApplicationSummary) {
	p := &referenceItemPicker{
		scopes: scopes, limit: limit, summary: newReferenceCoverageApplicationSummary(),
		needed: map[string]referenceCoverageNeededSource{}, applied: map[string]bool{}, tried: map[string]bool{},
	}
	p.summary.RawCandidateCount = len(selected)
	p.summary.NeededSourceCount = len(fieldIndex.NeededSourceItems)
	if limit <= 0 {
		return []referenceInjectionItem{}, p.summary
	}
	p.items = make([]referenceInjectionItem, 0, limit)
	p.readNeeded(fieldIndex.NeededSourceItems)

	// Let relation companions compete inside the same total item limit without
	// assigning them synthetic vector scores. First preserve the best direct
	// Chroma candidate from each binding, then consider companions and remaining
	// direct candidates in their existing deterministic order.
	hasDirect := map[string]bool{}
	for _, candidate := range selected {
		if !hasDirect[candidate.BindingID] {
			hasDirect[candidate.BindingID] = p.addDirect(candidate)
		}
	}
	for _, companion := range relationCompanions {
		p.addRelation(companion)
	}
	for _, candidate := range selected {
		p.addDirect(candidate)
	}
	for _, needed := range p.stillNeeded(bindings, fieldIndex.NeededSourceItems) {
		p.addNeeded(needed)
	}
	p.summary.TruncatedByItemLimit += referenceCoverageRemainingInjectableCount(fieldIndex.NeededSourceItems, p.applied)
	p.summary.AppliedCount = len(p.items)
	return p.items, p.summary
}

type referenceItemPicker struct {
	scopes  map[string]referenceRecallScope // by binding
	needed  map[string]referenceCoverageNeededSource
	limit   int
	items   []referenceInjectionItem
	applied map[string]bool // entries already picked
	tried   map[string]bool // search results already looked at
	summary referenceCoverageApplicationSummary
}

func (p *referenceItemPicker) full() bool { return len(p.items) >= p.limit }

func (needed *referenceCoverageNeededSource) key() string {
	return referenceCoverageSourceKey(needed.BindingID, needed.ReferenceKind, needed.SourceID)
}

func (item *referenceRecallItem) key() string {
	return referenceCoverageSourceKey(item.BindingID, item.ReferenceKind, item.SourceID)
}

// readNeeded lists what the scene needs, and counts what the chat covers.
func (p *referenceItemPicker) readNeeded(sources []referenceCoverageNeededSource) {
	for _, needed := range sources {
		p.needed[needed.key()] = needed
		if !referenceCoverageStatusInjectable(needed.CoverageStatus) {
			status := strings.TrimSpace(needed.CoverageStatus)
			if status == "" {
				status = "unknown"
			}
			p.summary.SkippedStatusCounts[status]++
		}
	}
}

// add picks an entry, unless it has no text.
func (p *referenceItemPicker) add(item referenceInjectionItem, scope referenceRecallScope, needed referenceCoverageNeededSource) bool {
	if item.Text == "" {
		p.summary.SkippedEmptyContent++
		return false
	}
	p.items = append(p.items, referenceCoverageAttachSourceExcerpt(item, scope, needed))
	p.applied[referenceCoverageSourceKey(item.BindingID, item.ReferenceKind, item.SourceID)] = true
	p.summary.ModeCounts[item.ReferenceMode]++
	return true
}

// itemOfCandidate copies what a search result and an entry have in common.
func itemOfCandidate(candidate referenceRecallItem, scope referenceRecallScope) referenceInjectionItem {
	return referenceInjectionItem{
		BindingID:      candidate.BindingID,
		WorkID:         candidate.WorkID,
		WorkTitle:      candidate.WorkTitle,
		ContinuityID:   candidate.ContinuityID,
		ReferenceKind:  candidate.ReferenceKind,
		SourceID:       candidate.SourceID,
		KnowledgeScope: referenceKnowledgeScopeForItem(candidate, scope),
	}
}

// addDirect picks a search result: of what the scene needs, only the part the
// chat lacks; from a primary work also what merely fits.
func (p *referenceItemPicker) addDirect(candidate referenceRecallItem) bool {
	key := candidate.key()
	if p.full() || p.tried[key] || p.applied[key] {
		return false
	}
	p.tried[key] = true
	scope, found := p.scopes[candidate.BindingID]
	if !found {
		return false
	}
	mode := referenceBindingMode(scope.binding)
	needed, isNeeded := p.needed[key]
	var text, selection string
	switch {
	case mode == referenceModeUnknown:
		p.summary.SkippedUnknownMode++
		return false
	case isNeeded:
		if !needed.Eligible || !referenceCoverageStatusInjectable(needed.CoverageStatus) {
			return false
		}
		text, selection = referenceCoverageMissingFieldText(scope, needed), "chroma_candidate"
	case mode == referenceModePrimary && referencePrimaryCandidateApplicable(candidate):
		needed = referenceCoverageNeededSource{
			BindingID:         candidate.BindingID,
			WorkID:            candidate.WorkID,
			ContinuityID:      candidate.ContinuityID,
			ReferenceKind:     candidate.ReferenceKind,
			SourceID:          candidate.SourceID,
			NeededBy:          []string{"primary_chroma_relevance"},
			CoverageStatus:    "primary_context",
			Eligible:          true,
			EligibilityReason: candidate.Reason,
		}
		text, selection = strings.TrimSpace(candidate.Text), "primary_chroma_candidate"
	default:
		p.summary.SkippedNoSceneNeed++
		return false
	}
	item := itemOfCandidate(candidate, scope)
	item.ReferenceMode, item.Text, item.SelectionSource = mode, text, selection
	item.CoverageStatus = needed.CoverageStatus
	item.MissingFields = append([]string{}, needed.MissingFields...)
	item.NeededBy = append([]string{}, needed.NeededBy...)
	rank := candidate.ChromaRank
	item.ChromaRank, item.Distance, item.CosineSimilarity = &rank, candidate.Distance, candidate.CosineSimilarity
	if !p.add(item, scope, needed) {
		return false
	}
	p.summary.ChromaAppliedCount++
	return true
}

// addRelation picks a relation of a search result, from primary works only.
func (p *referenceItemPicker) addRelation(candidate referenceRecallItem) {
	if p.full() || p.applied[candidate.key()] || !candidate.Eligible || !referenceCoverageStatusInjectable(candidate.CoverageStatus) {
		return
	}
	scope, found := p.scopes[candidate.BindingID]
	if !found || referenceBindingMode(scope.binding) != referenceModePrimary {
		return
	}
	item := itemOfCandidate(candidate, scope)
	item.ReferenceMode, item.Text = referenceModePrimary, strings.TrimSpace(candidate.Text)
	item.CoverageStatus = "primary_context"
	item.NeededBy = []string{"primary_relation_companion"}
	item.SelectionSource = "primary_relation_expansion"
	if p.add(item, scope, referenceRelationCompanionNeededSource(candidate)) {
		p.summary.RelationAppliedCount++
	}
}

// stillNeeded returns the needed entries not picked yet, those of the most
// important works first.
func (p *referenceItemPicker) stillNeeded(bindings []store.SessionReferenceBinding, sources []referenceCoverageNeededSource) []referenceCoverageNeededSource {
	open := slices.DeleteFunc(slices.Clone(sources), func(needed referenceCoverageNeededSource) bool {
		return p.applied[needed.key()] || !needed.Eligible || !referenceCoverageStatusInjectable(needed.CoverageStatus)
	})
	sort.SliceStable(open, func(i, j int) bool {
		left := referenceRecallBindingPriority(bindings, open[i].BindingID)
		right := referenceRecallBindingPriority(bindings, open[j].BindingID)
		if left != right {
			return left > right
		}
		return open[i].ReferenceKind+":"+open[i].SourceID < open[j].ReferenceKind+":"+open[j].SourceID
	})
	return open
}

// addNeeded picks an entry the search did not find.
func (p *referenceItemPicker) addNeeded(needed referenceCoverageNeededSource) {
	scope, found := p.scopes[needed.BindingID]
	if p.full() || !found {
		return
	}
	mode := referenceBindingMode(scope.binding)
	if mode == referenceModeUnknown {
		p.summary.SkippedUnknownMode++
		return
	}
	item := referenceInjectionItem{
		BindingID:       needed.BindingID,
		WorkID:          needed.WorkID,
		ContinuityID:    needed.ContinuityID,
		ReferenceKind:   needed.ReferenceKind,
		SourceID:        needed.SourceID,
		ReferenceMode:   mode,
		Text:            referenceCoverageMissingFieldText(scope, needed),
		KnowledgeScope:  referenceKnowledgeScopeForNeededSource(scope, needed),
		CoverageStatus:  needed.CoverageStatus,
		MissingFields:   append([]string{}, needed.MissingFields...),
		NeededBy:        append([]string{}, needed.NeededBy...),
		SelectionSource: "coverage_field_index",
	}
	if scope.work != nil {
		item.WorkTitle = scope.work.Title
	}
	if p.add(item, scope, needed) {
		p.summary.FieldIndexApplied++
	}
}
