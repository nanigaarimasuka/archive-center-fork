package httpapi

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// buildSessionReferenceRecallWithSceneContext finds what the reference works
// bound to the session say about the query, and leaves out what the session
// already covers. A limit of -1 allows every approved item.
func (s *Server) buildSessionReferenceRecallWithSceneContext(ctx context.Context, sid, query string, limit int, clientMeta map[string]any, messages []map[string]any, sceneContext referenceCoverageSceneContext) referenceRecallResult {
	recall := referenceRecall{
		s: s, ctx: ctx, messages: messages, scene: sceneContext, scopes: map[string]referenceRecallScope{},
		result: referenceRecallResult{
			ContractVersion:    referenceRecallContractVersion,
			Status:             "skipped",
			Mode:               "shadow",
			ChatSessionID:      strings.TrimSpace(sid),
			Query:              strings.TrimSpace(query),
			Selected:           []referenceRecallItem{},
			RelationCompanions: []referenceRecallItem{},
			Excluded:           []referenceRecallItem{},
			InjectionItems:     []referenceInjectionItem{},
			Warnings:           []string{},
			ScoreContract:      referenceVectorScoreContract(),
			CoverageShadow:     newReferenceCoverageSummary(sceneContext),
			ReferenceModes:     map[string]int{},
		},
	}
	recall.run(limit, clientMeta)
	return recall.result
}

type referenceRecall struct {
	s        *Server
	ctx      context.Context
	messages []map[string]any
	scene    referenceCoverageSceneContext

	bindings   []store.SessionReferenceBinding
	scopes     map[string]referenceRecallScope // by binding
	fieldIndex referenceCoverageFieldIndexSummary
	failures   int // bindings that could not be read
	result     referenceRecallResult
}

func (r *referenceRecall) warn(warning string) {
	r.result.Warnings = append(r.result.Warnings, warning)
}

func (r *referenceRecall) fail(warning string) {
	r.warn(warning)
	r.result.Status = "failed"
}

func (r *referenceRecall) run(limit int, clientMeta map[string]any) {
	if r.result.ChatSessionID == "" || r.result.Query == "" {
		r.warn("missing_session_or_query")
		return
	}
	library, ok := r.s.Store.(store.ReferenceLibraryStore)
	if !ok {
		r.fail("reference_store_unavailable")
		return
	}
	bindings, err := library.ListSessionReferenceBindings(r.ctx, r.result.ChatSessionID, false)
	if err != nil {
		r.fail("reference_binding_read_failed: " + err.Error())
		return
	}
	r.bindings = bindings
	r.result.BindingCount, r.result.LiveBindingCount = len(bindings), len(bindings)
	r.result.ReferenceModes = referenceBindingModeCounts(bindings)
	if len(bindings) == 0 {
		r.result.Status = "empty"
		return
	}
	r.loadScopes(library, clientMeta)

	if limit == -1 {
		limit = 0
		for _, scope := range r.scopes {
			limit += len(referenceRecallApprovedIDs(scope))
		}
	}
	if limit <= 0 {
		r.applyCoverage()
		r.result.Status = "empty"
		if r.degraded() {
			r.result.Status = "degraded"
		}
		return
	}
	search, unavailable := r.openSearch(clientMeta)
	if unavailable != "" {
		r.fail(unavailable)
		return
	}
	answered := 0
	for _, binding := range r.bindings {
		if r.searchBinding(search, binding) {
			answered++
		}
	}
	if answered == 0 {
		switch {
		case r.failures > 0 || len(r.scopes) == 0:
			r.result.Status = "failed"
		case r.degraded():
			r.result.Status = "degraded"
		default:
			r.result.Status = "empty"
		}
		return
	}
	r.choose(limit)
}

// loadScopes reads the approved items of every bound work, and which of the
// session's fields they are about.
func (r *referenceRecall) loadScopes(library store.ReferenceLibraryStore, clientMeta map[string]any) {
	sceneEntities := referenceRecallStringSet(clientMeta["reference_scene_entity_ids"])
	for _, binding := range r.bindings {
		scope, err := loadReferenceRecallScope(r.ctx, library, binding, sceneEntities)
		if err != nil {
			r.warn("binding_scope_failed:" + binding.BindingID + ": " + err.Error())
			r.failures++
			continue
		}
		if referenceBindingMode(binding) == referenceModeUnknown {
			r.warn("reference_mode_unknown:" + binding.BindingID)
		}
		r.scopes[binding.BindingID] = scope
	}
	fieldIndex, warnings := r.s.buildReferenceCoverageFieldIndex(r.ctx, r.bindings, r.scopes, r.result.Query, r.messages, r.scene)
	r.fieldIndex, r.result.CoverageShadow.FieldIndex = fieldIndex, fieldIndex
	r.result.Warnings = append(r.result.Warnings, warnings...)
}

func (r *referenceRecall) degraded() bool {
	return r.failures > 0 || r.fieldIndex.Status == "degraded"
}

type referenceRecallSearch struct {
	querier         vector.ExactMetadataQuerier
	query           []float32
	provider, model string
}

// openSearch prepares the query for the vector store, or returns why there can
// be no search.
func (r *referenceRecall) openSearch(clientMeta map[string]any) (search referenceRecallSearch, unavailable string) {
	if r.s.ReferenceVectorOpenError != nil {
		return search, "reference_vector_open_failed"
	}
	if r.s.ReferenceVector == nil {
		return search, "reference_vector_unavailable"
	}
	querier, ok := r.s.ReferenceVector.(vector.ExactMetadataQuerier)
	if !ok {
		return search, "reference_vector_exact_query_unavailable"
	}
	embedder := r.s.completeTurnExtractionConfig(clientMeta).Embedder
	if !embedder.hasConfig() {
		return search, "embedding_config_missing"
	}
	embeddingJSON, model, err := callQueryEmbedding(r.ctx, embedder, r.result.Query)
	if err != nil {
		return search, "reference_query_embedding_failed: " + err.Error()
	}
	search = referenceRecallSearch{querier: querier, query: parseFloat32JSONList(embeddingJSON), provider: embedder.Provider, model: model}
	if len(search.query) == 0 {
		return search, "reference_query_embedding_empty"
	}
	return search, ""
}

// searchBinding sorts the hits of one bound work into selected and excluded
// items. It reports whether the vector store answered.
func (r *referenceRecall) searchBinding(search referenceRecallSearch, binding store.SessionReferenceBinding) bool {
	scope, ok := r.scopes[binding.BindingID]
	if !ok {
		return false
	}
	approvedIDs := referenceRecallApprovedIDs(scope)
	if len(approvedIDs) == 0 {
		return false
	}
	if err := validateReferenceQueryEmbeddingSpace(r.ctx, r.s.ReferenceVector, binding.WorkID, binding.ContinuityID, approvedIDs, search.provider, search.model); err != nil {
		r.warn("embedding_space_mismatch:" + binding.BindingID + ": " + err.Error())
		r.failures++
		return false
	}
	hits, err := search.querier.QueryExact(r.ctx, vector.ExactQuery{Embedding: search.query, Limit: len(approvedIDs), Where: map[string]any{"$and": []map[string]any{
		{"work_id": binding.WorkID},
		{"continuity_id": binding.ContinuityID},
		{"review_status": "approved"},
	}}})
	if errors.Is(err, vector.ErrNotFound) {
		return true
	}
	if err != nil {
		r.warn("reference_vector_query_failed:" + binding.BindingID + ": " + err.Error())
		r.failures++
		return false
	}
	for _, hit := range hits {
		item, include := referenceRecallCanonicalItem(scope, hit)
		if !include {
			continue
		}
		item = applyReferenceCoverageShadow(item, scope, r.result.Query, r.messages, r.scene)
		if item.Eligible {
			r.result.Selected = append(r.result.Selected, item)
		} else {
			r.result.Excluded = append(r.result.Excluded, item)
		}
	}
	return true
}

// choose orders the selected items and takes as many of them as may be sent.
func (r *referenceRecall) choose(limit int) {
	slices.SortStableFunc(r.result.Selected, func(a, b referenceRecallItem) int {
		return cmp.Or(
			cmp.Compare(referenceRecallBindingPriority(r.bindings, b.BindingID), referenceRecallBindingPriority(r.bindings, a.BindingID)),
			cmp.Compare(a.ChromaRank, b.ChromaRank),
		)
	})
	// Coverage and whole-source packing own the delivery limit. A covered hit
	// must not consume a slot before the next Chroma-ranked source is examined.
	r.result.RelationCompanions = buildPrimaryReferenceRelationCompanions(r.scopes, r.result.Selected, r.result.Query, r.messages, r.scene, limit)
	r.applyCoverage()
	r.result.InjectionItems, r.result.CoverageShadow.Application = buildReferenceCoverageInjectionItems(r.bindings, r.scopes, r.result.Selected, r.result.RelationCompanions, r.fieldIndex, limit)
	if len(r.result.Selected) > limit {
		r.result.Selected = r.result.Selected[:limit] // Keep the preview payload bounded after packing.
	}
	switch {
	case r.degraded():
		r.result.Status = "degraded"
	case len(r.result.Selected) == 0 && len(r.result.InjectionItems) == 0:
		r.result.Status = "empty"
	default:
		r.result.Status = "ready"
	}
}

// applyCoverage records what the session already covers, as applied to the
// items.
func (r *referenceRecall) applyCoverage() {
	r.result.CoverageShadow = summarizeReferenceCoverage(r.result.Selected, r.result.Excluded, r.scene, r.fieldIndex)
	r.result.CoverageShadow.Mode = "applied"
	r.result.CoverageShadow.InjectionFiltered = true
	r.result.Mode = "live"
}
