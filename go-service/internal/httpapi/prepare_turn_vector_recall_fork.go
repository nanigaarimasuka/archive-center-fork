package httpapi

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/dto"
	"github.com/risulongmemory/archive-center-go/internal/parallel"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// prepareTurnVectorRecall searches the vectors of a chat's history for the
// current input and for the recent turns.
type prepareTurnVectorRecall struct {
	s       *Server
	ctx     context.Context
	req     dto.PrepareTurnRequest
	queries []prepareTurnRetrievalQuery

	shadow map[string]any
	timing *backendTimingTrace
	// Passes report their responses into the same counts.
	countsMu sync.Mutex
	counts   map[string]int

	limit        int // per session
	sessionIDs   []string
	passes       []prepareTurnVectorPass
	passContexts map[string]context.Context
	early        map[prepareTurnEarlySearchKey]*prepareTurnEarlySearch

	// The queries that have a vector; origins are their places in queries.
	vectors       [][]float32
	origins       []int
	vectorQueries []prepareTurnRetrievalQuery
	vectorKey     string
}

const (
	prepareTurnMemoryVectorFilter  = `tier == "memory"`
	prepareTurnPreciseVectorFilter = `source_table == "precise_memory_units"`
)

// prepareTurnVectorPass is one way of searching all sessions with all queries.
type prepareTurnVectorPass struct {
	name             string
	filter           func(sessionID string) string
	perSessionLimits map[string]int
}

// prepareTurnEarlySearch is a search started before embedding ended, for a
// recent-turn query whose embedding was kept. It is used only for a final
// search with the same pass, session, query, vector, limit and filter.
type prepareTurnEarlySearch struct {
	vector   []float32
	limit    int
	filter   string
	done     chan struct{}
	results  []vector.VectorDocument
	err      error
	duration time.Duration
}

type prepareTurnEarlySearchKey struct {
	pass, sessionID string
	origin          int
}

// prepareTurnQueryEmbedding is the embedding of one query.
type prepareTurnQueryEmbedding struct {
	vector    []float32
	model     string
	err       error
	attempted bool
	cacheHit  bool
}

// logFailures reports what went wrong.
func (run *prepareTurnVectorRecall) logFailures() {
	for _, key := range []string{"health_error", "query_embedding_error", "query_history_embedding_errors", "search_error", "memory_search_error", "precise_memory_search_error"} {
		if value, ok := run.shadow[key]; ok && fmt.Sprint(value) != "" {
			slog.WarnContext(run.ctx, "memory retrieval failed", "session_id", run.req.ChatSessionID, "stage", key,
				"error", run.s.completeTurnPersistenceDiagnostics([]string{key + ": " + fmt.Sprint(value)}))
		}
	}
}

// checkHealth tells whether the vector store can be searched.
func (run *prepareTurnVectorRecall) checkHealth() bool {
	shadow := run.shadow
	if run.s.Vector == nil {
		shadow["status"] = "disabled"
		shadow["health_error"] = "vector store is not configured"
		return false
	}
	started := time.Now()
	health, err := run.s.Vector.Health(run.ctx)
	run.timing.addElapsed("health", started)
	shadow["health_checked"] = true
	if err != nil {
		shadow["status"] = "degraded"
		shadow["health_error"] = err.Error()
		return false
	}
	shadow["status"] = health.Status
	shadow["collection"] = health.Collection
	shadow["persist_dir"] = health.PersistDir
	shadow["total_count"] = health.TotalCount
	shadow["project_model"] = health.ProjectModel
	shadow["model_ready"] = health.ModelReady
	shadow["preflight_issues"] = health.PreflightIssues
	return true
}

// preparePasses sets the search parameters. They do not depend on the query
// vectors, so searches for already known vectors can start before embedding
// ends.
func (run *prepareTurnVectorRecall) preparePasses(filter string, preciseLimits map[string]int, preciseCount int) {
	// Passes and queries return mostly the same documents; each stored
	// embedding is transferred once for all of them. The store also sends
	// waiting searches together and bounds its requests.
	shared := vector.WithSharedEmbeddings(run.ctx)
	if diagTapeInstalled { // TEMPORARY (perf/lean-diag): fixed query shapes for record/replay
		shared = run.ctx
	}
	run.passContexts = map[string]context.Context{}
	for _, pass := range []string{"all", "memory", "precise"} {
		run.passContexts[pass] = vector.WithQueryResponseObserver(shared, func(size, status int) {
			run.countsMu.Lock()
			defer run.countsMu.Unlock()
			run.counts[pass+".http_responses"]++
			run.counts[pass+".response_bytes"] += size
		})
	}
	// Both passes read few enough documents to compare every one here; the
	// session's other documents are searched by Chroma's index.
	for _, pass := range []string{"memory", "precise"} {
		run.passContexts[pass] = vector.WithExhaustiveSearch(run.passContexts[pass])
	}
	always := func(filter string) func(string) string { return func(string) string { return filter } }
	all := func(sessionID string) string { return fmt.Sprintf("chat_session_id == %q", sessionID) }
	if filter != "" {
		all = always(filter)
	}
	run.passes = []prepareTurnVectorPass{{"all", all, nil}, {"memory", always(prepareTurnMemoryVectorFilter), nil}}
	if preciseCount > 0 {
		run.passes = append(run.passes, prepareTurnVectorPass{"precise", always(prepareTurnPreciseVectorFilter), preciseLimits})
	}
}

// eachSearch lists a pass's searches per session, as they are launched.
func (run *prepareTurnVectorRecall) eachSearch(pass prepareTurnVectorPass, each func(sessionID string, limit int, filter string)) {
	for _, sessionID := range run.sessionIDs {
		limit := run.limit
		if pass.perSessionLimits != nil {
			limit = pass.perSessionLimits[sessionID]
			if limit <= 0 {
				continue
			}
		}
		each(sessionID, limit, pass.filter(sessionID))
	}
}

// useSuppliedVector takes the vector the client sent instead of embedding.
func (run *prepareTurnVectorRecall) useSuppliedVector(supplied []float32) {
	query := prepareTurnRetrievalQuery{Source: "client_query_vector"}
	if len(run.queries) > 0 {
		query = run.queries[0]
	}
	run.addVector(0, query, supplied)
	run.vectorKey = "chroma_query_vector"
	run.shadow["query_vector_supplied_count"] = 1
	run.shadow["query_history_embedding_skipped_count"] = maxInt(len(run.queries)-1, 0)
}

func (run *prepareTurnVectorRecall) addVector(origin int, query prepareTurnRetrievalQuery, value []float32) {
	run.vectors = append(run.vectors, value)
	run.origins = append(run.origins, origin)
	run.vectorQueries = append(run.vectorQueries, query)
}

// embedQueries turns the queries into vectors. Without one for the current
// input there is no search.
func (run *prepareTurnVectorRecall) embedQueries() bool {
	shadow := run.shadow
	shadow["query_embedding_attempted"] = true
	cfg := run.s.completeTurnExtractionConfig(run.req.ClientMeta).Embedder
	model := strings.TrimSpace(cfg.Model)
	shadow["query_embedding_configured"] = cfg.hasConfig()
	shadow["query_embedding_model"] = model
	if !cfg.hasConfig() {
		shadow["search_skipped_reason"] = "missing_chroma_query_vector_and_embedding_config"
		shadow["query_embedding_missing_fields"] = cfg.missingFields()
		return false
	}
	if len(run.queries) == 0 {
		shadow["search_skipped_reason"] = "missing_query_text_for_embedding"
		return false
	}
	historyErrors := []string{}
	for index, embedded := range run.requestEmbeddings(cfg) {
		problem := ""
		if embedded.err != nil {
			problem = embedded.err.Error()
		} else if len(embedded.vector) == 0 {
			problem = "query_embedding_empty"
		}
		if problem == "" {
			run.addVector(index, run.queries[index], embedded.vector)
			model = firstNonEmpty(strings.TrimSpace(embedded.model), model)
			continue
		}
		if index > 0 {
			historyErrors = append(historyErrors, problem)
			continue
		}
		shadow["status"] = "degraded"
		if embedded.err != nil {
			shadow["query_embedding_status"] = "error"
			shadow["query_embedding_error"] = problem
			shadow["search_skipped_reason"] = "query_embedding_failed"
		} else {
			shadow["query_embedding_status"] = "empty"
			shadow["search_skipped_reason"] = problem
		}
		return false
	}
	run.vectorKey = "server_query_embedding"
	if len(run.vectors) > 1 {
		run.vectorKey = "server_query_embeddings"
	}
	shadow["query_embedding_status"] = "ok"
	shadow["query_embedding_model"] = model
	shadow["query_embedding_count"] = len(run.vectors)
	shadow["query_history_embedding_error_count"] = len(historyErrors)
	if len(historyErrors) > 0 {
		shadow["query_history_embedding_errors"] = historyErrors
	}
	return true
}

// requestEmbeddings asks for the embedding of every query. If the current input
// cannot be embedded, no requests are spent on history. History requests are
// then sent together, so embedding takes two waits however many recent turns
// are configured; each keeps its per-call timeout.
func (run *prepareTurnVectorRecall) requestEmbeddings(cfg completeTurnEmbeddingConfig) []prepareTurnQueryEmbedding {
	embeddings := make([]prepareTurnQueryEmbedding, len(run.queries))
	embed := func(index int) {
		text, model, hit, err := queryEmbedding(run.ctx, cfg, run.queries[index].Text)
		embeddings[index] = prepareTurnQueryEmbedding{parseFloat32JSONList(text), model, err, true, hit}
	}
	cacheAllowed := queryEmbeddingCacheAllowed(run.ctx)
	started := time.Now()
	if cacheAllowed {
		run.startEarlySearches(cfg)
	}
	embed(0)
	if embeddings[0].err == nil && len(embeddings[0].vector) > 0 {
		historyTexts := make([]string, 0, len(run.queries)-1)
		for _, query := range run.queries[1:] {
			historyTexts = append(historyTexts, query.Text)
		}
		// Kept queries are left to the cache; new embeddings are kept.
		var skipKept func(string) bool
		var keepNew func(text, embedding, model string)
		if cacheAllowed {
			skipKept = func(text string) bool {
				_, kept := sharedQueryEmbeddingCache.peek(cfg, text)
				return kept
			}
			keepNew = func(text, embedding, model string) {
				sharedQueryEmbeddingCache.store(newQueryEmbeddingCacheKey(cfg, text), embedding, model)
			}
		}
		for offset, batched := range prepareTurnBatchQueryEmbeddings(run.ctx, cfg, historyTexts, skipKept, keepNew) {
			embeddings[offset+1] = prepareTurnQueryEmbedding{parseFloat32JSONList(batched.embedding), batched.model, nil, true, false}
		}
		var workers parallel.Group
		for index := range embeddings {
			if !embeddings[index].attempted {
				workers.Go(func() { embed(index) })
			}
		}
		workers.Wait()
	}
	// This timing measures elapsed preparation, not summed concurrent calls.
	run.timing.addElapsed("embedding", started)
	if cacheAllowed {
		hits := 0
		for _, embedded := range embeddings {
			if embedded.cacheHit {
				hits++
			}
		}
		slog.InfoContext(run.ctx, "query embedding cache", "queries", len(run.queries), "hits", hits,
			"current_input_hit", embeddings[0].cacheHit, "newest_history_hit", len(embeddings) > 1 && embeddings[1].cacheHit,
			"elapsed_ms", time.Since(started).Milliseconds())
	}
	for _, embedded := range embeddings {
		if embedded.attempted {
			run.addCount("embedding_calls")
			if embedded.err != nil || len(embedded.vector) == 0 {
				run.addCount("embedding_failures")
			}
		}
	}
	return embeddings
}

func (run *prepareTurnVectorRecall) addCount(key string) {
	run.countsMu.Lock()
	defer run.countsMu.Unlock()
	run.counts[key]++
}

// startEarlySearches searches for the recent turns whose embedding was kept.
func (run *prepareTurnVectorRecall) startEarlySearches(cfg completeTurnEmbeddingConfig) {
	for index := 1; index < len(run.queries); index++ {
		text, kept := sharedQueryEmbeddingCache.peek(cfg, run.queries[index].Text)
		known := parseFloat32JSONList(text)
		if !kept || len(known) == 0 {
			continue
		}
		for _, pass := range run.passes {
			run.eachSearch(pass, func(sessionID string, limit int, filter string) {
				search := &prepareTurnEarlySearch{vector: known, limit: limit, filter: filter, done: make(chan struct{})}
				run.early[prepareTurnEarlySearchKey{pass.name, sessionID, index}] = search
				go func() {
					defer close(search.done)
					started := time.Now()
					if caught := parallel.Catch(func() {
						search.results, search.err = run.s.Vector.Search(run.passContexts[pass.name], sessionID, known, limit, filter)
					}); caught != nil {
						search.err = caught
					}
					search.duration = time.Since(started)
				}()
			})
		}
	}
}

// waitForEarlySearches lets the early searches end, used or not: they report
// into the counts of the answer.
func (run *prepareTurnVectorRecall) waitForEarlySearches() {
	for _, search := range run.early {
		<-search.done
	}
}

// prepareTurnVectorSearchCall is one search of a pass.
type prepareTurnVectorSearchCall struct {
	sessionID  string
	queryIndex int
	results    []vector.VectorDocument
	err        error
	duration   time.Duration
}

// launch starts a pass's searches. Vector reads are independent of each other,
// so every pass is launched before any is merged; the returned function waits
// and merges sessions and queries in their original order.
func (run *prepareTurnVectorRecall) launch(pass prepareTurnVectorPass) func() ([]vector.VectorDocument, error) {
	passStarted := time.Now()
	calls := []*prepareTurnVectorSearchCall{}
	var searches parallel.Group
	run.eachSearch(pass, func(sessionID string, limit int, filter string) {
		for queryIndex, queryVector := range run.vectors {
			call := &prepareTurnVectorSearchCall{sessionID: sessionID, queryIndex: queryIndex}
			calls = append(calls, call)
			searches.Go(func() {
				if early := run.early[prepareTurnEarlySearchKey{pass.name, sessionID, run.origins[queryIndex]}]; early != nil &&
					early.limit == limit && early.filter == filter && prepareTurnSameFloat32s(early.vector, queryVector) {
					<-early.done
					call.results, call.err, call.duration = early.results, early.err, early.duration
					return
				}
				started := time.Now()
				call.results, call.err = run.s.Vector.Search(run.passContexts[pass.name], sessionID, queryVector, limit, filter)
				call.duration = time.Since(started)
			})
		}
	})
	return func() ([]vector.VectorDocument, error) {
		searches.Wait()
		defer func() { run.timing.addElapsed("pass_"+pass.name, passStarted) }()
		return run.merge(pass.name, calls)
	}
}

// prepareTurnFoundDocument is a document of a pass: its best result, and the
// queries that found it.
type prepareTurnFoundDocument struct {
	best         *vector.VectorDocument
	observations []any
}

// merge joins the results of a pass, best first. A document that several
// searches found is kept once, with its best score.
func (run *prepareTurnVectorRecall) merge(pass string, calls []*prepareTurnVectorSearchCall) ([]vector.VectorDocument, error) {
	// Other passes may still be reporting responses into the same counts.
	run.countsMu.Lock()
	defer run.countsMu.Unlock()
	run.counts[pass+".sessions"] = len(run.sessionIDs)
	run.counts[pass+".queries"] = len(run.vectors)
	found := []*prepareTurnFoundDocument{}
	byKey := map[prepareTurnVectorDocumentKey]*prepareTurnFoundDocument{}
	var firstErr error
	for _, call := range calls {
		run.counts[pass+".calls"]++
		// Summed per-call time; the pass entry is elapsed time.
		run.timing.addMilliseconds("vector_search", durationMilliseconds(call.duration))
		run.counts[pass+".returned_rows"] += len(call.results)
		if call.err != nil {
			if !errors.Is(call.err, vector.ErrNotFound) {
				run.counts[pass+".failures"]++
				firstErr = cmp.Or(firstErr, call.err)
			}
			continue
		}
		for index := range call.results {
			doc := &call.results[index]
			if strings.TrimSpace(doc.ChatSessionID) == "" {
				doc.ChatSessionID = call.sessionID
			}
			key := newPrepareTurnVectorDocumentKey(doc)
			document := byKey[key]
			if document == nil {
				document = &prepareTurnFoundDocument{best: doc}
				byKey[key] = document
				found = append(found, document)
			} else if prepareTurnVectorDocumentRanksBefore(doc, document.best) {
				document.best = doc
			}
			// Only the best score per unit is read from the precise pass.
			if pass != "precise" {
				query := run.vectorQueries[call.queryIndex]
				document.observations = append(document.observations, map[string]any{
					"query": query.Text, "source": query.Source,
					"query_index": call.queryIndex, "rank": index + 1,
					"similarity": doc.Similarity, "similarity_observed": doc.SimilarityAvailable,
				})
			}
		}
	}
	if len(found) == 0 {
		return nil, cmp.Or(firstErr, vector.ErrNotFound)
	}
	sort.SliceStable(found, func(i, j int) bool {
		return prepareTurnVectorDocumentRanksBefore(found[i].best, found[j].best)
	})
	results := make([]vector.VectorDocument, len(found))
	for i, document := range found {
		results[i] = *document.best
		if document.observations != nil {
			metadata := make(map[string]any, len(document.best.Metadata)+1)
			maps.Copy(metadata, document.best.Metadata)
			metadata["recall_queries"] = document.observations
			results[i].Metadata = metadata
		}
	}
	return results, nil
}

// prepareTurnVectorDocumentKey identifies a found document: by its id, or by
// its source and text if it has none.
type prepareTurnVectorDocumentKey struct {
	sessionID, id, sourceTable, sourceRowID, text string
}

func newPrepareTurnVectorDocumentKey(doc *vector.VectorDocument) prepareTurnVectorDocumentKey {
	key := prepareTurnVectorDocumentKey{sessionID: strings.TrimSpace(doc.ChatSessionID), id: strings.TrimSpace(doc.ID)}
	if key.id == "" {
		key.sourceTable, key.sourceRowID, key.text = strings.TrimSpace(doc.SourceTable), strings.TrimSpace(doc.SourceRowID), strings.TrimSpace(doc.DocumentText)
	}
	return key
}

// describeSearch notes what is searched.
func (run *prepareTurnVectorRecall) describeSearch(filter string) {
	shadow := run.shadow
	if strings.TrimSpace(run.s.Cfg.ChromaEndpoint) != "" && run.s.VectorOpenError == nil {
		shadow["source"] = "go_r2_chromadb_product_read"
		shadow["note"] = "R2 product read proof: ChromaDB search is enabled as the support-only vector accelerator"
		shadow["live_retrieval_enabled"] = true
		shadow["chromadb_live_enabled"] = true
	} else {
		shadow["note"] = "R2 bounded recall read drill: ChromaDB vector search remains support-only until endpoint readiness is configured"
	}
	shadow["search_attempted"] = true
	shadow["query_vector_key"] = run.vectorKey
	shadow["query_vector_dim"] = len(run.vectors[0])
	shadow["query_vector_count"] = len(run.vectors)
	shadow["limit"] = run.limit
	shadow["candidate_limit"] = run.limit
	shadow["candidate_policy"] = "ui_configured_vector_recall_limit_per_worldline_history_session"
	shadow["filter"] = filter
	shadow["history_session_ids"] = run.sessionIDs
}

// recordAll notes what the search over all documents found.
func (run *prepareTurnVectorRecall) recordAll(results []vector.VectorDocument, err error) {
	run.recordResults("", results, err)
	if err != nil && !errors.Is(err, vector.ErrNotFound) {
		run.shadow["status"] = "degraded"
	}
}

// recordMemories notes what the search over memories found.
func (run *prepareTurnVectorRecall) recordMemories(results []vector.VectorDocument, err error) {
	run.shadow["memory_search_attempted"] = true
	run.shadow["memory_search_filter"] = prepareTurnMemoryVectorFilter
	run.recordResults("memory_", results, err)
}

func (run *prepareTurnVectorRecall) recordResults(prefix string, results []vector.VectorDocument, err error) {
	shadow := run.shadow
	if err == nil {
		started := time.Now()
		var filtered map[string]any
		results, filtered = run.s.filterPrepareTurnActiveSourceRevisionVectors(run.ctx, run.req.ChatSessionID, results)
		run.timing.addElapsed("revision_checks", started)
		shadow[prefix+"source_revision_filter"] = filtered
		if len(results) == 0 {
			err = vector.ErrNotFound
		}
	}
	shadow[prefix+"search_result"] = prepareTurnVectorSearchStatus(err)
	if shadow[prefix+"search_result"] == "error" {
		shadow[prefix+"search_error"] = err.Error()
		if prefix == "" {
			return
		}
	}
	shadow[prefix+"search_result_count"] = len(results)
	shadow[prefix+"search_results"] = vectorDocumentSearchPreview(results)
}

// recordPrecise notes what the search over precise memories found.
func (run *prepareTurnVectorRecall) recordPrecise(result *prepareTurnVectorRecallResult, results []vector.VectorDocument, err error) {
	shadow := run.shadow
	shadow["precise_memory_search_attempted"] = true
	shadow["precise_memory_search_result"] = prepareTurnVectorSearchStatus(err)
	shadow["precise_memory_search_result_count"] = len(results)
	if err == nil {
		result.PreciseHits, result.PreciseHitsAvailable = results, true
	} else if shadow["precise_memory_search_result"] == "error" {
		shadow["precise_memory_search_error"] = err.Error()
	}
}

func prepareTurnVectorSearchStatus(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, vector.ErrNotFound):
		return "not_found"
	case errors.Is(err, vector.ErrNotEnabled):
		return "err_not_enabled"
	default:
		return "error"
	}
}
