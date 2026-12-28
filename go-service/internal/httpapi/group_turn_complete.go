package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/dto"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

type completeTurnPersistenceDiagnostic struct {
	Operation string `json:"operation"`
	Cause     string `json:"cause"`
}

func (s *Server) completeTurnPersistenceDiagnostics(details []string) []completeTurnPersistenceDiagnostic {
	out := make([]completeTurnPersistenceDiagnostic, 0, len(details))
	seen := map[string]bool{}
	runtime := s.runtimeConfigSnapshot()
	secrets := []string{
		runtime.MainAPIKey,
		runtime.CriticAPIKey,
		runtime.SupervisorAPIKey,
		runtime.EmbeddingAPIKey,
		runtime.SourceSearchPlannerAPIKey,
		s.Cfg.MariaDBDSN,
	}
	for _, raw := range details {
		text := strings.TrimSpace(scrubCriticFailureText(raw, ""))
		for _, secret := range secrets {
			if secret = strings.TrimSpace(secret); secret != "" {
				text = strings.ReplaceAll(text, secret, "[redacted]")
			}
		}
		if text == "" || seen[text] {
			continue
		}
		seen[text] = true
		parts := strings.SplitN(text, ":", 2)
		operation := strings.TrimSpace(parts[0])
		cause := text
		if len(parts) == 2 {
			cause = strings.TrimSpace(parts[1])
		}
		if operation == "" {
			operation = "persistence"
		}
		out = append(out, completeTurnPersistenceDiagnostic{
			Operation: truncateRunes(operation, 120),
			Cause:     truncateRunes(cause, 600),
		})
	}
	return out
}

func completeTurnPersistenceRollbackState(diagnostics []completeTurnPersistenceDiagnostic, committed, errors int) string {
	for _, diagnostic := range diagnostics {
		if diagnostic.Operation == "CommitMemoryAdmission" {
			return "atomic_rollback"
		}
	}
	if errors <= 0 {
		return "not_applicable"
	}
	if committed > 0 {
		return "partial_commit"
	}
	return "no_commit"
}

func completeTurnPersistenceFailureSummary(diagnostics []completeTurnPersistenceDiagnostic) string {
	if len(diagnostics) == 0 {
		return "derived_persist_failed"
	}
	return "derived_persist_failed: operation=" + diagnostics[0].Operation + "; cause=" + diagnostics[0].Cause
}

func completeTurnPersistenceDiagnosticMessages(diagnostics []completeTurnPersistenceDiagnostic) []string {
	out := make([]string, 0, len(diagnostics))
	for _, diagnostic := range diagnostics {
		out = append(out, diagnostic.Operation+": "+diagnostic.Cause)
	}
	return out
}

func completeTurnPersistenceHUDDetails(
	diagnostics []completeTurnPersistenceDiagnostic,
	attempted, committed int,
	rollbackState string,
	reprocessingDurable bool,
) []turnWorkflowHUDDetail {
	details := []turnWorkflowHUDDetail{
		{Key: "derived_attempted", Value: strconv.Itoa(maxInt(0, attempted))},
		{Key: "derived_committed", Value: strconv.Itoa(maxInt(0, committed))},
		{Key: "transaction", Value: strings.TrimSpace(rollbackState)},
	}
	if reprocessingDurable {
		details = append(details, turnWorkflowHUDDetail{Key: "reprocessing", Value: "queued"})
	}
	for _, diagnostic := range diagnostics {
		details = append(details,
			turnWorkflowHUDDetail{Key: "operation", Value: diagnostic.Operation},
			turnWorkflowHUDDetail{Key: "cause", Value: diagnostic.Cause},
		)
	}
	return details
}

func (s *Server) handleCompleteTurn(w http.ResponseWriter, r *http.Request) {
	var req dto.M4CompleteTurnRequest
	if err := dto.DecodeWithDefaults(r.Body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	workflowRequestID := completeTurnWorkflowRequestID(req)
	diagnosticCtx, finishDiagnostic := diagnosticTurnRequest(r.Context(), "complete_turn", workflowRequestID)
	defer finishDiagnostic()
	r = r.WithContext(s.withBackupLLMWorkflowNotice(diagnosticCtx, workflowRequestID))

	s.executeCompleteTurnIdempotent(
		r.Context(),
		w,
		completeTurnIdempotencyKey(req.ClientMeta),
		completeTurnRequestFingerprint(req),
		func(target http.ResponseWriter) {
			if s.reuseWorldlineRecoveredCompletion(r.Context(), target, req) {
				return
			}
			slog.DebugContext(r.Context(), "turn acceptance started", "request_id", workflowRequestID, "requested_turn", req.TurnIndex)
			acceptance := s.beginCompleteTurnSourceAcceptance(r.Context(), req)
			slog.InfoContext(r.Context(), "turn acceptance decided", "request_id", workflowRequestID,
				"enabled", acceptance.Enabled, "accepted", acceptance.Accepted, "reason", acceptance.Reason,
				"requested_turn", req.TurnIndex, "bound_turn", acceptance.BoundTurn,
				"replace_existing", acceptance.ReplaceExisting, "replacement_kind", acceptance.ReplacementKind)
			slog.DebugContext(r.Context(), "turn host position", "request_id", workflowRequestID,
				"user_message_index", acceptance.Observation.UserMessageIndex,
				"input_group_ordinal", acceptance.Observation.UserObservedPairOrdinal,
				"assistant_message_index", acceptance.Observation.MessageIndex,
				"active_message_count", acceptance.Observation.ActiveMessageCount,
				"later_active_turn_messages", acceptance.Observation.LaterActiveTurnMessageCount,
				"previous_bound_turn", acceptance.previousState.TurnIndex)
			if acceptance.Enabled && !acceptance.Accepted {
				if s.TurnWorkflows != nil && workflowRequestID != "" {
					s.TurnWorkflows.invalidate(workflowRequestID, acceptance.Reason)
				}
				writeCompleteTurnSourceAcceptanceRejection(target, req, acceptance)
				return
			}
			if acceptance.Enabled && acceptance.BoundTurn > 0 {
				req.TurnIndex = acceptance.BoundTurn
			}
			s.handleCompleteTurnDecoded(target, r, req, acceptance)
		},
	)
}

// handleCompleteTurnDecoded saves an accepted turn and what the Critic found in
// it. Each step leaves its results in run for the later ones.
func (s *Server) handleCompleteTurnDecoded(w http.ResponseWriter, r *http.Request, req dto.M4CompleteTurnRequest, sourceAcceptance completeTurnSourceAcceptanceDecision) {
	run := &completeTurnRun{s: s, w: w, r: r, req: req, sourceAcceptance: sourceAcceptance}
	run.timing = newBackendTimingTrace("complete_turn.backend_timing.v1")
	run.preflightStartedAt = time.Now()
	run.workflowRequestID = completeTurnWorkflowRequestID(run.req)
	defer run.failUnfinished()
	run.sid = strings.TrimSpace(run.req.ChatSessionID)
	if run.sid == "" {
		writeError(run.w, http.StatusBadRequest, "missing_param", "chat_session_id is required")
		return
	}

	run.ctx = run.r.Context()
	if lock, err := run.s.sessionMigrationSourceLock(run.ctx, run.sid); err != nil {
		writeInternalError(run.w, err.Error())
		return
	} else if lock != nil {
		run.s.writeCompleteTurnMigrationSourceLockBlocked(run.w, run.req, run.sid, run.workflowRequestID, lock)
		return
	}
	run.openWorkflow()
	run.readRequest()
	if run.replaceEditedTurn() {
		return
	}
	if run.checkRepeated() {
		return
	}
	if run.settleTurnNumber() {
		return
	}
	// Once a validated turn reaches the persistence boundary, an HTTP client or
	// reverse-proxy disconnect must not cancel canonical writes. Provider and
	// embedding calls still apply their configured child deadlines.
	run.ctx = context.WithoutCancel(run.ctx)
	var releaseSourceAcceptanceWorker func()
	run.ctx, releaseSourceAcceptanceWorker = run.s.completeTurnSourceAcceptanceProcessingContext(run.ctx, run.sourceAcceptance, run.sid, run.turnIndex)
	defer releaseSourceAcceptanceWorker()
	if lock, err := run.s.sessionMigrationSourceLock(context.WithoutCancel(run.ctx), run.sid); err != nil {
		writeInternalError(run.w, err.Error())
		return
	} else if lock != nil {
		run.s.writeCompleteTurnMigrationSourceLockBlocked(run.w, run.req, run.sid, run.workflowRequestID, lock)
		return
	}
	if run.saveTexts() {
		return
	}
	if run.askCritic() {
		return
	}
	run.saveArtifacts()
	run.runMaintenance()
	run.closeWorkflow()
	run.writeAnswer()
}

func (s *Server) writeCompleteTurnMigrationSourceLockBlocked(
	w http.ResponseWriter,
	req dto.M4CompleteTurnRequest,
	sid string,
	workflowRequestID string,
	lock *store.SessionMigrationLock,
) {
	if s.TurnWorkflows != nil && workflowRequestID != "" {
		s.TurnWorkflows.invalidate(workflowRequestID, "source_session_migrated_away")
	}
	now := time.Now().UTC()
	writeJSON(w, http.StatusOK, map[string]any{
		"status":                           "blocked",
		"source":                           s.storeWriteSource(),
		"chat_session_id":                  sid,
		"turn_index":                       req.TurnIndex,
		"generated_at":                     now.Format(time.RFC3339),
		"save_ok":                          false,
		"save_error":                       "source_session_migrated_away",
		"chat_logs_saved":                  0,
		"memories_saved":                   0,
		"evidence_saved":                   0,
		"kg_triples_saved":                 0,
		"persona_capsule_candidates":       0,
		"subjective_entity_memories_saved": 0,
		"derived_artifacts_saved":          0,
		"critic_triggered":                 false,
		"critic_result":                    nil,
		"maintenance_enqueued":             false,
		"fail_reasons":                     []string{"source_session_migrated_away"},
		"migration_source_lock":            sessionMigrationLockPayload(lock),
		"trace_handoff": map[string]any{
			"skeleton":              false,
			"turn_index":            req.TurnIndex,
			"save_ok":               false,
			"critic_triggered":      false,
			"store_mode":            string(s.Cfg.StoreMode),
			"store_write_source":    s.storeWriteSource(),
			"migration_source_lock": sessionMigrationLockPayload(lock),
			"note":                  "complete-turn refused writes for a migrated-away source session",
		},
		"warnings": []string{"source_session_migrated_away: continue in target_session_id " + lock.TargetSessionID},
		"note":     "complete-turn blocked because this source session has been migrated away",
	})
}

func (s *Server) completeTurnEpisodeCheckpoint(ctx context.Context, sid string, turnIndex int, meta map[string]any) map[string]any {
	interval := normalizedEpisodeInterval(intFromAny(meta["episode_interval_turns"], 0))
	result := map[string]any{
		"checked":   true,
		"triggered": false,
		"interval":  interval,
		"range":     nil,
	}
	if s == nil || s.Store == nil {
		result["reason"] = "store_unavailable"
		return result
	}
	if turnIndex <= 0 {
		result["reason"] = "turn_index_missing"
		return result
	}
	fromTurn := ((turnIndex - 1) / interval * interval) + 1
	toTurn := fromTurn + interval - 1
	result["range"] = []int{fromTurn, toTurn}
	if turnIndex < toTurn {
		result["reason"] = "episode_interval_not_closed"
		return result
	}
	logs, err := s.Store.ListChatLogs(ctx, sid, 0, 0)
	if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrNotEnabled) {
		result["status"] = "partial_error"
		result["error"] = "list_chat_logs: " + err.Error()
		return result
	}
	memories, err := s.Store.ListMemories(store.WithoutEmbeddings(ctx), sid, 0, 0)
	if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrNotEnabled) {
		result["status"] = "partial_error"
		result["error"] = "list_memories: " + err.Error()
		return result
	}
	evidence, err := s.Store.ListEvidence(ctx, sid)
	if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrNotEnabled) {
		result["status"] = "partial_error"
		result["error"] = "list_evidence: " + err.Error()
		return result
	}
	checkpoint := s.backfillEpisodeSummariesFromChatLogs(ctx, sid, logs, memories, evidence, interval, false, map[int]bool{turnIndex: true}, false)
	checkpoint["checked"] = true
	checkpoint["triggered"] = true
	checkpoint["range"] = []int{fromTurn, toTurn}
	checkpoint["policy"] = "complete_turn_interval_checkpoint"
	return checkpoint
}

func (s *Server) completeTurnHierarchyPromotionCheckpoint(ctx context.Context, sid string, turnIndex int, meta map[string]any) map[string]any {
	result := map[string]any{
		"checked":   true,
		"triggered": false,
		"policy":    completeTurnHierarchyPromotionVersion,
		"mode":      "guarded_closed_ranges",
	}
	if s == nil || s.Store == nil {
		result["reason"] = "store_unavailable"
		return result
	}
	if turnIndex <= 0 {
		result["reason"] = "turn_index_missing"
		return result
	}
	if !completeTurnBoolFromAny(meta["long_session_refresh_enabled"]) {
		result["reason"] = "long_session_refresh_disabled"
		return result
	}
	chapterEnabled := completeTurnBoolFromAny(meta["chapter_auto_enabled"])
	arcEnabled := true
	if _, ok := meta["arc_auto_enabled"]; ok {
		arcEnabled = completeTurnBoolFromAny(meta["arc_auto_enabled"])
	}
	sagaEnabled := true
	if _, ok := meta["saga_auto_enabled"]; ok {
		sagaEnabled = completeTurnBoolFromAny(meta["saga_auto_enabled"])
	}
	if !chapterEnabled && !arcEnabled && !sagaEnabled {
		result["reason"] = "hierarchy_layers_disabled"
		return result
	}
	logs, err := s.Store.ListChatLogs(ctx, sid, 0, 0)
	if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrNotEnabled) {
		result["status"] = "partial_error"
		result["error"] = "list_chat_logs: " + err.Error()
		return result
	}
	promotionMeta := map[string]any{}
	for k, v := range meta {
		promotionMeta[k] = v
	}
	backfill := s.backfillHierarchySummaries(ctx, sid, logs, map[int]bool{turnIndex: true}, promotionMeta, false)
	result["triggered"] = true
	result["reason"] = nil
	result["backfill"] = backfill
	result["status"] = backfill["status"]
	result["chapter"] = backfill["chapter"]
	result["arc"] = backfill["arc"]
	result["saga"] = backfill["saga"]
	if errText := strings.TrimSpace(stringFromMap(backfill, "error")); errText != "" {
		result["error"] = errText
	}
	return result
}

func completeTurnAlreadyPersistedWithContent(logs []store.ChatLog, sid string, turnIndex int, userText, assistantText string) bool {
	hasUser := false
	hasAssistant := false
	normalizedUser := completeTurnComparableContentForRole("user", userText)
	normalizedAssistant := completeTurnComparableContentForRole("assistant", assistantText)
	if normalizedUser == "" || normalizedAssistant == "" {
		return false
	}
	for _, item := range logs {
		if item.ChatSessionID != sid || item.TurnIndex != turnIndex {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(item.Role))
		content := completeTurnComparableContentForRole(role, item.Content)
		switch role {
		case "user":
			if content == normalizedUser {
				hasUser = true
			}
		case "assistant":
			if content == normalizedAssistant {
				hasAssistant = true
			}
		}
	}
	return hasUser && hasAssistant
}

func completeTurnFindPersistedTurnWithContent(logs []store.ChatLog, sid string, userText, assistantText string) (int, bool) {
	normalizedUser := completeTurnComparableContentForRole("user", userText)
	normalizedAssistant := completeTurnComparableContentForRole("assistant", assistantText)
	if normalizedUser == "" || normalizedAssistant == "" {
		return 0, false
	}
	type pairPresence struct {
		user      bool
		assistant bool
	}
	byTurn := map[int]pairPresence{}
	for _, item := range logs {
		if item.ChatSessionID != sid || item.TurnIndex <= 0 {
			continue
		}
		presence := byTurn[item.TurnIndex]
		role := strings.ToLower(strings.TrimSpace(item.Role))
		content := completeTurnComparableContentForRole(role, item.Content)
		switch role {
		case "user":
			if content == normalizedUser {
				presence.user = true
			}
		case "assistant":
			if content == normalizedAssistant {
				presence.assistant = true
			}
		}
		byTurn[item.TurnIndex] = presence
	}
	bestTurn := 0
	for turn, presence := range byTurn {
		if presence.user && presence.assistant && (bestTurn == 0 || turn < bestTurn) {
			bestTurn = turn
		}
	}
	if bestTurn <= 0 {
		return 0, false
	}
	return bestTurn, true
}

func completeTurnComparableContentForRole(role, text string) string {
	normalizedRole := strings.ToLower(strings.TrimSpace(role))
	content := text
	if normalizedRole == "assistant" {
		content = completeTurnCanonicalAssistantPersistenceText(content)
	}
	return completeTurnLooseCompareText(content)
}

func completeTurnLooseCompareText(text string) string {
	clean := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"))
	if clean == "" {
		return ""
	}
	return strings.Join(strings.Fields(clean), " ")
}

func completeTurnCanonicalAssistantPersistenceText(text string) string {
	raw := strings.TrimSpace(text)
	if raw == "" {
		return ""
	}
	for _, tag := range []string{
		"ArchiveCenterFinalOutput",
		"ArchiveCenterFinal",
		"ACFinalOutput",
		"ACFinal",
		"PostprocessorFinalOutput",
		"PostprocessorFinal",
		"PostProcessFinal",
		"FinalAssistantOutput",
		"CanonicalAssistantOutput",
		"QualityLayerFinalOutput",
		"QualityLayerFinal",
	} {
		if blocks := completeTurnExtractTaggedBlocks(raw, tag); len(blocks) > 0 {
			return strings.TrimSpace(strings.Join(blocks, "\n\n"))
		}
	}
	if strings.Contains(strings.ToLower(raw), "<rekocompare") || strings.Contains(strings.ToLower(raw), "<rekoresult") {
		visible := completeTurnRemoveTaggedBlocks(raw, "ReKoCompare")
		if strings.TrimSpace(visible) != "" {
			return strings.TrimSpace(visible)
		}
		if blocks := completeTurnExtractTaggedBlocks(raw, "ReKoAfter"); len(blocks) > 0 {
			return strings.TrimSpace(strings.Join(blocks, "\n\n"))
		}
		if blocks := completeTurnExtractTaggedBlocks(raw, "ReKoResult"); len(blocks) > 0 {
			return strings.TrimSpace(strings.Join(blocks, "\n\n"))
		}
	}
	if strings.Contains(strings.ToLower(raw), "<gigatrans") {
		if blocks := completeTurnExtractTaggedBlocks(raw, "GigaTrans"); len(blocks) > 0 {
			return strings.TrimSpace(strings.Join(blocks, "\n\n"))
		}
	}
	return raw
}

func completeTurnExtractTaggedBlocks(text, tagName string) []string {
	tag := strings.TrimSpace(tagName)
	if tag == "" || strings.TrimSpace(text) == "" {
		return nil
	}
	if !strings.Contains(text, "<") {
		return []string{}
	}
	matches := completeTurnTaggedBlockPattern(tag).FindAllStringSubmatch(text, -1)
	out := make([]string, 0, len(matches))
	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		if block := strings.TrimSpace(match[1]); block != "" {
			out = append(out, block)
		}
	}
	return out
}

func completeTurnRemoveTaggedBlocks(text, tagName string) string {
	tag := strings.TrimSpace(tagName)
	if tag == "" || strings.TrimSpace(text) == "" {
		return text
	}
	re := regexp.MustCompile(`(?is)<\s*` + regexp.QuoteMeta(tag) + `\b[^>]*>.*?<\s*/\s*` + regexp.QuoteMeta(tag) + `\s*>`)
	return strings.TrimSpace(re.ReplaceAllString(text, ""))
}

type completeTurnRawSaveResult struct {
	ChatLogsSaved    int
	Attempted        int
	Errors           int
	ErrorDetails     []string
	Warnings         []string
	UserDurable      bool
	AssistantDurable bool
}

func (s *Server) persistCompleteTurnRaw(ctx context.Context, sid string, turnIndex int, userText, assistantText string, now time.Time, pairAlreadyPersisted, userAlreadyPersisted, assistantAlreadyPersisted bool) completeTurnRawSaveResult {
	result := completeTurnRawSaveResult{
		UserDurable:      userAlreadyPersisted,
		AssistantDurable: assistantAlreadyPersisted,
	}
	if !s.usesShadowWriteStore() {
		return result
	}
	if pairAlreadyPersisted {
		result.UserDurable = true
		result.AssistantDurable = true
		result.Warnings = append(result.Warnings, "raw_chat_logs_already_persisted: duplicate raw save skipped")
		return result
	}
	if userAlreadyPersisted {
		result.Warnings = append(result.Warnings, "raw_user_chat_log_already_persisted: duplicate user raw save skipped")
	} else {
		result.Attempted++
		if err := s.Store.SaveChatLog(ctx, &store.ChatLog{
			ChatSessionID: sid,
			TurnIndex:     turnIndex,
			Role:          "user",
			Content:       userText,
			CreatedAt:     now,
		}); err != nil {
			result.Errors++
			result.ErrorDetails = append(result.ErrorDetails, "SaveChatLog(user): "+err.Error())
		} else {
			result.ChatLogsSaved++
			result.UserDurable = true
		}
	}
	if assistantAlreadyPersisted {
		result.Warnings = append(result.Warnings, "raw_assistant_chat_log_already_persisted: duplicate assistant raw save skipped")
	} else {
		result.Attempted++
		if err := s.Store.SaveChatLog(ctx, &store.ChatLog{
			ChatSessionID: sid,
			TurnIndex:     turnIndex,
			Role:          "assistant",
			Content:       assistantText,
			CreatedAt:     now,
		}); err != nil {
			result.Errors++
			result.ErrorDetails = append(result.ErrorDetails, "SaveChatLog(assistant): "+err.Error())
		} else {
			result.ChatLogsSaved++
			result.AssistantDurable = true
		}
	}
	return result
}

func completeTurnRawRolePresence(logs []store.ChatLog, sid string, turnIndex int) (bool, bool) {
	hasUser := false
	hasAssistant := false
	for _, item := range logs {
		if item.ChatSessionID != sid || item.TurnIndex != turnIndex {
			continue
		}
		if strings.TrimSpace(item.Content) == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(item.Role)) {
		case "user":
			hasUser = true
		case "assistant":
			hasAssistant = true
		}
	}
	return hasUser, hasAssistant
}

func completeTurnRawRoleContentMatches(logs []store.ChatLog, sid string, turnIndex int, userText, assistantText string) (bool, bool) {
	userMatches := false
	assistantMatches := false
	normalizedUser := completeTurnComparableContentForRole("user", userText)
	normalizedAssistant := completeTurnComparableContentForRole("assistant", assistantText)
	for _, item := range logs {
		if item.ChatSessionID != sid || item.TurnIndex != turnIndex {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(item.Role))
		content := completeTurnComparableContentForRole(role, item.Content)
		switch role {
		case "user":
			if normalizedUser != "" && content == normalizedUser {
				userMatches = true
			}
		case "assistant":
			if normalizedAssistant != "" && content == normalizedAssistant {
				assistantMatches = true
			}
		}
	}
	return userMatches, assistantMatches
}

func completeTurnHasDerivedArtifacts(ctx context.Context, st store.Store, sid string, turnIndex int) bool {
	if st == nil || strings.TrimSpace(sid) == "" || turnIndex <= 0 {
		return false
	}
	if memories, err := st.ListMemories(store.WithRowOutline(ctx), sid, turnIndex, turnIndex); err == nil {
		for _, item := range memories {
			if item.ChatSessionID == sid && item.TurnIndex == turnIndex {
				return true
			}
		}
	}
	if evidence, err := st.ListEvidence(store.WithRowOutline(ctx), sid); err == nil {
		for _, item := range evidence {
			if item.ChatSessionID != sid || item.Tombstoned {
				continue
			}
			if item.TurnAnchor == turnIndex || item.SourceTurnStart == turnIndex || item.SourceTurnEnd == turnIndex {
				return true
			}
		}
	}
	if triples, err := st.ListKGTriples(store.WithRowOutline(ctx), sid); err == nil {
		for _, item := range triples {
			if item.ChatSessionID == sid && (item.SourceTurn == turnIndex || item.ValidFrom == turnIndex) {
				return true
			}
		}
	}
	return false
}

func (s *Server) buildCompleteTurnMaintenanceHandoff(ctx context.Context, sid string, turnIndex int, saveOK bool, now time.Time, writeSource string, req dto.M4CompleteTurnRequest) completeTurnMaintenanceHandoff {
	handoff := completeTurnMaintenanceHandoff{
		QueueStatus: "audit_not_recorded",
		QueueDepth:  0,
		RefreshPlan: map[string]any{},
		Trace: map[string]any{
			"owner":          "complete_turn",
			"version":        completeTurnMaintenancePlanVersion,
			"worker_enabled": false,
			"queue_mode":     "none",
			"audit_mode":     "plan_only",
			"status":         "audit_not_recorded",
		},
	}
	if !s.usesShadowWriteStore() {
		handoff.QueueStatus = "skipped_store_write_disabled"
		handoff.Trace["status"] = handoff.QueueStatus
		return handoff
	}
	if !saveOK {
		handoff.QueueStatus = "skipped_save_failed"
		handoff.Trace["status"] = handoff.QueueStatus
		return handoff
	}
	if s.Store == nil {
		handoff.QueueStatus = "skipped_store_missing"
		handoff.Trace["status"] = handoff.QueueStatus
		return handoff
	}

	meta := req.ClientMeta
	refreshEnabled := completeTurnBoolFromAny(meta["long_session_refresh_enabled"])
	chapterAutoEnabled := completeTurnBoolFromAny(meta["chapter_auto_enabled"])
	arcAutoEnabled := true
	if _, ok := meta["arc_auto_enabled"]; ok {
		arcAutoEnabled = completeTurnBoolFromAny(meta["arc_auto_enabled"])
	}
	sagaAutoEnabled := true
	if _, ok := meta["saga_auto_enabled"]; ok {
		sagaAutoEnabled = completeTurnBoolFromAny(meta["saga_auto_enabled"])
	}
	plan := map[string]any{
		"enabled": refreshEnabled,
		"version": completeTurnMaintenancePlanVersion,
		"mode":    "complete_turn_maintenance_audit",
		"layers": map[string]any{
			"chapter": map[string]any{
				"enabled":           refreshEnabled && chapterAutoEnabled,
				"interval_episodes": intFromAny(meta["chapter_interval_episodes"], 0),
			},
			"arc": map[string]any{
				"enabled":           refreshEnabled && arcAutoEnabled,
				"interval_chapters": intFromAny(meta["arc_interval_chapters"], 0),
			},
			"saga": map[string]any{
				"enabled":       refreshEnabled && sagaAutoEnabled,
				"interval_arcs": intFromAny(meta["saga_interval_arcs"], 0),
			},
		},
		"worker_enabled": false,
		"queue_mode":     "none",
		"audit_only":     true,
	}

	handoff.RefreshEnabled = refreshEnabled
	handoff.RefreshPlan = plan
	handoff.QueueStatus = "audit_recorded"
	handoff.QueueDepth = 0
	handoff.Enqueued = false
	handoff.Trace = map[string]any{
		"owner":                    "complete_turn",
		"version":                  completeTurnMaintenancePlanVersion,
		"status":                   handoff.QueueStatus,
		"queue_depth":              handoff.QueueDepth,
		"worker_enabled":           false,
		"queue_mode":               "none",
		"audit_mode":               "plan_only",
		"maintenance_pass_enabled": false,
		"refresh_enabled":          refreshEnabled,
		"refresh_plan":             plan,
	}

	handoff.Attempted = 1
	err := s.Store.SaveAuditLog(ctx, &store.AuditLog{
		ChatSessionID: sid,
		EventType:     "maintenance_audit_recorded",
		TargetType:    "turn",
		TargetID:      int64(turnIndex),
		Summary:       fmt.Sprintf("complete-turn maintenance plan recorded turn %d", turnIndex),
		DetailsJSON:   mustCompactJSON(plan),
		Source:        writeSource,
		CreatedAt:     now,
	})
	if err != nil {
		handoff.AuditRecorded = false
		handoff.QueueStatus = "audit_record_failed"
		handoff.QueueDepth = 0
		handoff.Errors = 1
		handoff.ErrorDetails = append(handoff.ErrorDetails, "SaveAuditLog(maintenance_audit_recorded): "+err.Error())
		handoff.Trace["status"] = handoff.QueueStatus
		handoff.Trace["queue_depth"] = 0
		handoff.Trace["error"] = err.Error()
		return handoff
	}
	handoff.AuditSaved = 1
	handoff.AuditRecorded = true
	return handoff
}

func completeTurnBoolFromAny(v any) bool {
	switch typed := v.(type) {
	case bool:
		return typed
	case string:
		switch strings.ToLower(strings.TrimSpace(typed)) {
		case "1", "true", "yes", "on", "enabled":
			return true
		default:
			return false
		}
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case float64:
		return typed != 0
	case json.Number:
		i, err := typed.Int64()
		return err == nil && i != 0
	default:
		return false
	}
}

func completeTurnActualEmptyUserInput(meta map[string]any) bool {
	if meta == nil {
		return false
	}
	if completeTurnBoolFromAny(meta["actual_empty_user_input"]) {
		return true
	}
	if kind, ok := meta["user_input_kind"].(string); ok && strings.EqualFold(strings.TrimSpace(kind), "auto_continue") {
		return true
	}
	if key, ok := meta["logical_user_turn_key"].(string); ok && strings.TrimSpace(key) == completeTurnAutoContinueUserInputMarker {
		return true
	}
	return false
}

func mustCompactJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// handlePrepareTurn replaces the degraded/off placeholder with a Store-backed
// read assembly where possible. No LLM calls and no writes are performed.
