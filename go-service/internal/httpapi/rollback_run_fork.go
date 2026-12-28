package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// rollbackRun is the removal of a session's turns from one turn on. It holds
// what each step of handleRollback deleted or could not delete.
type rollbackRun struct {
	// The request.
	s *Server
	w http.ResponseWriter
	r *http.Request

	// From readRequest.
	turnIndex           int
	sid                 string
	reqSource           string
	hostObservedAtMS    int64
	decisionVerified    bool
	lifecycleAction     string
	requestedTurnIndex  int
	protectedBeforeTurn int
	minFromTurn         int
	baselineClamped     bool

	// From checkStore.
	rollbackStore      store.RollbackStore
	canonicalTailStore store.LogicalTurnReplacementStore
	hasCanonicalTail   bool

	// From stopWorkers.
	ctx       context.Context
	deletions map[string]any
	delErrs   []string

	// From deleteTail.
	lifecycleOutbox   bool
	canonicalRollback bool
	priorTrust        narrativeManualTrustSnapshot

	// From collectVectors.
	vectorIDs         []string
	vectorCollectErr  error
	vectorCountBefore int
	vectorCountAfter  int

	// From deleteRows.
	tables []struct {
		name string
		fn   func() error
	}
}

// readRequest finds which turn goes and why, and checks the host's decision.
func (run *rollbackRun) readRequest() (answered bool) {
	turnIndexStr := run.r.PathValue("turn_index")
	var err error
	run.turnIndex, err = strconv.Atoi(turnIndexStr)
	if err != nil || run.turnIndex < 0 {
		writeError(run.w, http.StatusBadRequest, "bad_request", "invalid turn_index")
		return true
	}

	run.sid = strings.TrimSpace(run.r.URL.Query().Get("chat_session_id"))
	if run.sid == "" {
		run.sid = "default"
	}
	run.reqSource = strings.TrimSpace(run.r.URL.Query().Get("req_source"))
	if run.reqSource == "" {
		run.reqSource = "unknown"
	}
	run.hostObservedAtMS, _ = strconv.ParseInt(strings.TrimSpace(run.r.URL.Query().Get("host_observed_at_ms")), 10, 64)
	decisionToken := strings.TrimSpace(run.r.URL.Query().Get("decision_token"))
	assistantObservationDigest := strings.TrimSpace(run.r.URL.Query().Get("assistant_observation_digest"))
	run.lifecycleAction = store.LogicalTurnLifecycleDeleted
	if decisionToken != "" {
		record, ok := run.s.rollbackDecisionLedger().consume(decisionToken, run.sid, run.turnIndex, assistantObservationDigest)
		if !ok {
			writeJSON(run.w, http.StatusConflict, map[string]any{
				"status": "blocked", "code": "rollback_decision_token_invalid",
				"chat_session_id": run.sid, "turn_index": run.turnIndex,
			})
			return true
		}
		run.decisionVerified = true
		run.lifecycleAction = record.LifecycleAction
		// A one-use decision owns the operation identity from detection through
		// terminal persistence. Do not let a second query value split one delete
		// into unrelated HUD notices or audit sources.
		if decisionSource := strings.TrimSpace(record.RequestSource); decisionSource != "" {
			run.reqSource = decisionSource
		}
		if strings.TrimSpace(record.StableCharacterID) != "" || strings.TrimSpace(record.HostChatID) != "" {
			binding, resolveErr := resolveExistingRollbackRoute(
				run.r.Context(), run.s.Store, record.StableCharacterID, record.HostChatID,
			)
			if resolveErr != nil ||
				strings.TrimSpace(binding.CanonicalSessionID) != strings.TrimSpace(record.CanonicalSessionID) ||
				strings.TrimSpace(binding.CanonicalSessionID) != run.sid ||
				binding.Revision != record.RouteBindingRevision {
				writeJSON(run.w, http.StatusConflict, map[string]any{
					"status": "blocked", "code": "rollback_session_route_changed",
					"chat_session_id": run.sid, "turn_index": run.turnIndex,
				})
				return true
			}
		}
	}
	run.requestedTurnIndex = run.turnIndex
	run.protectedBeforeTurn = intFromAny(run.r.URL.Query().Get("protected_before_turn"), 0)
	run.minFromTurn = intFromAny(run.r.URL.Query().Get("min_from_turn"), 0)
	if run.minFromTurn <= 0 && run.protectedBeforeTurn > 0 {
		run.minFromTurn = run.protectedBeforeTurn + 1
	}
	if run.minFromTurn > 0 && run.turnIndex < run.minFromTurn {
		run.turnIndex = run.minFromTurn
		run.baselineClamped = true
	}
	return false
}

// checkStore answers with a plan only when the store cannot delete turns.
func (run *rollbackRun) checkStore() (answered bool) {
	var hasRollback bool
	run.rollbackStore, hasRollback = run.s.Store.(store.RollbackStore)
	run.canonicalTailStore, run.hasCanonicalTail = run.s.Store.(store.LogicalTurnReplacementStore)
	if (!hasRollback && !run.hasCanonicalTail) || !run.s.usesShadowWriteStore() {
		rollbackPlan := buildRollbackPlan(run.sid, run.turnIndex, run.reqSource)
		rollbackPlan["requested_turn_index"] = run.requestedTurnIndex
		rollbackPlan["protected_before_turn"] = run.protectedBeforeTurn
		rollbackPlan["min_from_turn"] = run.minFromTurn
		rollbackPlan["session_routing_baseline_clamped"] = run.baselineClamped
		rollbackPlan["decision_verified"] = run.decisionVerified
		writeJSON(run.w, http.StatusOK, map[string]any{
			"status":          "ok",
			"source":          "shadow",
			"chat_session_id": run.sid,
			"turn_index":      run.turnIndex,
			"rollback_plan":   rollbackPlan,
			"note":            "rollback is a shadow plan; no mutations performed",
		})
		return true
	}
	return false
}

// stopWorkers stops the saves of these turns that are still running.
func (run *rollbackRun) stopWorkers() (answered bool) {
	run.ctx = run.r.Context()
	run.deletions = map[string]any{}

	// Stop and drain source-bound foreground/worker writes before invalidating
	// or deleting any derived rows. This prevents a canceled late Critic result
	// from recreating secondary artifacts after rollback cleanup has passed.
	if err := run.s.cancelCompleteTurnSourceWorkers(run.sid, run.turnIndex); err != nil {
		requestID := fmt.Sprintf("rollback:%s:%d:%s", run.sid, run.turnIndex, run.reqSource)
		view := run.s.turnWorkflowHUDOperationNotice(
			requestID,
			run.sid,
			run.turnIndex,
			"failed",
			"warning",
			"turn_hud.notice.delete_sync_failed",
			"turn_hud.error.delete_sync_interrupted",
			"COMPLETE_TURN_SOURCE_WORKER_STOP_TIMEOUT",
		)
		writeJSON(run.w, http.StatusConflict, map[string]any{
			"status":            "interrupted",
			"code":              "complete_turn_source_worker_stop_timeout",
			"retryable":         true,
			"chat_session_id":   run.sid,
			"turn_index":        run.turnIndex,
			"detail":            err.Error(),
			"turn_workflow_hud": view,
		})
		return true
	}
	return false
}

// deleteTail deletes the turns in one transaction, or marks their sources as
// gone when the store has no such transaction.
func (run *rollbackRun) deleteTail() (answered bool) {
	var err error
	run.priorTrust, err = captureNarrativeManualTrust(run.ctx, run.s.Store, run.sid)
	if err != nil && !errors.Is(err, store.ErrNotEnabled) {
		writeInternalError(run.w, err.Error())
		return true
	}
	if run.hasCanonicalTail {
		err := run.canonicalTailStore.RollbackCanonicalTail(run.ctx, store.LogicalTurnRollback{
			ChatSessionID:   run.sid,
			TurnIndex:       run.turnIndex,
			LifecycleAction: run.lifecycleAction,
			Reason:          "turn_rollback",
			CreatedAt:       time.Now().UTC(),
		})
		if err != nil && !errors.Is(err, store.ErrNotEnabled) {
			run.deletions["canonical_tail_transaction"] = map[string]any{"ok": false, "error": err.Error()}
			run.answerFailed("canonical_tail_rollback_failed", "rollback transaction failed; MariaDB canonical state was not partially deleted")
			return true
		}
		if err == nil {
			run.canonicalRollback = true
			run.lifecycleOutbox = true
			run.deletions["canonical_tail_transaction"] = map[string]any{
				"ok": true, "canonical_committed": true, "vector_cleanup": "durable_outbox",
			}
			run.deletions["source_revisions"] = map[string]any{"ok": true, "vector_cleanup": "durable_outbox"}
		}
	}
	if !run.canonicalRollback {
		if lifecycle, ok := run.s.Store.(store.SourceRevisionStore); ok {
			if availability, hasAvailability := run.s.Store.(store.MemoryDerivationLifecycleAvailability); !hasAvailability || availability.MemoryDerivationLifecycleEnabled() {
				if err := lifecycle.InvalidateSourceRevisions(run.ctx, run.sid, run.turnIndex, run.lifecycleAction, "turn_rollback", time.Now().UTC()); err != nil {
					run.deletions["source_revisions"] = map[string]any{"ok": false, "error": err.Error()}
					run.answerFailed("source_invalidation_failed", "rollback stopped before canonical deletion")
					return true
				} else {
					run.lifecycleOutbox = true
					run.deletions["source_revisions"] = map[string]any{"ok": true, "vector_cleanup": "durable_outbox"}
				}
			}
		}
	}
	return false
}

// answerFailed answers that the turns could not be deleted, on the progress
// display as well.
func (run *rollbackRun) answerFailed(code, note string) {
	requestID := fmt.Sprintf("rollback:%s:%d:%s", run.sid, run.turnIndex, run.reqSource)
	rollbackHUDView := run.s.turnWorkflowHUDOperationNotice(
		requestID,
		run.sid, run.turnIndex, "failed", "error",
		"turn_hud.notice.delete_sync_failed",
		"turn_hud.error.delete_sync_partial",
		"ASSISTANT_OUTPUT_DELETE_SYNC_PARTIAL",
	)
	for _, fact := range rollbackHUDBlockedDeletionFacts() {
		setTurnWorkflowHUDFactValue(&rollbackHUDView, fact)
		if run.s.TurnWorkflows != nil {
			run.s.TurnWorkflows.setFact(requestID, fact)
		}
	}
	syncTurnWorkflowHUDPresentation(&rollbackHUDView)
	var rollbackHUD any = rollbackHUDView
	if run.s.TurnWorkflows != nil {
		rollbackHUD = run.s.turnWorkflowHUDSnapshot(requestID)
	}
	writeJSON(run.w, http.StatusInternalServerError, map[string]any{
		"status": "error", "code": code,
		"chat_session_id": run.sid, "turn_index": run.turnIndex,
		"deletions":         run.deletions,
		"note":              note,
		"turn_workflow_hud": rollbackHUD,
	})
}

// collectVectors lists the vectors to delete before their rows are gone.
func (run *rollbackRun) collectVectors() {
	if !run.lifecycleOutbox {
		run.vectorIDs, run.vectorCollectErr = rollbackVectorDocumentIDs(run.ctx, run.s.Store, run.sid, run.turnIndex)
	}
	run.vectorCountBefore = -1
	run.vectorCountAfter = -1
	if run.s.Vector != nil {
		if count, err := run.s.Vector.Count(run.ctx, run.sid); err == nil {
			run.vectorCountBefore = count
		}
	}
}

// deleteRows deletes the rows table by table if the transaction did not.
func (run *rollbackRun) deleteRows() {
	run.tables = []struct {
		name string
		fn   func() error
	}{
		{"chat_logs", func() error { return run.rollbackStore.DeleteChatLogs(run.ctx, run.sid, run.turnIndex) }},
		{"effective_inputs", func() error { return run.rollbackStore.DeleteEffectiveInputs(run.ctx, run.sid, run.turnIndex) }},
		{"memories", func() error { return run.rollbackStore.DeleteMemories(run.ctx, run.sid, run.turnIndex) }},
		{"direct_evidence", func() error { return run.rollbackStore.DeleteEvidence(run.ctx, run.sid, run.turnIndex) }},
		{"kg_triples", func() error { return run.rollbackStore.DeleteKGTriples(run.ctx, run.sid, run.turnIndex) }},
		{"critic_feedback", func() error { return run.rollbackStore.DeleteCriticFeedback(run.ctx, run.sid, run.turnIndex) }},
		{"character_events", func() error { return run.rollbackStore.DeleteCharacterEvents(run.ctx, run.sid, run.turnIndex) }},
		{"entities", func() error { return run.rollbackStore.DeleteEntities(run.ctx, run.sid, run.turnIndex) }},
		{"trust_states", func() error { return run.rollbackStore.DeleteTrustStates(run.ctx, run.sid, run.turnIndex) }},
		{"storylines", func() error { return run.rollbackStore.DeleteStorylines(run.ctx, run.sid, run.turnIndex) }},
		{"world_rules", func() error { return run.rollbackStore.DeleteWorldRules(run.ctx, run.sid, run.turnIndex) }},
		{"character_states", func() error { return run.rollbackStore.DeleteCharacterStates(run.ctx, run.sid, run.turnIndex) }},
		{"pending_threads", func() error { return run.rollbackStore.DeletePendingThreads(run.ctx, run.sid, run.turnIndex) }},
		{"active_states", func() error { return run.rollbackStore.DeleteActiveStates(run.ctx, run.sid, run.turnIndex) }},
		{"canonical_state_layers", func() error { return run.rollbackStore.DeleteCanonicalStateLayers(run.ctx, run.sid, run.turnIndex) }},
		{"episode_summaries", func() error { return run.rollbackStore.DeleteEpisodeSummaries(run.ctx, run.sid, run.turnIndex) }},
		{"guidance_plan_states", func() error { return run.rollbackStore.DeleteGuidancePlanState(run.ctx, run.sid, run.turnIndex) }},
		{"chapter_summaries", func() error { return run.rollbackStore.DeleteChapterSummaries(run.ctx, run.sid, run.turnIndex) }},
		{"arc_summaries", func() error { return run.rollbackStore.DeleteArcSummaries(run.ctx, run.sid, run.turnIndex) }},
		{"saga_digests", func() error { return run.rollbackStore.DeleteSagaDigests(run.ctx, run.sid, run.turnIndex) }},
		{"session_active_scopes", func() error { return run.rollbackStore.DeleteSessionActiveScopes(run.ctx, run.sid, run.turnIndex) }},
		{"subjective_entity_memories", func() error {
			return run.rollbackStore.DeleteProtagonistEntityMemories(run.ctx, run.sid, run.turnIndex)
		}},
		{"consequence_records", func() error { return run.rollbackStore.DeleteConsequenceRecords(run.ctx, run.sid, run.turnIndex) }},
		{"psychology_branches", func() error { return run.rollbackStore.DeletePsychologyBranches(run.ctx, run.sid, run.turnIndex) }},
		{"theme_offscreen_carries", func() error { return run.rollbackStore.DeleteThemeOffscreenCarries(run.ctx, run.sid, run.turnIndex) }},
		{"capture_verification_records", func() error {
			return run.rollbackStore.DeleteCaptureVerificationRecords(run.ctx, run.sid, run.turnIndex)
		}},
		{"status_current_values", func() error { return run.rollbackStore.DeleteStatusCurrentValues(run.ctx, run.sid, run.turnIndex) }},
		{"status_change_events", func() error { return run.rollbackStore.DeleteStatusChangeEvents(run.ctx, run.sid, run.turnIndex) }},
		{"status_effects", func() error { return run.rollbackStore.DeleteStatusEffects(run.ctx, run.sid, run.turnIndex) }},
	}

	for _, t := range run.tables {
		if run.canonicalRollback {
			run.deletions[t.name] = map[string]any{"ok": true, "mode": "canonical_tail_transaction"}
			continue
		}
		if err := t.fn(); err != nil {
			run.deletions[t.name] = map[string]any{"ok": false, "error": err.Error()}
			run.delErrs = append(run.delErrs, fmt.Sprintf("%s: %v", t.name, err))
		} else {
			run.deletions[t.name] = map[string]any{"ok": true}
		}
	}
}

// restoreStates puts the current states back to what they were before the turn.
func (run *rollbackRun) restoreStates() {
	if cleared, err := clearReferenceRuntimeCandidatesAfterRollback(run.ctx, run.s.Store, run.sid, run.turnIndex); err != nil {
		run.deletions["reference_runtime"] = map[string]any{"ok": false, "error": err.Error()}
		run.delErrs = append(run.delErrs, fmt.Sprintf("reference runtime: %v", err))
	} else {
		run.deletions["reference_runtime"] = map[string]any{"ok": true, "cleared_candidates": cleared, "bindings_preserved": true}
	}
	if restored, err := restoreNarrativeCurrentStatesAfterRollback(run.ctx, run.s.Store, run.sid, run.turnIndex-1, run.priorTrust); err != nil {
		run.deletions["narrative_current_state_restore"] = map[string]any{"ok": false, "error": err.Error()}
		run.delErrs = append(run.delErrs, fmt.Sprintf("narrative current state restore: %v", err))
	} else {
		run.deletions["narrative_current_state_restore"] = map[string]any{"ok": true, "restored": restored}
	}
	if run.canonicalRollback {
		run.deletions["story_clock_current_restore"] = map[string]any{"ok": true, "mode": "canonical_tail_transaction"}
	} else if restored, err := restoreStoryClockCurrentAfterRollback(run.ctx, run.s.Store, run.sid); err != nil {
		run.deletions["story_clock_current_restore"] = map[string]any{"ok": false, "error": err.Error()}
		run.delErrs = append(run.delErrs, fmt.Sprintf("story clock current restore: %v", err))
	} else {
		run.deletions["story_clock_current_restore"] = map[string]any{"ok": true, "restored": restored}
	}
	if run.canonicalRollback {
		run.deletions["reversible_state_current_restore"] = map[string]any{"ok": true, "mode": "canonical_tail_transaction"}
	} else if restored, err := restoreReversibleStateCurrentAfterRollback(run.ctx, run.s.Store, run.sid); err != nil {
		run.deletions["reversible_state_current_restore"] = map[string]any{"ok": false, "error": err.Error()}
		run.delErrs = append(run.delErrs, fmt.Sprintf("reversible state current restore: %v", err))
	} else {
		run.deletions["reversible_state_current_restore"] = map[string]any{"ok": true, "restored": restored}
	}
}

// deleteVectors deletes the vectors, or leaves them to the durable queue, and
// counts what is left.
func (run *rollbackRun) deleteVectors() {
	if run.lifecycleOutbox {
		run.s.wakeMemoryWorkers()
		run.deletions["vectors"] = map[string]any{
			"ok":                  true,
			"mode":                "durable_outbox",
			"canonical_committed": true,
			"vector_cleanup":      "queued",
			"queued":              true,
			"drain_attempted":     false,
			"processed":           0,
			"canonical_note":      "MariaDB invalidation is committed; vector cleanup is queued for the bounded worker",
		}
	} else if run.vectorCollectErr != nil {
		run.deletions["vectors"] = map[string]any{"ok": false, "attempted": false, "error": run.vectorCollectErr.Error()}
		run.delErrs = append(run.delErrs, fmt.Sprintf("vectors: collect rollback ids: %v", run.vectorCollectErr))
	} else if len(run.vectorIDs) == 0 {
		run.deletions["vectors"] = map[string]any{"ok": true, "attempted": false, "deleted_ids": 0}
	} else if run.s.Vector == nil {
		run.deletions["vectors"] = map[string]any{"ok": true, "attempted": false, "deleted_ids": 0, "warning": "vector store is not configured"}
	} else if deleter, ok := run.s.Vector.(vector.DocumentDeleter); ok {
		if err := deleter.DeleteDocuments(run.ctx, run.vectorIDs); err != nil {
			if errors.Is(err, vector.ErrNotEnabled) {
				run.deletions["vectors"] = map[string]any{"ok": true, "attempted": true, "deleted_ids": 0, "warning": "vector store is not enabled"}
			} else {
				run.deletions["vectors"] = map[string]any{"ok": false, "attempted": true, "deleted_ids": 0, "error": err.Error()}
				run.delErrs = append(run.delErrs, fmt.Sprintf("vectors: %v", err))
			}
		} else {
			run.deletions["vectors"] = map[string]any{"ok": true, "attempted": true, "deleted_ids": len(run.vectorIDs)}
		}
	} else {
		run.deletions["vectors"] = map[string]any{"ok": true, "attempted": false, "deleted_ids": 0, "warning": "vector store does not support document delete"}
	}
	if run.s.Vector != nil && !run.lifecycleOutbox {
		if count, err := run.s.Vector.Count(run.ctx, run.sid); err == nil {
			run.vectorCountAfter = count
		}
	}
	vectorOrphanCheck := map[string]any{
		"status":                 "bounded",
		"policy":                 "known_doc_ids_deleted_then_session_vector_count_checked",
		"known_delete_id_count":  len(run.vectorIDs),
		"session_count_before":   nilIfNegative(run.vectorCountBefore),
		"session_count_after":    nilIfNegative(run.vectorCountAfter),
		"full_listing_available": false,
	}
	if run.lifecycleOutbox {
		vectorOrphanCheck["status"] = "queued"
		vectorOrphanCheck["policy"] = "durable_outbox_cleanup_queued"
		vectorOrphanCheck["known_delete_id_count"] = nil
	}
	if run.s.Vector != nil && !run.lifecycleOutbox {
		fullAudit := run.s.adminVectorOrphanAudit(run.ctx, run.sid, false)
		if available, _ := fullAudit["full_listing_available"].(bool); available {
			fullAudit["status"] = "full"
			fullAudit["policy"] = "post_rollback_full_chromadb_listing_compared_with_mariadb_canonical_rows"
			if run.lifecycleOutbox {
				fullAudit["known_delete_id_count"] = nil
			} else {
				fullAudit["known_delete_id_count"] = len(run.vectorIDs)
			}
			fullAudit["session_count_before"] = nilIfNegative(run.vectorCountBefore)
			fullAudit["session_count_after"] = nilIfNegative(run.vectorCountAfter)
			vectorOrphanCheck = fullAudit
		} else {
			vectorOrphanCheck["full_audit"] = fullAudit
		}
	}
	run.deletions["vector_orphan_check"] = vectorOrphanCheck
}

// finish notes the rollback and answers.
func (run *rollbackRun) finish() {
	if err := run.s.Store.SaveAuditLog(run.ctx, &store.AuditLog{
		ChatSessionID: run.sid,
		EventType:     "rollback",
		TargetType:    "turn",
		TargetID:      int64(run.turnIndex),
		Summary:       fmt.Sprintf("rollback from turn %d", run.turnIndex),
		DetailsJSON:   fmt.Sprintf(`{"turn_index":%d,"req_source":%q,"vector_ids":%d}`, run.turnIndex, run.reqSource, len(run.vectorIDs)),
		Source:        run.reqSource,
		CreatedAt:     time.Now().UTC(),
	}); err != nil {
		run.deletions["rollback_audit"] = map[string]any{"ok": false, "error": err.Error()}
		run.delErrs = append(run.delErrs, fmt.Sprintf("rollback_audit: %v", err))
	} else {
		run.deletions["rollback_audit"] = map[string]any{"ok": true, "source": run.reqSource}
	}
	run.s.invalidateCompleteTurnSourceAcceptances(run.ctx, run.sid, run.turnIndex, run.reqSource, run.hostObservedAtMS)

	status := "ok"
	note := "rollback executed"
	hudStatus := "completed"
	hudSeverity := "info"
	hudTitleKey := "turn_hud.notice.delete_confirmed"
	hudMessageKey := "turn_hud.notice.delete_confirmed_detail"
	hudNoticeCode := "ASSISTANT_OUTPUT_DELETE_CONFIRMED"
	if len(run.delErrs) > 0 {
		status = "partial_error"
		note = "rollback executed with partial errors"
		hudStatus = "failed"
		hudSeverity = "error"
		hudTitleKey = "turn_hud.notice.delete_sync_failed"
		hudMessageKey = "turn_hud.error.delete_sync_partial"
		hudNoticeCode = "ASSISTANT_OUTPUT_DELETE_SYNC_PARTIAL"
	}
	var rollbackHUD any
	if run.decisionVerified || run.reqSource == "auto" || run.reqSource == "auto_rollback" || run.reqSource == "manual" {
		requestID := fmt.Sprintf("rollback:%s:%d:%s", run.sid, run.turnIndex, run.reqSource)
		view := run.s.turnWorkflowHUDOperationNotice(
			requestID,
			run.sid,
			run.turnIndex,
			hudStatus,
			hudSeverity,
			hudTitleKey,
			hudMessageKey,
			hudNoticeCode,
		)
		derivedKeys := make([]string, 0, len(run.tables))
		for _, table := range run.tables {
			if table.name != "chat_logs" && table.name != "effective_inputs" {
				derivedKeys = append(derivedKeys, table.name)
			}
		}
		derivedKeys = append(derivedKeys, "reference_runtime", "narrative_current_state_restore")
		facts := []turnWorkflowHUDFact{
			rollbackHUDDeletionFact("raw_persistence", "canonical_store", run.deletions, []string{"chat_logs", "effective_inputs"}),
			rollbackHUDDeletionFact("derived_memory", "canonical_store", run.deletions, derivedKeys),
			rollbackHUDVectorDeletionFact(run.deletions),
		}
		for _, fact := range facts {
			setTurnWorkflowHUDFactValue(&view, fact)
			if run.s.TurnWorkflows != nil {
				run.s.TurnWorkflows.setFact(requestID, fact)
			}
		}
		syncTurnWorkflowHUDPresentation(&view)
		rollbackHUD = view
		if run.s.TurnWorkflows != nil {
			rollbackHUD = run.s.turnWorkflowHUDSnapshot(requestID)
		}
	}

	writeJSON(run.w, http.StatusOK, map[string]any{
		"status":          status,
		"source":          run.s.storeWriteSource(),
		"chat_session_id": run.sid,
		"turn_index":      run.turnIndex,
		"rollback_plan": map[string]any{
			"status":                           "executed",
			"source":                           run.s.storeWriteSource(),
			"chat_session_id":                  run.sid,
			"turn_index":                       run.turnIndex,
			"requested_turn_index":             run.requestedTurnIndex,
			"req_source":                       run.reqSource,
			"protected_before_turn":            run.protectedBeforeTurn,
			"min_from_turn":                    run.minFromTurn,
			"session_routing_baseline_clamped": run.baselineClamped,
			"decision_verified":                run.decisionVerified,
			"would_delete":                     true,
			"would_write":                      true,
			"mutation_enabled":                 true,
			"sync_replay_gate":                 true,
			"save_update_delete_gate":          true,
			"stale_vector_replay_gate":         true,
			"rollback_vector_delete_gate":      true,
			"rebuild_replay_gate":              false,
			"vector_doc_delete_policy":         "canonical_row_first_then_vector",
			"stale_summary_policy":             "tombstone_before_rebuild",
			"turn_delete_policy":               "tail_from_earliest_deleted_turn",
			"hierarchy_invalidation":           "delete_overlapping_episode_chapter_arc_saga_ranges",
			"step23_invalidation":              "delete_turn_scoped_support_records_from_from_turn",
			"rebuild_owner":                    "chroma_shadow_orchestrator",
		},
		"deletions":         run.deletions,
		"errors":            run.delErrs,
		"turn_workflow_hud": rollbackHUD,
		"note":              note,
	})
}
