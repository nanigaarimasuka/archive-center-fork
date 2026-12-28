package httpapi

import (
	"context"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/dto"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

// sessionNormalizeRun brings a session back in order: raw lines first, then what is derived from them, then the vectors.
type sessionNormalizeRun struct {
	// The request.
	s        *Server
	ctx      context.Context
	sid      string
	req      adminSessionNormalizeRequest
	progress adminJobProgressFunc

	// From inspect.
	entries                  []dto.ChatLogRepairEntryRequest
	before                   map[string]any
	warnings                 []string
	plan                     map[string]any
	initialReviewNeededTurns []int

	// From repairRawLines.
	repairResult      map[string]any
	reviewNeededTurns []int

	// From applyTurnEdits.
	turnEditResult map[string]any
	editedTurns    []int

	// From chooseRescanTurns.
	replayResult         map[string]any
	replayTurns          []int
	inOrder              *adminRescanInOrder
	requestedRescanTurns []int
	rescanTurns          []int

	// From rescan.
	rescanResult map[string]any

	// From rebuildSummaries.
	hierarchyEditResult    map[string]any
	hierarchyRebuildResult map[string]any
	identityRepairResult   map[string]any

	// From reindex.
	reindexResult  map[string]any
	vectorDelivery map[string]any

	// From concludeNormalize.
	after                 map[string]any
	status                string
	pendingCount          int
	pendingTurns          []int
	pendingTurnsAvailable bool
	failedCount           int
	failedTurns           []map[string]any
	completionReason      string

	// From buildNormalizeResult.
	result map[string]any
}

// inspect looks at the session before anything is changed.
func (run *sessionNormalizeRun) inspect() {
	if run.progress != nil {
		run.progress(map[string]any{
			"status":           "running",
			"stage":            "inspect_before",
			"progress_percent": 3,
			"timeout_policy":   "background_job_detached_from_http_request",
			"destructive":      false,
		})
	}

	run.ctx = withSummaryProgress(run.ctx, run.progress)
	run.entries = adminSessionNormalizeRepairEntries(run.req)
	run.before, run.warnings = run.s.adminSessionNormalizeSnapshot(run.ctx, run.sid)
	run.plan = adminSessionNormalizePlan(run.req, run.entries, run.before)
	run.initialReviewNeededTurns = run.req.reviewTurns(adminSessionNormalizeConflictTurns(run.before))
}

// repairRawLines fills in raw lines the store misses.
func (run *sessionNormalizeRun) repairRawLines() error {
	if !run.req.SkipRepair && len(run.entries) > 0 {
		if run.progress != nil {
			run.progress(map[string]any{
				"status":                "running",
				"stage":                 "raw_repair_replay",
				"repair_entry_count":    len(run.entries),
				"candidate_count":       len(run.entries),
				"processed":             0,
				"succeeded":             0,
				"failed_count":          0,
				"skipped_count":         0,
				"review_needed_turns":   run.initialReviewNeededTurns,
				"progress_percent":      8,
				"non_destructive_scope": "insert_missing_raw_roles_only",
			})
		}
		dryRun := run.req.DryRun
		repairReq := dto.ChatLogRepairReplayRequest{
			ChatSessionID: &run.sid,
			DryRun:        &dryRun,
			Entries:       run.entries,
		}
		result, err := run.s.runChatLogRepairReplayWithProgress(
			run.ctx,
			run.sid,
			repairReq,
			adminSessionNormalizeProgressAdapter(run.progress, "raw_repair_replay", 8, 10),
		)
		if err != nil {
			return err
		}
		run.repairResult = result
	} else {
		run.repairResult = map[string]any{
			"status":          "skipped",
			"chat_session_id": run.sid,
			"dry_run":         run.req.DryRun,
			"entries_count":   len(run.entries),
			"reason":          adminSessionNormalizeSkipReason(run.req.SkipRepair, len(run.entries), "no_repair_entries"),
		}
	}
	afterRepair, afterRepairWarnings := run.s.adminSessionNormalizeSnapshot(run.ctx, run.sid)
	run.warnings = append(run.warnings, afterRepairWarnings...)
	run.reviewNeededTurns = append(
		adminSessionNormalizeConflictTurns(afterRepair),
		intSliceFromAny(run.repairResult["conflict_turns"])...,
	)
	run.reviewNeededTurns = append(run.reviewNeededTurns, intSliceFromAny(run.repairResult["failed_turn_indices"])...)
	run.reviewNeededTurns = run.req.reviewTurns(uniqueSortedInts(run.reviewNeededTurns))
	return nil
}

// applyTurnEdits saves the edited turns again.
func (run *sessionNormalizeRun) applyTurnEdits() error {
	var err error
	run.turnEditResult, err = run.s.normalizeTurnEdits(run.ctx, run.sid, run.req, run.entries, intSliceFromAny(run.repairResult["conflict_turns"]), run.progress)
	if err != nil {
		return err
	}
	if run.req.RedoTurns && (run.turnEditResult["status"] != "ok" || len(adminSessionNormalizeMapItems(run.turnEditResult["skipped"])) > 0) {
		run.warnings = append(run.warnings, "turn_redo_incomplete")
	}
	run.editedTurns = intSliceFromAny(run.turnEditResult["edited_turns"])
	if len(run.editedTurns) > 0 {
		editedSet := intsToSet(run.editedTurns)
		remaining := []int{}
		for _, turn := range run.reviewNeededTurns {
			if !editedSet[turn] {
				remaining = append(remaining, turn)
			}
		}
		run.reviewNeededTurns = remaining
	}
	if len(run.reviewNeededTurns) > 0 {
		run.warnings = append(run.warnings, "raw_mismatch_or_partial_requires_review")
	}
	return nil
}

// chooseRescanTurns decides which turns the critic reads again.
func (run *sessionNormalizeRun) chooseRescanTurns() error {
	var err error
	run.replayResult, run.replayTurns, err = run.s.clearDerivedForReplay(run.ctx, run.sid, run.req)
	if err != nil {
		return err
	}
	run.inOrder = normalizeInOrder(run.req.DryRun)
	if len(run.replayTurns) > 0 {
		run.req.MaxItems = 0
	}
	run.requestedRescanTurns = uniqueSortedNonNegativeInts(append(append(append([]int{}, run.req.TurnIndices...), run.editedTurns...), run.replayTurns...))
	if run.req.turnRange().active() && !run.req.SkipRescan && len(run.requestedRescanTurns) == 0 {
		stored, err := run.s.storedTurnsInRange(run.ctx, run.sid, run.req.turnRange())
		if err != nil {
			return err
		}
		run.requestedRescanTurns = stored
	}
	run.rescanTurns = append([]int{}, run.requestedRescanTurns...)
	if len(run.reviewNeededTurns) > 0 && len(run.rescanTurns) > 0 {
		reviewSet := map[int]bool{}
		for _, turn := range run.reviewNeededTurns {
			reviewSet[turn] = true
		}
		filtered := run.rescanTurns[:0]
		for _, turn := range run.rescanTurns {
			if !reviewSet[turn] {
				filtered = append(filtered, turn)
			}
		}
		run.rescanTurns = filtered
	}
	// Replayed turns lost what was derived from them, so they are derived again
	// from the stored text even when it waits for review.
	run.rescanTurns = uniqueSortedNonNegativeInts(append(run.rescanTurns, run.replayTurns...))
	return nil
}

// rescan lets the critic read the chosen turns again and waits for the memory worker.
func (run *sessionNormalizeRun) rescan() error {
	if run.req.turnRange().active() && !run.req.SkipRescan && len(run.requestedRescanTurns) == 0 {
		run.rescanResult = map[string]any{
			"status":          "skipped",
			"chat_session_id": run.sid,
			"dry_run":         run.req.DryRun,
			"reason":          "no_stored_turns_in_range",
		}
	} else if !run.req.SkipRescan && len(run.requestedRescanTurns) > 0 && len(run.rescanTurns) == 0 {
		run.rescanResult = map[string]any{
			"status":              "skipped",
			"chat_session_id":     run.sid,
			"dry_run":             run.req.DryRun,
			"candidate_count":     0,
			"succeeded":           0,
			"failed":              0,
			"skipped":             len(run.requestedRescanTurns),
			"review_needed_turns": run.reviewNeededTurns,
			"reason":              "all_requested_turns_require_raw_review",
		}
	} else if !run.req.SkipRescan {
		meta := adminSessionNormalizeClientMeta(run.req.ClientMeta)
		rescanReq := adminRescanRequest{
			ChatSessionID:      run.sid,
			MaxItems:           run.req.MaxItems,
			TurnIndices:        run.rescanTurns,
			ClientMeta:         meta,
			DryRun:             run.req.DryRun,
			Background:         false,
			CanonicalRawReplay: true,
			SourceObservations: adminSessionNormalizeSourceObservations(run.entries),
			InOrder:            run.inOrder,
		}
		res, err := run.s.runAdminRescanWithProgress(run.ctx, run.sid, rescanReq, adminSessionNormalizeProgressAdapter(run.progress, "critic_rescan_backfill", 18, 52))
		if err != nil {
			return err
		}
		run.rescanResult = res
	} else {
		run.rescanResult = map[string]any{
			"status":          "skipped",
			"chat_session_id": run.sid,
			"dry_run":         run.req.DryRun,
			"reason":          "skip_rescan_requested",
		}
	}

	// Turns the rescan queued for memory reprocessing are rebuilt by the
	// memory worker; the repair waits for them so the vectors it then writes
	// are of the rebuilt memories.
	if !run.req.DryRun && intFromAny(run.rescanResult["deferred"], 0) > 0 {
		waited, err := run.s.waitForQueuedReprocessing(run.ctx, run.sid, run.rescanResult, adminSessionNormalizeProgressAdapter(run.progress, "reprocessing_wait", 70, 2))
		if err != nil {
			return err
		}
		run.rescanResult = waited
	}
	return nil
}

// rebuildSummaries writes the summaries over edited turns again and repairs missing character identities.
func (run *sessionNormalizeRun) rebuildSummaries() {
	run.hierarchyEditResult = run.s.regenerateHierarchyForEditedTurns(run.ctx, run.sid, turnsBefore(run.editedTurns, run.req.ReplayFromTurn), run.req.ClientMeta)
	run.hierarchyRebuildResult = map[string]any{"status": "skipped", "reason": "not_requested"}
	if run.req.RebuildHierarchy && !run.req.DryRun {
		run.hierarchyRebuildResult = run.s.rebuildFlaggedHierarchy(run.ctx, run.sid)
	}
	clearSummaryProgress(run.ctx)
	if run.progress != nil {
		run.progress(map[string]any{
			"status":           "running",
			"stage":            "character_identity_repair",
			"progress_percent": 71,
			"destructive":      false,
		})
	}
	run.identityRepairResult = map[string]any{"status": "skipped", "reason": "vector_only"}
	if !run.req.VectorOnly {
		run.identityRepairResult = run.s.repairMissingCharacterIdentities(run.ctx, run.sid, run.req.DryRun)
	}
	if intFromAny(run.identityRepairResult["failed"], 0) > 0 {
		run.warnings = append(run.warnings, "character_identity_repair_partial")
	}
}

// reindex writes the vectors and waits until they are stored.
func (run *sessionNormalizeRun) reindex() error {
	reindexDeferredReasons := run.s.adminSessionNormalizeReindexDeferral(run.ctx, run.sid, run.rescanResult)
	if !run.req.SkipReindex && len(reindexDeferredReasons) == 0 {
		reindexReq := map[string]any{
			"chat_session_id": run.sid,
			"max_items":       run.req.MaxItems,
			"batch_size":      run.req.BatchSize,
			"force":           adminSessionNormalizeForceReindex(run.req),
			"dry_run":         run.req.DryRun,
			"background":      true,
			"client_meta":     adminSessionNormalizeClientMeta(run.req.ClientMeta),
			"from_turn":       run.req.FromTurn,
			"to_turn":         run.req.ToTurn,
		}
		res, err := run.s.runAdminReindexJob(run.ctx, run.sid, reindexReq, adminSessionNormalizeProgressAdapter(run.progress, "vector_reindex", 72, 23))
		if err != nil {
			return err
		}
		run.reindexResult = res
	} else if !run.req.SkipReindex {
		run.reindexResult = map[string]any{
			"status":          "deferred",
			"chat_session_id": run.sid,
			"dry_run":         run.req.DryRun,
			"reason":          "derived_reprocessing_incomplete",
			"deferred_by":     reindexDeferredReasons,
		}
		run.warnings = append(run.warnings, "vector_reindex_deferred_until_derived_reprocessing_completes")
	} else {
		run.reindexResult = map[string]any{
			"status":          "skipped",
			"chat_session_id": run.sid,
			"dry_run":         run.req.DryRun,
			"reason":          "skip_reindex_requested",
		}
	}

	// The vectors this repair queued are written by the memory worker; the
	// repair is done when they are, not when they are queued.

	if !run.req.DryRun {
		delivery, err := run.s.waitForQueuedVectorWork(run.ctx, adminSessionNormalizeProgressAdapter(run.progress, "vector_delivery", 95, 4))
		if err != nil {
			return err
		}
		run.vectorDelivery = delivery
		if intFromAny(run.vectorDelivery["waiting"], 0) > 0 {
			run.warnings = append(run.warnings, "vector_delivery_incomplete")
		}
		if intFromAny(run.vectorDelivery["failed"], 0) > 0 {
			run.warnings = append(run.warnings, "vector_delivery_failed")
		}
	}
	return nil
}

// concludeNormalize settles the replay and sums up what is left to do.
func (run *sessionNormalizeRun) concludeNormalize() {
	run.s.settleNormalizeRescan(run.ctx, run.sid, run.rescanResult, run.replayResult, run.inOrder, run.replayTurns)
	var afterWarnings []string
	run.after, afterWarnings = run.s.adminSessionNormalizeSnapshot(run.ctx, run.sid)
	run.warnings = append(run.warnings, afterWarnings...)
	run.status = adminSessionNormalizeStatus(
		run.repairResult,
		run.rescanResult,
		run.identityRepairResult,
		run.reindexResult,
		run.warnings,
	)
	switch {
	case intFromAny(run.vectorDelivery["failed"], 0) > 0 && (run.status == "ok" || run.status == "partial_deferred"):
		run.status = "partial_error"
	case intFromAny(run.vectorDelivery["waiting"], 0) > 0 && run.status == "ok":
		run.status = "partial_deferred"
	}
	run.pendingCount = maxInt(
		intFromAny(run.rescanResult["deferred"], 0),
		intFromAny(run.rescanResult["queued"], 0),
	)
	run.pendingTurns = []int{}
	for _, item := range adminSessionNormalizeMapItems(run.rescanResult["deferred_turns"]) {
		if turn := intFromAny(item["turn_index"], 0); turn > 0 {
			run.pendingTurns = append(run.pendingTurns, turn)
		}
	}
	run.pendingTurns = uniqueSortedNonNegativeInts(run.pendingTurns)
	run.pendingTurnsAvailable = run.pendingCount == 0 || len(run.pendingTurns) == run.pendingCount
	run.failedCount = intFromAny(run.rescanResult["failed"], 0)
	run.failedTurns = adminSessionNormalizeMapItems(run.rescanResult["failed_turns"])
	run.completionReason = ""
	if run.pendingCount > 0 {
		run.completionReason = "derived_reprocessing_pending"
	} else if run.failedCount > 0 {
		run.completionReason = "derived_reprocessing_failed"
	}
}

// buildNormalizeResult describes the outcome.
func (run *sessionNormalizeRun) buildNormalizeResult() {
	run.result = map[string]any{
		"status":                    run.status,
		"contract_version":          "session-normalize.v1",
		"source":                    run.s.storeWriteSource(),
		"chat_session_id":           run.sid,
		"dry_run":                   run.req.DryRun,
		"destructive":               false,
		"rollback_attempted":        false,
		"delete_attempted":          false,
		"plan":                      run.plan,
		"counts_before":             run.before,
		"counts_after":              run.after,
		"repair_replay":             run.repairResult,
		"turn_edits":                run.turnEditResult,
		"edited_hierarchy":          run.hierarchyEditResult,
		"replay":                    run.replayResult,
		"hierarchy_rebuild":         run.hierarchyRebuildResult,
		"rescan":                    run.rescanResult,
		"character_identity_repair": run.identityRepairResult,
		"reindex":                   run.reindexResult,
		"vector_delivery":           run.vectorDelivery,
		"review_needed_turns":       run.reviewNeededTurns,
		"pending_count":             run.pendingCount,
		"pending_turns_available":   run.pendingTurnsAvailable,
		"failed_count":              run.failedCount,
		"failed_turns":              run.failedTurns,
		"completion_reason":         run.completionReason,
		"warnings":                  uniqueStrings(run.warnings),
		"generated_at":              time.Now().UTC(),
		"note":                      "session normalize repaired canonical raw logs, rebuilt derived artifacts from canonical backend state, and reported vector reindex separately without rollback or destructive trim",
	}
	run.req.addScope(run.result)
	if run.pendingTurnsAvailable {
		run.result["pending_turns"] = run.pendingTurns
	} else {
		run.result["pending_turns_unavailable_reason"] = "durable_reprocessing_result_has_aggregate_count_only"
	}
	for _, key := range []string{"retry_attempt", "retry_max_attempts", "next_retry_at", "retry_after_seconds"} {
		if value, ok := run.rescanResult[key]; ok {
			run.result[key] = value
		}
	}
}

// recordNormalize writes the outcome to the audit log and to the progress display.
func (run *sessionNormalizeRun) recordNormalize() {
	run.s.saveAuditLogBestEffort(run.ctx, &store.AuditLog{
		ChatSessionID: run.sid,
		EventType:     "session_normalize",
		TargetType:    "session",
		TargetID:      0,
		Summary:       "Session Normalize finished",
		DetailsJSON: mustCompactJSON(map[string]any{
			"status":              run.status,
			"dry_run":             run.req.DryRun,
			"destructive":         false,
			"repair_entry_count":  len(run.entries),
			"review_needed_turns": run.reviewNeededTurns,
			"pending_count":       run.pendingCount,
			"failed_count":        run.failedCount,
			"character_identity_repair": map[string]any{
				"status":             run.identityRepairResult["status"],
				"candidates":         run.identityRepairResult["candidates"],
				"created_identities": run.identityRepairResult["created_identities"],
				"created_surfaces":   run.identityRepairResult["created_surfaces"],
				"skipped":            run.identityRepairResult["skipped"],
				"failed":             run.identityRepairResult["failed"],
			},
			"plan":     run.plan,
			"warnings": uniqueStrings(run.warnings),
		}),
		Source:    run.s.storeWriteSource(),
		CreatedAt: time.Now().UTC(),
	})
	if run.progress != nil {
		finalStage := "completed"
		finalProgressStatus := "completed"
		finalProgressPercent := 100
		if run.status != "ok" {
			finalStage = run.status
		}
		switch run.status {
		case "partial_deferred":
			finalProgressStatus = "deferred"
			finalProgressPercent = 99
		case "partial_error":
			finalProgressStatus = "partial_error"
		case "failed", "blocked":
			finalProgressStatus = run.status
		}
		finalProgress := map[string]any{
			"status":                  finalProgressStatus,
			"stage":                   finalStage,
			"outcome_status":          run.status,
			"progress_percent":        finalProgressPercent,
			"review_needed_turns":     run.reviewNeededTurns,
			"pending_count":           run.pendingCount,
			"pending_turns_available": run.pendingTurnsAvailable,
			"failed_count":            run.failedCount,
			"failed_turns":            run.failedTurns,
			"reason":                  run.completionReason,
			"counts_after":            run.after,
			"warnings":                uniqueStrings(run.warnings),
		}
		if run.pendingTurnsAvailable {
			finalProgress["pending_turns"] = run.pendingTurns
		} else {
			finalProgress["pending_turns_unavailable_reason"] = "durable_reprocessing_result_has_aggregate_count_only"
		}
		for _, key := range []string{"retry_attempt", "retry_max_attempts", "next_retry_at", "retry_after_seconds"} {
			if value, ok := run.rescanResult[key]; ok {
				finalProgress[key] = value
			}
		}
		run.progress(finalProgress)
	}
}
