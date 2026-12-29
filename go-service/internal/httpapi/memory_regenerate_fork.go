package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// handleRegenerateMemory makes the memories of a turn again: as a job if the
// store keeps source revisions, else at once.
func (s *Server) handleRegenerateMemory(w http.ResponseWriter, r *http.Request) {
	if !s.usesShadowWriteStore() {
		writeShadowGuard(w, "POST /explorer/memories/regenerate")
		return
	}
	if s.Store == nil {
		writeInternalError(w, "store is not configured")
		return
	}
	var req explorerRegenerateMemoryRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBadRequest(w, "invalid JSON body")
		return
	}
	sid := strings.TrimSpace(req.ChatSessionID)
	if sid == "" {
		writeBadRequest(w, "chat_session_id is required")
		return
	}
	if req.TurnIndex <= 0 {
		writeBadRequest(w, "turn_index is required")
		return
	}

	userText, assistantText, err := s.turnTexts(r.Context(), sid, req.TurnIndex)
	if err != nil {
		writeInternalError(w, err.Error())
		return
	}
	if strings.TrimSpace(assistantText) == "" {
		writeJSON(w, http.StatusOK, s.regenerateMemoryFailure(sid, req.TurnIndex, "assistant_content_missing", "no completed assistant output was found for this turn"))
		return
	}
	if req.DryRun {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":          "ok",
			"code":            "dry_run_ready",
			"dry_run":         true,
			"chat_session_id": sid,
			"turn_index":      req.TurnIndex,
			"source":          s.storeWriteSource(),
			"note":            "Explorer regenerate dry-run found a completed turn but did not enqueue or write artifacts",
		})
		return
	}
	if availability, ok := s.Store.(store.MemoryDerivationLifecycleAvailability); ok && availability.MemoryDerivationLifecycleEnabled() {
		status, answer := s.queueMemoryRegeneration(r.Context(), sid, req.TurnIndex)
		writeJSON(w, status, answer)
		return
	}
	writeJSON(w, http.StatusOK, s.regenerateMemoryNow(r.Context(), sid, req, userText, assistantText))
}

func (s *Server) regenerateMemoryFailure(sid string, turnIndex int, code, detail string) map[string]any {
	return map[string]any{
		"status":          "failed",
		"code":            code,
		"detail":          detail,
		"chat_session_id": sid,
		"turn_index":      turnIndex,
		"source":          s.storeWriteSource(),
	}
}

// turnTexts are the stored texts of a turn, cleaned for the Critic.
func (s *Server) turnTexts(ctx context.Context, sid string, turnIndex int) (user, assistant string, err error) {
	logs, err := s.Store.ListChatLogs(ctx, sid, turnIndex, turnIndex)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", "", err
	}
	for _, log := range logs {
		if log.ChatSessionID != sid || log.TurnIndex != turnIndex {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(log.Role)) {
		case "user":
			user = appendUniqueTurnRoleText(user, log.Content)
		case "assistant":
			assistant = appendUniqueTurnRoleText(assistant, log.Content)
		}
	}
	return sanitizeCriticStorageText(user), sanitizeCriticStorageText(assistant), nil
}

// queueMemoryRegeneration hands a turn to the reprocessing worker. It returns
// the HTTP status and the answer.
func (s *Server) queueMemoryRegeneration(ctx context.Context, sid string, turnIndex int) (int, map[string]any) {
	lister, listOK := s.Store.(store.ActiveSourceRevisionLister)
	queue, queueOK := s.Store.(store.MemoryReprocessingJobStore)
	if !listOK || !queueOK {
		return http.StatusServiceUnavailable, map[string]any{"status": "failed", "code": "durable_reprocessing_unavailable"}
	}
	sources, err := lister.ListActiveSourceRevisions(ctx, sid, turnIndex, turnIndex)
	if err != nil || len(sources) != 1 {
		code := "accepted_source_revision_missing"
		if len(sources) > 1 {
			code = "active_source_revision_ambiguous"
		}
		return http.StatusConflict, map[string]any{"status": "failed", "code": code, "chat_session_id": sid, "turn_index": turnIndex}
	}
	inserted, err := s.enqueueSourceRevisionReprocessingJob(ctx, queue, &sources[0], "explorer_regenerate_requested", time.Now().UTC(), time.Time{}, true)
	if err != nil {
		return http.StatusInternalServerError, map[string]any{"status": "failed", "code": "reprocessing_enqueue_failed"}
	}
	return http.StatusOK, map[string]any{
		"status": "ok", "code": "reprocessing_queued",
		"chat_session_id": sid, "turn_index": turnIndex,
		"queued": inserted, "idempotent_replay": !inserted,
		"source_revision": sources[0].SourceRevision,
		"note":            "Explorer regeneration was handed to the durable source-fenced worker",
	}
}

// regenerateMemoryNow asks the Critic about the turn again and saves its answer.
func (s *Server) regenerateMemoryNow(ctx context.Context, sid string, req explorerRegenerateMemoryRequest, userText, assistantText string) map[string]any {
	extractionCfg := s.completeTurnExtractionConfig(req.ClientMeta)
	llmTrace := completeTurnLLMConfigTrace(extractionCfg)
	if !extractionCfg.Critic.hasConfig() {
		failure := s.regenerateMemoryFailure(sid, req.TurnIndex, "critic_config_missing", "critic LLM configuration is incomplete")
		failure["llm_config_trace"] = llmTrace
		return failure
	}
	extraction, criticTrace, err := s.runCompleteTurnCriticFromCanonicalLogs(ctx, sid, req.TurnIndex, userText, assistantText, extractionCfg)
	if err != nil {
		failure := s.regenerateMemoryFailure(sid, req.TurnIndex, "critic_extract_failed", err.Error())
		failure["critic_trace"], failure["llm_config_trace"] = criticTrace, llmTrace
		return failure
	}
	now := time.Now().UTC()
	content := strings.TrimSpace(strings.Join([]string{userText, assistantText}, "\n"))
	saveResult := s.saveCriticExtractionArtifacts(ctx, sid, req.TurnIndex, extraction, content, extractionCfg.Embedder, now)
	status := "ok"
	code := "regenerated"
	if saveResult.Errors > 0 {
		status = "partial_error"
		code = "regenerated_with_warnings"
	}

	allLogs, _ := s.Store.ListChatLogs(ctx, sid, 0, 0)
	allMemories, _ := s.Store.ListMemories(store.WithoutEmbeddings(ctx), sid, 0, 0)
	allEvidence, _ := s.Store.ListEvidence(ctx, sid)
	targetTurns := map[int]bool{req.TurnIndex: true}
	episodeInterval := normalizedEpisodeInterval(intFromAny(req.ClientMeta["episode_interval_turns"], 0))
	episodeBackfill := s.backfillEpisodeSummariesFromChatLogs(ctx, sid, allLogs, allMemories, allEvidence, episodeInterval, false, targetTurns, true)
	worldRuleBackfill := s.backfillWorldRulesFromMemories(ctx, sid, allMemories, targetTurns, false)

	s.saveAuditLogBestEffort(ctx, &store.AuditLog{
		ChatSessionID: sid,
		EventType:     "explorer_regenerate_memory",
		TargetType:    "turn",
		TargetID:      int64(req.TurnIndex),
		Summary:       fmt.Sprintf("Explorer regenerated derived artifacts for turn %d", req.TurnIndex),
		DetailsJSON: mustCompactJSON(map[string]any{
			"artifact_result":     saveResult,
			"episode_backfill":    episodeBackfill,
			"world_rule_backfill": worldRuleBackfill,
			"critic_trace":        criticTrace,
		}),
		Source:    "explorer_regenerate",
		CreatedAt: now,
	})

	return map[string]any{
		"status":                           status,
		"code":                             code,
		"source":                           s.storeWriteSource(),
		"chat_session_id":                  sid,
		"turn_index":                       req.TurnIndex,
		"memories_saved":                   saveResult.Memories,
		"evidence_saved":                   saveResult.Evidence,
		"kg_triples_saved":                 saveResult.KGTriples,
		"subjective_entity_memories_saved": saveResult.SubjectiveEntityMemories,
		"character_states_saved":           saveResult.CharacterStates,
		"world_rules_saved":                saveResult.WorldRules,
		"entities_saved":                   saveResult.Entities,
		"trust_states_saved":               saveResult.TrustStates,
		"storylines_saved":                 saveResult.Storylines,
		"pending_threads_saved":            saveResult.PendingThreads,
		"active_states_saved":              saveResult.ActiveStates,
		"canonical_state_layers_saved":     saveResult.CanonicalStateLayers,
		"vectors_upserted":                 saveResult.VectorsUpserted,
		"episode_backfill":                 episodeBackfill,
		"world_rule_backfill":              worldRuleBackfill,
		"warnings":                         saveResult.Warnings,
		"skip_reasons":                     saveResult.SkipReasons,
		"store_write_errors":               saveResult.Errors,
		"store_write_error_details":        saveResult.ErrorDetails,
		"critic_result":                    extraction,
		"critic_trace":                     criticTrace,
		"llm_config_trace":                 llmTrace,
		"note":                             "Explorer regenerate rebuilt this turn through the same Critic artifact pipeline used by complete-turn and admin rescan",
	}
}
