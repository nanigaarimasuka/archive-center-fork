package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

func (s *Server) handleRollback(w http.ResponseWriter, r *http.Request) {
	run := &rollbackRun{s: s, w: w, r: r}
	if run.readRequest() {
		return
	}
	if run.checkStore() {
		return
	}
	if run.stopWorkers() {
		return
	}
	if run.deleteTail() {
		return
	}
	run.collectVectors()
	run.deleteRows()
	run.restoreStates()
	run.deleteVectors()
	run.finish()
}

func rollbackHUDBlockedDeletionFacts() []turnWorkflowHUDFact {
	facts := []turnWorkflowHUDFact{{
		Key: "finality", Owner: "go_backend", Scope: "current_request",
		Status: "blocked", Disposition: "dropped",
		ReasonCode: "source_invalidation_failed", Severity: turnWorkflowHUDSeverityError,
	}}
	for _, item := range []struct {
		key   string
		owner string
	}{
		{key: "raw_persistence", owner: "canonical_store"},
		{key: "derived_memory", owner: "canonical_store"},
		{key: "vector_index", owner: "vector_store"},
	} {
		facts = append(facts, turnWorkflowHUDFact{
			Key: item.key, Owner: item.owner, Scope: "current_turn",
			Status: "blocked", Disposition: "dropped",
			ReasonCode: "source_invalidation_failed", Severity: turnWorkflowHUDSeverityError,
		})
	}
	return facts
}

func rollbackHUDDeletionFact(
	key string,
	owner string,
	deletions map[string]any,
	deletionKeys []string,
) turnWorkflowHUDFact {
	fact := turnWorkflowHUDFact{
		Key: key, Owner: owner, Scope: "current_turn",
		Status: "unobserved", Disposition: "deferred",
		ReasonCode: "rollback_lane_unobserved", Severity: turnWorkflowHUDSeverityNotice,
	}
	observed := 0
	failed := 0
	for _, deletionKey := range deletionKeys {
		result := mapFromAny(deletions[deletionKey])
		if len(result) == 0 {
			continue
		}
		observed++
		ok, typed := result["ok"].(bool)
		if !typed || !ok {
			failed++
		}
	}
	switch {
	case observed == 0:
		return fact
	case failed > 0:
		fact.Status = "partial_error"
		fact.Disposition = "dropped"
		fact.ReasonCode = "rollback_lane_partial_error"
		fact.Severity = turnWorkflowHUDSeverityError
	default:
		fact.Status = "deleted"
		fact.Disposition = "dropped"
		fact.ReasonCode = "rollback_lane_deleted"
		fact.Severity = turnWorkflowHUDSeverityNotice
	}
	return fact
}

func rollbackHUDVectorDeletionFact(deletions map[string]any) turnWorkflowHUDFact {
	fact := turnWorkflowHUDFact{
		Key: "vector_index", Owner: "vector_store", Scope: "current_turn",
		Status: "unobserved", Disposition: "deferred",
		ReasonCode: "rollback_vector_unobserved", Severity: turnWorkflowHUDSeverityNotice,
	}
	result := mapFromAny(deletions["vectors"])
	if len(result) == 0 {
		return fact
	}
	if queued, _ := result["queued"].(bool); queued || strings.EqualFold(strings.TrimSpace(extractionStringFromAny(result["vector_cleanup"])), "queued") {
		fact.Status = "queued"
		fact.Disposition = "deferred"
		fact.ReasonCode = "rollback_vector_cleanup_queued"
		fact.Severity = turnWorkflowHUDSeverityNotice
		fact.Count = intValuePtr(0)
		return fact
	}
	if permanent := intFromAny(result["permanent"], 0); permanent > 0 {
		fact.Status = "partial_error"
		fact.Disposition = "dropped"
		fact.ReasonCode = "rollback_vector_permanent_failure"
		fact.Severity = turnWorkflowHUDSeverityError
		fact.Count = intValuePtr(permanent)
		return fact
	}
	if ok, typed := result["ok"].(bool); !typed || !ok {
		fact.Status = "failed"
		fact.Disposition = "dropped"
		fact.ReasonCode = "rollback_vector_delete_failed"
		fact.Severity = turnWorkflowHUDSeverityError
		return fact
	}
	if retryable := intFromAny(result["retryable_queued"], 0); retryable > 0 {
		fact.Status = "queued"
		fact.Disposition = "deferred"
		fact.ReasonCode = "rollback_vector_retry_queued"
		fact.Severity = turnWorkflowHUDSeverityNotice
		fact.Count = intValuePtr(retryable)
		return fact
	}
	if warning := strings.TrimSpace(extractionStringFromAny(result["warning"])); warning != "" {
		fact.Status = "skipped"
		fact.Disposition = "dropped"
		fact.ReasonCode = "rollback_vector_unavailable"
		fact.Severity = turnWorkflowHUDSeverityWarning
		fact.Count = intValuePtr(0)
		return fact
	}
	count := intFromAny(result["deleted_ids"], intFromAny(result["completed"], 0))
	fact.Count = intValuePtr(maxInt(0, count))
	if count == 0 {
		fact.Status = "empty"
		fact.Disposition = "dropped"
		fact.ReasonCode = "rollback_vector_empty"
		fact.Severity = turnWorkflowHUDSeverityNormal
		return fact
	}
	fact.Status = "deleted"
	fact.Disposition = "dropped"
	fact.ReasonCode = "rollback_vector_deleted"
	fact.Severity = turnWorkflowHUDSeverityNotice
	return fact
}

func clearReferenceRuntimeCandidatesAfterRollback(ctx context.Context, base store.Store, sid string, fromTurn int) (int, error) {
	ref, ok := base.(store.ReferenceLibraryStore)
	if !ok {
		return 0, nil
	}
	bindings, err := ref.ListSessionReferenceBindings(ctx, sid, false)
	if err != nil {
		return 0, err
	}
	cleared := 0
	for _, binding := range bindings {
		runtimeState, err := ref.GetSessionReferenceRuntime(ctx, binding.BindingID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return cleared, err
		}
		if runtimeState.CandidateSourceTurn <= 0 || runtimeState.CandidateSourceTurn < fromTurn {
			continue
		}
		runtimeState.CandidateNodeID = ""
		runtimeState.CandidateSourceTurn = 0
		runtimeState.CandidateEvidenceJSON = ""
		runtimeState.CandidateConfirmed = false
		runtimeState.LastClaimIDsJSON = ""
		runtimeState.DiagnosticsJSON = `{"reason":"candidate_source_turn_rolled_back"}`
		if err := ref.UpsertSessionReferenceRuntime(ctx, runtimeState, runtimeState.Revision); err != nil {
			return cleared, err
		}
		cleared++
	}
	return cleared, nil
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func rollbackVectorDocumentIDs(ctx context.Context, st store.Store, sid string, fromTurn int) ([]string, error) {
	if st == nil {
		return nil, nil
	}
	ids := []string{}
	seen := map[string]bool{}
	add := func(candidates ...string) {
		for _, id := range candidates {
			id = strings.TrimSpace(id)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			ids = append(ids, id)
		}
	}

	memories, err := st.ListMemories(store.WithRowOutline(ctx), sid, fromTurn, 0)
	if err != nil {
		if !errors.Is(err, store.ErrNotEnabled) {
			return nil, err
		}
	} else {
		for _, mem := range memories {
			if mem.ChatSessionID != "" && mem.ChatSessionID != sid {
				continue
			}
			if mem.ID > 0 {
				add(memoryVectorDocumentID(sid, mem), rollbackVectorDocumentAlias("memory", sid, mem.ID), rollbackVectorDocumentLegacyAlias("memory", mem.ID))
			}
		}
	}

	evidence, err := st.ListEvidence(store.WithRowOutline(ctx), sid)
	if err != nil {
		if !errors.Is(err, store.ErrNotEnabled) {
			return nil, err
		}
	} else {
		for _, item := range evidence {
			if item.ID > 0 && item.SourceTurnEnd >= fromTurn {
				add(rollbackVectorDocumentAlias("evidence", sid, item.ID), rollbackVectorDocumentLegacyAlias("evidence", item.ID))
			}
		}
	}

	worldRules, err := st.ListWorldRules(store.WithRowOutline(ctx), sid)
	if err != nil {
		if !errors.Is(err, store.ErrNotEnabled) {
			return nil, err
		}
	} else {
		for _, item := range worldRules {
			if item.ID > 0 && item.SourceTurn >= fromTurn {
				add(rollbackVectorDocumentAlias("world_rule", sid, item.ID), rollbackVectorDocumentLegacyAlias("world_rule", item.ID))
			}
		}
	}

	triples, err := st.ListKGTriples(store.WithRowOutline(ctx), sid)
	if err != nil {
		if !errors.Is(err, store.ErrNotEnabled) {
			return nil, err
		}
	} else {
		for _, item := range triples {
			if item.ID > 0 && (item.SourceTurn >= fromTurn || item.ValidFrom >= fromTurn) {
				add(rollbackVectorDocumentAlias("kg_triple", sid, item.ID), rollbackVectorDocumentLegacyAlias("kg_triple", item.ID))
			}
		}
	}

	episodes, err := st.ListEpisodeSummaries(store.WithRowOutline(ctx), sid, 0, 0, 0)
	if err != nil {
		if !errors.Is(err, store.ErrNotEnabled) {
			return nil, err
		}
	} else {
		for _, item := range episodes {
			if item.ID > 0 && (item.ToTurn >= fromTurn || item.FromTurn >= fromTurn) {
				add(rollbackVectorDocumentAlias("episode", sid, item.ID), rollbackVectorDocumentLegacyAlias("episode", item.ID))
			}
		}
	}

	if chapterStore, ok := st.(store.ChapterSummaryStore); ok {
		chapters, err := chapterStore.SearchChapterSummaries(ctx, sid, "", 0, 0, 0)
		if err != nil && !errors.Is(err, store.ErrNotEnabled) {
			return nil, err
		}
		for _, item := range chapters {
			if item.ID > 0 && (item.ToTurn >= fromTurn || item.FromTurn >= fromTurn) {
				add(rollbackVectorDocumentAlias("chapter", sid, item.ID), rollbackVectorDocumentLegacyAlias("chapter", item.ID))
			}
		}
	}

	if arcStore, ok := st.(store.ArcSummaryStore); ok {
		arcs, err := arcStore.ListArcSummaries(ctx, sid, "", 0)
		if err != nil && !errors.Is(err, store.ErrNotEnabled) {
			return nil, err
		}
		for _, item := range arcs {
			if item.ID > 0 && (item.ToTurn >= fromTurn || item.FromTurn >= fromTurn) {
				add(rollbackVectorDocumentAlias("arc", sid, item.ID), rollbackVectorDocumentLegacyAlias("arc", item.ID))
			}
		}
	}

	if sagaStore, ok := st.(store.SagaDigestStore); ok {
		sagas, err := sagaStore.ListSagaDigests(ctx, sid, 0)
		if err != nil && !errors.Is(err, store.ErrNotEnabled) {
			return nil, err
		}
		for _, item := range sagas {
			if item.ID > 0 && (item.ToTurn >= fromTurn || item.FromTurn >= fromTurn) {
				add(rollbackVectorDocumentAlias("saga", sid, item.ID), rollbackVectorDocumentLegacyAlias("saga", item.ID))
			}
		}
	}
	return ids, nil
}

func rollbackVectorDocumentAlias(tier, sid string, rowID int64) string {
	tier = strings.TrimSpace(tier)
	sid = strings.TrimSpace(sid)
	if tier == "" || sid == "" || rowID <= 0 {
		return ""
	}
	return fmt.Sprintf("%s:%s:%d", tier, sid, rowID)
}

func rollbackVectorDocumentLegacyAlias(tier string, rowID int64) string {
	tier = strings.TrimSpace(tier)
	if tier == "" || rowID <= 0 {
		return ""
	}
	return fmt.Sprintf("%s:%d", tier, rowID)
}

func memoryVectorDocumentID(sid string, mem store.Memory) string {
	sid = strings.TrimSpace(sid)
	if sid == "" {
		return ""
	}
	sourceRowID := ""
	if mem.ID > 0 {
		sourceRowID = strconv.FormatInt(mem.ID, 10)
	} else if mem.TurnIndex > 0 {
		sourceRowID = fmt.Sprintf("turn_%d_memory", mem.TurnIndex)
	}
	if sourceRowID == "" {
		return ""
	}
	return fmt.Sprintf("memory:%s:%s", sid, sourceRowID)
}

func nilIfNegative(value int) any {
	if value < 0 {
		return nil
	}
	return value
}

func vectorDocumentSearchPreview(docs []vector.VectorDocument) []map[string]any {
	out := make([]map[string]any, len(docs))
	prepareTurnParallelFor(len(docs), func(i int) { out[i] = vectorDocumentPreview(&docs[i]) })
	return out
}

func vectorDocumentPreview(doc *vector.VectorDocument) map[string]any {
	item := map[string]any{
		"id":              doc.ID,
		"tier":            doc.Tier,
		"chat_session_id": doc.ChatSessionID,
		"source_table":    doc.SourceTable,
		"source_row_id":   doc.SourceRowID,
		"schema_version":  doc.SchemaVersion,
		"preview":         truncateTextForShadow(doc.DocumentText, 240),
	}
	if doc.SimilarityAvailable {
		item["similarity"] = doc.Similarity
		item["distance"] = doc.Distance
		item["similarity_source"] = doc.SimilaritySource
	}
	if queries := sliceFromAny(doc.Metadata["recall_queries"]); len(queries) > 0 {
		item["recall_queries"] = append([]any{}, queries...)
	}
	if strings.TrimSpace(doc.SearchTextPolicy) != "" {
		item["search_text_policy"] = strings.TrimSpace(doc.SearchTextPolicy)
	}
	if strings.TrimSpace(doc.RawLanguage) != "" {
		item["raw_language"] = strings.TrimSpace(doc.RawLanguage)
	}
	if strings.TrimSpace(doc.SummaryLanguage) != "" {
		item["summary_language"] = strings.TrimSpace(doc.SummaryLanguage)
	}
	if strings.TrimSpace(doc.SessionOutputLanguage) != "" {
		item["session_output_language"] = strings.TrimSpace(doc.SessionOutputLanguage)
	}
	if doc.AliasCount > 0 {
		item["alias_count"] = doc.AliasCount
	}
	if doc.MigrationID > 0 {
		item["migration_id"] = doc.MigrationID
	}
	if strings.TrimSpace(doc.MigratedFromSessionID) != "" {
		item["migrated_from_session_id"] = doc.MigratedFromSessionID
	}
	return item
}

func hasStructuredFeedback(msgs []map[string]any) bool {
	for _, m := range msgs {
		keys := []string{"score", "rating", "feedback_type", "category", "suggestion", "correction", "issues", "improvements", "critique", "review"}
		for _, k := range keys {
			if _, ok := m[k]; ok {
				return true
			}
		}
	}
	return false
}

func completeTurnPreserveRequestedTurnIndex(meta map[string]any) bool {
	if completeTurnBoolFromAny(meta["preserve_requested_turn_index"]) {
		return true
	}
	activeBackfill := mapFromAny(meta["active_chat_backfill"])
	if completeTurnBoolFromAny(activeBackfill["preserve_requested_turn_index"]) {
		return true
	}
	source := strings.TrimSpace(fmt.Sprint(activeBackfill["source"]))
	switch source {
	case "active_chat_recent_rebuild", "risu_active_chat_complete_turn_backfill":
		return true
	default:
		return false
	}
}

func hasImprovementTrace(trace *map[string]any) bool {
	if trace == nil || len(*trace) == 0 {
		return false
	}
	keys := []string{"score", "rating", "feedback_type", "category", "suggestion", "correction", "issues", "improvements", "critique", "review"}
	for _, k := range keys {
		if _, ok := (*trace)[k]; ok {
			return true
		}
	}
	return false
}

func stringPtrValue(v *string, fallback string) string {
	if v == nil {
		return fallback
	}
	return strings.TrimSpace(*v)
}

func intPtrValue(v *int, fallback int) int {
	if v == nil {
		return fallback
	}
	return *v
}
