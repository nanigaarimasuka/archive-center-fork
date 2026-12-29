package httpapi

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// adminReindexRun is one reindex of a session on its way through the steps of
// runAdminReindexJob. It holds what one step leaves for the later ones.
type adminReindexRun struct {
	// The request.
	s        *Server
	ctx      context.Context
	sid      string
	req      map[string]any
	progress adminJobProgressFunc

	// From readRequest.
	maxItems                      int
	batchSize                     int
	force                         bool
	dryRun                        bool
	background                    bool
	turns                         normalizeTurnRange
	meta                          map[string]any
	cfg                           completeTurnExtractionConfig
	staleDeleteOperationsRejected int64

	// From readRows.
	memories      []store.Memory
	allMemories   []store.Memory
	evidence      []store.DirectEvidence
	worldRules    []store.WorldRule
	allEvidence   []store.DirectEvidence
	allWorldRules []store.WorldRule

	// From checkIndex.
	checkCtx     context.Context
	preIntegrity map[string]any

	// From findGaps.
	gaps                 *adminVectorGaps
	vectorGapsError      string
	orphanVectorsDeleted int
	vectorGapPreview     map[string]any

	// From findSources.
	publicMemories             []store.Memory
	derivedEvidenceCandidates  int
	derivedWorldRuleCandidates int
	canonicalCandidates        []adminCanonicalMemoryReplayCandidate
	invalidSourceTurns         []int64
	sourceErrors               []string
	canonicalOwnerUnavailable  bool
	canonicalSourcesFound      bool

	// From countCandidates.
	totalCandidates int

	// From replayMemories.
	processed                 int
	upserted                  int
	canonicalReplaysCompleted int
	vectorReplaysQueued       int
	skipped                   int
	errorsOut                 []string
	failedTurns               []int64
	failedIDs                 []int64
	skippedIDs                []int64
	contextMemoryEmbeddings   map[string]string
	contextMemoryErr          error

	// From embedWorldRules.
	artifactResult adminReindexDerivedArtifactResult
}

// readRequest takes the options out of the request and drops outdated deletions.
func (run *adminReindexRun) readRequest() error {
	run.maxItems = intFromAny(run.req["max_items"], 0)
	if run.maxItems < 0 {
		run.maxItems = 0
	}
	run.batchSize = intFromAny(run.req["batch_size"], 0)
	if run.batchSize < 0 {
		run.batchSize = 0
	}
	run.force = completeTurnBoolFromAny(run.req["force"])
	run.dryRun = completeTurnBoolFromAny(run.req["dry_run"])
	run.background = completeTurnBoolFromAny(run.req["background"])
	run.turns = normalizeTurnRange{From: intFromAny(run.req["from_turn"], 0), To: intFromAny(run.req["to_turn"], 0)}
	run.meta = mapFromAny(run.req["client_meta"])
	run.cfg = run.s.completeTurnExtractionConfig(run.meta)
	run.staleDeleteOperationsRejected = int64(0)
	if !run.dryRun {
		if maintenance, ok := run.s.Store.(store.MemoryVectorOutboxMaintenanceStore); ok {
			rejected, cleanupErr := maintenance.CoalesceInactiveMemoryVectorDeleteOperations(run.ctx, run.sid, time.Now().UTC())
			if cleanupErr != nil && !errors.Is(cleanupErr, store.ErrNotEnabled) {
				return cleanupErr
			}
			run.staleDeleteOperationsRejected = rejected
		}
	}
	return nil
}

// readRows reads the rows the vectors belong to.
func (run *adminReindexRun) readRows() error {
	var err error
	run.memories, err = run.s.Store.ListMemories(run.ctx, run.sid, 0, 0)
	if err != nil {
		return err
	}
	run.allMemories = append([]store.Memory(nil), run.memories...)
	run.evidence, err = run.s.Store.ListEvidence(run.ctx, run.sid)
	if err != nil {
		if errors.Is(err, store.ErrNotEnabled) {
			run.evidence = nil
		} else {
			return err
		}
	}
	run.worldRules, err = run.s.Store.ListWorldRules(run.ctx, run.sid)
	if err != nil {
		if errors.Is(err, store.ErrNotEnabled) {
			run.worldRules = nil
		} else {
			return err
		}
	}
	run.allEvidence = append([]store.DirectEvidence(nil), run.evidence...)
	run.allWorldRules = append([]store.WorldRule(nil), run.worldRules...)
	return nil
}

// checkIndex compares the vectors with the rows and stops when nothing is missing.
func (run *adminReindexRun) checkIndex() (map[string]any, error, bool) {
	// The checks before anything is changed share one listing of the vectors.
	run.checkCtx = withVectorCheckRows(withVectorListing(run.ctx, run.sid), run.sid, run.memories, run.evidence, run.worldRules)
	run.preIntegrity = run.s.adminReindexIntegrityReport(run.checkCtx, run.sid, run.allMemories, run.allEvidence, run.allWorldRules, strings.TrimSpace(run.cfg.Embedder.Model))
	if !run.dryRun && !run.force && len(replayTurns(run.ctx)) == 0 && boolFromAny(run.preIntegrity["vector_index_current"]) {
		result := map[string]any{
			"status":                 "ok",
			"source":                 run.s.storeWriteSource(),
			"chat_session_id":        run.sid,
			"mutation_enabled":       true,
			"reindex_executed":       false,
			"reason":                 "vector_index_already_current",
			"dry_run":                false,
			"force":                  false,
			"batch_size":             run.batchSize,
			"max_items":              run.maxItems,
			"candidates":             0,
			"processed":              0,
			"upserted":               0,
			"skipped":                0,
			"embedding_config_trace": adminEmbeddingConfigTrace(run.meta, run.cfg),
			"integrity_report":       run.preIntegrity,
			"pre_reindex_integrity":  run.preIntegrity,
			"post_reindex_integrity": run.preIntegrity,
			"errors":                 []string{},
			"background":             run.background,
			"note":                   "reindex skipped because the canonical vector candidate count and stored ChromaDB documents are already current",
		}
		result["duplicate_deletes_rejected"] = run.staleDeleteOperationsRejected
		if run.progress != nil {
			run.progress(map[string]any{
				"status":           "completed",
				"stage":            "already_current",
				"reason":           "vector_index_already_current",
				"candidate_count":  0,
				"processed":        0,
				"upserted":         0,
				"skipped_count":    0,
				"failed_count":     0,
				"integrity_report": run.preIntegrity,
				"progress_percent": 100,
			})
		}
		return result, nil, true
	}
	return nil, nil, false
}

// findGaps finds the vectors that are missing or left over.
func (run *adminReindexRun) findGaps() error {
	// Unless forced, a session whose vectors differ only by some missing or
	// leftover documents is repaired in place: rows without a vector are
	// embedded, vectors without a row are removed, and the rest is untouched.
	// A memory row without an embedding is a gap of its own turn. A changed
	// embedding model still embeds everything.

	reembedReasons, _ := run.preIntegrity["reembed_reasons"].([]string)
	if !run.dryRun && !run.force && !reembedNeedsWholeSession(reembedReasons) {
		if found, gapErr := run.s.adminVectorGaps(run.checkCtx, run.sid); gapErr == nil {
			run.gaps = &found
			for _, turn := range replayTurns(run.ctx) {
				run.gaps.MissingTurns[turn] = true
			}
		} else {
			run.vectorGapsError = gapErr.Error()
		}
	}
	if run.gaps != nil && len(run.gaps.OrphanIDs) > 0 {
		if deleter, ok := run.s.Vector.(vector.DocumentDeleter); ok {
			if err := deleter.DeleteDocuments(run.ctx, run.gaps.OrphanIDs); err != nil {
				return err
			}
			run.orphanVectorsDeleted = len(run.gaps.OrphanIDs)
		}
	}
	if run.gaps != nil {
		run.allWorldRules = run.gaps.onlyGapWorldRules(run.allWorldRules)
	}
	run.allWorldRules = run.turns.keepWorldRules(run.allWorldRules)
	// A dry run lists what a repair would touch, without changing anything.
	run.vectorGapPreview = map[string]any(nil)
	if run.dryRun {
		if found, gapErr := run.s.adminVectorGaps(run.checkCtx, run.sid); gapErr == nil {
			run.vectorGapPreview = found.preview()
		} else {
			run.vectorGapsError = gapErr.Error()
		}
	} else if run.gaps != nil {
		run.vectorGapPreview = run.gaps.preview()
	}
	return nil
}

// findSources finds the accepted sources to replay and the rows that have none.
func (run *adminReindexRun) findSources() error {
	run.publicMemories = make([]store.Memory, 0, len(run.memories))
	for _, mem := range run.memories {
		if memoryHasDocumentText(run.checkCtx, mem) {
			run.publicMemories = append(run.publicMemories, mem)
		}
	}
	run.derivedEvidenceCandidates, run.derivedWorldRuleCandidates = adminReindexDerivedArtifactCandidateCounts(run.maxItems, run.allEvidence, run.allWorldRules)
	run.canonicalCandidates = []adminCanonicalMemoryReplayCandidate{}
	run.invalidSourceTurns = []int64{}
	run.sourceErrors = []string{}
	if !run.dryRun {
		var err error
		candidateCtx := run.ctx
		if run.gaps != nil {
			// Every turn is checked but only the gaps are replayed; those are
			// read in full below.
			candidateCtx = store.WithRowOutline(run.ctx)
		}
		run.canonicalCandidates, run.invalidSourceTurns, run.sourceErrors, err =
			run.s.adminCanonicalMemoryReplayCandidates(candidateCtx, run.sid, run.maxItems, run.turns)
		if errors.Is(err, store.ErrNotEnabled) {
			run.canonicalOwnerUnavailable = true
			if len(run.allMemories) > 0 || len(run.allEvidence) > 0 {
				run.invalidSourceTurns = append(run.invalidSourceTurns, 0)
				run.sourceErrors = append(run.sourceErrors, "canonical source revision/admission owner is unavailable")
			}
		} else if err != nil {
			return err
		}
		// When the unbounded inventory contains both canonical sources and
		// legacy/manual artifacts, do not let the valid sources hide rows that
		// have no source revision owner. Those rows are never sent directly to
		// Chroma; report their turn explicitly for repair instead.
		if len(run.canonicalCandidates) > 0 {
			coveredTurns := make(map[int64]struct{}, len(run.canonicalCandidates))
			for _, candidate := range run.canonicalCandidates {
				coveredTurns[int64(candidate.Source.TurnIndex)] = struct{}{}
			}
			reportedTurns := make(map[int64]struct{}, len(run.invalidSourceTurns))
			for _, turn := range run.invalidSourceTurns {
				reportedTurns[turn] = struct{}{}
			}
			markUnmatched := func(turn int64, artifact string, id int64) {
				if !run.turns.holds(int(turn)) {
					return
				}
				if _, ok := coveredTurns[turn]; ok {
					return
				}
				run.sourceErrors = append(run.sourceErrors, fmt.Sprintf(
					"%s:%d has no active committed source revision", artifact, id,
				))
				if _, reported := reportedTurns[turn]; !reported {
					reportedTurns[turn] = struct{}{}
					run.invalidSourceTurns = append(run.invalidSourceTurns, turn)
				}
			}
			for _, memory := range run.allMemories {
				if _, covered := coveredTurns[int64(memory.TurnIndex)]; run.maxItems > 0 && !covered {
					continue
				}
				markUnmatched(int64(memory.TurnIndex), "memory", memory.ID)
			}
			for _, item := range run.allEvidence {
				turn := item.TurnAnchor
				if turn == 0 {
					turn = item.SourceTurnEnd
				}
				if turn == 0 {
					turn = item.SourceTurnStart
				}
				if _, covered := coveredTurns[int64(turn)]; run.maxItems > 0 && !covered {
					continue
				}
				captureStage := strings.TrimSpace(item.CaptureStage)
				if !run.turns.holds(turn) {
					continue
				}
				if captureStage != "" && captureStage != "critic_extract" {
					run.sourceErrors = append(run.sourceErrors, fmt.Sprintf(
						"evidence:%d has unsupported capture_stage %q for canonical admission replay",
						item.ID, captureStage,
					))
					if _, reported := reportedTurns[int64(turn)]; !reported {
						reportedTurns[int64(turn)] = struct{}{}
						run.invalidSourceTurns = append(run.invalidSourceTurns, int64(turn))
					}
					continue
				}
				markUnmatched(int64(turn), "evidence", item.ID)
			}
		}
	}
	// Finding none to replay is a problem only when the session has none at
	// all, not when its gaps or the asked turns leave none.
	run.canonicalSourcesFound = len(run.canonicalCandidates) > 0 || run.turns.active()
	if run.gaps != nil {
		run.canonicalCandidates = run.gaps.onlyGapCandidates(run.canonicalCandidates)
		var failedReads []int64
		var readErrors []string
		run.canonicalCandidates, failedReads, readErrors = run.s.withFullSources(run.ctx, run.sid, run.canonicalCandidates)
		run.invalidSourceTurns = append(run.invalidSourceTurns, failedReads...)
		run.sourceErrors = append(run.sourceErrors, readErrors...)
	}
	return nil
}

// checkEmbedding stops when vectors are needed but no embedding model is set.
func (run *adminReindexRun) checkEmbedding() (map[string]any, error, bool) {
	canonicalReplayNeedsEmbedding := false
	for _, candidate := range run.canonicalCandidates {
		if candidate.RequiresEmbedding {
			canonicalReplayNeedsEmbedding = true
			break
		}
	}
	preflightEvidenceCandidates := run.derivedEvidenceCandidates
	preflightMemories := run.publicMemories
	if !run.dryRun {
		// Evidence mutation is part of canonical admission replay. It is never
		// embedded again through the legacy derived-artifact loop. Once canonical
		// replay owns memory/evidence, its public projections also own the embedding
		// decision: legacy rows must not hide an invalid source or block a private
		// delete replay.
		preflightEvidenceCandidates = 0
		if !run.canonicalOwnerUnavailable {
			preflightMemories = nil
		}
	}
	if block := adminReindexEmbeddingPreflightBlock(
		run.sid, run.cfg, run.meta, run.force, run.dryRun, run.maxItems, run.batchSize, preflightMemories,
		len(run.canonicalCandidates), canonicalReplayNeedsEmbedding,
		preflightEvidenceCandidates, run.derivedWorldRuleCandidates, run.preIntegrity,
	); block != nil {
		if run.progress != nil {
			run.progress(block)
		}
		return block, nil, true
	}
	return nil, nil, false
}

// countCandidates counts the work and reports the start.
func (run *adminReindexRun) countCandidates() {
	run.totalCandidates = len(run.canonicalCandidates) + len(run.invalidSourceTurns) + run.derivedWorldRuleCandidates
	if run.dryRun {
		run.totalCandidates = len(run.publicMemories) + run.derivedEvidenceCandidates + run.derivedWorldRuleCandidates
	} else if !run.canonicalSourcesFound && len(run.invalidSourceTurns) == 0 &&
		(len(run.allMemories) > 0 || len(run.allEvidence) > 0) {
		run.invalidSourceTurns = append(run.invalidSourceTurns, 0)
		run.sourceErrors = append(run.sourceErrors, "canonical source revision is missing for memory/evidence reindex")
		run.totalCandidates++
	}
	if run.progress != nil {
		run.progress(map[string]any{
			"status":                 "running",
			"stage":                  "canonical_memory_replay",
			"tier":                   "memory_evidence_precise",
			"candidate_count":        run.totalCandidates,
			"memory_candidates":      len(run.canonicalCandidates),
			"evidence_candidates":    run.derivedEvidenceCandidates,
			"world_rule_candidates":  run.derivedWorldRuleCandidates,
			"processed":              0,
			"upserted":               0,
			"skipped_count":          0,
			"failed_count":           0,
			"progress_percent":       0,
			"foreground_timeout":     false,
			"timeout_policy":         "background_job_detached_from_http_request",
			"integrity_report":       run.preIntegrity,
			"llm_config_trace":       completeTurnLLMConfigTrace(run.cfg),
			"embedding_config_trace": adminEmbeddingConfigTrace(run.meta, run.cfg),
		})
	}
}

// replayMemories saves the sources' memories and evidence again, which queues
// their vectors.
func (run *adminReindexRun) replayMemories() {
	run.processed = len(run.invalidSourceTurns)
	run.skipped = len(run.invalidSourceTurns)
	run.errorsOut = append([]string{}, run.sourceErrors...)
	run.failedTurns = append([]int64{}, run.invalidSourceTurns...)
	run.failedIDs = []int64{}
	run.skippedIDs = []int64{}
	run.contextMemoryEmbeddings = map[string]string(nil)
	run.contextMemoryErr = error(nil)
	if !run.dryRun && run.cfg.Embedder.hasConfig() && usesVoyageContextualizedEmbedding(run.cfg.Embedder) {
		derivedNeedsEmbedding := run.s.Vector != nil && strings.TrimSpace(run.s.Cfg.ChromaEndpoint) != ""
		// Canonical admission constructs its own public-only contextual chunks.
		// World rules remain an independent tier and are embedded without replaying
		// raw user/assistant chat logs into the administrator's Voyage request.
		items := adminReindexContextualizedEmbeddingItems(nil, nil, run.allWorldRules, run.maxItems, run.cfg.Embedder, run.force, derivedNeedsEmbedding)
		if contextualizedEmbeddingItemsNeedEmbedding(items) {
			run.contextMemoryEmbeddings, _, run.contextMemoryErr = callContextualizedEmbeddingItems(run.ctx, run.cfg.Embedder, nil, items)
		}
	}
	if !run.dryRun {
		replayCtx := run.ctx
		if lister, ok := run.s.Vector.(vector.DocumentLister); ok && !run.force && len(run.canonicalCandidates) > 0 {
			if docs, err := listSessionVectors(run.checkCtx, lister, run.sid); err == nil {
				replayCtx = run.s.withStoredVectors(run.ctx, run.sid, run.cfg.Embedder, docs, run.allMemories)
			}
		}
		replayProcessed, replayCompleted, replayVectorQueued, replaySkipped, replayFailed, replayErrors :=
			run.s.replayAdminCanonicalMemories(
				replayCtx, run.cfg, run.canonicalCandidates,
				run.s.Vector != nil && strings.TrimSpace(run.s.Cfg.ChromaEndpoint) != "",
				run.progress, run.totalCandidates,
			)
		run.processed += replayProcessed
		run.canonicalReplaysCompleted += replayCompleted
		run.vectorReplaysQueued += replayVectorQueued
		run.skipped += replaySkipped
		run.failedTurns = append(run.failedTurns, replayFailed...)
		run.errorsOut = append(run.errorsOut, replayErrors...)
	}
}

// embedWorldRules embeds the world rules, which have no source to replay.
func (run *adminReindexRun) embedWorldRules() (map[string]any, error, bool) {
	artifactProgress := adminReindexDerivedArtifactProgress{
		Progress:      run.progress,
		BaseProcessed: run.processed,
		BaseUpserted:  run.upserted,
		BaseSkipped:   run.skipped,
		Total:         run.totalCandidates,
		FailedIDs:     append([]int64{}, run.failedIDs...),
		SkippedIDs:    append([]int64{}, run.skippedIDs...),
		Errors:        append([]string{}, run.errorsOut...),
	}
	derivedEvidence := []store.DirectEvidence(nil)
	if run.dryRun {
		derivedEvidence = run.allEvidence
	}
	run.artifactResult = run.s.adminReindexDerivedArtifacts(run.ctx, run.sid, run.cfg, run.dryRun, run.maxItems, derivedEvidence, run.allWorldRules, run.contextMemoryEmbeddings, run.contextMemoryErr, artifactProgress)
	if !run.dryRun {
		run.processed += run.artifactResult.Processed
		run.upserted += run.artifactResult.Upserted
		run.skipped += run.artifactResult.Skipped
		run.errorsOut = append(run.errorsOut, run.artifactResult.Errors...)
		if run.artifactResult.BlockedReason != "" {
			blocked := adminReindexCollectionMismatchResult(run.sid, run.cfg, run.meta, run.dryRun, run.force, run.maxItems, run.batchSize, run.totalCandidates, run.processed, run.upserted, run.skipped, run.failedIDs, run.skippedIDs, run.errorsOut, run.preIntegrity, run.artifactResult, run.artifactResult.BlockedTier, run.artifactResult.BlockedRowID)
			if run.progress != nil {
				run.progress(blocked)
			}
			return blocked, nil, true
		}
	}
	return nil, nil, false
}

// finish checks the vectors again, notes the run and describes the outcome.
func (run *adminReindexRun) finish() (map[string]any, error) {
	processedBatches := 0
	if run.processed > 0 {
		processedBatches = 1
		if run.batchSize > 0 {
			processedBatches = (run.processed + run.batchSize - 1) / run.batchSize
		}
	}
	qualityStatus := "not_run"
	if run.dryRun {
		qualityStatus = "dry_run"
	} else if run.vectorReplaysQueued > 0 {
		qualityStatus = "pending_outbox_readback"
	} else if run.upserted > 0 {
		qualityStatus = "requires_before_after_report"
	}
	integrityReport := run.preIntegrity
	var postIntegrity map[string]any
	// With vectors still queued the check would be premature; none is reported.
	if !run.dryRun && run.vectorReplaysQueued == 0 {
		if refreshedMemories, err := run.s.Store.ListMemories(run.ctx, run.sid, 0, 0); err == nil {
			run.allMemories = refreshedMemories
		}
		if refreshedEvidence, err := run.s.Store.ListEvidence(run.ctx, run.sid); err == nil {
			run.allEvidence = refreshedEvidence
		}
		if refreshedWorldRules, err := run.s.Store.ListWorldRules(run.ctx, run.sid); err == nil {
			run.allWorldRules = refreshedWorldRules
		}
		postIntegrity = run.s.adminReindexIntegrityReport(withVectorListing(run.ctx, run.sid), run.sid, run.allMemories, run.allEvidence, run.allWorldRules, strings.TrimSpace(run.cfg.Embedder.Model))
		integrityReport = postIntegrity
	}
	postIntegrityStatus := "observed"
	if run.dryRun {
		postIntegrityStatus = "dry_run"
	} else if run.vectorReplaysQueued > 0 {
		postIntegrityStatus = "pending_outbox_readback"
	}
	now := time.Now().UTC()
	auditWritten := run.s.saveAuditLogBestEffort(run.ctx, &store.AuditLog{
		ChatSessionID: run.sid,
		EventType:     "admin_reindex",
		TargetType:    adminAuditTargetType(run.sid),
		TargetID:      0,
		Summary:       "Admin reindex requested",
		DetailsJSON: mustCompactJSON(map[string]any{
			"background":                  run.background,
			"request_keys":                adminAuditRequestKeys(run.req),
			"dry_run":                     run.dryRun,
			"force":                       run.force,
			"batch_size":                  run.batchSize,
			"max_items":                   run.maxItems,
			"candidates":                  run.totalCandidates,
			"processed":                   run.processed,
			"processed_batches":           processedBatches,
			"upserted":                    run.upserted,
			"canonical_replays_completed": run.canonicalReplaysCompleted,
			"vector_replays_queued":       run.vectorReplaysQueued,
			"duplicate_deletes_rejected":  run.staleDeleteOperationsRejected,
			"skipped":                     run.skipped,
			"embedding_model":             strings.TrimSpace(run.cfg.Embedder.Model),
			"embedding_provider":          strings.TrimSpace(run.cfg.Embedder.Provider),
			"embedding_configured":        run.cfg.Embedder.hasConfig(),
			"embedding_missing_fields":    run.cfg.Embedder.missingFields(),
			"embedding_config_trace":      adminEmbeddingConfigTrace(run.meta, run.cfg),
			"failed_ids":                  run.failedIDs,
			"failed_turns":                run.failedTurns,
			"skipped_ids":                 run.skippedIDs,
			"derived_artifact_reindex":    run.artifactResult.Summary(),
			"errors":                      run.errorsOut,
			"integrity_report":            integrityReport,
			"pre_reindex_integrity":       run.preIntegrity,
			"post_reindex_integrity":      postIntegrity,
			"quality_verification": map[string]any{
				"status":               qualityStatus,
				"required_for_cutover": true,
			},
		}),
		Source:    run.s.storeWriteSource(),
		CreatedAt: now,
	})
	result := map[string]any{
		"status":                      "ok",
		"source":                      run.s.storeWriteSource(),
		"chat_session_id":             run.sid,
		"mutation_enabled":            true,
		"reindex_executed":            !run.dryRun && (run.canonicalReplaysCompleted > 0 || run.upserted > 0),
		"dry_run":                     run.dryRun,
		"force":                       run.force,
		"batch_size":                  run.batchSize,
		"max_items":                   run.maxItems,
		"candidates":                  run.totalCandidates,
		"processed":                   run.processed,
		"processed_batches":           processedBatches,
		"upserted":                    run.upserted,
		"canonical_replays_completed": run.canonicalReplaysCompleted,
		"vector_replays_queued":       run.vectorReplaysQueued,
		"duplicate_deletes_rejected":  run.staleDeleteOperationsRejected,
		"vector_gap_repair":           run.gaps != nil,
		"orphan_vectors_deleted":      run.orphanVectorsDeleted,
		"vector_gaps":                 run.vectorGapPreview,
		"vector_gaps_error":           run.vectorGapsError,
		"vector_delivery_pending":     run.vectorReplaysQueued > 0,
		"post_integrity_status":       postIntegrityStatus,
		"skipped":                     run.skipped,
		"embedding_model":             strings.TrimSpace(run.cfg.Embedder.Model),
		"embedding_provider":          strings.TrimSpace(run.cfg.Embedder.Provider),
		"embedding_configured":        run.cfg.Embedder.hasConfig(),
		"embedding_missing_fields":    run.cfg.Embedder.missingFields(),
		"embedding_config_trace":      adminEmbeddingConfigTrace(run.meta, run.cfg),
		"failed_ids":                  run.failedIDs,
		"failed_turns":                run.failedTurns,
		"skipped_ids":                 run.skippedIDs,
		"derived_artifact_reindex":    run.artifactResult.Summary(),
		"errors":                      run.errorsOut,
		"integrity_report":            integrityReport,
		"pre_reindex_integrity":       run.preIntegrity,
		"post_reindex_integrity":      postIntegrity,
		"quality_verification": map[string]any{
			"status":                qualityStatus,
			"required_for_cutover":  true,
			"before_after_required": true,
			"report_scope":          "search quality before/after reindex",
		},
		"audit_written": auditWritten,
		"changed_at":    now,
		"background":    run.background,
		"note":          "reindex replayed canonical committed memory admissions through the durable vector outbox and retained world-rule maintenance",
	}
	if run.progress != nil {
		run.progress(map[string]any{
			"status":           "completed",
			"candidate_count":  run.totalCandidates,
			"processed":        run.processed,
			"upserted":         run.upserted,
			"skipped_count":    run.skipped,
			"failed_count":     len(run.failedIDs) + len(run.failedTurns),
			"failed_ids":       run.failedIDs,
			"failed_turns":     run.failedTurns,
			"skipped_ids":      run.skippedIDs,
			"errors":           run.errorsOut,
			"integrity_report": integrityReport,
			"progress_percent": 100,
		})
	}
	return result, nil
}
