package httpapi

import (
	"maps"
	"net/http"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/config"
)

// writeAnswer tells the plugin what was saved and what has to be repeated.
func (run *completeTurnRun) writeAnswer() {
	saved := run.artifacts.savedByKind()
	pipeline := run.persistencePipeline(saved)
	backendTiming := run.timing.snapshot()
	run.timing.logTurnSave(run.ctx)
	outcome := run.outcome()
	commitState := "not_committed"
	if run.rawTurnDurable {
		commitState = "committed"
	}
	answer := map[string]any{
		"status":                               outcome.status,
		"source":                               run.writeSource,
		"chat_session_id":                      run.sid,
		"turn_index":                           run.turnIndex,
		"generated_at":                         time.Now().UTC().Format(time.RFC3339),
		"save_ok":                              run.saveOK,
		"save_error":                           run.saveErr,
		"raw_committed":                        run.rawTurnDurable,
		"commit_state":                         commitState,
		"reconciliation_required":              run.rawTurnDurable && run.derivedPersistenceFailed,
		"reconciliation_retry_idempotency_key": nilIfEmpty(outcome.retryKey),
		"retryable":                            outcome.queueAction == "retry",
		"queue_action":                         outcome.queueAction,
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
		"derived_retry_required":               outcome.derivedRetry,
		"source_acceptance":                    completeTurnSourceAcceptancePayload(run.sourceAcceptance),
		"source_to_final_lineage":              buildSourceToFinalLineage(run.req, run.sourceAcceptance),
		"episode_result":                       run.episodeResult,
		"chapter_result":                       nil,
		"hierarchy_promotion_result":           run.hierarchyPromotionResult,
		"persistence_pipeline":                 pipeline,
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
		"fail_reasons":   run.failReasons,
		"trace_handoff":  run.traceHandoff(saved, pipeline, outcome),
		"writeback_plan": run.writebackPlan,
		"warnings":       run.warnings,
		"note":           run.note,
	}
	maps.Copy(answer, saved)
	writeJSON(run.w, http.StatusOK, answer)
}

type completeTurnOutcome struct {
	status       string
	queueAction  string // what the plugin's queue does with the turn
	derivedRetry bool   // the extraction is queued here to be repeated
	retryKey     string
}

// outcome decides who repeats what failed: this backend's own queue, or if it
// could not take the job, the plugin.
func (run *completeTurnRun) outcome() completeTurnOutcome {
	switch {
	case !run.rawTurnDurable && run.s.usesShadowWriteStore():
		return completeTurnOutcome{status: "error", queueAction: "retry"}
	case !run.rawTurnDurable:
	case run.reprocessingReason != "" && run.reprocessingDurable:
		return completeTurnOutcome{status: "partial", queueAction: "discard", derivedRetry: true}
	case run.criticFailureReason != "" || run.derivedPersistenceFailed:
		return completeTurnOutcome{
			status: "partial", queueAction: "retry",
			retryKey: completeTurnReconciliationRetryIdempotencyKey(run.req.ClientMeta),
		}
	}
	return completeTurnOutcome{status: "ok"}
}

// savedByKind is the number of saved items of each kind, by the names the
// answer uses.
func (a *artifactSaveResult) savedByKind() map[string]any {
	return map[string]any{
		"memories_saved":                    a.Memories,
		"precise_memory_units_saved":        a.PreciseMemoryUnits,
		"evidence_saved":                    a.Evidence,
		"kg_triples_saved":                  a.KGTriples,
		"persona_capsule_candidates":        a.PersonaCapsuleCandidates,
		"subjective_entity_memories_saved":  a.SubjectiveEntityMemories,
		"character_events_saved":            a.CharacterEvents,
		"storylines_saved":                  a.Storylines,
		"world_rules_saved":                 a.WorldRules,
		"character_states_saved":            a.CharacterStates,
		"physical_conditions_saved":         a.PhysicalConditions,
		"entity_conditions_saved":           a.EntityConditions,
		"status_schema_definitions_saved":   a.StatusSchemaDefinitions,
		"status_effects_saved":              a.StatusEffects,
		"narrative_current_states_saved":    a.NarrativeCurrentStates,
		"narrative_state_events_saved":      a.NarrativeStateEvents,
		"relationship_current_states_saved": a.RelationCurrentStates,
		"relationship_state_events_saved":   a.RelationStateEvents,
		"habit_evidence_current_saved":      a.HabitEvidenceCurrent,
		"habit_evidence_events_saved":       a.HabitEvidenceEvents,
		"character_profiles_saved":          a.CharacterProfiles,
		"voice_behavior_projections_saved":  a.VoiceBehaviorProjections,
		"pending_threads_saved":             a.PendingThreads,
		"active_states_saved":               a.ActiveStates,
		"canonical_state_layers_saved":      a.CanonicalStateLayers,
		"entities_saved":                    a.Entities,
		"entity_identities_saved":           a.EntityIdentities,
		"identity_surfaces_saved":           a.IdentitySurfaces,
		"identity_links_saved":              a.EntityIdentityLinks,
		"identity_bindings_saved":           a.IdentityBindings,
		"speaker_attributions_saved":        a.SpeakerAttributions,
		"trust_states_saved":                a.TrustStates,
		"vectors_upserted":                  a.VectorsUpserted,
		"vectors_memory_upserted":           a.VectorsMemoryUpserted,
		"vectors_evidence_upserted":         a.VectorsEvidenceUpserted,
		"vectors_world_rule_upserted":       a.VectorsWorldRuleUpserted,
	}
}

func pickAnswerFields(from map[string]any, names []string, into map[string]any) {
	for _, name := range names {
		into[name] = from[name]
	}
}

// completeTurnPipelineCounts are the counts the pipeline report repeats.
var completeTurnPipelineCounts = []string{
	"memories_saved",
	"precise_memory_units_saved",
	"kg_triples_saved",
	"world_rules_saved",
	"subjective_entity_memories_saved",
	"character_states_saved",
	"physical_conditions_saved",
	"entity_conditions_saved",
	"status_schema_definitions_saved",
	"status_effects_saved",
	"narrative_current_states_saved",
	"narrative_state_events_saved",
	"canonical_state_layers_saved",
	"entity_identities_saved",
	"identity_surfaces_saved",
	"identity_links_saved",
	"identity_bindings_saved",
	"speaker_attributions_saved",
	"relationship_current_states_saved",
	"relationship_state_events_saved",
	"habit_evidence_current_saved",
	"habit_evidence_events_saved",
	"character_profiles_saved",
	"voice_behavior_projections_saved",
}

// persistencePipeline reports the three stages of the save: the turn's texts,
// what was derived from them, and the vectors.
func (run *completeTurnRun) persistencePipeline(saved map[string]any) map[string]any {
	derived := map[string]any{
		"status":                run.derivedStatus,
		"attempted":             run.artifacts.Attempted,
		"committed":             run.derivedCommitted,
		"rollback_state":        run.derivedRollbackState,
		"error_count":           run.artifacts.Errors,
		"error_diagnostics":     run.derivedDiagnostics,
		"artifacts_saved":       run.derivedCommitted,
		"direct_evidence_saved": run.artifacts.Evidence,
	}
	pickAnswerFields(saved, completeTurnPipelineCounts, derived)
	return map[string]any{
		"contract_version": "complete_turn.persistence_pipeline.v1",
		"raw": map[string]any{
			"status":                run.rawStatus,
			"chat_logs_saved":       run.chatLogsSaved,
			"effective_input_saved": run.effectiveInputSaved,
		},
		"derived": derived,
		"vector": map[string]any{
			"status":                   run.vectorPipelineStatus,
			"embedding_status":         run.embeddingStatus,
			"upserted_total":           run.artifacts.VectorsUpserted,
			"memory_upserted":          run.artifacts.VectorsMemoryUpserted,
			"direct_evidence_upserted": run.artifacts.VectorsEvidenceUpserted,
			"world_rule_upserted":      run.artifacts.VectorsWorldRuleUpserted,
		},
	}
}

// completeTurnTraceCounts are the counts the trace repeats.
var completeTurnTraceCounts = []string{
	"persona_capsule_candidates",
	"subjective_entity_memories_saved",
	"canonical_state_layers_saved",
	"physical_conditions_saved",
	"entity_conditions_saved",
	"status_schema_definitions_saved",
	"status_effects_saved",
	"relationship_current_states_saved",
	"relationship_state_events_saved",
	"habit_evidence_current_saved",
	"habit_evidence_events_saved",
	"character_profiles_saved",
	"voice_behavior_projections_saved",
}

// traceHandoff describes the save for the plugin's diagnostics.
func (run *completeTurnRun) traceHandoff(saved, pipeline map[string]any, outcome completeTurnOutcome) map[string]any {
	trace := map[string]any{
		"shadow_mode":                              run.s.Cfg.StoreMode != config.StoreModeMariaDBAuthority,
		"store_mode":                               string(run.s.Cfg.StoreMode),
		"save_ok":                                  run.saveOK,
		"critic_attempted":                         run.extractionCfg.Critic.hasConfig(),
		"critic_triggered":                         run.criticTriggered,
		"llm_config_trace":                         run.llmConfigTrace,
		"derived_artifacts_saved":                  run.derivedCommitted,
		"derived_retry_required":                   outcome.derivedRetry,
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
		"subjective_entity_memory_policy":          "support_only_entity_subjective_memory_bank",
		"canonical_state_promotion_policy_version": "hs1.verified_only.v1",
		"canonical_state_hard_floor_enabled":       true,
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
		"persistence_pipeline":                     pipeline,
		"note":                                     "complete-turn owns save, critic extraction, maintenance handoff, and JS adapter handoff; no fake memory/evidence/KG placeholders are written",
	}
	pickAnswerFields(saved, completeTurnTraceCounts, trace)
	return trace
}
