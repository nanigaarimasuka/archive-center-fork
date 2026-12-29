package httpapi

import (
	"context"
	"slices"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// runSourceDiscoveryPipelineWith searches for sources about a work, reads them,
// and has facts extracted from them, until a round brings nothing new. It
// returns the input with the sources read, the result, how well the requested
// domains are covered, and the state of the discovery.
func runSourceDiscoveryPipelineWith(ctx context.Context, cfg completeTurnLLMConfig, input store.SourceDiscoveryInput, deps sourceDiscoveryPipelineDeps) (store.SourceDiscoveryInput, map[string]any, map[string]any, string) {
	d := sourceDiscovery{
		ctx: ctx, cfg: cfg, input: input, deps: deps,
		seenURLs: map[string]bool{}, seenQueries: map[string]bool{}, seenDocuments: map[string]bool{}, seenSections: map[string]map[string]any{},
		pending:    slices.Clone(input.Sources),
		candidates: []map[string]any{}, coverageDeltas: []map[string]any{}, searchRounds: []map[string]any{},
		processing: []map[string]any{}, documents: []map[string]any{}, extractionTraces: []map[string]any{},
		observations: []any{}, sections: []any{}, exceptions: []any{},
	}
	if len(input.Sources) == 0 {
		d.frontier = []map[string]any{{"query": strings.TrimSpace(input.WorkQuery), "domain": "identity", "generated_by": "initial_work_query", "state": "pending"}}
	}
	for round := 1; d.round(round); round++ {
	}
	d.input.Sources = sourceDiscoverySourcesFromObservations(d.observations)
	return d.outcome()
}

type sourceDiscovery struct {
	ctx   context.Context
	cfg   completeTurnLLMConfig
	input store.SourceDiscoveryInput
	deps  sourceDiscoveryPipelineDeps

	frontier []map[string]any // the queries to search next
	pending  []store.SourceDiscoverySource

	seenURLs      map[string]bool
	seenQueries   map[string]bool
	seenDocuments map[string]bool           // by content hash
	seenSections  map[string]map[string]any // the first section with a content

	candidates        []map[string]any
	coverageDeltas    []map[string]any
	searchRounds      []map[string]any
	processing        []map[string]any
	documents         []map[string]any
	extractionTraces  []map[string]any
	extractionFailure map[string]any
	duplicateSections int

	observations, sections, exceptions []any

	saturated        bool // a round brought nothing new
	timedOut         bool
	extractionCutOff bool // not every section could be analysed
}

// round searches, reads and extracts once. It reports whether another round is
// to follow.
func (d *sourceDiscovery) round(round int) bool {
	if err := d.ctx.Err(); err != nil {
		d.exceptions = append(d.exceptions, map[string]any{"code": "operational_timeout", "message": err.Error()})
		d.timedOut = true
		return false
	}
	queries := []string{}
	if len(d.pending) == 0 && d.deps.search != nil {
		queries = d.search(round)
	}
	observations, sections, failures := d.read(round)
	d.observations = append(d.observations, observations...)
	d.sections = append(d.sections, sections...)
	d.exceptions = append(d.exceptions, failures...)

	candidates, followUps := d.extract(round, sections)
	before := len(d.candidates)
	d.candidates, _ = reconcileSourceCandidates(d.candidates, candidates)
	enrichSourceCandidatesWithEquivalentEvidence(d.candidates, d.sections)
	gained := len(d.candidates) - before
	d.coverageDeltas = append(d.coverageDeltas, map[string]any{
		"round": round, "queries": queries, "new_sources": len(observations),
		"failed_sources": len(failures), "new_sections": len(sections),
		"new_candidates": gained, "duplicate_candidates": len(candidates) - gained,
	})
	d.frontier = uniqueSourceDiscoveryFrontier(followUps, d.seenQueries)
	if d.extractionCutOff {
		return false
	}
	d.saturated = len(d.frontier) == 0 && gained == 0
	return !d.saturated
}

// search asks the queries not asked before, and queues the new sources found.
func (d *sourceDiscovery) search(round int) []string {
	asked := []string{}
	for _, item := range d.frontier {
		query := strings.TrimSpace(stringFromMap(item, "query"))
		key := strings.ToLower(query)
		if query == "" || d.seenQueries[key] {
			continue
		}
		d.seenQueries[key] = true
		asked = append(asked, query)
		input := d.input
		input.WorkQuery, input.Sources = query, nil
		sources, diagnostics, err := d.deps.search(d.ctx, input)
		if err != nil {
			d.exceptions = append(d.exceptions, map[string]any{"query": query, "code": "search_provider_failed", "message": err.Error()})
			continue
		}
		d.searchRounds = append(d.searchRounds, map[string]any{"round": round, "query": query, "diagnostics": diagnostics})
		for _, source := range sources {
			if key := canonicalDiscoveryURL(source.URL); key != "" && !d.seenURLs[key] {
				d.seenURLs[key] = true
				d.pending = append(d.pending, source)
			}
		}
	}
	return asked
}

// read fetches the queued sources. It returns what was observed, the sections
// not seen before, and the sources that failed.
func (d *sourceDiscovery) read(round int) (observations, sections, failures []any) {
	observations, sections, failures = []any{}, []any{}, []any{}
	for _, source := range d.pending {
		key := canonicalDiscoveryURL(source.URL)
		if key == "" {
			continue
		}
		d.seenURLs[key] = true
		observation, found, err := d.deps.fetch(d.ctx, source)
		if err != nil {
			failures = append(failures, map[string]any{"url": source.URL, "code": discoveryFetchErrorCode(err), "message": err.Error()})
			continue
		}
		duplicate := d.keepDocument(source, observation)
		observations = append(observations, observation)
		processed := map[string]any{
			"round": round, "source_url": source.URL, "document_sha256": observation["document_sha256"],
			"discovered_sections": len(found), "processing_status": "normalized_for_extraction",
		}
		d.processing = append(d.processing, processed)
		if duplicate {
			observation["extraction_status"] = "duplicate_content_hash"
			processed["processing_status"] = "duplicate_content_hash_skipped"
			continue
		}
		sections = append(sections, d.newSections(source, observation, found)...)
	}
	// Internal links remain in source provenance. Coverage-driven follow-up
	// queries decide which pages deserve another network and LLM pass.
	d.pending = nil
	return observations, prioritizeDiscoverySections(sections), failures
}

// keepDocument moves the raw text of a source out of its observation, and
// reports whether a document with the same content was read before.
func (d *sourceDiscovery) keepDocument(source store.SourceDiscoverySource, observation map[string]any) (duplicate bool) {
	hash, text := stringFromMap(observation, "document_sha256"), stringFromMap(observation, "_raw_body")
	delete(observation, "_raw_body")
	if hash == "" {
		return false
	}
	if text != "" {
		d.documents = append(d.documents, map[string]any{
			"document_sha256": hash, "raw_text": text,
			"source_url":  firstNonEmpty(stringFromMap(observation, "final_url"), stringFromMap(observation, "requested_url")),
			"source_type": source.SourceType, "media_type": observation["media_type"], "retrieved_at": observation["retrieved_at"],
			"document_title": observation["document_title"],
		})
	}
	duplicate = d.seenDocuments[hash]
	d.seenDocuments[hash] = true
	return duplicate
}

// newSections returns the sections with content not seen before. The others
// are added to the first one as further evidence.
func (d *sourceDiscovery) newSections(source store.SourceDiscoverySource, observation map[string]any, found []map[string]any) []any {
	sections := []any{}
	for _, section := range found {
		section["source_url"] = source.URL
		section["source_type"] = source.SourceType
		section["document_sha256"] = observation["document_sha256"]
		section["review_state"] = "pending"
		if signature := discoverySectionSignature(section); signature != "" {
			if first := d.seenSections[signature]; first != nil {
				appendDiscoveryEquivalentEvidence(first, section)
				d.duplicateSections++
				continue
			}
			d.seenSections[signature] = section
		}
		sections = append(sections, section)
	}
	return sections
}

// extract has the facts of the sections extracted, with the queries that could
// complete them.
func (d *sourceDiscovery) extract(round int, sections []any) (candidates, followUps []map[string]any) {
	if len(sections) == 0 || d.deps.extract == nil {
		return nil, nil
	}
	candidates, followUps, trace, err := d.deps.extract(d.ctx, d.cfg, d.input, map[string]any{"section_candidates": sections})
	if err != nil {
		d.extractionFailure = sourceCandidateExtractionFailure(err)
		d.exceptions = append(d.exceptions, map[string]any{"round": round, "code": "candidate_extraction_failed", "message": err.Error()})
		return nil, nil
	}
	d.extractionTraces = append(d.extractionTraces, trace)
	if boolFromAny(trace["processing_incomplete"]) || boolFromAny(trace["input_truncated"]) || int64FromMap(trace, "processed_sections", 0) < int64FromMap(trace, "discovered_sections", 0) {
		d.extractionCutOff = true
		d.exceptions = append(d.exceptions, map[string]any{"round": round, "code": "processing_inventory_incomplete", "message": "not every normalized section fit in the bounded extraction request"})
	}
	return candidates, followUps
}

func (d *sourceDiscovery) outcome() (store.SourceDiscoveryInput, map[string]any, map[string]any, string) {
	conflicts, uncertainties := sourceDiscoveryReconciliation(d.candidates)
	extraction := d.extractionFailure
	if len(extraction) == 0 {
		extraction = summarizeSourceDiscoveryExtraction(d.extractionTraces, d.sections)
	}
	coverage := discoveryCoverageFromCandidates(normalizedDiscoveryDomains(d.input.RequestedDomains), d.candidates, d.observations, d.coverageDeltas, d.exceptions, d.saturated, d.timedOut || d.extractionCutOff)
	state, reason := d.state(len(conflicts), len(uncertainties), len(coverageMissingDomains(coverage)))
	return d.input, map[string]any{
		"contract": "source-discovery-result.v1", "admission_status": "pending",
		"extraction_contract":         sourceCandidateExtractionContract,
		"termination_reason":          reason,
		"observations":                d.observations,
		"section_candidates":          d.sections,
		"exceptions":                  d.exceptions,
		"discovered_candidates":       d.candidates,
		"dynamic_query_frontier":      d.frontier,
		"coverage_delta":              d.coverageDeltas,
		"processing_inventory":        d.processing,
		"duplicate_analysis_sections": d.duplicateSections,
		"extraction":                  extraction,
		"_retained_documents":         mapsToAny(d.documents),
		"search_rounds":               d.searchRounds,
		"search_llm":                  sourceDiscoverySearchSummary(d.searchRounds),
		"conflicts":                   conflicts,
		"uncertainties":               uncertainties,
		"source_lineage":              sourceDiscoverySourceLineage(d.observations),
		"scope_distinct_groups":       sourceDiscoveryScopeDistinctGroups(d.candidates),
		"review_queue":                map[string]any{"mode": "exception_only", "conflicts": conflicts, "uncertainties": uncertainties, "admission_eligible": false},
		"admission_preview":           sourceDiscoveryAdmissionPreview(d.candidates, conflicts, uncertainties),
	}, coverage, state
}

// state tells what is to happen with the discovery, and why it ended.
func (d *sourceDiscovery) state(conflicts, uncertainties, missingDomains int) (state, reason string) {
	switch {
	case d.saturated && len(d.candidates) > 0 && conflicts == 0 && missingDomains == 0:
		return "ready_for_admission", "coverage_saturation"
	case d.extractionCutOff:
		return "insufficient_source_coverage", "analysis_backlog_remaining"
	case d.timedOut:
		return "insufficient_source_coverage", "operational_limit_reached"
	case len(d.observations) == 0 && d.deps.search == nil && len(d.input.Sources) == 0:
		return "insufficient_source_coverage", "search_provider_required"
	case len(d.observations) == 0:
		return "blocked_by_access_policy", "all_sources_blocked_or_failed"
	case conflicts > 0 || uncertainties > 0:
		return "awaiting_exception_review", "exception_review_required"
	}
	return "insufficient_source_coverage", "insufficient_source_coverage"
}
