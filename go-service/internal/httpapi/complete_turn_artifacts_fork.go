package httpapi

import (
	"fmt"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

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
	if !run.s.usesShadowWriteStore() {
		run.timing.addElapsed("raw_and_audit_store", auditStoreStartedAt)
		if workflows := run.s.TurnWorkflows; workflows != nil && run.workflowRequestID != "" {
			workflows.finishStage(run.workflowRequestID, turnWorkflowStageDerivedPersist, "skipped", "store_writes_disabled")
			workflows.addWarning(run.workflowRequestID, "STORE_WRITES_DISABLED", "turn_hud.warning.store_writes_disabled", turnWorkflowStageDerivedPersist)
			workflows.startStage(run.workflowRequestID, turnWorkflowStageCheckpoints)
		}
		return
	}
	run.saveTurnRecords()
	run.timing.addElapsed("raw_and_audit_store", auditStoreStartedAt)
	if run.criticResult != nil {
		run.saveExtraction()
	}
	run.judgeDerivedSave()
	run.queueReprocessing()
	run.reportDerivedSave()
}

// write makes one write and counts it. The answer names it if it failed.
func (run *completeTurnRun) write(name string, save func() error) bool {
	run.storeWriteAttempted++
	if err := save(); err != nil {
		run.storeWriteErrors++
		run.storeWriteErrorDetails = append(run.storeWriteErrorDetails, name+": "+err.Error())
		return false
	}
	return true
}

// saveTurnRecords saves what was sent to the model, the user's feedback, and
// the audit entries about them and about a Critic that failed.
func (run *completeTurnRun) saveTurnRecords() {
	if run.verifiedEffectiveInput != "" && run.write("SaveEffectiveInput", func() error {
		return run.s.Store.SaveEffectiveInput(run.ctx, &store.EffectiveInput{
			ChatSessionID:  run.sid,
			TurnIndex:      run.turnIndex,
			EffectiveInput: run.verifiedEffectiveInput,
			CreatedAt:      run.now,
		})
	}) {
		run.effectiveInputSaved++
	}
	if (hasStructuredFeedback(run.req.ContextMessages) || hasImprovementTrace(run.req.ImprovementTrace)) && run.write("SaveCriticFeedback", func() error {
		return run.s.Store.SaveCriticFeedback(run.ctx, &store.CriticFeedback{
			ChatSessionID: run.sid,
			TargetType:    "turn",
			TargetID:      int64(run.turnIndex),
			FeedbackValue: "structured_feedback",
			FeedbackNote:  fmt.Sprintf(`{"turn_index":%d,"context_count":%d,"has_improvement_trace":%t}`, run.turnIndex, len(run.req.ContextMessages), run.req.ImprovementTrace != nil),
			Source:        run.writeSource,
			CreatedAt:     run.now,
		})
	}) {
		run.criticFeedbackSaved++
	}
	if run.effectiveInputSaved > 0 {
		run.saveTurnAudit("SaveAuditLog", "effective_input_saved", "effective input saved",
			fmt.Sprintf(`{"turn_index":%d,"length":%d}`, run.turnIndex, len(run.verifiedEffectiveInput)))
	}
	if run.criticFailureReason != "" {
		run.saveTurnAudit("SaveAuditLog(critic_extract_failed)", "critic_extract_failed", "critic extraction failed", mustCompactJSON(map[string]any{
			"turn_index":       run.turnIndex,
			"reason":           run.criticFailureReason,
			"failure":          run.criticFailure,
			"trace":            run.criticFailureTrace,
			"llm_config_trace": run.llmConfigTrace,
		}))
	}
}

func (run *completeTurnRun) saveTurnAudit(name, event, summary, details string) {
	if run.write(name, func() error {
		return run.s.Store.SaveAuditLog(run.ctx, &store.AuditLog{
			ChatSessionID: run.sid,
			EventType:     event,
			TargetType:    "turn",
			TargetID:      int64(run.turnIndex),
			Summary:       fmt.Sprintf("%s turn %d", summary, run.turnIndex),
			DetailsJSON:   details,
			Source:        run.writeSource,
			CreatedAt:     run.now,
		})
	}) {
		run.auditSaved++
	}
}

// saveExtraction saves what the Critic extracted and takes over the counts.
func (run *completeTurnRun) saveExtraction() {
	startedAt := time.Now()
	ctx := contextWithEntityIdentitySource(run.ctx, run.sourceAcceptance)
	if clientDebugRequested(run.r) {
		ctx = withTurnSaveReport(ctx)
	}
	run.artifacts = run.s.saveCriticExtractionArtifacts(ctx, run.sid, run.turnIndex, run.criticResult, run.content, run.extractionCfg.Embedder, run.now)
	saved := &run.artifacts
	embeddingMS, vectorUpsertMS := saved.TimingMS["embedding"], saved.TimingMS["vector_upsert"]
	run.timing.addMilliseconds("derived_store", max(durationMilliseconds(time.Since(startedAt))-embeddingMS-vectorUpsertMS, 0))
	run.timing.addMilliseconds("embedding", embeddingMS)
	run.timing.addMilliseconds("vector_upsert", vectorUpsertMS)
	run.storeWriteAttempted += saved.Attempted
	run.storeWriteErrors += saved.Errors
	run.storeWriteErrorDetails = append(run.storeWriteErrorDetails, saved.ErrorDetails...)
	run.artifactWarnings = append(run.artifactWarnings, saved.Warnings...)
	run.conflictResolutions = append(run.conflictResolutions, saved.ConflictResolutions...)
	run.retentionDecisions = append(run.retentionDecisions, saved.RetentionDecisions...)
	run.embeddingStatus = saved.EmbeddingStatus
	run.vectorStatus = saved.VectorStatus
}

// judgeDerivedSave tells how much of the extraction is in the store, and
// whether the turn has to be processed again.
func (run *completeTurnRun) judgeDerivedSave() {
	run.derivedDiagnostics = run.s.completeTurnPersistenceDiagnostics(run.artifacts.ErrorDetails)
	run.derivedCommitted = run.artifacts.savedCount()
	run.derivedRollbackState = completeTurnPersistenceRollbackState(run.derivedDiagnostics, run.derivedCommitted, run.artifacts.Errors)
	if run.derivedRollbackState == "atomic_rollback" {
		run.derivedCommitted = 0
	}
	if run.reprocessingReason == "" && run.artifacts.Errors > 0 {
		run.reprocessingReason = "derived_persist_failed"
	}
}

func (a *artifactSaveResult) savedCount() int {
	return a.Memories + a.PreciseMemoryUnits + a.Evidence + a.KGTriples + a.SubjectiveEntityMemories +
		a.CharacterEvents + a.Storylines + a.WorldRules + a.CharacterStates + a.PhysicalConditions +
		a.EntityConditions + a.StatusSchemaDefinitions + a.StatusEffects + a.NarrativeCurrentStates + a.NarrativeStateEvents +
		a.RelationCurrentStates + a.RelationStateEvents + a.HabitEvidenceCurrent + a.HabitEvidenceEvents + a.CharacterProfiles +
		a.VoiceBehaviorProjections + a.PendingThreads + a.ActiveStates + a.CanonicalStateLayers + a.Entities +
		a.EntityIdentities + a.IdentitySurfaces + a.EntityIdentityLinks + a.IdentityBindings + a.SpeakerAttributions +
		a.TrustStates
}

// queueReprocessing leaves a job for a turn whose extraction failed, if the
// turn itself is saved and the store keeps such jobs.
func (run *completeTurnRun) queueReprocessing() {
	if run.reprocessingReason != "" && run.canReprocess() {
		reason := run.reprocessingReason
		if strings.HasPrefix(strings.TrimSpace(reason), "CRITIC_") || reason == "critic_config_missing" {
			run.reprocessingRetryAfter = time.Now().UTC().Add(
				criticReprocessingDelay(run.s.runtimeConfigSnapshot(), run.criticFailureTrace),
			)
		}
		if reason == "derived_persist_failed" {
			reason = completeTurnPersistenceFailureSummary(run.derivedDiagnostics)
		}
		if run.write("EnqueueMemoryReprocessingJob", func() error {
			_, err := run.s.enqueueCompleteTurnReprocessingJob(run.ctx, run.sourceAcceptance, run.sid, reason, run.now, run.reprocessingRetryAfter)
			return err
		}) {
			run.reprocessingDurable = true
		}
	}
	if run.reprocessingDurable && run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
		run.s.TurnWorkflows.bindRecoveryTarget(run.workflowRequestID, run.sid, run.turnIndex, run.sourceAcceptance.Revision)
	}
}

func (run *completeTurnRun) canReprocess() bool {
	if !run.rawTurnDurable || !run.sourceAcceptance.Enabled || !run.sourceAcceptance.Accepted ||
		strings.TrimSpace(run.sourceAcceptance.Revision) == "" {
		return false
	}
	if _, ok := run.s.Store.(store.MemoryReprocessingJobStore); !ok {
		return false
	}
	availability, ok := run.s.Store.(store.MemoryDerivationLifecycleAvailability)
	return !ok || availability.MemoryDerivationLifecycleEnabled()
}

// reportDerivedSave shows in the turn's progress display how the save went.
func (run *completeTurnRun) reportDerivedSave() {
	workflows, id := run.s.TurnWorkflows, run.workflowRequestID
	if workflows == nil || id == "" {
		return
	}
	switch {
	case run.criticResult == nil:
		workflows.finishStage(id, turnWorkflowStageDerivedPersist, "skipped", "critic_result_unavailable")
		if code := strings.TrimSpace(stringFromMap(run.criticFailure, "code")); code != "" {
			workflows.failWithDetails(id, code, "turn_hud.error.critic_llm_failed", turnWorkflowStageCriticLLM,
				boolFromAny(run.criticFailure["retryable"]), run.criticFailureDetails())
		}
	case run.artifacts.Errors > 0:
		workflows.failWithDetails(id, "DERIVED_PERSIST_FAILED", "turn_hud.error.derived_persist_failed", turnWorkflowStageDerivedPersist, true,
			completeTurnPersistenceHUDDetails(run.derivedDiagnostics, run.artifacts.Attempted, run.derivedCommitted, run.derivedRollbackState, run.reprocessingDurable))
	case strings.HasPrefix(run.embeddingStatus, "error:"):
		workflows.fail(id, "EMBEDDING_FAILED", "turn_hud.error.embedding_failed", turnWorkflowStageDerivedPersist, true)
	case strings.HasPrefix(run.vectorStatus, "error:"):
		workflows.fail(id, "VECTOR_INDEX_FAILED", "turn_hud.error.vector_index_failed", turnWorkflowStageDerivedPersist, true)
	default:
		workflows.finishStage(id, turnWorkflowStageDerivedPersist, "succeeded", "")
		if run.embeddingStatus == "missing_config" || run.vectorStatus == "missing_embedding_config" || run.vectorStatus == "vector_not_configured" {
			workflows.addWarning(id, "VECTOR_INDEX_SKIPPED", "turn_hud.warning.vector_index_skipped", turnWorkflowStageDerivedPersist)
		}
	}
	workflows.startStage(id, turnWorkflowStageCheckpoints)
}

// criticFailureDetails are the lines the progress display shows about a Critic
// that failed.
func (run *completeTurnRun) criticFailureDetails() []turnWorkflowHUDDetail {
	details := criticProviderHUDDetails(run.criticFailureTrace)
	add := func(key, value string) {
		if value = strings.TrimSpace(value); value != "" {
			details = append(details, turnWorkflowHUDDetail{Key: key, Value: truncateRunes(value, 1000)})
		}
	}
	add("pipeline_stage", stringFromMap(run.criticFailure, "stage"))
	add("cause", scrubCriticFailureText(run.criticFailureReason, run.extractionCfg.Critic.APIKey))
	add("raw_preview", stringFromMap(run.criticFailureTrace, "raw_preview"))
	if !run.reprocessingDurable {
		add("reprocessing", "unavailable")
		return details
	}
	add("reprocessing", "queued")
	if !run.reprocessingRetryAfter.IsZero() {
		add("next_retry_at", run.reprocessingRetryAfter.UTC().Format(time.RFC3339Nano))
	}
	return details
}
