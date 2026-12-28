package httpapi

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/dto"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

// completeTurnRun is one accepted turn on its way through the steps of
// handleCompleteTurnDecoded. It holds what one step leaves for the later ones.
type completeTurnRun struct {
	// The request.
	s                *Server
	w                http.ResponseWriter
	r                *http.Request
	req              dto.M4CompleteTurnRequest
	sourceAcceptance completeTurnSourceAcceptanceDecision

	// Set by handleCompleteTurnDecoded itself.
	timing             *backendTimingTrace
	preflightStartedAt time.Time
	workflowRequestID  string
	sid                string
	ctx                context.Context

	// From readRequest.
	userText                     string
	assistantText                string
	content                      string
	verifiedEffectiveInput       string
	extractionCfg                completeTurnExtractionConfig
	languageContext              map[string]any
	llmConfigTrace               map[string]any
	requestedTurnIndex           int
	preserveRequestedTurnIndex   bool
	rawTurnAlreadyPersisted      bool
	rawUserAlreadyPersisted      bool
	rawAssistantAlreadyPersisted bool
	requestedTurnHasAnyRaw       bool
	rawTurnContentConflict       bool

	// From settleTurnNumber.
	turnIndex int

	// From saveTexts.
	now            time.Time
	rawSave        completeTurnRawSaveResult
	rawTurnDurable bool

	// From askCritic.
	criticResult           map[string]any
	criticTrace            map[string]any
	criticTriggered        bool
	criticFailureReason    string
	reprocessingReason     string
	reprocessingDurable    bool
	reprocessingRetryAfter time.Time
	criticFailureTrace     map[string]any
	criticFailure          map[string]any
	failReasons            []string

	// From saveArtifacts.
	saveOK                 bool
	saveErr                string
	chatLogsSaved          int
	effectiveInputSaved    int
	auditSaved             int
	criticFeedbackSaved    int
	artifacts              artifactSaveResult
	derivedCommitted       int
	derivedDiagnostics     []completeTurnPersistenceDiagnostic
	derivedRollbackState   string
	storeWriteAttempted    int
	storeWriteErrors       int
	storeWriteErrorDetails []string
	artifactWarnings       []string
	conflictResolutions    []map[string]any
	retentionDecisions     []map[string]any
	embeddingStatus        string
	vectorStatus           string
	writeSource            string

	// From runMaintenance.
	note                     string
	writebackPlan            map[string]any
	warnings                 []string
	maintenanceHandoff       completeTurnMaintenanceHandoff
	episodeResult            map[string]any
	hierarchyPromotionResult map[string]any

	// From closeWorkflow.
	rawStatus                string
	derivedPersistenceFailed bool
	derivedStatus            string
	vectorPipelineStatus     string
}

// failUnfinished marks the turn as failed on its progress display when it ends
// without an outcome.
func (run *completeTurnRun) failUnfinished() {
	if run.s.TurnWorkflows == nil || run.workflowRequestID == "" {
		return
	}
	view, ok := run.s.TurnWorkflows.snapshot(run.workflowRequestID)
	if !ok || turnWorkflowHUDTerminal(view.Status) || view.Status == "recovering" {
		return
	}
	stageKey := turnWorkflowStageFinalAccepted
	if view.CurrentStage != nil && strings.TrimSpace(view.CurrentStage.Key) != "" {
		stageKey = view.CurrentStage.Key
	}
	run.s.TurnWorkflows.fail(run.workflowRequestID, "COMPLETE_TURN_ABORTED", "turn_hud.error.complete_turn_aborted", stageKey, true)
}

// openWorkflow shows on the progress display that the turn arrived.
func (run *completeTurnRun) openWorkflow() {
	if run.s.TurnWorkflows == nil || run.workflowRequestID == "" {
		return
	}
	if _, found := run.s.TurnWorkflows.snapshot(run.workflowRequestID); !found {
		// A restart can discard the previous turn's in-memory HUD while its
		// accepted output still awaits Critic processing. Register only the
		// observed finalization; retain unknown preparation times and the
		// independent current request's active-session ownership.
		run.s.TurnWorkflows.recordOperation(turnWorkflowHUDViewModel{
			ContractVersion: turnWorkflowHUDContractVersion,
			RequestID:       run.workflowRequestID, ChatSessionID: run.sid,
			Attempt: 1, Revision: 1, Status: "running",
			Severity: turnWorkflowHUDSeverityNormal, DismissalPolicy: turnWorkflowHUDDismissNone,
			StartedAt: time.Now().UTC(), Stages: newTurnWorkflowHUDStages(),
			Counts: newTurnWorkflowHUDCounts(), Facts: newTurnWorkflowHUDFacts(),
		})
	}
	run.s.TurnWorkflows.setEstimatedLogicalTurn(run.workflowRequestID, run.req.TurnIndex)
	run.s.TurnWorkflows.startStage(run.workflowRequestID, turnWorkflowStageFinalAccepted)
	payloadObservation := mapFromAny(run.req.ClientMeta["source_to_final_lineage_observation"])
	payloadStatus := strings.TrimSpace(extractionStringFromAny(payloadObservation["payload_application_status"]))
	payloadStage := strings.TrimSpace(extractionStringFromAny(payloadObservation["payload_observation_stage"]))
	payloadFact := turnWorkflowHUDFact{
		Key:         "payload_delivery",
		Owner:       "risu_host",
		Scope:       "current_request",
		Status:      firstNonEmpty(payloadStatus, "unobserved"),
		Disposition: "deferred",
		ReasonCode:  "source_to_final_payload_application_unobserved",
		Severity:    turnWorkflowHUDSeverityNotice,
	}
	if (payloadStatus == "applied" || payloadStatus == "empty") && payloadStage == "archive_center_before_request_return" {
		payloadFact.Disposition = "delivered"
		payloadFact.ReasonCode = "risu_host_payload_application_observed"
		payloadFact.Severity = turnWorkflowHUDSeverityNormal
	} else if payloadStatus != "" && payloadStatus != "applied" && payloadStatus != "empty" {
		payloadFact.Disposition = "dropped"
		payloadFact.ReasonCode = "risu_host_payload_application_rejected"
		payloadFact.Severity = turnWorkflowHUDSeverityWarning
	}
	run.s.TurnWorkflows.setFact(run.workflowRequestID, payloadFact)
	run.s.TurnWorkflows.setFact(run.workflowRequestID, turnWorkflowHUDFact{
		Key:         "finality",
		Owner:       "go_backend",
		Scope:       "current_request",
		Status:      "active_final",
		Disposition: "delivered",
		ReasonCode:  "active_final_source_accepted",
		Severity:    turnWorkflowHUDSeverityNormal,
	})
}

// readRequest takes the turn's texts and settings out of the request.
func (run *completeTurnRun) readRequest() {
	run.userText = sanitizeCriticStorageText(*run.req.UserInput)
	run.assistantText = sanitizeCriticStorageText(*run.req.AssistantContent)
	actualEmptyUserInput := completeTurnActualEmptyUserInput(run.req.ClientMeta)
	if strings.TrimSpace(run.userText) == "" && actualEmptyUserInput {
		run.userText = completeTurnAutoContinueUserInputMarker
	}
	run.content = strings.TrimSpace(strings.Join([]string{run.userText, run.assistantText}, "\n"))
	effectiveInputObservation := mapFromAny(run.req.ClientMeta["effective_input_observation"])
	if extractionStringFromAny(effectiveInputObservation["contract_version"]) == "effective_input_observation.v1" &&
		extractionStringFromAny(effectiveInputObservation["status"]) == "verified" &&
		extractionStringFromAny(effectiveInputObservation["capture_stage"]) == "before_request_return" &&
		extractionStringFromAny(effectiveInputObservation["hash_algorithm"]) == "or1c_utf16_djb2.v1" &&
		completeTurnBoolFromAny(effectiveInputObservation["payload_content_match"]) {
		candidate := extractionStringFromAny(effectiveInputObservation["effective_input"])
		if strings.TrimSpace(candidate) != "" && prepareOR1CHash(candidate) == extractionStringFromAny(effectiveInputObservation["effective_input_hash"]) {
			run.verifiedEffectiveInput = candidate
		}
	}
	run.extractionCfg = run.s.completeTurnExtractionConfig(run.req.ClientMeta)
	run.languageContext = completeTurnLanguageContextFromClientMeta(run.req.ClientMeta)
	run.llmConfigTrace = completeTurnLLMConfigTrace(run.extractionCfg)
	run.requestedTurnIndex = run.req.TurnIndex
	if run.requestedTurnIndex <= 0 {
		run.requestedTurnIndex = 1
	}
	run.preserveRequestedTurnIndex = completeTurnPreserveRequestedTurnIndex(run.req.ClientMeta)
}

// replaceEditedTurn replaces the saved turn when the user edited or rerolled it.
func (run *completeTurnRun) replaceEditedTurn() (answered bool) {
	if run.sourceAcceptance.Enabled && run.sourceAcceptance.Accepted && run.sourceAcceptance.ReplaceExisting {
		now := time.Now().UTC()
		if !run.s.completeTurnSourceAcceptanceStillCurrent(run.sourceAcceptance, run.sid, run.req.TurnIndex) {
			if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
				run.s.TurnWorkflows.invalidate(run.workflowRequestID, "source_acceptance_revision_superseded_before_replacement")
			}
			writeCompleteTurnSourceAcceptanceRejection(run.w, run.req, rejectedCompleteTurnSourceAcceptance("source_acceptance_revision_superseded_before_replacement", false, run.sourceAcceptance.Observation))
			return true
		}
		if replacementErr := run.s.replaceCompleteTurnLogicalTail(run.ctx, run.sid, run.req.TurnIndex, run.userText, run.assistantText, run.sourceAcceptance, now); replacementErr != nil {
			replacementDiagnostics := run.s.completeTurnPersistenceDiagnostics([]string{replacementErr.Error()})
			// This response deliberately remains HTTP 200. Log its actual failure
			// before returning so diagnostics do not mistake it for HTTP success.
			slog.ErrorContext(run.ctx, "logical turn replacement failed", "request_id", run.workflowRequestID,
				"turn_index", run.req.TurnIndex, "code", replacementErr.Code,
				"stage", replacementErr.Stage, "commit_state", replacementErr.CommitState,
				"error", replacementDiagnostics)
			failureAcceptance := run.sourceAcceptance
			if replacementErr.CommitState == "not_committed" {
				failureAcceptance = run.s.completeTurnSourceReplacementFailed(run.ctx, run.sourceAcceptance, run.sid, run.req.TurnIndex, replacementErr)
			}
			queueAction := "retry"
			status := "error"
			saveOK := false
			reconciliationRequired := replacementErr.CommitState == "unknown"
			if !replacementErr.Retryable {
				queueAction = "discard"
			}
			if replacementErr.RawCommitted {
				status = "partial"
				saveOK = true
				queueAction = "discard"
				reconciliationRequired = true
				run.s.completeTurnSourceReplacementCompleted(run.ctx, run.sourceAcceptance, run.sid, run.req.TurnIndex)
			}
			if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
				if replacementErr.RawCommitted {
					run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStageFinalAccepted, "succeeded", "")
					run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStageRawPersist, "succeeded", "")
					run.s.TurnWorkflows.addWarning(run.workflowRequestID, replacementErr.Code, "turn_hud.error.logical_turn_replace_failed", turnWorkflowStageRawPersist)
					run.s.TurnWorkflows.complete(run.workflowRequestID)
				} else {
					run.s.TurnWorkflows.failWithDetails(
						run.workflowRequestID,
						replacementErr.Code,
						"turn_hud.error.logical_turn_replace_failed",
						turnWorkflowStageFinalAccepted,
						replacementErr.Retryable,
						completeTurnPersistenceHUDDetails(replacementDiagnostics, 0, 0, replacementErr.CommitState, false),
					)
				}
			}
			writeJSON(run.w, http.StatusOK, map[string]any{
				"status":                  status,
				"code":                    replacementErr.Code,
				"stage":                   replacementErr.Stage,
				"retryable":               replacementErr.Retryable && !replacementErr.RawCommitted,
				"raw_committed":           replacementErr.RawCommitted,
				"commit_state":            replacementErr.CommitState,
				"save_ok":                 saveOK,
				"reconciliation_required": reconciliationRequired,
				"derived_retry_required":  false,
				"queue_action":            queueAction,
				"turn_index":              run.req.TurnIndex,
				"fail_reasons":            []string{replacementErr.Code},
				"persistence_diagnostics": replacementDiagnostics,
				"source_acceptance":       completeTurnSourceAcceptancePayload(failureAcceptance),
				"source_to_final_lineage": buildSourceToFinalLineage(run.req, failureAcceptance),
				"turn_workflow_hud":       run.s.turnWorkflowHUDSnapshot(run.workflowRequestID),
			})
			return true
		}
		// ReplaceLogicalTurn committed both canonical raw roles atomically. Shadow
		// mode reads from its no-op primary, so a follow-up ListChatLogs cannot be
		// used to rediscover those rows and must not trigger duplicate raw writes.
		run.rawTurnAlreadyPersisted = true
		run.rawUserAlreadyPersisted = true
		run.rawAssistantAlreadyPersisted = true
		run.requestedTurnHasAnyRaw = true
		run.s.completeTurnSourceReplacementCompleted(run.ctx, run.sourceAcceptance, run.sid, run.req.TurnIndex)
	}
	return false
}

// checkRepeated answers a repeated request without saving the turn twice.
func (run *completeTurnRun) checkRepeated() (answered bool) {
	if run.s.usesShadowWriteStore() && run.req.TurnIndex > 0 && !run.rawTurnAlreadyPersisted {
		if existingLogs, err := run.s.Store.ListChatLogs(run.ctx, run.sid, run.req.TurnIndex, run.req.TurnIndex); err == nil {
			run.rawUserAlreadyPersisted, run.rawAssistantAlreadyPersisted = completeTurnRawRolePresence(existingLogs, run.sid, run.req.TurnIndex)
			run.requestedTurnHasAnyRaw = run.rawUserAlreadyPersisted || run.rawAssistantAlreadyPersisted
			rawUserContentMatches, rawAssistantContentMatches := completeTurnRawRoleContentMatches(existingLogs, run.sid, run.req.TurnIndex, run.userText, run.assistantText)
			rawExactPairAlreadyPersisted := completeTurnAlreadyPersistedWithContent(existingLogs, run.sid, run.req.TurnIndex, run.userText, run.assistantText)
			run.rawTurnAlreadyPersisted = rawExactPairAlreadyPersisted || (run.rawUserAlreadyPersisted && run.rawAssistantAlreadyPersisted)
			run.rawTurnContentConflict = (strings.TrimSpace(run.userText) != "" && run.rawUserAlreadyPersisted && !rawUserContentMatches) ||
				(strings.TrimSpace(run.assistantText) != "" && run.rawAssistantAlreadyPersisted && !rawAssistantContentMatches) ||
				(run.rawUserAlreadyPersisted && run.rawAssistantAlreadyPersisted && !rawExactPairAlreadyPersisted)
			if run.rawTurnContentConflict {
				now := time.Now().UTC()
				duplicateHUD := run.s.completeTurnWorkflowHUDDuplicate(
					run.workflowRequestID,
					run.sid,
					run.req.TurnIndex,
					"duplicate_turn_conflict",
					"DUPLICATE_TURN_CONFLICT",
					"turn_hud.warning.duplicate_turn_conflict",
					"turn_hud.notice.duplicate_conflict_preserved",
				)
				writeJSON(run.w, http.StatusOK, map[string]any{
					"status":                  "partial",
					"source":                  run.s.storeWriteSource(),
					"chat_session_id":         run.sid,
					"turn_index":              run.req.TurnIndex,
					"generated_at":            now.Format(time.RFC3339),
					"save_ok":                 true,
					"save_error":              "",
					"chat_logs_saved":         0,
					"memories_saved":          0,
					"evidence_saved":          0,
					"kg_triples_saved":        0,
					"vectors_upserted":        0,
					"derived_artifacts_saved": 0,
					"critic_triggered":        false,
					"critic_result":           nil,
					"llm_config_trace":        run.llmConfigTrace,
					"episode_result":          map[string]any{"checked": false, "triggered": false, "range": nil, "reason": "raw_turn_content_conflict"},
					"chapter_result":          map[string]any{"checked": false, "triggered": false, "range": nil, "reason": "raw_turn_content_conflict"},
					"maintenance_enqueued":    false,
					"fail_reasons":            []string{"raw_turn_content_conflict"},
					"trace_handoff": map[string]any{
						"skeleton":           false,
						"turn_index":         run.req.TurnIndex,
						"save_ok":            true,
						"critic_triggered":   false,
						"store_mode":         string(run.s.Cfg.StoreMode),
						"store_write_source": run.s.storeWriteSource(),
						"existing_chat_logs": len(existingLogs),
						"duplicate_guard":    "same_turn_role_pair_exists_with_different_content",
						"note":               "complete-turn refused duplicate raw/derived writes for an existing turn with conflicting raw text",
					},
					"warnings":          []string{"complete_turn_raw_content_conflict: existing user+assistant logs for this turn differ; duplicate writes skipped"},
					"turn_workflow_hud": duplicateHUD,
					"note":              "complete-turn duplicate guard kept existing raw turn; use explicit rollback/delete+rebuild to replace it",
				})
				return true
			}
			if rawExactPairAlreadyPersisted && completeTurnHasDerivedArtifacts(run.ctx, run.s.Store, run.sid, run.req.TurnIndex) {
				now := time.Now().UTC()
				duplicateHUD := run.s.completeTurnWorkflowHUDDuplicate(
					run.workflowRequestID,
					run.sid,
					run.req.TurnIndex,
					"duplicate_turn_replay",
					"DUPLICATE_TURN_REPLAY",
					"turn_hud.warning.duplicate_turn_replay",
					"turn_hud.notice.duplicate_existing_preserved",
				)
				writeJSON(run.w, http.StatusOK, map[string]any{
					"status":                  "ok",
					"source":                  run.s.storeWriteSource(),
					"chat_session_id":         run.sid,
					"turn_index":              run.req.TurnIndex,
					"generated_at":            now.Format(time.RFC3339),
					"save_ok":                 true,
					"save_error":              "",
					"chat_logs_saved":         0,
					"memories_saved":          0,
					"evidence_saved":          0,
					"kg_triples_saved":        0,
					"vectors_upserted":        0,
					"derived_artifacts_saved": 0,
					"critic_triggered":        false,
					"critic_result":           nil,
					"llm_config_trace":        run.llmConfigTrace,
					"episode_result":          map[string]any{"checked": false, "triggered": false, "range": nil, "reason": "idempotent_replay"},
					"chapter_result":          map[string]any{"checked": false, "triggered": false, "range": nil, "reason": "idempotent_replay"},
					"maintenance_enqueued":    false,
					"fail_reasons":            []string{},
					"trace_handoff": map[string]any{
						"skeleton":             false,
						"turn_index":           run.req.TurnIndex,
						"save_ok":              true,
						"critic_triggered":     false,
						"idempotent_replay":    true,
						"llm_config_trace":     run.llmConfigTrace,
						"store_mode":           string(run.s.Cfg.StoreMode),
						"store_write_source":   run.s.storeWriteSource(),
						"existing_chat_logs":   len(existingLogs),
						"derived_write_policy": "skip_when_raw_and_derived_artifacts_exist",
						"note":                 "complete-turn retry detected existing raw and derived turn artifacts and skipped duplicate writes",
					},
					"warnings":          []string{"complete_turn_idempotent_replay: existing raw and derived turn artifacts found; duplicate writes skipped"},
					"turn_workflow_hud": duplicateHUD,
					"note":              "complete-turn idempotent replay; existing turn artifacts kept",
				})
				return true
			}
		}
	}
	if run.s.usesShadowWriteStore() && strings.TrimSpace(run.userText) != "" && strings.TrimSpace(run.assistantText) != "" {
		if existingLogs, err := run.s.completeTurnLogsWithUserInput(run.ctx, run.sid, run.userText); err == nil {
			if existingTurn, ok := completeTurnFindPersistedTurnWithContent(existingLogs, run.sid, run.userText, run.assistantText); ok && existingTurn > 0 && existingTurn != run.req.TurnIndex {
				if completeTurnHasDerivedArtifacts(run.ctx, run.s.Store, run.sid, existingTurn) {
					now := time.Now().UTC()
					duplicateHUD := run.s.completeTurnWorkflowHUDDuplicate(
						run.workflowRequestID,
						run.sid,
						run.req.TurnIndex,
						"duplicate_pair_replay",
						"DUPLICATE_PAIR_REPLAY",
						"turn_hud.warning.duplicate_pair_replay",
						"turn_hud.notice.duplicate_existing_preserved",
					)
					writeJSON(run.w, http.StatusOK, map[string]any{
						"status":                  "ok",
						"source":                  run.s.storeWriteSource(),
						"chat_session_id":         run.sid,
						"turn_index":              existingTurn,
						"generated_at":            now.Format(time.RFC3339),
						"save_ok":                 true,
						"save_error":              "",
						"chat_logs_saved":         0,
						"memories_saved":          0,
						"evidence_saved":          0,
						"kg_triples_saved":        0,
						"vectors_upserted":        0,
						"derived_artifacts_saved": 0,
						"critic_triggered":        false,
						"critic_result":           nil,
						"llm_config_trace":        run.llmConfigTrace,
						"episode_result":          map[string]any{"checked": false, "triggered": false, "range": nil, "reason": "idempotent_pair_replay"},
						"chapter_result":          map[string]any{"checked": false, "triggered": false, "range": nil, "reason": "idempotent_pair_replay"},
						"maintenance_enqueued":    false,
						"fail_reasons":            []string{},
						"trace_handoff": map[string]any{
							"skeleton":               false,
							"turn_index":             existingTurn,
							"save_ok":                true,
							"critic_triggered":       false,
							"idempotent_replay":      true,
							"idempotent_pair_replay": true,
							"requested_turn_index":   run.requestedTurnIndex,
							"llm_config_trace":       run.llmConfigTrace,
							"store_mode":             string(run.s.Cfg.StoreMode),
							"store_write_source":     run.s.storeWriteSource(),
							"existing_chat_logs":     len(existingLogs),
							"duplicate_guard":        "same_session_exact_pair_exists_on_another_turn",
							"note":                   "complete-turn detected the same raw user+assistant pair on another turn and skipped duplicate writes",
						},
						"warnings":          []string{"complete_turn_idempotent_pair_replay: same raw user+assistant pair already exists on turn " + strconv.Itoa(existingTurn) + "; duplicate writes skipped"},
						"turn_workflow_hud": duplicateHUD,
						"note":              "complete-turn idempotent pair replay; existing turn artifacts kept",
					})
					return true
				}
				run.req.TurnIndex = existingTurn
				run.requestedTurnIndex = existingTurn
				run.rawUserAlreadyPersisted = true
				run.rawAssistantAlreadyPersisted = true
				run.rawTurnAlreadyPersisted = true
				run.requestedTurnHasAnyRaw = true
			}
		}
	}
	return false
}

// settleTurnNumber gives the turn its final number and refuses what may not be saved.
func (run *completeTurnRun) settleTurnNumber() (answered bool) {
	run.turnIndex = run.requestedTurnIndex
	if run.s.usesShadowWriteStore() && !run.rawTurnAlreadyPersisted && !run.preserveRequestedTurnIndex && !run.requestedTurnHasAnyRaw {
		run.turnIndex = canonicalCompleteTurnIndex(run.ctx, run.s.Store, run.sid, run.requestedTurnIndex)
	}
	if run.turnIndex != run.req.TurnIndex {
		run.rawUserAlreadyPersisted = false
		run.rawAssistantAlreadyPersisted = false
		run.rawTurnAlreadyPersisted = false
		run.requestedTurnHasAnyRaw = false
	}
	run.sourceAcceptance = run.s.rebindCompleteTurnSourceAcceptance(run.ctx, run.sourceAcceptance, run.sid, run.sourceAcceptance.BoundTurn, run.turnIndex)
	if run.sourceAcceptance.Enabled && !run.sourceAcceptance.Accepted {
		if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
			run.s.TurnWorkflows.invalidate(run.workflowRequestID, run.sourceAcceptance.Reason)
		}
		writeCompleteTurnSourceAcceptanceRejection(run.w, run.req, run.sourceAcceptance)
		return true
	}
	if shouldApplyCompleteTurnOOCGuard(run.req.ClientMeta) {
		if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
			run.s.TurnWorkflows.setLogicalTurn(run.workflowRequestID, run.turnIndex)
			run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStageFinalAccepted, "succeeded", "")
			run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStageRawPersist, "skipped", "ooc_turn_guard")
			run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStageCriticLLM, "skipped", "ooc_turn_guard")
			run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStageDerivedPersist, "skipped", "ooc_turn_guard")
			run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStageCheckpoints, "skipped", "ooc_turn_guard")
			run.s.TurnWorkflows.addNotice(run.workflowRequestID, "OOC_TURN_SKIPPED", "turn_hud.notice.ooc_turn_skipped", turnWorkflowStageFinalAccepted)
			run.s.TurnWorkflows.setCounts(run.workflowRequestID, turnWorkflowHUDCountsFromComplete(
				false, false, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
			))
			run.s.TurnWorkflows.setPersistenceFacts(run.workflowRequestID, "skipped", 0, "skipped", 0, "not_requested", 0)
			run.s.TurnWorkflows.completeWithNotice(
				run.workflowRequestID,
				"turn_hud.notice.ooc_recognized",
				"turn_hud.notice.ooc_recognized_detail",
				"OOC_INPUT_CANCELLED",
			)
		}
		writeJSON(run.w, http.StatusOK, map[string]any{
			"status":               "ok",
			"source":               run.s.storeWriteSource(),
			"chat_session_id":      run.sid,
			"turn_index":           run.turnIndex,
			"generated_at":         time.Now().UTC().Format(time.RFC3339),
			"save_ok":              true,
			"save_error":           "skipped_by_ooc_guard",
			"critic_triggered":     false,
			"critic_result":        nil,
			"llm_config_trace":     run.llmConfigTrace,
			"episode_result":       map[string]any{"checked": false, "triggered": false, "range": nil, "reason": "ooc_turn_guard"},
			"chapter_result":       map[string]any{"checked": false, "triggered": false, "range": nil, "reason": "ooc_turn_guard"},
			"maintenance_enqueued": false,
			"fail_reasons":         []string{},
			"trace_handoff": map[string]any{
				"skeleton":               false,
				"turn_index":             run.turnIndex,
				"save_ok":                true,
				"critic_triggered":       false,
				"llm_config_trace":       run.llmConfigTrace,
				"ooc_turn_guard_applied": true,
				"store_mode":             string(run.s.Cfg.StoreMode),
				"note":                   "OOC turn skipped before chat log, critic, memory, evidence, KG, and vector writes",
			},
			"warnings":          []string{"ooc_turn_guard_applied"},
			"turn_workflow_hud": run.s.turnWorkflowHUDSnapshot(run.workflowRequestID),
			"note":              "complete-turn skipped by OOC guard",
		})
		return true
	}
	if strings.TrimSpace(run.userText) == "" && !run.rawUserAlreadyPersisted {
		if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
			run.s.TurnWorkflows.fail(run.workflowRequestID, "USER_INPUT_MISSING", "turn_hud.error.user_input_missing", turnWorkflowStageFinalAccepted, false)
			run.s.TurnWorkflows.setCounts(run.workflowRequestID, turnWorkflowHUDCountsFromComplete(
				false, false, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
			))
		}
		writeJSON(run.w, http.StatusOK, map[string]any{
			"status":                           "error",
			"source":                           run.s.storeWriteSource(),
			"chat_session_id":                  run.sid,
			"turn_index":                       run.turnIndex,
			"generated_at":                     time.Now().UTC().Format(time.RFC3339),
			"save_ok":                          false,
			"save_error":                       "user_input_missing",
			"chat_logs_saved":                  0,
			"memories_saved":                   0,
			"evidence_saved":                   0,
			"kg_triples_saved":                 0,
			"persona_capsule_candidates":       0,
			"subjective_entity_memories_saved": 0,
			"derived_artifacts_saved":          0,
			"critic_triggered":                 false,
			"critic_result":                    nil,
			"llm_config_trace":                 run.llmConfigTrace,
			"episode_result":                   map[string]any{"checked": false, "triggered": false, "range": nil, "reason": "user_input_missing"},
			"chapter_result":                   map[string]any{"checked": false, "triggered": false, "range": nil, "reason": "user_input_missing"},
			"maintenance_enqueued":             false,
			"fail_reasons":                     []string{"user_input_missing"},
			"trace_handoff": map[string]any{
				"skeleton":           false,
				"turn_index":         run.turnIndex,
				"save_ok":            false,
				"critic_triggered":   false,
				"llm_config_trace":   run.llmConfigTrace,
				"store_mode":         string(run.s.Cfg.StoreMode),
				"store_write_source": run.s.storeWriteSource(),
				"note":               "complete-turn refused to persist an assistant-only turn without a user input row",
			},
			"warnings":          []string{"user_input_missing: assistant-only complete-turn request skipped to prevent phantom turns"},
			"turn_workflow_hud": run.s.turnWorkflowHUDSnapshot(run.workflowRequestID),
			"note":              "complete-turn skipped because user_input is required for a persisted turn",
		})
		return true
	}
	run.timing.addElapsed("preflight", run.preflightStartedAt)
	return false
}

// saveTexts saves the two texts of the turn.
func (run *completeTurnRun) saveTexts() (answered bool) {
	if !run.s.completeTurnSourceAcceptanceStillCurrent(run.sourceAcceptance, run.sid, run.turnIndex) {
		if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
			run.s.TurnWorkflows.invalidate(run.workflowRequestID, "source_acceptance_revision_superseded_before_persistence")
		}
		rejectedDecision := completeTurnSourceAcceptanceDecision{
			Enabled: true, Accepted: false, Status: "rejected", Reason: "source_acceptance_revision_superseded_before_persistence",
			QueueAction: "discard", Revision: run.sourceAcceptance.Revision, Previous: run.sourceAcceptance.Previous,
			Observation: run.sourceAcceptance.Observation,
		}
		writeJSON(run.w, http.StatusOK, map[string]any{
			"status": "rejected", "code": "source_acceptance_revision_superseded_before_persistence",
			"chat_session_id": run.sid, "turn_index": run.turnIndex, "save_ok": false,
			"chat_logs_saved": 0, "derived_artifacts_saved": 0, "vectors_upserted": 0,
			"critic_triggered": false, "derived_retry_required": false, "queue_action": "discard",
			"fail_reasons":            []string{"source_acceptance_revision_superseded_before_persistence"},
			"source_acceptance":       completeTurnSourceAcceptancePayload(rejectedDecision),
			"source_to_final_lineage": buildSourceToFinalLineage(run.req, rejectedDecision),
			"turn_workflow_hud":       run.s.turnWorkflowHUDSnapshot(run.workflowRequestID),
		})
		return true
	}
	run.now = time.Now().UTC()
	if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
		run.s.TurnWorkflows.setLogicalTurn(run.workflowRequestID, run.turnIndex)
		run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStageFinalAccepted, "succeeded", "")
		run.s.TurnWorkflows.startStage(run.workflowRequestID, turnWorkflowStageRawPersist)
	}
	rawStoreStartedAt := time.Now()
	run.rawSave = run.s.persistCompleteTurnRaw(run.ctx, run.sid, run.turnIndex, run.userText, run.assistantText, run.now, run.rawTurnAlreadyPersisted, run.rawUserAlreadyPersisted, run.rawAssistantAlreadyPersisted)
	run.timing.addElapsed("raw_and_audit_store", rawStoreStartedAt)
	run.rawTurnDurable = run.rawSave.UserDurable && run.rawSave.AssistantDurable
	if run.rawTurnDurable {
		if err := run.s.registerCompleteTurnSourceRevision(run.ctx, run.sourceAcceptance, run.sid, run.turnIndex, run.userText, run.assistantText, run.now); err != nil {
			run.rawSave.Errors++
			run.rawSave.ErrorDetails = append(run.rawSave.ErrorDetails, "RegisterAcceptedSourceRevision: "+err.Error())
			run.rawTurnDurable = false
		}
	}
	if run.rawTurnDurable {
		run.s.wakeMemoryWorkers()
	}
	if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
		if !run.s.usesShadowWriteStore() {
			run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStageRawPersist, "skipped", "store_writes_disabled")
			run.s.TurnWorkflows.addWarning(run.workflowRequestID, "STORE_WRITES_DISABLED", "turn_hud.warning.store_writes_disabled", turnWorkflowStageRawPersist)
		} else if run.rawTurnDurable {
			run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStageRawPersist, "succeeded", "")
		} else {
			run.s.TurnWorkflows.fail(run.workflowRequestID, "RAW_TURN_PERSIST_FAILED", "turn_hud.error.raw_turn_persist_failed", turnWorkflowStageRawPersist, true)
		}
	}
	return false
}

// askCritic has the Critic read the turn.
func (run *completeTurnRun) askCritic() (answered bool) {
	run.criticTrace = map[string]any{}
	run.reprocessingRetryAfter = time.Time{}

	run.criticFailure = map[string]any{}
	run.failReasons = []string{}
	criticWorkflowStageHandled := false
	if run.s.usesShadowWriteStore() && run.content != "" {
		if !run.rawTurnDurable {
			run.failReasons = append(run.failReasons, "critic_skipped: raw_chat_logs_not_durable")
			criticWorkflowStageHandled = true
			if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
				run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStageCriticLLM, "skipped", "raw_chat_logs_not_durable")
			}
		} else if run.extractionCfg.Critic.hasConfig() {
			if run.assistantText == "" {
				run.failReasons = append(run.failReasons, "critic_skipped: assistant_content_missing")
				criticWorkflowStageHandled = true
				if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
					run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStageCriticLLM, "skipped", "assistant_content_missing")
				}
			} else {
				criticWorkflowStageHandled = true
				if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
					run.s.TurnWorkflows.startStage(run.workflowRequestID, turnWorkflowStageCriticLLM)
				}
				criticStartedAt := time.Now()
				result, trace, err := run.s.runCompleteTurnCriticWithInputPolicy(run.ctx, run.sid, run.turnIndex, run.userText, run.assistantText, run.req.ContextMessages, run.req.OutputLanguageOverride, run.extractionCfg.Critic, true, run.s.completeTurnCriticInputPolicy(run.req.ClientMeta), completeTurnCriticInputReplay{SourceRevision: run.sourceAcceptance.Revision}, run.languageContext)
				run.timing.addElapsed("critic_llm", criticStartedAt)
				if err != nil {
					run.criticFailure = criticPipelineErrorDetails(err)
					criticCode := strings.TrimSpace(stringFromMap(run.criticFailure, "code"))
					if criticCode == "" {
						criticCode = "CRITIC_UNKNOWN_FAILED"
					}
					run.criticFailureReason = strings.TrimSpace(err.Error())
					if !strings.HasPrefix(run.criticFailureReason, criticCode) {
						run.criticFailureReason = criticCode + ": " + run.criticFailureReason
					}
					run.reprocessingReason = criticCode
					run.failReasons = append(run.failReasons, run.criticFailureReason)
					if trace != nil {
						run.criticTrace = trace
						run.criticFailureTrace = trace
					} else {
						run.criticTrace = run.criticFailure
						run.criticFailureTrace = run.criticFailure
					}
				} else {
					run.criticTriggered = true
					if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
						run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStageCriticLLM, "succeeded", "")
					}
					var personaRoleTrace map[string]any
					run.criticResult, personaRoleTrace = applyRisuPersonaSubjectiveMemoryRoles(result, run.req.ClientMeta)
					run.criticTrace = trace
					run.criticTrace["risu_persona_role_resolution"] = personaRoleTrace
				}
			}
		} else {
			// Configuration can arrive after this accepted turn. Capture its
			// original input now so automatic recovery can replay it unchanged.
			_, run.criticTrace, _ = run.s.runCompleteTurnCriticWithInputPolicy(run.ctx, run.sid, run.turnIndex, run.userText, run.assistantText, run.req.ContextMessages, run.req.OutputLanguageOverride, run.extractionCfg.Critic, true, run.s.completeTurnCriticInputPolicy(run.req.ClientMeta), completeTurnCriticInputReplay{SourceRevision: run.sourceAcceptance.Revision}, run.languageContext)
			run.failReasons = append(run.failReasons, "critic_config_missing")
			run.reprocessingReason = "critic_config_missing"
			criticWorkflowStageHandled = true
			if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
				run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStageCriticLLM, "skipped", "critic_config_missing")
				run.s.TurnWorkflows.addWarning(run.workflowRequestID, "CRITIC_LLM_NOT_CONFIGURED", "turn_hud.warning.critic_llm_not_configured", turnWorkflowStageCriticLLM)
			}
		}
	}
	if !criticWorkflowStageHandled && run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
		run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStageCriticLLM, "skipped", "critic_not_applicable")
	}
	if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
		run.s.TurnWorkflows.startStage(run.workflowRequestID, turnWorkflowStageDerivedPersist)
	}
	if !run.s.completeTurnSourceAcceptanceStillCurrent(run.sourceAcceptance, run.sid, run.turnIndex) {
		if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
			run.s.TurnWorkflows.invalidate(run.workflowRequestID, "source_acceptance_revision_superseded_during_processing")
		}
		rejectedDecision := completeTurnSourceAcceptanceDecision{
			Enabled: true, Accepted: false, Status: "rejected", Reason: "source_acceptance_revision_superseded_during_processing",
			QueueAction: "discard", Revision: run.sourceAcceptance.Revision, Previous: run.sourceAcceptance.Previous,
			Observation: run.sourceAcceptance.Observation,
		}
		writeJSON(run.w, http.StatusOK, map[string]any{
			"status": "rejected", "code": "source_acceptance_revision_superseded_during_processing",
			"chat_session_id": run.sid, "turn_index": run.turnIndex, "save_ok": run.rawTurnDurable,
			"chat_logs_saved": run.rawSave.ChatLogsSaved, "derived_artifacts_saved": 0, "vectors_upserted": 0,
			"critic_triggered": run.criticTriggered, "derived_retry_required": false, "queue_action": "discard",
			"fail_reasons":            []string{"source_acceptance_revision_superseded_during_processing"},
			"source_acceptance":       completeTurnSourceAcceptancePayload(rejectedDecision),
			"source_to_final_lineage": buildSourceToFinalLineage(run.req, rejectedDecision),
			"turn_workflow_hud":       run.s.turnWorkflowHUDSnapshot(run.workflowRequestID),
		})
		return true
	}
	return false
}

// saveArtifacts saves the memories the Critic found and everything around them.
func (run *completeTurnRun) saveArtifacts() {
	// save_ok is the canonical raw-turn durability boundary. Derived/audit
	// failures are reported separately and must never cause a full raw replay.
	run.saveOK = run.rawTurnDurable
	run.saveErr = "shadow_mode: save disabled in R0/R1"
	if run.rawTurnDurable {
		run.saveErr = ""
	} else if run.s.usesShadowWriteStore() {
		run.saveErr = "raw turn persistence failed"
	}
	run.chatLogsSaved = run.rawSave.ChatLogsSaved

	derivedWriteErrorDetails := []string{}
	derivedArtifactsSaved := 0
	run.derivedDiagnostics = []completeTurnPersistenceDiagnostic{}
	run.derivedRollbackState = "not_applicable"
	run.storeWriteAttempted = run.rawSave.Attempted
	run.storeWriteErrors = run.rawSave.Errors
	run.storeWriteErrorDetails = append([]string(nil), run.rawSave.ErrorDetails...)
	run.artifactWarnings = append([]string(nil), run.rawSave.Warnings...)
	run.conflictResolutions = []map[string]any{}
	run.retentionDecisions = []map[string]any{}
	run.embeddingStatus = "not_requested"
	run.vectorStatus = "not_requested"

	auditStoreStartedAt := time.Now()
	run.writeSource = run.s.storeWriteSource()
	if run.s.usesShadowWriteStore() {
		if run.verifiedEffectiveInput != "" {
			run.storeWriteAttempted++
			if err := run.s.Store.SaveEffectiveInput(run.ctx, &store.EffectiveInput{
				ChatSessionID:  run.sid,
				TurnIndex:      run.turnIndex,
				EffectiveInput: run.verifiedEffectiveInput,
				CreatedAt:      run.now,
			}); err != nil {
				run.storeWriteErrors++
				run.storeWriteErrorDetails = append(run.storeWriteErrorDetails, "SaveEffectiveInput: "+err.Error())
			} else {
				run.effectiveInputSaved++
			}
		}

		if hasStructuredFeedback(run.req.ContextMessages) || hasImprovementTrace(run.req.ImprovementTrace) {
			run.storeWriteAttempted++
			if err := run.s.Store.SaveCriticFeedback(run.ctx, &store.CriticFeedback{
				ChatSessionID: run.sid,
				TargetType:    "turn",
				TargetID:      int64(run.turnIndex),
				FeedbackValue: "structured_feedback",
				FeedbackNote:  fmt.Sprintf(`{"turn_index":%d,"context_count":%d,"has_improvement_trace":%t}`, run.turnIndex, len(run.req.ContextMessages), run.req.ImprovementTrace != nil),
				Source:        run.writeSource,
				CreatedAt:     run.now,
			}); err != nil {
				run.storeWriteErrors++
				run.storeWriteErrorDetails = append(run.storeWriteErrorDetails, "SaveCriticFeedback: "+err.Error())
			} else {
				run.criticFeedbackSaved++
			}
		}

		if run.effectiveInputSaved > 0 {
			run.storeWriteAttempted++
			if err := run.s.Store.SaveAuditLog(run.ctx, &store.AuditLog{
				ChatSessionID: run.sid,
				EventType:     "effective_input_saved",
				TargetType:    "turn",
				TargetID:      int64(run.turnIndex),
				Summary:       fmt.Sprintf("effective input saved turn %d", run.turnIndex),
				DetailsJSON:   fmt.Sprintf(`{"turn_index":%d,"length":%d}`, run.turnIndex, len(run.verifiedEffectiveInput)),
				Source:        run.writeSource,
				CreatedAt:     run.now,
			}); err != nil {
				run.storeWriteErrors++
				run.storeWriteErrorDetails = append(run.storeWriteErrorDetails, "SaveAuditLog: "+err.Error())
			} else {
				run.auditSaved++
			}
		}

		if run.criticFailureReason != "" {
			run.storeWriteAttempted++
			if err := run.s.Store.SaveAuditLog(run.ctx, &store.AuditLog{
				ChatSessionID: run.sid,
				EventType:     "critic_extract_failed",
				TargetType:    "turn",
				TargetID:      int64(run.turnIndex),
				Summary:       fmt.Sprintf("critic extraction failed turn %d", run.turnIndex),
				DetailsJSON: mustCompactJSON(map[string]any{
					"turn_index":       run.turnIndex,
					"reason":           run.criticFailureReason,
					"failure":          run.criticFailure,
					"trace":            run.criticFailureTrace,
					"llm_config_trace": run.llmConfigTrace,
				}),
				Source:    run.writeSource,
				CreatedAt: run.now,
			}); err != nil {
				run.storeWriteErrors++
				run.storeWriteErrorDetails = append(run.storeWriteErrorDetails, "SaveAuditLog(critic_extract_failed): "+err.Error())
			} else {
				run.auditSaved++
			}
		}
		var existingEvidence []store.DirectEvidence
		if run.s.Store != nil {
			existingEvidence, _ = run.s.Store.ListEvidence(run.ctx, run.sid)
		}
		run.timing.addElapsed("raw_and_audit_store", auditStoreStartedAt)
		if run.criticResult != nil {
			artifactStartedAt := time.Now()
			artifactContext := contextWithEntityIdentitySource(run.ctx, run.sourceAcceptance)
			if clientDebugRequested(run.r) {
				artifactContext = withEvidenceConflictReport(artifactContext)
			}
			run.artifacts = run.s.saveCriticExtractionArtifacts(artifactContext, run.sid, run.turnIndex, run.criticResult, run.content, run.extractionCfg.Embedder, run.now, existingEvidence)
			artifactTotalMS := durationMilliseconds(time.Since(artifactStartedAt))
			embeddingMS := run.artifacts.TimingMS["embedding"]
			vectorUpsertMS := run.artifacts.TimingMS["vector_upsert"]
			derivedStoreMS := artifactTotalMS - embeddingMS - vectorUpsertMS
			if derivedStoreMS < 0 {
				derivedStoreMS = 0
			}
			run.timing.addMilliseconds("derived_store", derivedStoreMS)
			run.timing.addMilliseconds("embedding", embeddingMS)
			run.timing.addMilliseconds("vector_upsert", vectorUpsertMS)
			derivedWriteErrorDetails = append(derivedWriteErrorDetails, run.artifacts.ErrorDetails...)
			run.storeWriteAttempted += run.artifacts.Attempted
			run.storeWriteErrors += run.artifacts.Errors
			run.storeWriteErrorDetails = append(run.storeWriteErrorDetails, run.artifacts.ErrorDetails...)
			run.artifactWarnings = append(run.artifactWarnings, run.artifacts.Warnings...)
			run.conflictResolutions = append(run.conflictResolutions, run.artifacts.ConflictResolutions...)
			run.retentionDecisions = append(run.retentionDecisions, run.artifacts.RetentionDecisions...)
			run.embeddingStatus = run.artifacts.EmbeddingStatus
			run.vectorStatus = run.artifacts.VectorStatus
		}
		derivedArtifactsSaved = run.artifacts.Memories + run.artifacts.PreciseMemoryUnits + run.artifacts.Evidence + run.artifacts.KGTriples + run.artifacts.SubjectiveEntityMemories + run.artifacts.CharacterEvents + run.artifacts.Storylines + run.artifacts.WorldRules + run.artifacts.CharacterStates + run.artifacts.PhysicalConditions + run.artifacts.EntityConditions + run.artifacts.StatusSchemaDefinitions + run.artifacts.StatusEffects + run.artifacts.NarrativeCurrentStates + run.artifacts.NarrativeStateEvents + run.artifacts.RelationCurrentStates + run.artifacts.RelationStateEvents + run.artifacts.HabitEvidenceCurrent + run.artifacts.HabitEvidenceEvents + run.artifacts.CharacterProfiles + run.artifacts.VoiceBehaviorProjections + run.artifacts.PendingThreads + run.artifacts.ActiveStates + run.artifacts.CanonicalStateLayers + run.artifacts.Entities + run.artifacts.EntityIdentities + run.artifacts.IdentitySurfaces + run.artifacts.EntityIdentityLinks + run.artifacts.IdentityBindings + run.artifacts.SpeakerAttributions + run.artifacts.TrustStates
		run.derivedDiagnostics = run.s.completeTurnPersistenceDiagnostics(derivedWriteErrorDetails)
		run.derivedCommitted = derivedArtifactsSaved
		run.derivedRollbackState = completeTurnPersistenceRollbackState(run.derivedDiagnostics, run.derivedCommitted, run.artifacts.Errors)
		if run.derivedRollbackState == "atomic_rollback" {
			run.derivedCommitted = 0
		}
		if run.reprocessingReason == "" && run.artifacts.Errors > 0 {
			run.reprocessingReason = "derived_persist_failed"
		}
		if run.reprocessingReason != "" && run.rawTurnDurable &&
			run.sourceAcceptance.Enabled && run.sourceAcceptance.Accepted &&
			strings.TrimSpace(run.sourceAcceptance.Revision) != "" {
			_, supported := run.s.Store.(store.MemoryReprocessingJobStore)
			if availability, ok := run.s.Store.(store.MemoryDerivationLifecycleAvailability); ok &&
				!availability.MemoryDerivationLifecycleEnabled() {
				supported = false
			}
			if supported {
				if strings.HasPrefix(strings.TrimSpace(run.reprocessingReason), "CRITIC_") || run.reprocessingReason == "critic_config_missing" {
					run.reprocessingRetryAfter = time.Now().UTC().Add(
						criticReprocessingDelay(run.s.runtimeConfigSnapshot(), run.criticFailureTrace),
					)
				}
				run.storeWriteAttempted++
				reprocessingJobReason := run.reprocessingReason
				if run.reprocessingReason == "derived_persist_failed" {
					reprocessingJobReason = completeTurnPersistenceFailureSummary(run.derivedDiagnostics)
				}
				if _, err := run.s.enqueueCompleteTurnReprocessingJob(
					run.ctx, run.sourceAcceptance, run.sid, reprocessingJobReason, run.now, run.reprocessingRetryAfter,
				); err != nil {
					run.storeWriteErrors++
					run.storeWriteErrorDetails = append(
						run.storeWriteErrorDetails,
						"EnqueueMemoryReprocessingJob: "+err.Error(),
					)
				} else {
					run.reprocessingDurable = true
				}
			}
		}
		if run.reprocessingDurable && run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
			run.s.TurnWorkflows.bindRecoveryTarget(
				run.workflowRequestID,
				run.sid,
				run.turnIndex,
				run.sourceAcceptance.Revision,
			)
		}
		if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
			switch {
			case run.criticResult == nil:
				run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStageDerivedPersist, "skipped", "critic_result_unavailable")
				criticCode := strings.TrimSpace(stringFromMap(run.criticFailure, "code"))
				if criticCode != "" {
					details := criticProviderHUDDetails(run.criticFailureTrace)
					for _, item := range []struct {
						key   string
						value string
					}{
						{key: "pipeline_stage", value: stringFromMap(run.criticFailure, "stage")},
						{key: "cause", value: scrubCriticFailureText(run.criticFailureReason, run.extractionCfg.Critic.APIKey)},
						{key: "raw_preview", value: stringFromMap(run.criticFailureTrace, "raw_preview")},
					} {
						if value := strings.TrimSpace(item.value); value != "" {
							details = append(details, turnWorkflowHUDDetail{Key: item.key, Value: truncateRunes(value, 1000)})
						}
					}
					if run.reprocessingDurable {
						details = append(details, turnWorkflowHUDDetail{Key: "reprocessing", Value: "queued"})
						if !run.reprocessingRetryAfter.IsZero() {
							details = append(details, turnWorkflowHUDDetail{
								Key: "next_retry_at", Value: run.reprocessingRetryAfter.UTC().Format(time.RFC3339Nano),
							})
						}
					} else {
						details = append(details, turnWorkflowHUDDetail{Key: "reprocessing", Value: "unavailable"})
					}
					run.s.TurnWorkflows.failWithDetails(
						run.workflowRequestID,
						criticCode,
						"turn_hud.error.critic_llm_failed",
						turnWorkflowStageCriticLLM,
						boolFromAny(run.criticFailure["retryable"]),
						details,
					)
				}
			case run.artifacts.Errors > 0:
				run.s.TurnWorkflows.failWithDetails(
					run.workflowRequestID,
					"DERIVED_PERSIST_FAILED",
					"turn_hud.error.derived_persist_failed",
					turnWorkflowStageDerivedPersist,
					true,
					completeTurnPersistenceHUDDetails(
						run.derivedDiagnostics,
						run.artifacts.Attempted,
						run.derivedCommitted,
						run.derivedRollbackState,
						run.reprocessingDurable,
					),
				)
			case strings.HasPrefix(run.embeddingStatus, "error:"):
				run.s.TurnWorkflows.fail(run.workflowRequestID, "EMBEDDING_FAILED", "turn_hud.error.embedding_failed", turnWorkflowStageDerivedPersist, true)
			case strings.HasPrefix(run.vectorStatus, "error:"):
				run.s.TurnWorkflows.fail(run.workflowRequestID, "VECTOR_INDEX_FAILED", "turn_hud.error.vector_index_failed", turnWorkflowStageDerivedPersist, true)
			default:
				run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStageDerivedPersist, "succeeded", "")
				if run.embeddingStatus == "missing_config" || run.vectorStatus == "missing_embedding_config" || run.vectorStatus == "vector_not_configured" {
					run.s.TurnWorkflows.addWarning(run.workflowRequestID, "VECTOR_INDEX_SKIPPED", "turn_hud.warning.vector_index_skipped", turnWorkflowStageDerivedPersist)
				}
			}
			run.s.TurnWorkflows.startStage(run.workflowRequestID, turnWorkflowStageCheckpoints)
		}
	}
	if !run.s.usesShadowWriteStore() {
		run.timing.addElapsed("raw_and_audit_store", auditStoreStartedAt)
		if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
			run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStageDerivedPersist, "skipped", "store_writes_disabled")
			run.s.TurnWorkflows.addWarning(run.workflowRequestID, "STORE_WRITES_DISABLED", "turn_hud.warning.store_writes_disabled", turnWorkflowStageDerivedPersist)
			run.s.TurnWorkflows.startStage(run.workflowRequestID, turnWorkflowStageCheckpoints)
		}
	}
}

// runMaintenance notes the warnings and runs the periodic summaries.
func (run *completeTurnRun) runMaintenance() {
	run.note = "complete-turn is a shadow skeleton; no mutations performed"
	if run.s.usesShadowWriteStore() {
		if run.saveOK {
			run.note = "complete-turn saved in " + run.writeSource + " mode"
		} else {
			run.note = "complete-turn write attempted in " + run.writeSource + " mode but failed"
		}
	}

	run.writebackPlan = buildWritebackPlan(run.sid, run.turnIndex, run.s.usesShadowWriteStore(), run.writeSource, run.req)
	run.warnings = []string{"complete-turn did not write because store writes are disabled"}
	if run.s.usesShadowWriteStore() {
		run.warnings = []string{"complete-turn writes use critic extraction when LLM settings are present; no fake memory/evidence/KG placeholders are written"}
	}
	run.warnings = append(run.warnings, run.artifactWarnings...)
	if !run.extractionCfg.Critic.hasConfig() {
		run.warnings = append(run.warnings, "critic_config_missing: derived memory/evidence/KG/entities/trust/world extraction skipped")
	} else if !run.extractionCfg.Embedder.hasConfig() {
		run.warnings = append(run.warnings, "embedding_config_missing: memory text can be saved but vector upsert is skipped")
	}
	if len(run.failReasons) == 0 {
		run.failReasons = []string{}
	}

	maintenanceStartedAt := time.Now()
	run.maintenanceHandoff = run.s.buildCompleteTurnMaintenanceHandoff(run.ctx, run.sid, run.turnIndex, run.saveOK, run.now, run.writeSource, run.req)
	run.timing.addElapsed("maintenance_handoff", maintenanceStartedAt)
	run.auditSaved += run.maintenanceHandoff.AuditSaved
	run.storeWriteAttempted += run.maintenanceHandoff.Attempted
	run.storeWriteErrors += run.maintenanceHandoff.Errors
	run.storeWriteErrorDetails = append(run.storeWriteErrorDetails, run.maintenanceHandoff.ErrorDetails...)
	if run.maintenanceHandoff.Errors > 0 {
		run.failReasons = append(run.failReasons, "maintenance_audit")
	}
	if len(run.failReasons) == 0 {
		run.failReasons = []string{}
	}
	run.episodeResult = map[string]any{"checked": false, "triggered": false, "range": nil, "reason": "store_write_not_ok"}
	if run.saveOK {
		episodeStartedAt := time.Now()
		run.episodeResult = run.s.completeTurnEpisodeCheckpoint(run.ctx, run.sid, run.turnIndex, run.req.ClientMeta)
		run.timing.addElapsed("episode_checkpoint", episodeStartedAt)
		if errText := strings.TrimSpace(stringFromMap(run.episodeResult, "error")); errText != "" {
			run.warnings = append(run.warnings, "episode_checkpoint_failed: "+errText)
		}
	}
	run.hierarchyPromotionResult = map[string]any{"checked": false, "triggered": false, "policy": completeTurnHierarchyPromotionVersion, "reason": "store_write_not_ok"}
	if run.saveOK {
		hierarchyStartedAt := time.Now()
		run.hierarchyPromotionResult = run.s.completeTurnHierarchyPromotionCheckpoint(run.ctx, run.sid, run.turnIndex, run.req.ClientMeta)
		run.timing.addElapsed("hierarchy_checkpoint", hierarchyStartedAt)
		if errText := strings.TrimSpace(stringFromMap(run.hierarchyPromotionResult, "error")); errText != "" {
			run.warnings = append(run.warnings, "hierarchy_promotion_failed: "+errText)
		}
	}
}

// closeWorkflow sums up the outcome and ends the progress display.
func (run *completeTurnRun) closeWorkflow() {
	episodeSummariesSaved := intFromAny(run.episodeResult["generated"], 0)
	run.rawStatus = "skipped"
	if run.rawTurnDurable {
		run.rawStatus = "ok"
	} else if run.s.usesShadowWriteStore() {
		run.rawStatus = "error"
	}
	run.derivedPersistenceFailed = run.rawTurnDurable && run.artifacts.Errors > 0
	run.derivedStatus = "skipped"
	if run.derivedPersistenceFailed {
		run.derivedStatus = "error"
	} else if run.derivedCommitted > 0 {
		run.derivedStatus = "ok"
	} else if run.criticTriggered && run.derivedCommitted == 0 {
		run.derivedStatus = "empty"
	} else if run.rawStatus == "ok" && !run.criticTriggered {
		run.derivedStatus = "delayed"
	} else if run.rawStatus == "error" {
		run.derivedStatus = "not_checked_no_raw"
	}
	run.vectorPipelineStatus = run.vectorStatus
	if run.vectorPipelineStatus == "" {
		run.vectorPipelineStatus = "not_requested"
	}
	if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
		run.s.TurnWorkflows.setPersistenceFacts(
			run.workflowRequestID,
			run.rawStatus,
			run.rawSave.ChatLogsSaved,
			run.derivedStatus,
			run.derivedCommitted,
			run.vectorPipelineStatus,
			run.artifacts.VectorsUpserted,
		)
		if run.derivedPersistenceFailed {
			run.s.TurnWorkflows.setPersistenceFailureDetail(
				run.workflowRequestID,
				"derived_memory",
				"DERIVED_PERSIST_FAILED",
				fmt.Sprintf(
					"attempted=%d / committed=%d / transaction=%s / %s",
					run.artifacts.Attempted,
					run.derivedCommitted,
					run.derivedRollbackState,
					completeTurnPersistenceFailureSummary(run.derivedDiagnostics),
				),
				run.derivedCommitted,
			)
		}
		run.s.TurnWorkflows.setCounts(run.workflowRequestID, turnWorkflowHUDCountsFromComplete(
			run.rawSave.UserDurable,
			run.rawSave.AssistantDurable,
			run.effectiveInputSaved,
			run.artifacts.Memories,
			run.artifacts.PreciseMemoryUnits,
			run.artifacts.Evidence,
			run.artifacts.KGTriples,
			run.artifacts.SubjectiveEntityMemories,
			run.artifacts.WorldRules,
			run.artifacts.CharacterStates,
			run.artifacts.PhysicalConditions,
			run.artifacts.EntityConditions,
			run.artifacts.StatusSchemaDefinitions,
			run.artifacts.StatusEffects,
			run.artifacts.CharacterEvents,
			run.artifacts.Storylines,
			run.artifacts.NarrativeCurrentStates,
			run.artifacts.NarrativeStateEvents,
			run.artifacts.RelationCurrentStates,
			run.artifacts.RelationStateEvents,
			run.artifacts.PendingThreads,
			run.artifacts.ActiveStates,
			run.artifacts.CanonicalStateLayers,
			run.artifacts.Entities,
			run.artifacts.TrustStates,
			run.artifacts.EntityIdentities,
			run.artifacts.IdentitySurfaces,
			run.artifacts.IdentityBindings,
			run.artifacts.SpeakerAttributions,
			episodeSummariesSaved,
			run.artifacts.VectorsUpserted,
		))
		switch {
		case strings.TrimSpace(stringFromMap(run.episodeResult, "error")) != "":
			run.s.TurnWorkflows.fail(run.workflowRequestID, "EPISODE_CHECKPOINT_FAILED", "turn_hud.error.episode_checkpoint_failed", turnWorkflowStageCheckpoints, true)
		case strings.TrimSpace(stringFromMap(run.hierarchyPromotionResult, "error")) != "":
			run.s.TurnWorkflows.fail(run.workflowRequestID, "HIERARCHY_CHECKPOINT_FAILED", "turn_hud.error.hierarchy_checkpoint_failed", turnWorkflowStageCheckpoints, true)
		default:
			run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStageCheckpoints, "succeeded", "")
			if run.maintenanceHandoff.Errors > 0 {
				run.s.TurnWorkflows.addWarning(run.workflowRequestID, "MAINTENANCE_HANDOFF_FAILED", "turn_hud.warning.maintenance_handoff_failed", turnWorkflowStageCheckpoints)
			}
			if len(blockedRangesWithReason(run.episodeResult, "blocked_missing_memory")) > 0 {
				run.s.TurnWorkflows.addWarning(run.workflowRequestID, "EPISODE_BLOCKED_MISSING_MEMORY", "turn_hud.warning.episode_blocked_missing_memory", turnWorkflowStageCheckpoints)
			}
			if hierarchyLLMFailureCount(run.hierarchyPromotionResult) > 0 {
				run.s.TurnWorkflows.addWarning(run.workflowRequestID, "HIERARCHY_SUMMARY_FAILED", "turn_hud.warning.hierarchy_summary_failed", turnWorkflowStageCheckpoints)
			}
			if run.sourceAcceptance.Enabled && run.sourceAcceptance.Accepted && run.sourceAcceptance.ReplaceExisting {
				titleKey, messageKey := "turn_hud.notice.reroll_confirmed", "turn_hud.notice.reroll_confirmed_detail"
				if run.sourceAcceptance.ReplacementKind == "host_observed_edit" {
					titleKey, messageKey = "turn_hud.notice.edit_confirmed", "turn_hud.notice.edit_confirmed_detail"
				}
				run.s.TurnWorkflows.completeWithNotice(
					run.workflowRequestID,
					titleKey,
					messageKey,
					"LOGICAL_TURN_REPLACED",
				)
			} else {
				run.s.TurnWorkflows.complete(run.workflowRequestID)
			}
		}
	}
	if run.reprocessingDurable {
		run.s.wakeMemoryWorkers()
	}
}

// writeAnswer tells the plugin what was saved and what has to be repeated.
func (run *completeTurnRun) writeAnswer() {
	persistencePipeline := map[string]any{
		"contract_version": "complete_turn.persistence_pipeline.v1",
		"raw": map[string]any{
			"status":                run.rawStatus,
			"chat_logs_saved":       run.chatLogsSaved,
			"effective_input_saved": run.effectiveInputSaved,
		},
		"derived": map[string]any{
			"status":                           run.derivedStatus,
			"attempted":                        run.artifacts.Attempted,
			"committed":                        run.derivedCommitted,
			"rollback_state":                   run.derivedRollbackState,
			"error_count":                      run.artifacts.Errors,
			"error_diagnostics":                run.derivedDiagnostics,
			"artifacts_saved":                  run.derivedCommitted,
			"memories_saved":                   run.artifacts.Memories,
			"precise_memory_units_saved":       run.artifacts.PreciseMemoryUnits,
			"direct_evidence_saved":            run.artifacts.Evidence,
			"kg_triples_saved":                 run.artifacts.KGTriples,
			"world_rules_saved":                run.artifacts.WorldRules,
			"subjective_entity_memories_saved": run.artifacts.SubjectiveEntityMemories,
			"character_states_saved":           run.artifacts.CharacterStates,
			"physical_conditions_saved":        run.artifacts.PhysicalConditions,
			"entity_conditions_saved":          run.artifacts.EntityConditions,
			"status_schema_definitions_saved":  run.artifacts.StatusSchemaDefinitions,
			"status_effects_saved":             run.artifacts.StatusEffects,
			"narrative_current_states_saved":   run.artifacts.NarrativeCurrentStates,
			"narrative_state_events_saved":     run.artifacts.NarrativeStateEvents,
			"canonical_state_layers_saved":     run.artifacts.CanonicalStateLayers,
			"entity_identities_saved":          run.artifacts.EntityIdentities,
			"identity_surfaces_saved":          run.artifacts.IdentitySurfaces,
			"identity_links_saved":             run.artifacts.EntityIdentityLinks,
			"identity_bindings_saved":          run.artifacts.IdentityBindings,
			"speaker_attributions_saved":       run.artifacts.SpeakerAttributions,

			"relationship_current_states_saved": run.artifacts.RelationCurrentStates,
			"relationship_state_events_saved":   run.artifacts.RelationStateEvents,
			"habit_evidence_current_saved":      run.artifacts.HabitEvidenceCurrent,
			"habit_evidence_events_saved":       run.artifacts.HabitEvidenceEvents,
			"character_profiles_saved":          run.artifacts.CharacterProfiles,
			"voice_behavior_projections_saved":  run.artifacts.VoiceBehaviorProjections,
		},
		"vector": map[string]any{
			"status":                   run.vectorPipelineStatus,
			"embedding_status":         run.embeddingStatus,
			"upserted_total":           run.artifacts.VectorsUpserted,
			"memory_upserted":          run.artifacts.VectorsMemoryUpserted,
			"direct_evidence_upserted": run.artifacts.VectorsEvidenceUpserted,
			"world_rule_upserted":      run.artifacts.VectorsWorldRuleUpserted,
		},
	}
	backendTiming := run.timing.snapshot()
	run.timing.logTurnSave(run.ctx)
	derivedRetryRequired := run.rawTurnDurable && run.reprocessingReason != "" && run.reprocessingDurable
	reconciliationRequired := run.rawTurnDurable && run.derivedPersistenceFailed
	nonDurableDerivedRetryRequired := run.rawTurnDurable &&
		(run.criticFailureReason != "" || run.derivedPersistenceFailed) &&
		!derivedRetryRequired
	responseStatus := "ok"
	queueAction := ""
	retryable := false
	commitState := "not_committed"
	if run.rawTurnDurable {
		commitState = "committed"
	}
	if run.rawTurnDurable && derivedRetryRequired {
		responseStatus = "partial"
		queueAction = "discard"
	} else if nonDurableDerivedRetryRequired {
		responseStatus = "partial"
		queueAction = "retry"
		retryable = true
	} else if !run.rawTurnDurable && run.s.usesShadowWriteStore() {
		responseStatus = "error"
		queueAction = "retry"
		retryable = true
	}
	reconciliationRetryIdempotencyKey := ""
	if nonDurableDerivedRetryRequired {
		reconciliationRetryIdempotencyKey = completeTurnReconciliationRetryIdempotencyKey(run.req.ClientMeta)
	}

	writeJSON(run.w, http.StatusOK, map[string]any{
		"status":                               responseStatus,
		"source":                               run.writeSource,
		"chat_session_id":                      run.sid,
		"turn_index":                           run.turnIndex,
		"generated_at":                         time.Now().UTC().Format(time.RFC3339),
		"save_ok":                              run.saveOK,
		"save_error":                           run.saveErr,
		"raw_committed":                        run.rawTurnDurable,
		"commit_state":                         commitState,
		"reconciliation_required":              reconciliationRequired,
		"reconciliation_retry_idempotency_key": nilIfEmpty(reconciliationRetryIdempotencyKey),
		"retryable":                            retryable,
		"queue_action":                         queueAction,
		"memories_saved":                       run.artifacts.Memories,
		"precise_memory_units_saved":           run.artifacts.PreciseMemoryUnits,
		"evidence_saved":                       run.artifacts.Evidence,
		"kg_triples_saved":                     run.artifacts.KGTriples,
		"persona_capsule_candidates":           run.artifacts.PersonaCapsuleCandidates,
		"subjective_entity_memories_saved":     run.artifacts.SubjectiveEntityMemories,
		"character_events_saved":               run.artifacts.CharacterEvents,
		"storylines_saved":                     run.artifacts.Storylines,
		"world_rules_saved":                    run.artifacts.WorldRules,
		"character_states_saved":               run.artifacts.CharacterStates,
		"physical_conditions_saved":            run.artifacts.PhysicalConditions,
		"entity_conditions_saved":              run.artifacts.EntityConditions,
		"status_schema_definitions_saved":      run.artifacts.StatusSchemaDefinitions,
		"status_effects_saved":                 run.artifacts.StatusEffects,
		"narrative_current_states_saved":       run.artifacts.NarrativeCurrentStates,
		"narrative_state_events_saved":         run.artifacts.NarrativeStateEvents,
		"relationship_current_states_saved":    run.artifacts.RelationCurrentStates,
		"relationship_state_events_saved":      run.artifacts.RelationStateEvents,
		"habit_evidence_current_saved":         run.artifacts.HabitEvidenceCurrent,
		"habit_evidence_events_saved":          run.artifacts.HabitEvidenceEvents,
		"character_profiles_saved":             run.artifacts.CharacterProfiles,
		"voice_behavior_projections_saved":     run.artifacts.VoiceBehaviorProjections,
		"pending_threads_saved":                run.artifacts.PendingThreads,
		"active_states_saved":                  run.artifacts.ActiveStates,
		"canonical_state_layers_saved":         run.artifacts.CanonicalStateLayers,
		"entities_saved":                       run.artifacts.Entities,
		"entity_identities_saved":              run.artifacts.EntityIdentities,
		"identity_surfaces_saved":              run.artifacts.IdentitySurfaces,
		"identity_links_saved":                 run.artifacts.EntityIdentityLinks,
		"identity_bindings_saved":              run.artifacts.IdentityBindings,
		"speaker_attributions_saved":           run.artifacts.SpeakerAttributions,
		"trust_states_saved":                   run.artifacts.TrustStates,
		"vectors_upserted":                     run.artifacts.VectorsUpserted,
		"vectors_memory_upserted":              run.artifacts.VectorsMemoryUpserted,
		"vectors_evidence_upserted":            run.artifacts.VectorsEvidenceUpserted,
		"vectors_world_rule_upserted":          run.artifacts.VectorsWorldRuleUpserted,
		"chat_logs_saved":                      run.chatLogsSaved,
		"effective_input_saved":                run.effectiveInputSaved,
		"audit_saved":                          run.auditSaved,
		"critic_feedback_saved":                run.criticFeedbackSaved,
		"store_write_attempted":                run.storeWriteAttempted,
		"store_write_errors":                   run.storeWriteErrors,
		"store_write_error_details":            completeTurnPersistenceDiagnosticMessages(run.s.completeTurnPersistenceDiagnostics(run.storeWriteErrorDetails)),
		"derived_write_attempted":              run.artifacts.Attempted,
		"derived_write_committed":              run.derivedCommitted,
		"derived_write_errors":                 run.artifacts.Errors,
		"derived_write_error_diagnostics":      run.derivedDiagnostics,
		"derived_write_rollback_state":         run.derivedRollbackState,
		"critic_triggered":                     run.criticTriggered,
		"critic_result":                        run.criticResult,
		"critic_failure":                       run.criticFailure,
		"language_context":                     run.languageContext,
		"llm_config_trace":                     run.llmConfigTrace,
		"derived_artifacts_saved":              run.derivedCommitted,
		"derived_retry_required":               derivedRetryRequired,
		"source_acceptance":                    completeTurnSourceAcceptancePayload(run.sourceAcceptance),
		"source_to_final_lineage":              buildSourceToFinalLineage(run.req, run.sourceAcceptance),
		"episode_result":                       run.episodeResult,
		"chapter_result":                       nil,
		"hierarchy_promotion_result":           run.hierarchyPromotionResult,
		"persistence_pipeline":                 persistencePipeline,
		"backend_timing":                       backendTiming,
		"turn_workflow_hud":                    run.s.turnWorkflowHUDSnapshot(run.workflowRequestID),
		"maintenance_enqueued":                 run.maintenanceHandoff.Enqueued,
		"maintenance_audit_recorded":           run.maintenanceHandoff.AuditRecorded,
		"memory_reprocessing_queue": map[string]any{
			"required":            run.reprocessingReason != "",
			"durable_or_existing": run.reprocessingDurable,
			"source_revision":     nilIfEmpty(run.sourceAcceptance.Revision),
			"reason_code":         nilIfEmpty(run.reprocessingReason),
		},
		"fail_reasons": run.failReasons,
		"trace_handoff": map[string]any{
			"shadow_mode":                              run.s.Cfg.StoreMode != config.StoreModeMariaDBAuthority,
			"store_mode":                               string(run.s.Cfg.StoreMode),
			"save_ok":                                  run.saveOK,
			"critic_attempted":                         run.extractionCfg.Critic.hasConfig(),
			"critic_triggered":                         run.criticTriggered,
			"llm_config_trace":                         run.llmConfigTrace,
			"derived_artifacts_saved":                  run.derivedCommitted,
			"derived_retry_required":                   derivedRetryRequired,
			"critic_trace":                             completeTurnResponseCriticTrace(run.r, run.criticTrace),
			"critic_pipeline_version":                  completeTurnCriticPipelineVersion,
			"language_context":                         run.languageContext,
			"critic_pipeline_split_enabled":            true,
			"critic_pipeline_all_in_single_call":       false,
			"critic_pipeline_extractor_stage":          "complete_turn.configured_critic_extract",
			"critic_pipeline_reducer_stage":            "complete_turn.saveCriticExtractionArtifacts",
			"critic_pipeline_compactor_stage":          "maintenance_handoff_shadow",
			"critic_pipeline_compactor_owner":          "complete_turn.maintenance_handoff",
			"persona_capsule_candidate_policy":         "proposal_only_auto_create_disabled",
			"persona_capsule_candidates":               run.artifacts.PersonaCapsuleCandidates,
			"subjective_entity_memories_saved":         run.artifacts.SubjectiveEntityMemories,
			"subjective_entity_memory_policy":          "support_only_entity_subjective_memory_bank",
			"canonical_state_promotion_policy_version": "hs1.verified_only.v1",
			"canonical_state_layers_saved":             run.artifacts.CanonicalStateLayers,
			"canonical_state_hard_floor_enabled":       true,
			"physical_conditions_saved":                run.artifacts.PhysicalConditions,
			"entity_conditions_saved":                  run.artifacts.EntityConditions,
			"status_schema_definitions_saved":          run.artifacts.StatusSchemaDefinitions,
			"status_effects_saved":                     run.artifacts.StatusEffects,
			"relationship_current_states_saved":        run.artifacts.RelationCurrentStates,
			"relationship_state_events_saved":          run.artifacts.RelationStateEvents,
			"habit_evidence_current_saved":             run.artifacts.HabitEvidenceCurrent,
			"habit_evidence_events_saved":              run.artifacts.HabitEvidenceEvents,
			"character_profiles_saved":                 run.artifacts.CharacterProfiles,
			"voice_behavior_projections_saved":         run.artifacts.VoiceBehaviorProjections,
			"physical_condition_policy":                "evidence_bound_status_effect_no_default_duration",
			"entity_condition_policy":                  "evidence_bound_entity_status_effect_no_default_duration",
			"canonical_state_upsert": map[string]any{
				"cost_measurement_policy_version": "lc1b.v1",
				"cost_measurement":                run.artifacts.CanonicalStateWriteCost,
			},
			"conflict_resolution_version":              "ea1h.v1",
			"conflict_confidence_policy_version":       "ea1i.v1",
			"conflict_resolutions":                     run.conflictResolutions,
			"direct_evidence_retention_policy_version": completeTurnDirectEvidenceRetentionVersion,
			"direct_evidence_retention_enabled":        true,
			"direct_evidence_retention_mode":           "importance_lineage_ttl",
			"retention_decisions":                      run.retentionDecisions,
			"maintenance_enqueued":                     run.maintenanceHandoff.Enqueued,
			"maintenance_audit_recorded":               run.maintenanceHandoff.AuditRecorded,
			"maintenance_queue_status":                 run.maintenanceHandoff.QueueStatus,
			"maintenance_queue_depth":                  run.maintenanceHandoff.QueueDepth,
			"maintenance_refresh_enabled":              run.maintenanceHandoff.RefreshEnabled,
			"maintenance_refresh_plan":                 run.maintenanceHandoff.RefreshPlan,
			"maintenance_handoff":                      run.maintenanceHandoff.Trace,
			"hierarchy_promotion_policy":               completeTurnHierarchyPromotionVersion,
			"hierarchy_promotion":                      run.hierarchyPromotionResult,
			"embedding_status":                         run.embeddingStatus,
			"vector_status":                            run.vectorStatus,
			"persistence_pipeline":                     persistencePipeline,
			"note":                                     "complete-turn owns save, critic extraction, maintenance handoff, and JS adapter handoff; no fake memory/evidence/KG placeholders are written",
		},
		"writeback_plan": run.writebackPlan,
		"warnings":       run.warnings,
		"note":           run.note,
	})
}
