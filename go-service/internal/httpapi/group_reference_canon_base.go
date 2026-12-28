package httpapi

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

type primaryCanonBaseResult struct {
	Status                   string   `json:"status"`
	ConfiguredSubbudgetChars int      `json:"configured_subbudget_chars"`
	EffectiveSubbudgetChars  int      `json:"effective_subbudget_chars"`
	BudgetScope              string   `json:"budget_scope"`
	ReferenceTotalCapChars   int      `json:"reference_total_cap_chars"`
	CandidateCount           int      `json:"candidate_count"`
	CandidateChars           int      `json:"candidate_chars"`
	SelectedCount            int      `json:"selected_count"`
	SelectedChars            int      `json:"selected_chars"`
	DeferredCount            int      `json:"deferred_count"`
	UsedChars                int      `json:"used_chars"`
	Truncated                bool     `json:"truncated"`
	MissingFields            []string `json:"missing_fields"`
	SelectedSourceIDs        []string `json:"selected_source_ids"`
	FoundationQueries        []string `json:"foundation_queries"`
	SearchStatus             string   `json:"search_status"`
	Text                     string   `json:"text,omitempty"`
	selectedSourceKeys       map[string]bool
}

type primaryCanonBaseCandidate struct {
	bindingID       string
	bindingPriority int
	referenceKind   string
	sourceID        string
	text            string
	queryMatched    bool
	semanticRank    int
	semanticMatch   bool
}

func newPrimaryCanonBaseResult(status string) primaryCanonBaseResult {
	return primaryCanonBaseResult{
		Status:             status,
		BudgetScope:        "within_reference_total",
		MissingFields:      []string{},
		SelectedSourceIDs:  []string{},
		FoundationQueries:  []string{},
		SearchStatus:       "not_attempted",
		selectedSourceKeys: map[string]bool{},
	}
}

func (s *Server) buildPrimaryCanonBase(ctx context.Context, sid, sceneQuery string, configuredBudget *int, referenceTotalCap int, injectionEnabled bool, clientMeta map[string]any) primaryCanonBaseResult {
	result := newPrimaryCanonBaseResult("disabled")
	if referenceTotalCap > 0 {
		result.ReferenceTotalCapChars = referenceTotalCap
	}
	if !injectionEnabled {
		return result
	}
	if configuredBudget == nil {
		result.Status = "budget_missing"
		result.MissingFields = append(result.MissingFields, "primary_canon_base_max_chars")
		return result
	}
	result.ConfiguredSubbudgetChars = *configuredBudget
	if result.ConfiguredSubbudgetChars < 0 {
		result.ConfiguredSubbudgetChars = 0
	}
	result.EffectiveSubbudgetChars = minReferenceBudget(result.ConfiguredSubbudgetChars, result.ReferenceTotalCapChars)
	if result.EffectiveSubbudgetChars <= 0 {
		return result
	}
	ref, ok := s.Store.(store.ReferenceLibraryStore)
	if !ok {
		result.Status = "failed"
		result.MissingFields = append(result.MissingFields, "reference_store")
		return result
	}
	bindings, err := ref.ListSessionReferenceBindings(ctx, strings.TrimSpace(sid), false)
	if err != nil {
		result.Status = "failed"
		result.MissingFields = append(result.MissingFields, "reference_bindings")
		return result
	}
	if len(bindings) == 0 {
		result.Status = "empty"
		return result
	}
	primaryBindings := make([]store.SessionReferenceBinding, 0, len(bindings))
	for _, binding := range bindings {
		if referenceBindingMode(binding) == referenceModePrimary {
			primaryBindings = append(primaryBindings, binding)
		}
	}
	if len(primaryBindings) == 0 {
		result.Status = "not_applicable"
		return result
	}
	sort.SliceStable(primaryBindings, func(i, j int) bool {
		if primaryBindings[i].Priority != primaryBindings[j].Priority {
			return primaryBindings[i].Priority > primaryBindings[j].Priority
		}
		return primaryBindings[i].BindingID < primaryBindings[j].BindingID
	})

	b := &primaryCanonBase{
		s: s, ctx: ctx, ref: ref, sceneQuery: sceneQuery,
		sceneEntities: referenceRecallStringSet(clientMeta["reference_scene_entity_ids"]),
		embedder:      s.completeTurnExtractionConfig(clientMeta).Embedder,
		result:        &result,
	}
	for _, binding := range primaryBindings {
		b.addBinding(binding)
	}
	b.settleSearchStatus()
	if len(b.identityLines) == 0 {
		result.Status = "failed"
		result.MissingFields = append(result.MissingFields, "work_identity")
		return result
	}
	if b.failedScopes > 0 {
		b.missing("primary_binding_scope")
	}
	b.sortCandidates()
	b.write()
	return result
}

// primaryCanonBase gathers what the bound works say, best match first, and
// writes as much of it as the budget holds.
type primaryCanonBase struct {
	s             *Server
	ctx           context.Context
	ref           store.ReferenceLibraryStore
	sceneQuery    string
	sceneEntities map[string]bool
	embedder      completeTurnEmbeddingConfig
	result        *primaryCanonBaseResult

	identityLines   []string
	candidates      []primaryCanonBaseCandidate
	failedScopes    int
	searchFailures  int
	searchSuccesses int
	semanticMatches int
}

func (b *primaryCanonBase) missing(field string) {
	b.result.MissingFields = appendPrimaryCanonBaseMissing(b.result.MissingFields, field)
}

// addBinding adds the people and facts of one bound work.
func (b *primaryCanonBase) addBinding(binding store.SessionReferenceBinding) {
	scope, err := loadReferenceRecallScope(b.ctx, b.ref, binding, b.sceneEntities)
	if err != nil {
		b.failedScopes++
		return
	}
	workTitle := "bound work"
	if scope.work != nil && strings.TrimSpace(scope.work.Title) != "" {
		workTitle = strings.TrimSpace(scope.work.Title)
	}
	continuityDisplay, continuityIdentity := b.continuityNames(binding)
	b.identityLines = append(b.identityLines, fmt.Sprintf("- Work: %s / Continuity: %s\n", workTitle, continuityDisplay))
	foundationQuery := strings.TrimSpace(strings.Join([]string{strings.TrimSpace(b.sceneQuery), workTitle, continuityIdentity}, "\n"))
	b.result.FoundationQueries = append(b.result.FoundationQueries, foundationQuery)

	ranks, missing := b.semanticRanks(binding, scope, foundationQuery)
	if missing != "" {
		b.searchFailures++
		b.missing(missing)
	} else {
		b.searchSuccesses++
		b.semanticMatches += len(ranks)
	}
	b.addEntities(binding, scope, ranks)
	b.addClaims(binding, scope, ranks)
}

// continuityNames is the name of the bound continuity, to show and to search with.
func (b *primaryCanonBase) continuityNames(binding store.SessionReferenceBinding) (display, identity string) {
	identity = strings.TrimSpace(binding.ContinuityID)
	continuities, err := b.ref.ListReferenceContinuities(b.ctx, binding.WorkID)
	if err == nil {
		for _, continuity := range continuities {
			if label := strings.TrimSpace(continuity.Label); continuity.ContinuityID == binding.ContinuityID && label != "" {
				return label, label + " (" + identity + ")"
			}
		}
	}
	return "active continuity", identity
}

// semanticRanks finds which facts of the work are closest to the scene. When
// the search is not possible it names what is missing.
func (b *primaryCanonBase) semanticRanks(binding store.SessionReferenceBinding, scope referenceRecallScope, foundationQuery string) (map[string]int, string) {
	if !b.embedder.hasConfig() {
		return nil, "embedding_config"
	}
	querier, exactQueryAvailable := b.s.ReferenceVector.(vector.ExactMetadataQuerier)
	if b.s.ReferenceVectorOpenError != nil || b.s.ReferenceVector == nil || !exactQueryAvailable {
		return nil, "reference_vector"
	}
	approvedIDs := referenceRecallApprovedIDs(scope)
	if len(approvedIDs) == 0 {
		return nil, ""
	}
	if foundationQuery == "" {
		return nil, "foundation_query"
	}
	embeddingJSON, model, err := callQueryEmbedding(b.ctx, b.embedder, foundationQuery)
	if err != nil {
		return nil, "foundation_embedding"
	}
	queryVector := parseFloat32JSONList(embeddingJSON)
	if len(queryVector) == 0 {
		return nil, "foundation_embedding"
	}
	if validateReferenceQueryEmbeddingSpace(b.ctx, b.s.ReferenceVector, binding.WorkID, binding.ContinuityID, approvedIDs, b.embedder.Provider, model) != nil {
		return nil, "embedding_space"
	}
	found, err := querier.QueryExact(b.ctx, vector.ExactQuery{Embedding: queryVector, Limit: len(approvedIDs), Where: map[string]any{"$and": []map[string]any{
		{"work_id": binding.WorkID},
		{"continuity_id": binding.ContinuityID},
		{"review_status": "approved"},
	}}})
	if err != nil && !errors.Is(err, vector.ErrNotFound) {
		return nil, "foundation_search"
	}
	ranks := make(map[string]int, len(found))
	for _, raw := range found {
		if item, include := referenceRecallCanonicalItem(scope, raw); include && item.Eligible {
			ranks[referenceCoverageSourceKey(binding.BindingID, item.ReferenceKind, item.SourceID)] = raw.ChromaRank
		}
	}
	return ranks, ""
}

func (b *primaryCanonBase) add(ranks map[string]int, candidate primaryCanonBaseCandidate) {
	candidate.semanticRank, candidate.semanticMatch = ranks[referenceCoverageSourceKey(candidate.bindingID, candidate.referenceKind, candidate.sourceID)]
	b.candidates = append(b.candidates, candidate)
}

func (b *primaryCanonBase) addEntities(binding store.SessionReferenceBinding, scope referenceRecallScope, ranks map[string]int) {
	for entityID, entity := range scope.entities {
		text := strings.TrimSpace(entity.CanonicalName)
		aliases := referenceCoverageUniqueStrings(scope.aliases[entityID])
		if len(aliases) > 0 {
			text += " (aliases: " + strings.Join(aliases, ", ") + ")"
		}
		if description := strings.TrimSpace(entity.DescriptionText); description != "" {
			text += ": " + description
		}
		if text == "" {
			continue
		}
		b.add(ranks, primaryCanonBaseCandidate{
			bindingID: binding.BindingID, bindingPriority: binding.Priority, referenceKind: "entity", sourceID: entityID, text: text,
			queryMatched: primaryCanonBaseQueryMatches(b.sceneQuery, append([]string{text, entity.CanonicalName}, aliases...)),
		})
	}
}

func (b *primaryCanonBase) addClaims(binding store.SessionReferenceBinding, scope referenceRecallScope, ranks map[string]int) {
	for claimID, claim := range scope.claims {
		eligible, _ := referenceRecallClaimEligible(scope, claim)
		if !eligible || strings.TrimSpace(claim.ClaimText) == "" {
			continue
		}
		anchors := []string{claim.ClaimText}
		if subject, exists := scope.entities[claim.SubjectEntityID]; exists {
			anchors = append(anchors, subject.CanonicalName)
			anchors = append(anchors, scope.aliases[claim.SubjectEntityID]...)
		}
		b.add(ranks, primaryCanonBaseCandidate{
			bindingID: binding.BindingID, bindingPriority: binding.Priority, referenceKind: "claim", sourceID: claimID, text: strings.TrimSpace(claim.ClaimText),
			queryMatched: primaryCanonBaseQueryMatches(b.sceneQuery, anchors),
		})
	}
}

// settleSearchStatus sums up how the searches went.
func (b *primaryCanonBase) settleSearchStatus() {
	switch {
	case b.searchFailures > 0:
		b.result.SearchStatus = "degraded"
	case b.searchSuccesses > 0 && b.semanticMatches == 0:
		b.result.SearchStatus = "empty"
		b.missing("semantic_candidates")
	case b.searchSuccesses > 0:
		b.result.SearchStatus = "ready"
	}
}

// sortCandidates puts the closest to the scene first.
func (b *primaryCanonBase) sortCandidates() {
	candidates := b.candidates
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].semanticMatch != candidates[j].semanticMatch {
			return candidates[i].semanticMatch
		}
		if candidates[i].semanticMatch && candidates[i].semanticRank != candidates[j].semanticRank {
			return candidates[i].semanticRank < candidates[j].semanticRank
		}
		if candidates[i].queryMatched != candidates[j].queryMatched {
			return candidates[i].queryMatched
		}
		if candidates[i].bindingPriority != candidates[j].bindingPriority {
			return candidates[i].bindingPriority > candidates[j].bindingPriority
		}
		if candidates[i].bindingID != candidates[j].bindingID {
			return candidates[i].bindingID < candidates[j].bindingID
		}
		if candidates[i].referenceKind != candidates[j].referenceKind {
			return candidates[i].referenceKind < candidates[j].referenceKind
		}
		return candidates[i].sourceID < candidates[j].sourceID
	})
}

// write fills the text up to the budget and reports what did not fit.
func (b *primaryCanonBase) write() {
	const title = "[Primary Canon Base]\n"
	result := b.result
	lines := make([]string, len(b.candidates))
	all := strings.Builder{}
	all.WriteString(title)
	for _, line := range b.identityLines {
		all.WriteString(line)
	}
	for i, candidate := range b.candidates {
		lines[i] = fmt.Sprintf("- [%s] %s\n", candidate.referenceKind, candidate.text)
		all.WriteString(lines[i])
	}
	result.CandidateCount = len(b.identityLines) + len(b.candidates)
	result.CandidateChars = utf8.RuneCountInString(strings.TrimSpace(all.String()))

	var text strings.Builder
	used := 0
	fits := func(line string) bool {
		chars := utf8.RuneCountInString(line)
		if used+chars > result.EffectiveSubbudgetChars {
			result.Truncated = true
			return false
		}
		used += chars
		text.WriteString(line)
		return true
	}
	if !fits(title) {
		result.Status = "budget_missing"
		result.MissingFields = append(result.MissingFields, "work_identity")
		return
	}
	for _, line := range b.identityLines {
		if !fits(line) {
			result.MissingFields = append(result.MissingFields, "work_identity")
			break
		}
		result.SelectedCount++
	}
	for i, candidate := range b.candidates {
		if !fits(lines[i]) {
			break
		}
		result.selectedSourceKeys[referenceCoverageSourceKey(candidate.bindingID, candidate.referenceKind, candidate.sourceID)] = true
		result.SelectedSourceIDs = append(result.SelectedSourceIDs, candidate.referenceKind+":"+candidate.sourceID)
		result.SelectedCount++
	}
	result.Text = strings.TrimSpace(text.String())
	result.UsedChars = utf8.RuneCountInString(result.Text)
	result.SelectedChars = result.UsedChars
	result.DeferredCount = maxInt(0, result.CandidateCount-result.SelectedCount)
	if len(result.SelectedSourceIDs) == 0 {
		result.Status = "undercovered"
		b.missing("canon_context")
	} else if b.failedScopes > 0 || b.searchFailures > 0 || len(result.MissingFields) > 0 {
		result.Status = "degraded"
	} else {
		result.Status = "ready"
	}
}

func appendPrimaryCanonBaseMissing(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func primaryCanonBaseQueryMatches(query string, candidates []string) bool {
	normalizedQuery := referenceCoverageNormalize(query)
	if normalizedQuery == "" {
		return false
	}
	for _, candidate := range candidates {
		normalizedCandidate := referenceCoverageNormalize(candidate)
		if normalizedCandidate != "" && (referenceCoverageContainsNormalized(normalizedQuery, normalizedCandidate) || referenceCoverageContainsNormalized(normalizedCandidate, normalizedQuery)) {
			return true
		}
	}
	return false
}

func removePrimaryCanonBaseDuplicates(items []referenceInjectionItem, selected map[string]bool) []referenceInjectionItem {
	if len(selected) == 0 {
		return items
	}
	out := make([]referenceInjectionItem, 0, len(items))
	for _, item := range items {
		if selected[referenceCoverageSourceKey(item.BindingID, item.ReferenceKind, item.SourceID)] {
			continue
		}
		out = append(out, item)
	}
	return out
}
