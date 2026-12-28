package httpapi

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// adminRescanRun is one rebuild of what the saved turns should have left behind.
// It holds the turns to rebuild and what became of them.
type adminRescanRun struct {
	// The request.
	s        *Server
	ctx      context.Context
	sid      string
	req      adminRescanRequest
	progress adminJobProgressFunc

	// From findTurns.
	logs                   []store.ChatLog
	memories               []store.Memory
	targetTurns            map[int]bool
	forceWorldRuleBackfill bool
	fullSessionBackfill    bool
	forceRawWorldRuleAudit bool
	forceDerivedRebuild    bool
	turnLogs               map[int]map[string]string
	turns                  []int

	// From prepareCounts.
	extractionCfg        completeTurnExtractionConfig
	llmTrace             map[string]any
	failedTurns          []map[string]any
	skippedTurns         []map[string]any
	deferredTurns        []map[string]any
	processedTurns       []int
	succeeded            int
	failed               int
	skipped              int
	deferred             int
	artifactCounts       map[string]int
	warnings             []string
	episodeInterval      int
	forceEpisodeBackfill bool
	episodeBackfill      map[string]any
	worldRuleBackfill    map[string]any
	hierarchyBackfill    map[string]any

	// When the rebuild began.
	now time.Time

	// Set while rebuilding from accepted sources.
	sources *adminRescanSources
}

// findTurns chooses the turns whose derived data is missing or was asked for.
func (run *adminRescanRun) findTurns() error {
	maxItems := run.req.MaxItems

	var err error
	run.logs, err = run.s.Store.ListChatLogs(run.ctx, run.sid, 0, 0)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	run.memories, err = run.s.Store.ListMemories(store.WithoutEmbeddings(run.ctx), run.sid, 0, 0)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}

	run.targetTurns = map[int]bool{}
	for _, turn := range run.req.TurnIndices {
		if turn >= 0 {
			run.targetTurns[turn] = true
		}
	}
	run.forceWorldRuleBackfill = boolFromAny(run.req.ClientMeta["force_world_rule_backfill"]) ||
		boolFromAny(run.req.ClientMeta["force_focused_world_rule_audit"])
	run.fullSessionBackfill = boolFromAny(run.req.ClientMeta["full_session_backfill"]) ||
		boolFromAny(run.req.ClientMeta["session_normalize_full_session_backfill"])
	run.forceRawWorldRuleAudit = boolFromAny(run.req.ClientMeta["force_raw_world_rule_audit"]) ||
		boolFromAny(run.req.ClientMeta["force_focused_world_rule_audit"]) ||
		run.fullSessionBackfill
	run.forceDerivedRebuild = boolFromAny(run.req.ClientMeta["force_derived_rebuild"]) ||
		boolFromAny(run.req.ClientMeta["derived_backfill_only"])
	memoryTurns := map[int]bool{}
	for _, mem := range run.memories {
		if mem.ChatSessionID == run.sid && mem.TurnIndex >= 0 {
			memoryTurns[mem.TurnIndex] = true
		}
	}
	run.turnLogs = map[int]map[string]string{}
	for _, log := range run.logs {
		if log.ChatSessionID != run.sid || log.TurnIndex < 0 {
			continue
		}
		if len(run.targetTurns) > 0 && !run.targetTurns[log.TurnIndex] {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(log.Role))
		if role != "user" && role != "assistant" {
			continue
		}
		if run.turnLogs[log.TurnIndex] == nil {
			run.turnLogs[log.TurnIndex] = map[string]string{}
		}
		run.turnLogs[log.TurnIndex][role] = appendUniqueTurnRoleText(run.turnLogs[log.TurnIndex][role], log.Content)
	}

	run.turns = []int{}
	for turn, roleMap := range run.turnLogs {
		if memoryTurns[turn] && !run.forceDerivedRebuild && !run.req.CanonicalRawReplay {
			continue
		}
		if strings.TrimSpace(roleMap["user"]) == "" && strings.TrimSpace(roleMap["assistant"]) == "" {
			continue
		}
		run.turns = append(run.turns, turn)
	}
	run.turns = uniqueSortedNonNegativeInts(run.turns)
	if maxItems > 0 && len(run.turns) > maxItems {
		run.turns = run.turns[:maxItems]
	}
	if run.progress != nil {
		run.progress(map[string]any{
			"status":             "running",
			"stage":              "candidate_scan",
			"candidate_count":    len(run.turns),
			"processed":          0,
			"succeeded":          0,
			"failed_count":       0,
			"skipped_count":      0,
			"processed_turns":    []int{},
			"failed_turns":       []map[string]any{},
			"skipped_turns":      []map[string]any{},
			"progress_percent":   0,
			"foreground_timeout": false,
			"timeout_policy":     "background_job_detached_from_http_request",
		})
	}
	return nil
}

// prepareCounts starts the counts with nothing done.
func (run *adminRescanRun) prepareCounts() {
	run.extractionCfg = run.s.completeTurnExtractionConfig(run.req.ClientMeta)
	run.llmTrace = completeTurnLLMConfigTrace(run.extractionCfg)
	run.failedTurns = []map[string]any{}
	run.skippedTurns = []map[string]any{}
	run.deferredTurns = []map[string]any{}
	run.processedTurns = []int{}
	run.artifactCounts = map[string]int{
		"memories":                   0,
		"evidence":                   0,
		"kg_triples":                 0,
		"subjective_entity_memories": 0,
		"character_events":           0,
		"storylines":                 0,
		"world_rules":                0,
		"character_states":           0,
		"pending_threads":            0,
		"active_states":              0,
		"entities":                   0,
		"trust_states":               0,
		"episode_summaries":          0,
		"chapter_summaries":          0,
		"arc_summaries":              0,
		"saga_digests":               0,
		"vectors_upserted":           0,
	}
	run.warnings = []string{}
	run.episodeInterval = normalizedEpisodeInterval(intFromAny(run.req.ClientMeta["episode_interval_turns"], 0))
	run.forceEpisodeBackfill = boolFromAny(run.req.ClientMeta["force_episode_backfill"])
	run.episodeBackfill = skippedEpisodeBackfillResult(run.req.DryRun, run.episodeInterval, run.forceEpisodeBackfill, "not_run")
	run.worldRuleBackfill = skippedWorldRuleBackfillResult(run.req.DryRun, "not_run")
	run.hierarchyBackfill = skippedHierarchyBackfillResult(run.req.DryRun, "not_run")
}

// runBackfills rebuilds the summaries and world rules that span several turns.
//

func (run *adminRescanRun) runBackfills(runLogs []store.ChatLog, runMemories []store.Memory, runEvidence []store.DirectEvidence, runTargets map[int]bool) {
	if run.progress != nil {
		run.progress(map[string]any{"stage": "episode_backfill", "candidate_count": len(run.turns)})
	}
	run.episodeBackfill = run.s.backfillEpisodeSummariesFromChatLogs(run.ctx, run.sid, runLogs, runMemories, runEvidence, run.episodeInterval, run.req.DryRun, runTargets, run.forceEpisodeBackfill)
	run.artifactCounts["episode_summaries"] += intFromAny(run.episodeBackfill["generated"], 0)
	if errText := strings.TrimSpace(stringFromMap(run.episodeBackfill, "error")); errText != "" {
		run.warnings = append(run.warnings, "episode_backfill_failed: "+errText)
	}
	if run.progress != nil {
		run.progress(map[string]any{"stage": "world_rule_backfill", "episode_backfill": run.episodeBackfill})
	}
	run.worldRuleBackfill = run.s.backfillWorldRulesFromMemories(run.ctx, run.sid, runMemories, runTargets, run.req.DryRun)
	run.artifactCounts["world_rules"] += intFromAny(run.worldRuleBackfill["generated"], 0)
	if errText := strings.TrimSpace(stringFromMap(run.worldRuleBackfill, "error")); errText != "" {
		run.warnings = append(run.warnings, "world_rule_backfill_failed: "+errText)
	}
	shouldRunRawWorldAudit := run.forceWorldRuleBackfill &&
		(run.forceRawWorldRuleAudit || (run.artifactCounts["world_rules"] == 0 && intFromAny(run.worldRuleBackfill["generated"], 0) == 0))
	if shouldRunRawWorldAudit {
		rawWorldRuleBackfill := run.s.backfillWorldRulesFromChatLogs(run.ctx, run.sid, runLogs, runTargets, run.req.DryRun, run.extractionCfg.Critic, run.progress)
		run.worldRuleBackfill = mergeWorldRuleBackfillResults(run.worldRuleBackfill, rawWorldRuleBackfill)
		run.artifactCounts["world_rules"] += intFromAny(rawWorldRuleBackfill["generated"], 0)
		if errText := strings.TrimSpace(stringFromMap(rawWorldRuleBackfill, "error")); errText != "" {
			run.warnings = append(run.warnings, "raw_world_rule_backfill_failed: "+errText)
		}
	}
	if run.progress != nil {
		run.progress(map[string]any{"stage": "hierarchy_backfill", "episode_backfill": run.episodeBackfill, "world_rule_backfill": run.worldRuleBackfill})
	}
	run.hierarchyBackfill = run.s.backfillHierarchySummaries(run.ctx, run.sid, runLogs, runTargets, run.req.ClientMeta, run.req.DryRun)
	run.artifactCounts["chapter_summaries"] += intFromAny(mapFromAny(run.hierarchyBackfill["chapter"])["generated"], 0)
	run.artifactCounts["arc_summaries"] += intFromAny(mapFromAny(run.hierarchyBackfill["arc"])["generated"], 0)
	run.artifactCounts["saga_digests"] += intFromAny(mapFromAny(run.hierarchyBackfill["saga"])["generated"], 0)
	if errText := strings.TrimSpace(stringFromMap(run.hierarchyBackfill, "error")); errText != "" {
		run.warnings = append(run.warnings, "hierarchy_backfill_failed: "+errText)
	}
	if run.progress != nil {
		run.progress(map[string]any{"stage": "backfill_done", "episode_backfill": run.episodeBackfill, "world_rule_backfill": run.worldRuleBackfill, "hierarchy_backfill": run.hierarchyBackfill})
	}
}

// fail, skip and postpone note what became of a turn. The returned entry can
// take further details.
func (run *adminRescanRun) fail(turn int, reason string) map[string]any {
	run.failed++
	entry := map[string]any{"turn_index": turn, "reason": reason}
	run.failedTurns = append(run.failedTurns, entry)
	return entry
}

func (run *adminRescanRun) skip(turn int, reason string) {
	run.skipped++
	run.skippedTurns = append(run.skippedTurns, map[string]any{"turn_index": turn, "reason": reason})
}

func (run *adminRescanRun) postpone(turn int, reason string) {
	run.deferred++
	run.deferredTurns = append(run.deferredTurns, map[string]any{"turn_index": turn, "reason": reason})
}

// keep counts what a rebuilt turn left behind.
func (run *adminRescanRun) keep(turn int, saved artifactSaveResult) {
	run.succeeded++
	run.processedTurns = append(run.processedTurns, turn)
	addAdminRescanArtifactCounts(run.artifactCounts, saved)
	run.warnings = append(run.warnings, saved.Warnings...)
}

// report shows how far the rebuild is, with what happened to the last turn.
func (run *adminRescanRun) report(turn int, reason string) {
	if run.progress == nil {
		return
	}
	value := adminRescanProgress(
		run.succeeded+run.failed+run.skipped+run.deferred, len(run.turns), run.succeeded, run.failed,
		run.skipped, run.processedTurns, run.failedTurns, run.skippedTurns,
		run.artifactCounts, turn, reason,
	)
	if run.sources != nil {
		value["deferred_count"] = run.deferred
		value["deferred_turns"] = append([]map[string]any{}, run.deferredTurns...)
	}
	run.progress(value)
}

// adminRescanSources is the store's side of a rebuild from accepted sources.
type adminRescanSources struct {
	writer           store.SourceRevisionStore
	queue            store.MemoryReprocessingJobStore
	byTurn           map[int][]store.MemorySourceRevision
	queued, reopened int
}

// rebuildSources rebuilds the turns from their accepted sources, here or through
// the durable queue. It leaves a store without accepted sources to replayTurns.
func (run *adminRescanRun) rebuildSources() (map[string]any, error, bool) {
	availability, ok := run.s.Store.(store.MemoryDerivationLifecycleAvailability)
	if !ok || !availability.MemoryDerivationLifecycleEnabled() {
		return nil, nil, false
	}
	lister, listOK := run.s.Store.(store.ActiveSourceRevisionLister)
	writer, writerOK := run.s.Store.(store.SourceRevisionStore)
	queue, queueOK := run.s.Store.(store.MemoryReprocessingJobStore)
	if !listOK || !writerOK || !queueOK {
		return nil, fmt.Errorf("durable rescan queue is unavailable"), true
	}
	sources, err := lister.ListActiveSourceRevisions(run.ctx, run.sid, 0, 0)
	if err != nil {
		return nil, err, true
	}
	run.sources = &adminRescanSources{writer: writer, queue: queue, byTurn: map[int][]store.MemorySourceRevision{}}
	for _, source := range sources {
		run.sources.byTurn[source.TurnIndex] = append(run.sources.byTurn[source.TurnIndex], source)
	}
	run.now = time.Now().UTC()
	for _, turn := range run.turns {
		if run.req.InOrder.stop(run.failedTurns) {
			break
		}
		if run.progress != nil {
			run.progress(map[string]any{"current_turn": turn})
		}
		run.report(turn, run.rebuildSource(turn))
	}
	if run.req.CanonicalRawReplay {
		run.backfillAfterTurns()
	}
	return run.sourcesResult(), nil, true
}

// rebuildSource rebuilds one turn from its accepted source and returns what the
// progress report says about it.
func (run *adminRescanRun) rebuildSource(turn int) string {
	source, reason := run.findSource(turn)
	if source == nil {
		return reason
	}
	switch {
	case run.req.DryRun:
		run.skip(turn, "dry_run")
	case run.req.CanonicalRawReplay:
		run.replaySource(turn, source)
	default:
		run.queueSource(turn, source)
	}
	return run.sourcePhase()
}

func (run *adminRescanRun) sourcePhase() string {
	if run.req.CanonicalRawReplay {
		return "canonical_raw_source_replay"
	}
	return "durable_reprocessing_queue"
}

// findSource returns the turn's one accepted source. When there is none to
// rebuild from, or nothing to rebuild, it notes that and returns the reason.
func (run *adminRescanRun) findSource(turn int) (*store.MemorySourceRevision, string) {
	stopFailed := func(reason string) (*store.MemorySourceRevision, string) {
		run.fail(turn, reason)
		return nil, reason
	}
	stopSkipped := func(reason string) (*store.MemorySourceRevision, string) {
		run.skip(turn, reason)
		return nil, reason
	}
	roleMap := run.turnLogs[turn]
	candidates := run.sources.byTurn[turn]
	if len(candidates) == 0 && run.req.CanonicalRawReplay {
		if run.req.DryRun {
			return stopSkipped("canonical_raw_source_registration_required")
		}
		source := adminRescanCanonicalRawSourceRevision(
			run.sid,
			turn,
			roleMap["user"],
			roleMap["assistant"],
			run.req.SourceObservations[turn],
			run.now,
		)
		if source == nil {
			return stopFailed("canonical_raw_pair_incomplete")
		}
		registration, err := run.sources.writer.RegisterAcceptedSourceRevision(run.ctx, source)
		switch {
		case err == nil && (registration.Inserted || registration.Idempotent):
			candidates = []store.MemorySourceRevision{*source}
		case errors.Is(err, store.ErrSourceRevisionConflict):
			return stopFailed("canonical_source_revision_conflict")
		case err == nil:
			return stopFailed("canonical_source_registration_unconfirmed")
		default:
			return stopFailed("canonical_source_registration_failed")
		}
	}
	switch {
	case len(candidates) == 0:
		run.fail(turn, "accepted_source_revision_missing")
		return nil, run.sourcePhase()
	case len(candidates) > 1:
		run.fail(turn, "active_source_revision_ambiguous")
		return nil, run.sourcePhase()
	}
	source := &candidates[0]
	if (sanitizeCriticStorageText(source.UserContent) != sanitizeCriticStorageText(roleMap["user"]) ||
		sanitizeCriticStorageText(source.AssistantContent) != sanitizeCriticStorageText(roleMap["assistant"])) &&
		!run.s.adminRescanMismatchAlreadyDerived(run.ctx, run.sources.writer, run.sid, *source, run.req.CanonicalRawReplay && !run.forceDerivedRebuild) {
		return stopFailed("active_source_raw_mismatch")
	}
	if !run.req.CanonicalRawReplay {
		return source, ""
	}
	source, err := run.sources.writer.GetSourceRevision(run.ctx, run.sid, source.SourceRevision)
	if err != nil || source == nil {
		return stopFailed("canonical_source_inspection_failed")
	}
	if !run.forceDerivedRebuild {
		complete, err := run.s.adminRescanSourceProjectionComplete(run.ctx, source)
		if err != nil {
			return stopFailed("derived_projection_inspection_failed")
		}
		if complete {
			return stopSkipped("derived_projection_complete")
		}
	}
	return source, ""
}

// replaySource has the Critic read the turn again right away.
func (run *adminRescanRun) replaySource(turn int, source *store.MemorySourceRevision) {
	derivation := run.req.InOrder.retry(run.ctx, turn, func() acceptedSourceDerivationResult {
		return run.s.processAcceptedSourceRevision(run.ctx, source, run.extractionCfg, true)
	})
	switch derivation.State {
	case "completed":
		run.keep(turn, derivation.SaveResult)
		return
	case "skipped_ooc":
		run.skip(turn, derivation.Failure)
		return
	}
	entry := run.fail(turn, derivation.Failure)
	entry["state"] = derivation.State
	if len(derivation.CriticTrace) > 0 {
		entry["trace"] = derivation.CriticTrace
	}
	if derivation.State != "retryable" {
		return
	}
	inserted, err := run.s.enqueueSourceRevisionReprocessingJob(
		run.ctx,
		run.sources.queue,
		source,
		derivation.Failure,
		run.now,
		run.now.Add(derivation.RetryDelay),
		true,
	)
	if err != nil {
		run.warnings = append(run.warnings, "reprocessing_enqueue_failed: "+err.Error())
	} else if inserted {
		run.sources.queued++
	}
}

// queueSource hands the turn to the durable queue, or reopens its finished job.
func (run *adminRescanRun) queueSource(turn int, source *store.MemorySourceRevision) {
	inserted, err := run.s.enqueueSourceRevisionReprocessingJob(
		run.ctx, run.sources.queue, source, "admin_rescan_requested", run.now, time.Time{}, true,
	)
	switch {
	case err != nil:
		run.fail(turn, "reprocessing_enqueue_failed")
		return
	case inserted:
		run.postpone(turn, "reprocessing_queued")
		run.sources.queued++
		return
	case !run.forceDerivedRebuild:
		run.postpone(turn, "reprocessing_job_already_pending")
		return
	}
	reopener, ok := run.s.Store.(store.MemoryReprocessingJobReopener)
	if !ok {
		run.skip(turn, "reprocessing_reopen_unavailable")
		return
	}
	idempotencyKey := completeTurnReprocessingIdempotencyKey(
		source.ChatSessionID,
		source.SourceRevision,
		store.MemoryAdmissionContract,
		completeTurnCriticPipelineVersion,
		memoryAdmissionIndexVersion,
	)
	reopened, err := reopener.ReopenMemoryReprocessingJob(
		run.ctx,
		idempotencyKey,
		source.ChatSessionID,
		source.SourceRevision,
		run.now,
	)
	if err != nil {
		run.fail(turn, "reprocessing_reopen_failed")
		return
	}
	if !reopened {
		run.skip(turn, "reprocessing_job_not_reopened")
		return
	}
	run.postpone(turn, "reprocessing_reopened")
	run.sources.queued++
	run.sources.reopened++
	run.s.wakeMemoryWorkers()
	if err := run.s.Store.SaveAuditLog(run.ctx, &store.AuditLog{
		ChatSessionID: run.sid,
		EventType:     "memory_reprocessing_reopened",
		TargetType:    "source_revision",
		TargetID:      0,
		Summary:       fmt.Sprintf("Reopened derived-memory rebuild for turn %d", turn),
		DetailsJSON: mustCompactJSON(map[string]any{
			"turn_index":      turn,
			"source_revision": source.SourceRevision,
			"idempotency_key": idempotencyKey,
			"raw_preserved":   true,
			"secondary_rows":  "preserved_for_operator_review",
		}),
		Source:    run.s.storeWriteSource(),
		CreatedAt: run.now,
	}); err != nil {
		run.warnings = append(run.warnings, "memory_reprocessing_reopen_audit_failed")
	}
}

// sourcesResult describes the outcome of rebuildSources.
func (run *adminRescanRun) sourcesResult() map[string]any {
	status := "ok"
	switch {
	case run.failed > 0:
		status = "partial_error"
	case run.deferred > 0:
		status = "deferred"
	}
	return map[string]any{
		"status":              status,
		"source":              run.s.storeWriteSource(),
		"chat_session_id":     run.sid,
		"dry_run":             run.req.DryRun,
		"candidate_count":     len(run.turns),
		"succeeded":           run.succeeded,
		"failed":              run.failed,
		"skipped":             run.skipped,
		"deferred":            run.deferred,
		"queued":              run.sources.queued,
		"reopened":            run.sources.reopened,
		"processed_turns":     run.processedTurns,
		"failed_turns":        run.failedTurns,
		"skipped_turns":       run.skippedTurns,
		"deferred_turns":      run.deferredTurns,
		"artifact_counts":     run.artifactCounts,
		"episode_backfill":    run.episodeBackfill,
		"world_rule_backfill": run.worldRuleBackfill,
		"hierarchy_backfill":  run.hierarchyBackfill,
		"warnings":            run.warnings,
		"llm_config_trace":    run.llmTrace,
		"note": func() string {
			if run.req.CanonicalRawReplay {
				return "canonical raw pairs were rebuilt synchronously through the shared source-fenced derivation owner"
			}
			return "rescan candidates were handed to the durable source-fenced reprocessing worker"
		}(),
	}
}

// replayTurns rebuilds the turns in a store without accepted sources.
func (run *adminRescanRun) replayTurns() error {
	run.now = time.Now().UTC()
	for _, turn := range run.turns {
		select {
		case <-run.ctx.Done():
			return run.ctx.Err()
		default:
		}
		roleMap := run.turnLogs[turn]
		userText := sanitizeCriticStorageText(roleMap["user"])
		assistantText := sanitizeCriticStorageText(roleMap["assistant"])
		if strings.TrimSpace(assistantText) == "" {
			run.fail(turn, "assistant_content_missing")
			run.report(turn, "assistant_content_missing")
			continue
		}
		if run.req.DryRun {
			run.skip(turn, "dry_run")
			run.report(turn, "dry_run")
			continue
		}
		extraction, trace, err := run.s.runCompleteTurnCriticFromCanonicalLogs(run.ctx, run.sid, turn, userText, assistantText, run.extractionCfg)
		if err != nil {
			run.fail(turn, "critic_extract_failed: "+err.Error())["trace"] = trace
			run.report(turn, "critic_extract_failed")
			continue
		}
		content := strings.TrimSpace(strings.Join([]string{userText, assistantText}, "\n"))
		saveResult := run.s.saveCriticExtractionArtifacts(run.ctx, run.sid, turn, extraction, content, run.extractionCfg.Embedder, run.now)
		if saveResult.Errors > 0 {
			run.fail(turn, "artifact_save_failed")["errors"] = saveResult.ErrorDetails
			run.warnings = append(run.warnings, saveResult.Warnings...)
			run.report(turn, "artifact_save_failed")
			continue
		}
		run.keep(turn, saveResult)
		run.report(turn, "saved")
	}
	return nil
}

// backfillAfterTurns runs the backfills over what the rebuilt turns left behind.
func (run *adminRescanRun) backfillAfterTurns() {
	backfillTargets := run.targetTurns
	if run.fullSessionBackfill {
		backfillTargets = map[int]bool{}
	} else if len(run.processedTurns) > 0 {
		backfillTargets = intsToSet(run.processedTurns)
	}
	postLogs := run.logs
	postMemories := run.memories
	postEvidence := []store.DirectEvidence(nil)
	if run.s.Store != nil {
		if listed, err := run.s.Store.ListChatLogs(run.ctx, run.sid, 0, 0); err == nil {
			postLogs = listed
		}
		if listed, err := run.s.Store.ListMemories(store.WithoutEmbeddings(run.ctx), run.sid, 0, 0); err == nil {
			postMemories = listed
		}
		if listed, err := run.s.Store.ListEvidence(run.ctx, run.sid); err == nil {
			postEvidence = listed
		}
	}
	run.runBackfills(postLogs, postMemories, postEvidence, backfillTargets)
}

// finish runs the backfills and describes the outcome.
func (run *adminRescanRun) finish() (map[string]any, error) {
	run.backfillAfterTurns()

	if run.succeeded > 0 {
		_ = run.s.Store.SaveAuditLog(run.ctx, &store.AuditLog{
			ChatSessionID: run.sid,
			EventType:     "rescan_rebuild",
			TargetType:    "session",
			TargetID:      0,
			Summary:       fmt.Sprintf("Rescan rebuilt derived artifacts for %d turns", run.succeeded),
			DetailsJSON: mustCompactJSON(map[string]any{
				"processed_turns":     run.processedTurns,
				"artifact_counts":     run.artifactCounts,
				"episode_backfill":    run.episodeBackfill,
				"world_rule_backfill": run.worldRuleBackfill,
				"hierarchy_backfill":  run.hierarchyBackfill,
				"failed":              run.failed,
				"skipped":             run.skipped,
			}),
			Source:    run.s.storeWriteSource(),
			CreatedAt: run.now,
		})
	}

	result := map[string]any{
		"status":              "ok",
		"source":              run.s.storeWriteSource(),
		"chat_session_id":     run.sid,
		"dry_run":             run.req.DryRun,
		"candidate_count":     len(run.turns),
		"succeeded":           run.succeeded,
		"failed":              run.failed,
		"skipped":             run.skipped,
		"processed_turns":     uniqueSortedNonNegativeInts(run.processedTurns),
		"failed_turns":        run.failedTurns,
		"skipped_turns":       run.skippedTurns,
		"artifact_counts":     run.artifactCounts,
		"episode_backfill":    run.episodeBackfill,
		"world_rule_backfill": run.worldRuleBackfill,
		"hierarchy_backfill":  run.hierarchyBackfill,
		"warnings":            run.warnings,
		"llm_config_trace":    run.llmTrace,
		"note":                "rescan reprocessed raw chat_logs that were missing memory and rebuilt derived artifacts through the configured Critic pipeline",
	}
	if run.progress != nil {
		run.progress(map[string]any{
			"status":              "completed",
			"stage":               "completed",
			"candidate_count":     len(run.turns),
			"processed":           len(run.processedTurns) + run.failed + run.skipped,
			"succeeded":           run.succeeded,
			"failed_count":        run.failed,
			"skipped_count":       run.skipped,
			"processed_turns":     uniqueSortedNonNegativeInts(run.processedTurns),
			"failed_turns":        run.failedTurns,
			"skipped_turns":       run.skippedTurns,
			"artifact_counts":     cloneIntMapAny(run.artifactCounts),
			"episode_backfill":    run.episodeBackfill,
			"world_rule_backfill": run.worldRuleBackfill,
			"hierarchy_backfill":  run.hierarchyBackfill,
			"progress_percent":    100,
		})
	}
	return result, nil
}
