package httpapi

import (
	"cmp"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// prepareTurnCandidateBuilder turns the facts of a request into the candidates
// the delivery chooses from. Work on one fact does not depend on the others
// and runs concurrently; candidates keep the order of their facts.
type prepareTurnCandidateBuilder struct {
	out      *prepareTurnInjectionAssembly
	query    string
	querySet []string
	// relevance scores a text for the query set; one goroutine may use it.
	relevance func(string) float64
	aliases   prepareTurnEntityAliasIndex
	// surfaces remembers which speakers, places and storylines the query
	// names: a few recur across all facts.
	surfaces     map[string]bool
	matchSurface func(string) bool

	candidates []prepareTurnPriorityMemoryCandidate
	metadata   []prepareTurnPriorityIdentityMetadata
}

func prepareTurnBuildPriorityCandidates(out *prepareTurnInjectionAssembly, query string, querySet []string, currentTurn int, semanticFacts []prepareTurnPrioritySemanticFact) (resolved, superseded []prepareTurnPriorityMemoryCandidate, identityMetadata []prepareTurnPriorityIdentityMetadata) {
	m := out.preparation.measurement()
	defer m.start("assembly.priority_candidates").end()
	m.add("candidates.semantic_facts", len(semanticFacts))
	m.add("candidates.queries", len(querySet))
	b := &prepareTurnCandidateBuilder{
		out: out, query: query, querySet: querySet,
		aliases:      newPrepareTurnEntityAliasIndex(out.PriorityEntityAliases),
		surfaces:     map[string]bool{},
		matchSurface: prepareTurnPrioritySurfaceMatcher(query),
		metadata:     []prepareTurnPriorityIdentityMetadata{},
	}
	if out.preparation != nil {
		b.relevance = out.preparation.relevanceScorer(querySet, query)
	} else {
		b.relevance = prepareTurnPriorityRelevanceScorer(querySet, query)
	}
	renderedLines := prepareTurnRenderedLineSeeds(out)
	b.candidates = make([]prepareTurnPriorityMemoryCandidate, 0, len(out.PriorityFactSeeds)+len(renderedLines))
	b.add(out.PriorityFactSeeds)
	b.add(renderedLines)
	b.linkSemanticFacts(semanticFacts)
	m.add("candidates.before_canonical", len(b.candidates))
	b.score(currentTurn)
	var prime []func([]string)
	if out.preparation != nil {
		prime = append(prime, func(texts []string) { out.preparation.primeRelevanceScores(querySet, query, texts) })
	}
	prepareTurnBuildReadingForms(b.candidates, b.relevance, out.preparation, prime...)
	if len(querySet) > 1 {
		b.weighCurrentQuery()
	}
	defer m.start("assembly.canonical_resolution").end()
	resolved, superseded = prepareTurnResolveCanonicalCandidates(b.candidates)
	m.add("candidates.resolved", len(resolved))
	m.add("candidates.superseded", len(superseded))
	for i := range resolved {
		m.add("candidates.lane."+resolved[i].Lane, 1)
	}
	return resolved, superseded, b.metadata
}

// add appends the candidates of seeds that have a text.
func (b *prepareTurnCandidateBuilder) add(seeds []prepareTurnPriorityFactSeed) {
	prepareTurnPrimeSurfaceMatches(seeds, b.surfaces, b.matchSurface)
	templates := b.templates(seeds)
	count := 0
	for _, template := range templates {
		if template != nil && template.metadata == nil {
			count++
		}
	}
	b.candidates = slices.Grow(b.candidates, count)
	for i, template := range templates {
		if template == nil {
			continue
		}
		if template.metadata != nil {
			b.metadata = append(b.metadata, *template.metadata)
			continue
		}
		seed := &seeds[i]
		b.candidates = append(b.candidates, template.candidate)
		candidate := &b.candidates[len(b.candidates)-1]
		candidate.LexicalRelevance = b.relevance(seed.Fact.Text)
		candidate.Relevance, candidate.RelevanceSource = candidate.LexicalRelevance, "atomic_fact_query"
		if seed.SemanticSimilarityObserved {
			candidate.Relevance = prepareTurnPriorityNormalizeScore(seed.SemanticSimilarity)
			candidate.RelevanceSource = "precise_memory_unit_vector_similarity"
		}
		candidate.SemanticUnitID, candidate.SemanticSimilaritySource = strings.TrimSpace(seed.SemanticUnitID), strings.TrimSpace(seed.SemanticSimilaritySource)
		candidate.SourceSelectionScore = seed.SourceSelectionScore
		candidate.SourceSelectionScoreObserved = seed.SourceSelectionScoreObserved
		candidate.SourceSelectionScoreIsVector = seed.SourceSelectionScoreIsVector
		candidate.RecallQueries = append([]any{}, seed.RecallQueries...)
	}
}

// templates returns each seed's template, nil for a seed without text. The
// request keeps them: a later search mostly brings the same seeds again.
func (b *prepareTurnCandidateBuilder) templates(seeds []prepareTurnPriorityFactSeed) []*prepareTurnSourceTemplate {
	templates := make([]*prepareTurnSourceTemplate, len(seeds))
	hasText := func(i int) bool { return strings.TrimSpace(seeds[i].Fact.Text) != "" }
	p := b.out.preparation
	if p == nil {
		prepareTurnParallelFor(len(seeds), func(i int) {
			if hasText(i) {
				templates[i] = b.template(&seeds[i])
			}
		})
		return templates
	}
	keys := p.primeFactSeeds(seeds, b.querySet, b.query)
	missing := []int{}
	for i := range seeds {
		if !hasText(i) {
			continue
		}
		if templates[i] = p.seedTemplates[keys[i]]; templates[i] == nil {
			templates[i] = &prepareTurnSourceTemplate{}
			p.seedTemplates[keys[i]] = templates[i]
			missing = append(missing, i)
		}
	}
	prepareTurnParallelFor(len(missing), func(m int) {
		i := missing[m]
		*templates[i] = *b.template(&seeds[i])
	})
	return templates
}

func (b *prepareTurnCandidateBuilder) matchesSurface(surface string) bool {
	if matched, known := b.surfaces[surface]; known {
		return matched
	}
	return b.matchSurface(surface)
}

// template is what a candidate takes from its seed alone.
func (b *prepareTurnCandidateBuilder) template(seed *prepareTurnPriorityFactSeed) *prepareTurnSourceTemplate {
	fact := &seed.Fact
	observationTurn := seed.SourceTurn
	if strings.HasSuffix(seed.ProjectionSource, ":field_provenance") {
		observationTurn = seed.FieldObservationTurn
	}
	sourceRef := seed.SourceRef
	if sourceRef == "" {
		sourceRef = prepareTurnPrioritySourceRef(seed.SourceTable, seed.SourceRowID, seed.ParentLineKey)
	}
	entityKey := b.aliases.entityKey(fact.EntitySurface)
	if fact.MemoryRole == "identity_metadata" {
		return &prepareTurnSourceTemplate{metadata: &prepareTurnPriorityIdentityMetadata{
			Text: fact.Text, EntityKey: entityKey, SourceTable: seed.SourceTable, SourceRef: sourceRef,
			SelectionStatus: "metadata", SelectionReason: "attached_support_not_k_candidate",
		}}
	}
	importance := 0.5
	importanceSource := "default_neutral"
	if seed.ImportancePresent {
		importance = seed.Importance
		importanceSource = "stored_source_value"
	}
	speakerBias, locationBias, storylineBias, structuredBias := prepareTurnPriorityStructuredBiasMatching(*fact, b.matchesSurface)
	identity, entityIdentityObserved := b.aliases.canonicalIdentity(*fact)
	if identity == "" {
		identity = collapseTextKey(fact.Text)
	}
	if seed.SourceOccurrence != "" {
		if fact.ArrayOrdinalPath {
			identity = seed.SourceOccurrence + "\x1f" + identity
		} else if entityIdentityObserved && seed.SourceTable == "character_states" {
			// Reviewed aliases already supply the current-state family.
		} else if prepareTurnPriorityUsesCanonicalFieldIdentity(seed.SourceTable, *fact) {
			// Structured current-state fields resolve across row revisions.
		} else {
			// Keep the fact identity under its source occurrence. This still
			// deduplicates the exact same fact, but changed plan/progress/
			// completion/follow-up expressions remain independent candidates.
			identity = seed.SourceOccurrence + "\x1f" + identity
		}
	}
	viewers := append([]string(nil), seed.AllowedViewers...)
	sort.Strings(viewers)
	scopeKey := strings.Join([]string{strings.TrimSpace(seed.Visibility), strings.TrimSpace(seed.PerspectiveOwner), strings.Join(viewers, "\x1f")}, "\x1f")
	if strings.Trim(scopeKey, "\x1f") != "" {
		identity = "scope:" + scopeKey + "\x1e" + identity
	}
	factIdentity := identity
	if prepareTurnPriorityUsesCanonicalFieldIdentity(seed.SourceTable, *fact) || (entityIdentityObserved && seed.SourceTable == "character_states" && !fact.ArrayOrdinalPath) {
		// A field groups updates; an evidence reference names one source/value.
		// Supplemental retrieval can therefore expose a changed value without
		// replacing a first-round recommendation behind its existing reference.
		factIdentity += "\x1f" + sourceRef + "\x1f" + strconv.Itoa(seed.SourceTurn) + "\x1f" + fact.Text
	}
	return &prepareTurnSourceTemplate{candidate: prepareTurnPriorityMemoryCandidate{
		KnowledgeBoundaries: fact.KnowledgeBoundaries,
		SourcePath:          fact.SourcePath, SourceFieldPath: fact.SourceFieldPath, Reading: fact.Reading,
		CanonicalFactID: prepareTurnPriorityFactID(factIdentity),
		CanonicalKey:    identity, SourceTable: seed.SourceTable, SourceRef: sourceRef,
		SourceRowID: seed.SourceRowID, SourceOccurrence: seed.SourceOccurrence,
		Lane: seed.Lane, Tier: seed.Tier, CompleteText: fact.Text,
		SourceTurn: observationTurn, Importance: importance,
		ContinuityBonus: prepareTurnPriorityContinuityBonus(seed.Lane, seed.SourceTable, fact.Text),
		SpeakerBias:     speakerBias, LocationBias: locationBias, StorylineBias: storylineBias, StructuredBias: structuredBias,
		Chars: len([]rune(fact.Text)), Visibility: strings.TrimSpace(seed.Visibility),
		PerspectiveOwner: strings.TrimSpace(seed.PerspectiveOwner), AllowedViewers: viewers,
		ProjectionSource: seed.ProjectionSource, ParentLineText: seed.ParentLineKey,
		SourceFactCount: seed.SourceFactCount,
		SemanticUnitID:  strings.TrimSpace(seed.SemanticUnitID), SemanticSimilaritySource: strings.TrimSpace(seed.SemanticSimilaritySource),
		ImportanceSource: importanceSource, SourceSelectionScore: seed.SourceSelectionScore,
		SourceSelectionScoreObserved: seed.SourceSelectionScoreObserved,
		SourceSelectionScoreIsVector: seed.SourceSelectionScoreIsVector, RecallQueries: append([]any{}, seed.RecallQueries...),
		EntityKey: entityKey, FactFamilyKey: fact.FamilyKey, FactValueKey: fact.ValueKey,
		LifecycleKey: fact.LifecycleKey, LifecycleTransition: fact.LifecycleTransition,
		SpeakerSurface: fact.SpeakerSurface, LocationSurface: fact.LocationSurface, StorylineSurface: fact.StorylineSurface,
	}}
}

// prepareTurnRenderedLineSeeds reads as facts the rendered lines whose sources
// gave no typed facts.
func prepareTurnRenderedLineSeeds(out *prepareTurnInjectionAssembly) []prepareTurnPriorityFactSeed {
	lineageByText := prepareTurnPriorityMemoryLineageByText(out.MemoryDeliveryLineage)
	metadataByText := prepareTurnPrioritySourceMetadataByText(out)
	seeded := map[string]bool{}
	for i := range out.PriorityFactSeeds {
		seed := &out.PriorityFactSeeds[i]
		seeded[seed.SourceTable+"\x1f"+seed.ParentLineKey] = true
		if seed.RenderedSourceTable != "" {
			seeded[seed.RenderedSourceTable+"\x1f"+seed.ParentLineKey] = true
		}
	}
	seeds := []prepareTurnPriorityFactSeed{}
	for _, input := range prepareTurnPriorityMemoryInputs(out) {
		for _, line := range prepareTurnDeliveryItems(input.Text) {
			if (input.SourceTable == "persona_memory_entries" || input.SourceTable == "protagonist_entity_memories") && !strings.HasPrefix(strings.TrimSpace(line), "-") {
				continue
			}
			var lineage map[string]any
			lineageKey := prepareTurnPriorityCleanLine(line)
			if seeded[input.SourceTable+"\x1f"+lineageKey] {
				continue
			}
			if input.SourceTable == "memories" && len(lineageByText[lineageKey]) > 0 {
				lineage = lineageByText[lineageKey][0]
				lineageByText[lineageKey] = lineageByText[lineageKey][1:]
			}
			var sourceMetadata *prepareTurnPrioritySourceMetadata
			metadataKey := input.SourceTable + "\x1f" + lineageKey
			if values := metadataByText[metadataKey]; len(values) > 0 {
				metadata := values[0]
				sourceMetadata = &metadata
				metadataByText[metadataKey] = values[1:]
			}
			facts := prepareTurnPreparedSplitFact(out, line)
			for _, fact := range facts {
				if strings.TrimSpace(fact.Text) == "" {
					continue
				}
				var sourceRowID any
				var sourceOccurrence string
				var sourceTurn int
				if lineage != nil {
					sourceRowID = lineage["source_row_id"]
					sourceOccurrence = strings.TrimSpace(extractionStringFromAny(lineage["source_occurrence_key"]))
					sourceTurn = intFromAny(lineage["turn_index"], 0)
				}
				if sourceMetadata != nil {
					sourceRowID = sourceMetadata.SourceRowID
					sourceOccurrence = sourceMetadata.SourceOccurrence
					sourceTurn = sourceMetadata.SourceTurn
				}
				if sourceTurn == 0 {
					sourceTurn = prepareTurnPrioritySourceTurn(line)
				}
				importance := 0.5
				importancePresent := false
				if lineage != nil {
					importance = prepareTurnPriorityNormalizeScore(extractionFloatFromAny(lineage["importance_score"], 0.5))
					importancePresent = true
				}
				if sourceMetadata != nil && sourceMetadata.ImportancePresent {
					importance = sourceMetadata.Importance
					importancePresent = true
				}
				visibility := "source_scope"
				perspectiveOwner := ""
				allowedViewers := []string(nil)
				if sourceMetadata != nil {
					visibility = sourceMetadata.Visibility
					perspectiveOwner = sourceMetadata.PerspectiveOwner
					allowedViewers = append([]string(nil), sourceMetadata.AllowedViewers...)
				}
				sourceSelectionScore := prepareTurnPriorityNormalizeScore(extractionFloatFromAny(lineage["selection_score"], 0))
				seed := prepareTurnPriorityFactSeed{
					Lane: input.Lane, SourceTable: input.SourceTable, Tier: input.Tier, Fact: fact,
					SourceRowID: sourceRowID, SourceOccurrence: sourceOccurrence, SourceTurn: sourceTurn,
					Importance: importance, ImportancePresent: importancePresent,
					Visibility: visibility, PerspectiveOwner: perspectiveOwner, AllowedViewers: allowedViewers,
					ProjectionSource: "legacy_rendered_line", ParentLineKey: lineageKey, SourceFactCount: len(facts),
					SourceSelectionScore: sourceSelectionScore, SourceSelectionScoreObserved: sourceSelectionScore > 0,
					SourceSelectionScoreIsVector: boolFromAny(lineage["vector_hit"]),
				}
				seeds = append(seeds, seed)
			}
		}
	}
	return seeds
}

// linkSemanticFacts gives the facts found by vector search to the candidates
// that state them, best first, and adds the others as candidates.
func (b *prepareTurnCandidateBuilder) linkSemanticFacts(facts []prepareTurnPrioritySemanticFact) {
	m := b.out.preparation.measurement()
	defer m.start("assembly.semantic_link").end()
	facts = slices.Clone(facts)
	slices.SortStableFunc(facts, func(a, b prepareTurnPrioritySemanticFact) int {
		return cmp.Or(cmp.Compare(b.Similarity, a.Similarity), cmp.Compare(a.UnitID, b.UnitID))
	})
	if len(facts) == 0 {
		return
	}
	texts := make([]string, len(facts))
	prepareTurnParallelFor(len(facts), func(i int) { texts[i] = collapseTextKey(facts[i].Fact.Text) })
	index := newPrepareTurnCandidateFactIndex(b.candidates)
	seeds := b.semanticSeeds(facts, texts, index)
	comparisons, largest := 0, 0
	for i := range facts {
		fact := &facts[i]
		match, compared := index.match(b.candidates, fact, texts[i])
		comparisons += compared
		largest = max(largest, compared)
		if match < 0 {
			before := len(b.candidates)
			b.add([]prepareTurnPriorityFactSeed{seeds[i]})
			if len(b.candidates) > before {
				b.candidates[before].SupplementalQueryMatched = fact.SupplementalQueryMatched
				index.add(before, &b.candidates[before], collapseTextKey(b.candidates[before].CompleteText))
			}
			continue
		}
		candidate := &b.candidates[match]
		candidate.SupplementalQueryMatched = candidate.SupplementalQueryMatched || fact.SupplementalQueryMatched
		if candidate.SemanticUnitID == "" || fact.Similarity > candidate.Relevance {
			candidate.Relevance = prepareTurnPriorityNormalizeScore(fact.Similarity)
			candidate.RelevanceSource = "precise_memory_unit_vector_similarity"
			candidate.SemanticUnitID = fact.UnitID
			candidate.SemanticSimilaritySource = fact.SimilaritySource
		}
	}
	m.add("candidates.semantic_comparisons", comparisons)
	m.add("candidates.semantic_bucket_max_sum", largest)
}

// semanticSeeds returns the seeds of the facts only vector search found, by the
// facts' indexes. They arrive after ordinary assembly and get the same request
// readings here, all at once: reading the request for each took longer than
// the rest of the linking. Candidates are only added while linking, so a fact
// that matches one already needs no seed.
func (b *prepareTurnCandidateBuilder) semanticSeeds(facts []prepareTurnPrioritySemanticFact, texts []string, index *prepareTurnCandidateFactIndex) map[int]prepareTurnPriorityFactSeed {
	unmatched := []int{}
	context := prepareTurnInjectionAssembly{PriorityEntityAliases: b.out.PriorityEntityAliases}
	for i := range facts {
		if match, _ := index.match(b.candidates, &facts[i], texts[i]); match < 0 {
			unmatched = append(unmatched, i)
			context.PriorityFactSeeds = append(context.PriorityFactSeeds, prepareTurnSemanticSeed(&facts[i]))
		}
	}
	if b.out.attachSourceContext != nil && len(unmatched) > 0 {
		b.out.attachSourceContext(&context)
	}
	seeds := make(map[int]prepareTurnPriorityFactSeed, len(unmatched))
	for at, i := range unmatched {
		seeds[i] = context.PriorityFactSeeds[at]
	}
	return seeds
}

func prepareTurnSemanticSeed(semantic *prepareTurnPrioritySemanticFact) prepareTurnPriorityFactSeed {
	lane := strings.TrimSpace(semantic.Lane)
	if lane == "" {
		lane = "event_recent"
	}
	return prepareTurnPriorityFactSeed{
		Lane: lane, SourceTable: "precise_memory_units", Tier: "required", Fact: semantic.Fact,
		SourceRowID: semantic.UnitID, SourceOccurrence: "precise-memory-unit:" + semantic.UnitID,
		SourceTurn: semantic.SourceTurn, Visibility: semantic.Visibility,
		PerspectiveOwner: semantic.Fact.PerspectiveOwner, AllowedViewers: append([]string(nil), semantic.Fact.AllowedViewers...),
		ProjectionSource: "precise_memory_unit", ParentLineKey: semantic.Fact.Text, SourceFactCount: 1,
		SemanticSimilarity: semantic.Similarity, SemanticSimilarityObserved: true,
		SemanticUnitID: semantic.UnitID, SemanticSimilaritySource: semantic.SimilaritySource,
	}
}

// prepareTurnCandidateFactIndex finds the candidates that state a fact: in the
// same words, or as the same value or family of facts.
type prepareTurnCandidateFactIndex struct {
	byText, byValue, byFamily map[string][]int
}

func newPrepareTurnCandidateFactIndex(candidates []prepareTurnPriorityMemoryCandidate) *prepareTurnCandidateFactIndex {
	index := &prepareTurnCandidateFactIndex{map[string][]int{}, map[string][]int{}, map[string][]int{}}
	texts := make([]string, len(candidates))
	prepareTurnParallelFor(len(candidates), func(i int) { texts[i] = collapseTextKey(candidates[i].CompleteText) })
	for i := range candidates {
		index.add(i, &candidates[i], texts[i])
	}
	return index
}

func (x *prepareTurnCandidateFactIndex) add(i int, c *prepareTurnPriorityMemoryCandidate, text string) {
	for _, entry := range []struct {
		index map[string][]int
		key   string
	}{{x.byText, text}, {x.byValue, c.FactValueKey}, {x.byFamily, c.FactFamilyKey}} {
		if entry.key != "" {
			entry.index[entry.key] = append(entry.index[entry.key], i)
		}
	}
}

// match returns the first candidate that states the fact in the same words, or
// else the first of the same value or family, and how many were compared. A
// candidate known to be of another turn is another fact. It returns -1 for
// none.
func (x *prepareTurnCandidateFactIndex) match(candidates []prepareTurnPriorityMemoryCandidate, fact *prepareTurnPrioritySemanticFact, text string) (best, compared int) {
	best = -1
	first := func(indexes []int) {
		compared += len(indexes)
		for _, i := range indexes {
			turn := candidates[i].SourceTurn
			if turn > 0 && fact.SourceTurn > 0 && turn != fact.SourceTurn {
				continue
			}
			if best < 0 || i < best {
				best = i
			}
			return // indexes ascend
		}
	}
	if first(x.byText[text]); best >= 0 {
		return best, compared
	}
	first(x.byValue[fact.Fact.ValueKey])
	first(x.byFamily[fact.Fact.FamilyKey])
	return best, compared
}

// score weighs relevance with importance, recency and the structured signals.
func (b *prepareTurnCandidateBuilder) score(currentTurn int) {
	maxTurn := 0
	for i := range b.candidates {
		maxTurn = max(maxTurn, b.candidates[i].SourceTurn)
	}
	if currentTurn <= 0 && maxTurn > 0 {
		currentTurn = maxTurn + 1
	}
	for i := range b.candidates {
		candidate := &b.candidates[i]
		candidate.Recency = prepareTurnPriorityTurnDistanceRecency(candidate.SourceTurn, currentTurn)
		candidate.FinalScore = candidate.weightedScore()
		candidate.OriginalRelevance, candidate.OriginalScore = candidate.Relevance, candidate.FinalScore
	}
}

func (c *prepareTurnPriorityMemoryCandidate) weightedScore() float64 {
	return prepareTurnPriorityScore(c.Relevance, c.Importance, c.Recency, c.ContinuityBonus, c.StructuredBias)
}

// weighCurrentQuery gives the current input two thirds of the relevance. Query
// order comes from the recall owner: current input (or its continuity query),
// then recent context and supplemental discovery. The original scores stay for
// canonical resolution and diagnostics.
func (b *prepareTurnCandidateBuilder) weighCurrentQuery() {
	current := b.querySet[0]
	relevance := prepareTurnPriorityRelevanceScorer(nil, current)
	if p := b.out.preparation; p != nil {
		relevance = p.relevanceScorer(b.querySet[:1], current)
		texts := make([]string, 0, 2*len(b.candidates))
		for i := range b.candidates {
			texts = append(texts, b.candidates[i].CompleteText)
			if form := b.candidates[i].Minimum; form != nil {
				texts = append(texts, form.Meaning)
			}
		}
		p.primeRelevanceScores(b.querySet[:1], current, texts)
	}
	scores := make([]float64, len(b.candidates))
	low, high := 1.0, 0.0
	for i := range b.candidates {
		score := relevance(b.candidates[i].CompleteText)
		if form := b.candidates[i].Minimum; form != nil {
			score = math.Max(score, relevance(form.Meaning))
		}
		scores[i] = score
		low, high = math.Min(low, score), math.Max(high, score)
	}
	// A short continuation with no distinguishing lexical clue retains the
	// existing context ranking instead of flattening its relevance scores.
	if high <= low {
		return
	}
	for i := range b.candidates {
		candidate := &b.candidates[i]
		candidate.Relevance = (2*scores[i] + candidate.Relevance) / 3
		if candidate.SemanticUnitID != "" {
			candidate.Relevance = math.Max(candidate.Relevance, candidate.OriginalRelevance)
		}
		candidate.FinalScore = candidate.weightedScore()
	}
	prepareTurnScoreReadingGroups(b.candidates)
}

// prepareTurnScoreReadingGroups gives each candidate with a reading the best
// score among the candidates of the same reading group.
func prepareTurnScoreReadingGroups(candidates []prepareTurnPriorityMemoryCandidate) {
	groups := map[string]float64{}
	for i := range candidates {
		if form := candidates[i].Minimum; form != nil {
			groups[form.Group] = math.Max(groups[form.Group], candidates[i].FinalScore)
		}
	}
	for i := range candidates {
		if form := candidates[i].Minimum; form != nil {
			candidates[i].ContextGroupScore = groups[form.Group]
		}
	}
}

// prepareTurnResolveCanonicalCandidates keeps the latest of the candidates with
// one observed identity, ranked; the others are superseded by it. Distinct
// source occurrences remain distinct even when their text happens to match.
func prepareTurnResolveCanonicalCandidates(candidates []prepareTurnPriorityMemoryCandidate) (resolved, superseded []prepareTurnPriorityMemoryCandidate) {
	winners := make(map[string]int, len(candidates))
	for i := range candidates {
		candidate := &candidates[i]
		best, seen := winners[candidate.CanonicalKey]
		if !seen || candidate.SourceTurn > candidates[best].SourceTurn ||
			(candidate.SourceTurn == candidates[best].SourceTurn && candidate.OriginalScore > candidates[best].OriginalScore) {
			winners[candidate.CanonicalKey] = i
		}
	}
	ranked := make([]*prepareTurnPriorityMemoryCandidate, 0, len(winners))
	superseded = make([]prepareTurnPriorityMemoryCandidate, 0, len(candidates)-len(winners))
	for i := range candidates {
		winner := &candidates[winners[candidates[i].CanonicalKey]]
		if winner == &candidates[i] {
			ranked = append(ranked, winner)
			continue
		}
		loser := candidates[i]
		loser.SelectionStatus = "deferred"
		loser.SelectionReason = "canonical_current_resolution"
		loser.SupersededBy = winner.CanonicalFactID
		superseded = append(superseded, loser)
	}
	slices.SortStableFunc(ranked, func(a, b *prepareTurnPriorityMemoryCandidate) int {
		return cmp.Or(
			cmp.Compare(b.FinalScore, a.FinalScore),
			cmp.Compare(b.Relevance, a.Relevance),
			cmp.Compare(b.Importance, a.Importance),
			cmp.Compare(b.SourceTurn, a.SourceTurn),
			strings.Compare(a.CanonicalFactID, b.CanonicalFactID),
		)
	})
	resolved = make([]prepareTurnPriorityMemoryCandidate, len(ranked))
	for i, candidate := range ranked {
		resolved[i] = *candidate
		resolved[i].FinalRank = i + 1
	}
	return resolved, superseded
}
