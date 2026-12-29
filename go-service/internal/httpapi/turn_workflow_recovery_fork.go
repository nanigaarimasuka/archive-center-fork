package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

// handleTurnWorkflowHUDRecovery answers the retry button of a turn whose
// memories could not be saved: it queues the turn for the Critic again.
func (s *Server) handleTurnWorkflowHUDRecovery(w http.ResponseWriter, r *http.Request) {
	var req turnWorkflowHUDRecoveryRequest
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid turn workflow recovery request")
		return
	}
	run := &turnWorkflowRecovery{server: s, ctx: r.Context(), w: w, requestID: strings.TrimSpace(req.RequestID), actionID: strings.TrimSpace(req.ActionID)}
	if strings.TrimSpace(req.ContractVersion) != turnWorkflowHUDRecoveryRequestContractVersion {
		writeError(w, http.StatusBadRequest, "unsupported_contract", "unsupported turn workflow recovery contract")
		return
	}
	if run.requestID == "" || run.actionID == "" {
		writeError(w, http.StatusBadRequest, "missing_param", "request_id and action_id are required")
		return
	}
	if !run.actionAvailable() || !run.canRecover() || !run.findSource() {
		return
	}
	complete, err := s.adminRescanSourceProjectionComplete(run.ctx, run.source)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "recovery_projection_check_failed", err.Error())
		return
	}
	if complete {
		view, _ := s.TurnWorkflows.setRecoveryActionStatus(run.requestID, run.actionID, "completed", "turn_hud.recovery.completed")
		run.answer(http.StatusOK, "ok", "completed", view)
		return
	}
	// The view changes first: a worker may finish the job at once.
	if _, ok := run.showState("requested"); !ok {
		return
	}
	state, wake, ok := run.queueJob()
	if !ok {
		return
	}
	view, ok := run.showState(state)
	if !ok {
		return
	}
	if wake {
		s.wakeMemoryWorkers()
	}
	run.audit(state)
	run.answer(http.StatusAccepted, "accepted", state, view)
}

// turnWorkflowRecovery is one press of the button. A step that returns false
// has answered the request.
type turnWorkflowRecovery struct {
	server              *Server
	ctx                 context.Context
	w                   http.ResponseWriter
	requestID, actionID string

	jobs     store.MemoryReprocessingJobStore
	reopener store.MemoryReprocessingJobReopener
	sources  store.SourceRevisionStore
	target   turnWorkflowHUDRecoveryTarget
	source   *store.MemorySourceRevision // the text of the turn
}

func (run *turnWorkflowRecovery) refuse(code, message string) bool {
	writeError(run.w, http.StatusConflict, code, message)
	return false
}

func (run *turnWorkflowRecovery) answer(httpStatus int, status, state string, view turnWorkflowHUDViewModel) {
	writeJSON(run.w, httpStatus, map[string]any{
		"status":            status,
		"recovery_state":    state,
		"request_id":        run.requestID,
		"chat_session_id":   run.target.ChatSessionID,
		"turn_index":        run.target.LogicalTurn,
		"turn_workflow_hud": view,
	})
}

// actionAvailable tells whether the button still applies. If it was pressed
// before, the answer is the state of that retry.
func (run *turnWorkflowRecovery) actionAvailable() bool {
	s := run.server
	var view turnWorkflowHUDViewModel
	known := s != nil && s.TurnWorkflows != nil
	if known {
		view, known = s.TurnWorkflows.snapshot(run.requestID)
	}
	if !known {
		writeError(run.w, http.StatusNotFound, "unknown_workflow", "turn workflow not found")
		return false
	}
	action, offered := turnWorkflowHUDRecoveryActionByID(view.Error, run.actionID)
	if !offered || run.actionID != turnWorkflowHUDRecoveryRetryDerivedTurn {
		writeJSON(run.w, http.StatusConflict, map[string]any{
			"status": "error", "code": "recovery_action_unavailable",
			"error":             "turn workflow recovery action is unavailable",
			"turn_workflow_hud": view,
		})
		return false
	}
	if action.Status == "available" {
		return true
	}
	if action.Status == "requested" || action.Status == "running" {
		s.wakeMemoryWorkers()
	}
	run.target.ChatSessionID, run.target.LogicalTurn = view.ChatSessionID, view.LogicalTurn
	run.answer(http.StatusOK, "ok", action.Status, view)
	return false
}

// canRecover checks that the store and the Critic can do the job.
func (run *turnWorkflowRecovery) canRecover() bool {
	s := run.server
	if s.Cfg.StoreMode != config.StoreModeMariaDBAuthority || s.Store == nil {
		return run.refuse("recovery_store_unavailable", "derived-memory recovery requires the MariaDB authority store")
	}
	if availability, ok := s.Store.(store.MemoryDerivationLifecycleAvailability); !ok || !availability.MemoryDerivationLifecycleEnabled() {
		return run.refuse("recovery_lifecycle_unavailable", "derived-memory recovery lifecycle is unavailable")
	}
	if !s.runtimeConfigSnapshot().Synced {
		return run.refuse("runtime_config_not_synced", "runtime model configuration is not synchronized")
	}
	if !s.completeTurnExtractionConfig(nil).Critic.hasConfig() {
		return run.refuse("critic_config_missing", "critic configuration is unavailable")
	}
	var hasSources, hasJobs, reopens bool
	run.sources, hasSources = s.Store.(store.SourceRevisionStore)
	run.jobs, hasJobs = s.Store.(store.MemoryReprocessingJobStore)
	run.reopener, reopens = s.Store.(store.MemoryReprocessingJobReopener)
	if !hasSources || !hasJobs || !reopens {
		return run.refuse("recovery_capability_unavailable", "scoped derived-memory recovery is unavailable")
	}
	return true
}

// findSource reads the saved text of the turn. It must still be the current one.
func (run *turnWorkflowRecovery) findSource() bool {
	var bound bool
	if run.target, bound = run.server.TurnWorkflows.recoveryTarget(run.requestID); !bound {
		return run.refuse("recovery_target_unavailable", "the failed workflow is not bound to a durable source revision")
	}
	source, err := run.sources.GetSourceRevision(run.ctx, run.target.ChatSessionID, run.target.SourceRevision)
	if err == nil && source == nil {
		err = store.ErrNotFound
	}
	if err != nil {
		return run.refuse("recovery_source_unavailable", err.Error())
	}
	if source.ChatSessionID != run.target.ChatSessionID || source.TurnIndex != run.target.LogicalTurn ||
		source.SourceRevision != run.target.SourceRevision || source.LifecycleState != "active" {
		return run.refuse("recovery_target_stale", "the bound source revision is no longer the active recovery target")
	}
	run.source = source
	return true
}

// showState shows the retry as requested or running in the turn's progress.
func (run *turnWorkflowRecovery) showState(state string) (turnWorkflowHUDViewModel, bool) {
	view, ok := run.server.TurnWorkflows.setRecoveryActionStatus(run.requestID, run.actionID, state, "turn_hud.recovery."+state)
	if !ok {
		run.refuse("recovery_action_stale", "turn workflow recovery action is no longer available")
	}
	return view, ok
}

// queueJob opens the turn's job again, or makes one. It returns the state of
// the retry and whether a worker has to be woken for it.
func (run *turnWorkflowRecovery) queueJob() (state string, wake, ok bool) {
	key := completeTurnReprocessingIdempotencyKey(
		run.source.ChatSessionID, run.source.SourceRevision,
		store.MemoryAdmissionContract, completeTurnCriticPipelineVersion, memoryAdmissionIndexVersion,
	)
	reopened, err := run.reopener.ReopenMemoryReprocessingJob(run.ctx, key, run.source.ChatSessionID, run.source.SourceRevision, time.Now().UTC())
	switch {
	case errors.Is(err, store.ErrMemoryReprocessingLeased):
		return "running", false, true // a worker is at it
	case errors.Is(err, store.ErrNotFound):
		reopened, err = run.server.enqueueSourceRevisionReprocessingJob(
			run.ctx, run.jobs, run.source, "turn_workflow_hud_recovery_requested", time.Now().UTC(), time.Time{}, false,
		)
		if err != nil {
			return "", false, run.fail("recovery_enqueue_failed", err)
		}
	case err != nil:
		return "", false, run.fail("recovery_reopen_failed", err)
	}
	if !reopened {
		return "running", true, true
	}
	return "requested", true, true
}

func (run *turnWorkflowRecovery) fail(code string, err error) bool {
	run.server.TurnWorkflows.updateRecoveryResult(
		run.target.ChatSessionID, run.target.LogicalTurn, run.target.SourceRevision, "terminal", code, artifactSaveResult{},
	)
	writeError(run.w, http.StatusInternalServerError, code, err.Error())
	return false
}

func (run *turnWorkflowRecovery) audit(state string) {
	run.server.saveAuditLogBestEffort(run.ctx, &store.AuditLog{
		ChatSessionID: run.target.ChatSessionID,
		EventType:     "turn_workflow_recovery_requested",
		TargetType:    "turn",
		TargetID:      int64(run.target.LogicalTurn),
		Summary:       "Requested scoped Critic-derived memory recovery",
		DetailsJSON: mustCompactJSON(map[string]any{
			"request_id":      run.requestID,
			"action_id":       run.actionID,
			"source_revision": run.source.SourceRevision,
			"recovery_state":  state,
			"raw_preserved":   true,
		}),
		Source:    run.server.storeWriteSource(),
		CreatedAt: time.Now().UTC(),
	})
}
