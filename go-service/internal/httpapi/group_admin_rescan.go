package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

type adminRescanRequest struct {
	ChatSessionID      string                               `json:"chat_session_id"`
	MaxItems           int                                  `json:"max_items"`
	TurnIndices        []int                                `json:"turn_indices"`
	ClientMeta         map[string]any                       `json:"client_meta"`
	DryRun             bool                                 `json:"dry_run"`
	Background         bool                                 `json:"background"`
	CanonicalRawReplay bool                                 `json:"-"`
	SourceObservations map[int]adminRescanSourceObservation `json:"-"`
	InOrder            *adminRescanInOrder                  `json:"-"`
}

type adminRescanSourceObservation struct {
	AssistantMessageID    string
	AssistantGenerationID string
	AssistantContentHash  string
	InputMode             string
	UserInputState        string
}

func (s *Server) runAdminRescan(ctx context.Context, sid string, req adminRescanRequest) (map[string]any, error) {
	return s.runAdminRescanWithProgress(ctx, sid, req, nil)
}

func (s *Server) runAdminRescanWithProgress(ctx context.Context, sid string, req adminRescanRequest, progress adminJobProgressFunc) (map[string]any, error) {
	run := &adminRescanRun{s: s, ctx: ctx, sid: sid, req: req, progress: progress}
	if err := run.findTurns(); err != nil {
		return nil, err
	}
	run.prepareCounts()
	episodeBackfillOnly := boolFromAny(run.req.ClientMeta["episode_backfill_only"])
	if episodeBackfillOnly {
		run.runBackfills(run.logs, run.memories, nil, run.targetTurns)
		return map[string]any{
			"status":                "ok",
			"source":                run.s.storeWriteSource(),
			"chat_session_id":       run.sid,
			"dry_run":               run.req.DryRun,
			"episode_backfill_only": true,
			"candidate_count":       0,
			"succeeded":             0,
			"failed":                0,
			"skipped":               0,
			"processed_turns":       []int{},
			"failed_turns":          []map[string]any{},
			"skipped_turns":         []map[string]any{},
			"artifact_counts":       run.artifactCounts,
			"episode_backfill":      run.episodeBackfill,
			"world_rule_backfill":   run.worldRuleBackfill,
			"hierarchy_backfill":    run.hierarchyBackfill,
			"warnings":              run.warnings,
			"llm_config_trace":      run.llmTrace,
			"note":                  "rescan ran episode/world-rule backfill only and did not reprocess Critic-derived artifacts",
		}, nil
	}

	if len(run.turns) == 0 {
		run.runBackfills(run.logs, run.memories, nil, run.targetTurns)
		return map[string]any{
			"status":              "ok",
			"source":              run.s.storeWriteSource(),
			"chat_session_id":     run.sid,
			"dry_run":             run.req.DryRun,
			"candidate_count":     0,
			"succeeded":           0,
			"failed":              0,
			"skipped":             0,
			"processed_turns":     []int{},
			"failed_turns":        []map[string]any{},
			"skipped_turns":       []map[string]any{},
			"artifact_counts":     run.artifactCounts,
			"episode_backfill":    run.episodeBackfill,
			"world_rule_backfill": run.worldRuleBackfill,
			"hierarchy_backfill":  run.hierarchyBackfill,
			"llm_config_trace":    run.llmTrace,
			"note":                "rescan found no raw chat_log turns missing memory for this session/target set",
		}, nil
	}
	if result, err, done := run.rebuildSources(); done {
		return result, err
	}
	if !run.extractionCfg.Critic.hasConfig() {
		for _, turn := range run.turns {
			run.failedTurns = append(run.failedTurns, map[string]any{"turn_index": turn, "reason": "critic_config_missing"})
		}
		run.runBackfills(run.logs, run.memories, nil, run.targetTurns)
		if run.progress != nil {
			run.progress(adminRescanProgress(len(run.turns), len(run.turns), 0, len(run.turns), 0, []int{}, run.failedTurns, []map[string]any{}, run.artifactCounts, 0, "critic_config_missing"))
		}
		return map[string]any{
			"status":              "partial_error",
			"source":              run.s.storeWriteSource(),
			"chat_session_id":     run.sid,
			"dry_run":             run.req.DryRun,
			"candidate_count":     len(run.turns),
			"succeeded":           0,
			"failed":              len(run.turns),
			"skipped":             0,
			"processed_turns":     []int{},
			"failed_turns":        run.failedTurns,
			"skipped_turns":       []map[string]any{},
			"artifact_counts":     run.artifactCounts,
			"episode_backfill":    run.episodeBackfill,
			"world_rule_backfill": run.worldRuleBackfill,
			"hierarchy_backfill":  run.hierarchyBackfill,
			"llm_config_trace":    run.llmTrace,
			"note":                "rescan needs configured Critic LLM settings before derived Memory/Direct Evidence/KG/state can be regenerated",
		}, nil
	}
	if err := run.replayTurns(); err != nil {
		return nil, err
	}
	return run.finish()
}

func adminRescanCanonicalRawSourceRevision(
	sid string,
	turn int,
	userText string,
	assistantText string,
	observation adminRescanSourceObservation,
	observedAt time.Time,
) *store.MemorySourceRevision {
	sid = strings.TrimSpace(sid)
	userText = strings.TrimSpace(userText)
	assistantText = strings.TrimSpace(assistantText)
	if sid == "" || turn <= 0 || assistantText == "" {
		return nil
	}
	if observedAt.IsZero() {
		observedAt = time.Now().UTC()
	}
	content := strings.TrimSpace(strings.Join([]string{userText, assistantText}, "\n"))
	contentHash := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	userHash := ""
	if userText != "" {
		userHash = fmt.Sprintf("%x", sha256.Sum256([]byte(userText)))
	}
	assistantHash := strings.TrimSpace(observation.AssistantContentHash)
	if assistantHash == "" {
		assistantHash = fmt.Sprintf("%x", sha256.Sum256([]byte(assistantText)))
	}
	revisionSeed := strings.Join([]string{
		"canonical_raw_reprocessing.v1",
		sid,
		fmt.Sprint(turn),
		contentHash,
		observedAt.UTC().Format(time.RFC3339Nano),
	}, "\x1f")
	revisionHash := fmt.Sprintf("%x", sha256.Sum256([]byte(revisionSeed)))
	return &store.MemorySourceRevision{
		ContractVersion:              store.MemorySourceRevisionContract,
		SourceRevision:               "sar_" + revisionHash,
		ChatSessionID:                sid,
		LogicalTurnID:                "canonical_turn_" + revisionHash,
		TurnIndex:                    turn,
		SourceMessageID:              strings.TrimSpace(observation.AssistantMessageID),
		SourceGenerationID:           strings.TrimSpace(observation.AssistantGenerationID),
		BranchState:                  "not_exposed",
		UserContent:                  userText,
		AssistantContent:             assistantText,
		CombinedContentHash:          contentHash,
		UserObservedContentHash:      userHash,
		AssistantObservedContentHash: assistantHash,
		HashAlgorithm:                "sha256",
		HostObservedAtMS:             observedAt.UnixMilli(),
		LifecycleState:               "active",
		CreatedAt:                    observedAt,
		UpdatedAt:                    observedAt,
	}
}

func (s *Server) adminRescanSourceProjectionComplete(
	ctx context.Context,
	source *store.MemorySourceRevision,
) (bool, error) {
	if s == nil || s.Store == nil || source == nil || source.LifecycleState != "active" ||
		source.DerivedAdmissionState != "committed" || source.DerivedAdmissionVersion != store.MemoryAdmissionContract ||
		source.DerivedExtractorVersion != completeTurnCriticPipelineVersion || source.DerivedIndexVersion != memoryAdmissionIndexVersion ||
		strings.TrimSpace(source.DerivedResultHash) == "" || strings.TrimSpace(source.DerivedResultJSON) == "" {
		return false, nil
	}
	turnOnly := store.WithAuditTarget(ctx, "turn", int64(source.TurnIndex))
	logs, err := s.Store.ListAuditLogs(turnOnly, source.ChatSessionID, "critic_ingest_trace", 0)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return false, err
	}
	return adminRescanSourceProjectionCompleteFromAudit(source, logs), nil
}

func adminRescanSourceProjectionCompleteFromAudit(source *store.MemorySourceRevision, logs []store.AuditLog) bool {
	if source == nil ||
		source.LifecycleState != "active" ||
		source.DerivedAdmissionState != "committed" ||
		source.DerivedAdmissionVersion != store.MemoryAdmissionContract ||
		source.DerivedExtractorVersion != completeTurnCriticPipelineVersion ||
		source.DerivedIndexVersion != memoryAdmissionIndexVersion ||
		strings.TrimSpace(source.DerivedResultHash) == "" ||
		strings.TrimSpace(source.DerivedResultJSON) == "" {
		return false
	}
	recoverableCharacterDeltaName := committedResultHasCharacterDeltaNameAlias(source.DerivedResultJSON)
	for _, item := range logs {
		if item.ChatSessionID != source.ChatSessionID ||
			item.TargetType != "turn" ||
			item.TargetID != int64(source.TurnIndex) {
			continue
		}
		details := map[string]any{}
		if json.Unmarshal([]byte(strings.TrimSpace(item.DetailsJSON)), &details) != nil {
			continue
		}
		if !boolFromAny(details["pipeline_complete"]) ||
			strings.TrimSpace(stringFromMap(details, "source_revision")) != source.SourceRevision ||
			strings.TrimSpace(stringFromMap(details, "derivation_version")) != store.MemoryAdmissionContract ||
			strings.TrimSpace(stringFromMap(details, "extractor_version")) != completeTurnCriticPipelineVersion ||
			strings.TrimSpace(stringFromMap(details, "index_version")) != memoryAdmissionIndexVersion {
			continue
		}
		for _, rawReason := range sliceFromAny(details["skip_reasons"]) {
			reason := mapFromAny(rawReason)
			if recoverableCharacterDeltaName &&
				stringFromMap(reason, "surface") == "character_deltas" &&
				stringFromMap(reason, "reason") == "missing_name" {
				return false
			}
		}
		return true
	}
	return false
}

func committedResultHasCharacterDeltaNameAlias(rawJSON string) bool {
	var extraction map[string]any
	if json.Unmarshal([]byte(strings.TrimSpace(rawJSON)), &extraction) != nil {
		return false
	}
	for _, raw := range sliceFromAny(extraction["character_deltas"]) {
		item := mapFromAny(raw)
		if stringFromMap(item, "name") == "" && strings.TrimSpace(extractionFirstNonEmpty(
			stringFromMap(item, "character_name"),
			stringFromMap(item, "character"),
		)) != "" {
			return true
		}
	}
	return false
}

func addAdminRescanArtifactCounts(counts map[string]int, result artifactSaveResult) {
	counts["memories"] += result.Memories
	counts["evidence"] += result.Evidence
	counts["kg_triples"] += result.KGTriples
	counts["subjective_entity_memories"] += result.SubjectiveEntityMemories
	counts["character_events"] += result.CharacterEvents
	counts["storylines"] += result.Storylines
	counts["world_rules"] += result.WorldRules
	counts["character_states"] += result.CharacterStates
	counts["pending_threads"] += result.PendingThreads
	counts["active_states"] += result.ActiveStates
	counts["entities"] += result.Entities
	counts["trust_states"] += result.TrustStates
	counts["vectors_upserted"] += result.VectorsUpserted
}

func adminRescanProgress(processed, total, succeeded, failed, skipped int, processedTurns []int, failedTurns, skippedTurns []map[string]any, artifactCounts map[string]int, lastTurn int, lastReason string) map[string]any {
	return map[string]any{
		"status":           "running",
		"stage":            "critic_artifact_rebuild",
		"candidate_count":  total,
		"processed":        processed,
		"succeeded":        succeeded,
		"failed_count":     failed,
		"skipped_count":    skipped,
		"processed_turns":  uniqueSortedNonNegativeInts(processedTurns),
		"failed_turns":     append([]map[string]any{}, failedTurns...),
		"skipped_turns":    append([]map[string]any{}, skippedTurns...),
		"artifact_counts":  cloneIntMapAny(artifactCounts),
		"last_processed":   lastTurn,
		"last_reason":      nilIfEmpty(lastReason),
		"progress_percent": adminJobProgressPercent(processed, total),
	}
}

func cloneIntMapAny(in map[string]int) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func skippedEpisodeBackfillResult(dryRun bool, interval int, force bool, reason string) map[string]any {
	return map[string]any{
		"status":    "skipped",
		"dry_run":   dryRun,
		"interval":  interval,
		"candidate": 0,
		"generated": 0,
		"existing":  0,
		"skipped":   0,
		"force":     force,
		"reason":    reason,
	}
}

func skippedWorldRuleBackfillResult(dryRun bool, reason string) map[string]any {
	return map[string]any{
		"status":    "skipped",
		"dry_run":   dryRun,
		"candidate": 0,
		"generated": 0,
		"existing":  0,
		"skipped":   0,
		"reason":    reason,
	}
}

func skippedHierarchyBackfillResult(dryRun bool, reason string) map[string]any {
	return map[string]any{
		"status":  "skipped",
		"dry_run": dryRun,
		"reason":  reason,
		"chapter": hierarchyLayerBackfillResult(dryRun, reason),
		"arc":     hierarchyLayerBackfillResult(dryRun, reason),
		"saga":    hierarchyLayerBackfillResult(dryRun, reason),
	}
}

func hierarchyLayerBackfillResult(dryRun bool, reason string) map[string]any {
	return map[string]any{
		"status":    "skipped",
		"dry_run":   dryRun,
		"candidate": 0,
		"generated": 0,
		"existing":  0,
		"skipped":   0,
		"failed":    0,
		"blocked":   []map[string]any{},
		"reason":    reason,
	}
}

func (s *Server) backfillHierarchySummaries(ctx context.Context, sid string, logs []store.ChatLog, targetTurns map[int]bool, meta map[string]any, dryRun bool) map[string]any {
	result := skippedHierarchyBackfillResult(dryRun, "not_run")
	result["status"] = "ok"
	result["reason"] = nil
	if s == nil || s.Store == nil {
		result["status"] = "skipped"
		result["reason"] = "store_unavailable"
		return result
	}
	minTurn, maxTurn := chatLogTurnBounds(sid, logs)
	if minTurn <= 0 || maxTurn <= 0 {
		result["status"] = "skipped"
		result["reason"] = "no_chat_logs"
		return result
	}
	chapterInterval := normalizedHierarchyChildCount(intFromAny(meta["chapter_interval_episodes"], 0))
	arcInterval := normalizedHierarchyChildCount(intFromAny(meta["arc_interval_chapters"], 0))
	sagaInterval := normalizedHierarchyChildCount(intFromAny(meta["saga_interval_arcs"], 0))
	force := boolFromAny(meta["force_hierarchy_backfill"]) || boolFromAny(meta["force_chapter_backfill"]) || boolFromAny(meta["force_arc_backfill"]) || boolFromAny(meta["force_saga_backfill"])

	var chapterResult map[string]any
	if hierarchyBackfillLayerEnabled(meta, "chapter_auto_enabled", true) {
		var err error
		chapterResult, err = s.backfillChapterSummaries(ctx, sid, minTurn, maxTurn, chapterInterval, targetTurns, dryRun, force)
		if err != nil {
			result["status"] = "partial_error"
			result["error"] = err.Error()
		}
	} else {
		chapterResult = hierarchyLayerBackfillResult(dryRun, "chapter_auto_disabled")
		chapterResult["interval_episodes"] = chapterInterval
	}
	result["chapter"] = chapterResult

	var arcResult map[string]any
	if hierarchyBackfillLayerEnabled(meta, "arc_auto_enabled", true) {
		var err error
		arcResult, err = s.backfillArcSummaries(ctx, sid, minTurn, maxTurn, arcInterval, targetTurns, dryRun, force)
		if err != nil && result["status"] != "partial_error" {
			result["status"] = "partial_error"
			result["error"] = err.Error()
		}
	} else {
		arcResult = hierarchyLayerBackfillResult(dryRun, "arc_auto_disabled")
		arcResult["interval_chapters"] = arcInterval
	}
	result["arc"] = arcResult

	var sagaResult map[string]any
	if hierarchyBackfillLayerEnabled(meta, "saga_auto_enabled", true) {
		var err error
		sagaResult, err = s.backfillSagaDigests(ctx, sid, minTurn, maxTurn, sagaInterval, targetTurns, dryRun, force)
		if err != nil && result["status"] != "partial_error" {
			result["status"] = "partial_error"
			result["error"] = err.Error()
		}
	} else {
		sagaResult = hierarchyLayerBackfillResult(dryRun, "saga_auto_disabled")
		sagaResult["interval_arcs"] = sagaInterval
	}
	result["saga"] = sagaResult
	result["chapter_interval_episodes"] = chapterInterval
	result["arc_interval_chapters"] = arcInterval
	result["saga_interval_arcs"] = sagaInterval
	result["range"] = map[string]any{"from_turn": minTurn, "to_turn": maxTurn}
	result["policy"] = "step23_closed_range_hierarchy_backfill"
	return result
}

func hierarchyBackfillLayerEnabled(meta map[string]any, key string, fallback bool) bool {
	if meta == nil {
		return fallback
	}
	if _, ok := meta[key]; !ok {
		return fallback
	}
	return boolFromAny(meta[key])
}

func (s *Server) backfillChapterSummaries(ctx context.Context, sid string, minTurn, maxTurn, interval int, targetTurns map[int]bool, dryRun, force bool) (map[string]any, error) {
	layer := hierarchyLayerBackfillResult(dryRun, "")
	layer["interval_episodes"] = interval
	if interval <= 0 {
		layer["status"] = "skipped"
		layer["reason"] = "chapter_interval_episodes_not_configured"
		return layer, nil
	}
	chapterStore, ok := s.Store.(store.ChapterSummaryStore)
	if !ok {
		layer["status"] = "skipped"
		layer["reason"] = "chapter_store_not_available"
		return layer, nil
	}
	episodes, err := s.Store.ListEpisodeSummaries(ctx, sid, 0, 0, 0)
	if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrNotEnabled) {
		return layer, err
	}
	sort.SliceStable(episodes, func(i, j int) bool {
		if episodes[i].FromTurn == episodes[j].FromTurn {
			return episodes[i].ToTurn < episodes[j].ToTurn
		}
		return episodes[i].FromTurn < episodes[j].FromTurn
	})
	closed := make([]store.EpisodeSummary, 0, len(episodes))
	seen := map[string]bool{}
	for _, episode := range episodes {
		if episode.FromTurn < minTurn || episode.ToTurn > maxTurn || episode.FromTurn <= 0 || episode.ToTurn < episode.FromTurn {
			continue
		}
		key := fmt.Sprintf("%d:%d", episode.FromTurn, episode.ToTurn)
		if seen[key] {
			continue
		}
		seen[key] = true
		closed = append(closed, episode)
	}
	groupStart := 0
	for ; groupStart+interval <= len(closed); groupStart += interval {
		group := closed[groupStart : groupStart+interval]
		fromTurn := group[0].FromTurn
		toTurn := group[len(group)-1].ToTurn
		if len(targetTurns) > 0 && !turnRangeContainsTargetTurn(fromTurn, toTurn, targetTurns) {
			layer["skipped"] = intFromAny(layer["skipped"], 0) + 1
			continue
		}
		if !episodeCoverageComplete(group, fromTurn, toTurn) {
			addHierarchyBlocked(layer, fromTurn, toTurn, "blocked_missing_episode")
			continue
		}
		layer["candidate"] = intFromAny(layer["candidate"], 0) + 1
		exists, err := chapterSummaryExists(ctx, chapterStore, sid, fromTurn, toTurn)
		if err != nil {
			return layer, err
		}
		if exists {
			layer["existing"] = intFromAny(layer["existing"], 0) + 1
			continue
		}
		if dryRun {
			continue
		}
		chapter, trace, genErr := s.buildChapterSummaryForRange(ctx, sid, fromTurn, toTurn, groupStart/interval+1, group)
		if genErr != nil {
			addHierarchyFailed(layer, fromTurn, toTurn, genErr, trace)
			continue
		}
		if err := chapterStore.SaveChapterSummary(ctx, &chapter); err != nil {
			return layer, err
		}
		layer["generated"] = intFromAny(layer["generated"], 0) + 1
	}
	if groupStart < len(closed) {
		addHierarchyBlocked(layer, closed[groupStart].FromTurn, closed[len(closed)-1].ToTurn, "open_tail_episode_count")
		annotateHierarchyWaiting(layer, len(closed)-groupStart, interval)
	}
	layer["status"] = "ok"
	layer["reason"] = nil
	return layer, nil
}

func (s *Server) backfillArcSummaries(ctx context.Context, sid string, minTurn, maxTurn, interval int, targetTurns map[int]bool, dryRun, force bool) (map[string]any, error) {
	layer := hierarchyLayerBackfillResult(dryRun, "")
	layer["interval_chapters"] = interval
	if interval <= 0 {
		layer["status"] = "skipped"
		layer["reason"] = "arc_interval_chapters_not_configured"
		return layer, nil
	}
	arcStore, ok := s.Store.(store.ArcSummaryStore)
	if !ok {
		layer["status"] = "skipped"
		layer["reason"] = "arc_store_not_available"
		return layer, nil
	}
	chapterStore, ok := s.Store.(store.ChapterSummaryStore)
	if !ok {
		layer["status"] = "skipped"
		layer["reason"] = "chapter_store_not_available"
		return layer, nil
	}
	chapters, err := chapterStore.SearchChapterSummaries(ctx, sid, "", 0, 0, 0)
	if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrNotEnabled) {
		return layer, err
	}
	sort.SliceStable(chapters, func(i, j int) bool {
		if chapters[i].FromTurn == chapters[j].FromTurn {
			return chapters[i].ToTurn < chapters[j].ToTurn
		}
		return chapters[i].FromTurn < chapters[j].FromTurn
	})
	closed := make([]store.ChapterSummary, 0, len(chapters))
	seen := map[string]bool{}
	for _, chapter := range chapters {
		if chapter.FromTurn < minTurn || chapter.ToTurn > maxTurn || chapter.FromTurn <= 0 || chapter.ToTurn < chapter.FromTurn {
			continue
		}
		key := fmt.Sprintf("%d:%d", chapter.FromTurn, chapter.ToTurn)
		if seen[key] {
			continue
		}
		seen[key] = true
		closed = append(closed, chapter)
	}
	groupStart := 0
	for ; groupStart+interval <= len(closed); groupStart += interval {
		group := closed[groupStart : groupStart+interval]
		fromTurn := group[0].FromTurn
		toTurn := group[len(group)-1].ToTurn
		if len(targetTurns) > 0 && !turnRangeContainsTargetTurn(fromTurn, toTurn, targetTurns) {
			layer["skipped"] = intFromAny(layer["skipped"], 0) + 1
			continue
		}
		if !chapterCoverageComplete(group, fromTurn, toTurn) {
			addHierarchyBlocked(layer, fromTurn, toTurn, "blocked_missing_chapter")
			continue
		}
		layer["candidate"] = intFromAny(layer["candidate"], 0) + 1
		exists, err := arcSummaryExists(ctx, arcStore, sid, fromTurn, toTurn)
		if err != nil {
			return layer, err
		}
		if exists {
			layer["existing"] = intFromAny(layer["existing"], 0) + 1
			continue
		}
		if dryRun {
			continue
		}
		arc, trace, genErr := s.buildArcSummaryForRange(ctx, sid, fromTurn, toTurn, groupStart/interval+1, group)
		if genErr != nil {
			addHierarchyFailed(layer, fromTurn, toTurn, genErr, trace)
			continue
		}
		if err := arcStore.SaveArcSummary(ctx, sid, &arc); err != nil {
			return layer, err
		}
		layer["generated"] = intFromAny(layer["generated"], 0) + 1
	}
	if groupStart < len(closed) {
		addHierarchyBlocked(layer, closed[groupStart].FromTurn, closed[len(closed)-1].ToTurn, "open_tail_chapter_count")
		annotateHierarchyWaiting(layer, len(closed)-groupStart, interval)
	}
	layer["status"] = "ok"
	layer["reason"] = nil
	return layer, nil
}

func (s *Server) backfillSagaDigests(ctx context.Context, sid string, minTurn, maxTurn, interval int, targetTurns map[int]bool, dryRun, force bool) (map[string]any, error) {
	layer := hierarchyLayerBackfillResult(dryRun, "")
	layer["interval_arcs"] = interval
	if interval <= 0 {
		layer["status"] = "skipped"
		layer["reason"] = "saga_interval_arcs_not_configured"
		return layer, nil
	}
	sagaStore, ok := s.Store.(store.SagaDigestStore)
	if !ok {
		layer["status"] = "skipped"
		layer["reason"] = "saga_store_not_available"
		return layer, nil
	}
	arcStore, ok := s.Store.(store.ArcSummaryStore)
	if !ok {
		layer["status"] = "skipped"
		layer["reason"] = "arc_store_not_available"
		return layer, nil
	}
	arcs, err := arcStore.SearchArcSummaries(ctx, sid, "", 0, 0, 0)
	if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrNotEnabled) {
		return layer, err
	}
	sort.SliceStable(arcs, func(i, j int) bool {
		if arcs[i].FromTurn == arcs[j].FromTurn {
			return arcs[i].ToTurn < arcs[j].ToTurn
		}
		return arcs[i].FromTurn < arcs[j].FromTurn
	})
	closed := make([]store.ArcSummary, 0, len(arcs))
	seen := map[string]bool{}
	for _, arc := range arcs {
		if arc.FromTurn < minTurn || arc.ToTurn > maxTurn || arc.FromTurn <= 0 || arc.ToTurn < arc.FromTurn {
			continue
		}
		key := fmt.Sprintf("%d:%d", arc.FromTurn, arc.ToTurn)
		if seen[key] {
			continue
		}
		seen[key] = true
		closed = append(closed, arc)
	}
	groupStart := 0
	for ; groupStart+interval <= len(closed); groupStart += interval {
		group := closed[groupStart : groupStart+interval]
		fromTurn := group[0].FromTurn
		toTurn := group[len(group)-1].ToTurn
		if len(targetTurns) > 0 && !turnRangeContainsTargetTurn(fromTurn, toTurn, targetTurns) {
			layer["skipped"] = intFromAny(layer["skipped"], 0) + 1
			continue
		}
		if !arcCoverageComplete(group, fromTurn, toTurn) {
			addHierarchyBlocked(layer, fromTurn, toTurn, "blocked_missing_arc")
			continue
		}
		layer["candidate"] = intFromAny(layer["candidate"], 0) + 1
		exists, err := sagaDigestExists(ctx, sagaStore, sid, fromTurn, toTurn)
		if err != nil {
			return layer, err
		}
		if exists {
			layer["existing"] = intFromAny(layer["existing"], 0) + 1
			continue
		}
		if dryRun {
			continue
		}
		saga, trace, genErr := s.buildSagaDigestForRange(ctx, sid, fromTurn, toTurn, group)
		if genErr != nil {
			addHierarchyFailed(layer, fromTurn, toTurn, genErr, trace)
			continue
		}
		if err := sagaStore.SaveSagaDigest(ctx, sid, &saga); err != nil {
			return layer, err
		}
		layer["generated"] = intFromAny(layer["generated"], 0) + 1
	}
	if groupStart < len(closed) {
		addHierarchyBlocked(layer, closed[groupStart].FromTurn, closed[len(closed)-1].ToTurn, "open_tail_arc_count")
		annotateHierarchyWaiting(layer, len(closed)-groupStart, interval)
	}
	layer["status"] = "ok"
	layer["reason"] = nil
	return layer, nil
}

func normalizedHierarchyChildCount(value int) int {
	if value <= 0 {
		return 0
	}
	return value
}

func chatLogTurnBounds(sid string, logs []store.ChatLog) (int, int) {
	minTurn, maxTurn := 0, 0
	for _, log := range logs {
		if log.ChatSessionID != sid || log.TurnIndex <= 0 {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(log.Role))
		if role != "user" && role != "assistant" {
			continue
		}
		if strings.TrimSpace(log.Content) == "" {
			continue
		}
		if minTurn == 0 || log.TurnIndex < minTurn {
			minTurn = log.TurnIndex
		}
		if log.TurnIndex > maxTurn {
			maxTurn = log.TurnIndex
		}
	}
	return minTurn, maxTurn
}

func addHierarchyBlocked(layer map[string]any, fromTurn, toTurn int, reason string) {
	layer["skipped"] = intFromAny(layer["skipped"], 0) + 1
	blocked := []map[string]any{}
	if raw, ok := layer["blocked"].([]map[string]any); ok {
		blocked = append(blocked, raw...)
	}
	blocked = append(blocked, map[string]any{"from_turn": fromTurn, "to_turn": toTurn, "reason": reason})
	layer["blocked"] = blocked
}

func chapterSummaryExists(ctx context.Context, chapterStore store.ChapterSummaryStore, sid string, fromTurn, toTurn int) (bool, error) {
	items, err := chapterStore.SearchChapterSummaries(ctx, sid, "", fromTurn, toTurn, 50)
	if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrNotEnabled) {
		return false, err
	}
	for _, item := range items {
		if item.FromTurn == fromTurn && item.ToTurn == toTurn {
			return true, nil
		}
	}
	return false, nil
}

func arcSummaryExists(ctx context.Context, arcStore store.ArcSummaryStore, sid string, fromTurn, toTurn int) (bool, error) {
	items, err := arcStore.SearchArcSummaries(ctx, sid, "", fromTurn, toTurn, 50)
	if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrNotEnabled) {
		return false, err
	}
	for _, item := range items {
		if item.FromTurn == fromTurn && item.ToTurn == toTurn {
			return true, nil
		}
	}
	return false, nil
}

func sagaDigestExists(ctx context.Context, sagaStore store.SagaDigestStore, sid string, fromTurn, toTurn int) (bool, error) {
	items, err := sagaStore.SearchSagaDigests(ctx, sid, "", fromTurn, toTurn, 50)
	if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrNotEnabled) {
		return false, err
	}
	for _, item := range items {
		if item.FromTurn == fromTurn && item.ToTurn == toTurn {
			return true, nil
		}
	}
	return false, nil
}

func episodeCoverageComplete(items []store.EpisodeSummary, fromTurn, toTurn int) bool {
	ranges := make([]turnRange, 0, len(items))
	for _, item := range items {
		ranges = append(ranges, turnRange{fromTurn: item.FromTurn, toTurn: item.ToTurn})
	}
	return turnRangesCover(ranges, fromTurn, toTurn)
}

func chapterCoverageComplete(items []store.ChapterSummary, fromTurn, toTurn int) bool {
	ranges := make([]turnRange, 0, len(items))
	for _, item := range items {
		ranges = append(ranges, turnRange{fromTurn: item.FromTurn, toTurn: item.ToTurn})
	}
	return turnRangesCover(ranges, fromTurn, toTurn)
}

func arcCoverageComplete(items []store.ArcSummary, fromTurn, toTurn int) bool {
	ranges := make([]turnRange, 0, len(items))
	for _, item := range items {
		ranges = append(ranges, turnRange{fromTurn: item.FromTurn, toTurn: item.ToTurn})
	}
	return turnRangesCover(ranges, fromTurn, toTurn)
}

type turnRange struct {
	fromTurn int
	toTurn   int
}

func turnRangesCover(ranges []turnRange, fromTurn, toTurn int) bool {
	if fromTurn <= 0 || toTurn < fromTurn {
		return false
	}
	sort.Slice(ranges, func(i, j int) bool {
		if ranges[i].fromTurn == ranges[j].fromTurn {
			return ranges[i].toTurn < ranges[j].toTurn
		}
		return ranges[i].fromTurn < ranges[j].fromTurn
	})
	next := fromTurn
	for _, item := range ranges {
		if item.fromTurn <= 0 || item.toTurn < item.fromTurn {
			continue
		}
		if item.toTurn < next {
			continue
		}
		if item.fromTurn > next {
			return false
		}
		next = item.toTurn + 1
		if next > toTurn {
			return true
		}
	}
	return next > toTurn
}

func intsToSet(items []int) map[int]bool {
	out := map[int]bool{}
	for _, item := range items {
		if item >= 0 {
			out[item] = true
		}
	}
	return out
}

func uniqueSortedNonNegativeInts(values []int) []int {
	seen := map[int]bool{}
	out := []int{}
	for _, value := range values {
		if value < 0 || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	sort.Ints(out)
	return out
}

func (s *Server) backfillEpisodeSummariesFromChatLogs(ctx context.Context, sid string, logs []store.ChatLog, memories []store.Memory, evidence []store.DirectEvidence, interval int, dryRun bool, targetTurns map[int]bool, force bool) map[string]any {
	result := map[string]any{
		"status":    "skipped",
		"dry_run":   dryRun,
		"interval":  interval,
		"candidate": 0,
		"generated": 0,
		"existing":  0,
		"skipped":   0,
		"force":     force,
	}
	if s == nil || s.Store == nil {
		result["reason"] = "store_unavailable"
		return result
	}
	episodeStore, ok := s.Store.(store.EpisodeSummaryStore)
	if !ok {
		result["reason"] = "episode_store_not_available"
		return result
	}
	if interval <= 0 {
		interval = normalizedEpisodeInterval(0)
	}
	if memories == nil {
		if listed, err := s.Store.ListMemories(store.WithoutEmbeddings(ctx), sid, 0, 0); err == nil {
			memories = listed
		}
	}
	if evidence == nil {
		if listed, err := s.Store.ListEvidence(ctx, sid); err == nil {
			evidence = listed
		}
	}
	minTurn, maxTurn := 0, 0
	for _, log := range logs {
		if log.ChatSessionID != sid || log.TurnIndex <= 0 {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(log.Role))
		if role != "user" && role != "assistant" {
			continue
		}
		if minTurn == 0 || log.TurnIndex < minTurn {
			minTurn = log.TurnIndex
		}
		if log.TurnIndex > maxTurn {
			maxTurn = log.TurnIndex
		}
	}
	if minTurn <= 0 || maxTurn <= 0 {
		result["reason"] = "no_chat_logs"
		return result
	}
	if minTurn > 1 {
		minTurn = ((minTurn-1)/interval)*interval + 1
	}
	candidates := 0
	generated := 0
	blocked := []map[string]any{}
	existingCount := 0
	skipped := 0
	partialSkipped := 0
	// The episodes there are, listed once: this run makes each range only once.
	existing, existingErr := s.Store.ListEpisodeSummaries(ctx, sid, 0, 0, 0)
	for fromTurn := minTurn; fromTurn <= maxTurn; fromTurn += interval {
		fullToTurn := fromTurn + interval - 1
		if fullToTurn > maxTurn {
			partialSkipped++
			skipped++
			continue
		}
		toTurn := fullToTurn
		if len(targetTurns) > 0 && !turnRangeContainsTargetTurn(fromTurn, toTurn, targetTurns) {
			skipped++
			continue
		}
		chatLogs := filterChatLogsForTurnRange(logs, fromTurn, toTurn, 24)
		rangeMemories := filterMemoriesForTurnRange(memories, sid, fromTurn, toTurn)
		rangeEvidence := filterEvidenceForTurnRange(evidence, sid, fromTurn, toTurn)
		if len(chatLogs) == 0 && len(rangeMemories) == 0 && len(rangeEvidence) == 0 {
			skipped++
			continue
		}
		candidates++
		if missing := episodeMissingMemoryTurns(sid, fromTurn, toTurn, logs, memories); len(missing) > 0 {
			// Leave any existing episode in place; a new one is built once
			// every turn of the range has its memory.
			blocked = append(blocked, map[string]any{
				"from_turn": fromTurn, "to_turn": toTurn,
				"reason": "blocked_missing_memory", "missing_memory_turns": missing,
			})
			skipped++
			continue
		}
		if err := existingErr; err == nil {
			foundExact := false
			for _, item := range existing {
				if item.FromTurn == fromTurn && item.ToTurn == toTurn {
					foundExact = true
					break
				}
			}
			if foundExact {
				if !force {
					existingCount++
					continue
				}
				if !dryRun {
					if deleter, ok := s.Store.(episodeSummaryRangeDeleter); ok {
						if _, err := deleter.DeleteEpisodeSummariesInRange(ctx, sid, fromTurn, toTurn); err != nil {
							result["status"] = "partial_error"
							result["error"] = err.Error()
							return result
						}
					} else {
						existingCount++
						continue
					}
				}
			}
		} else if !errors.Is(err, store.ErrNotEnabled) && !errors.Is(err, store.ErrNotFound) {
			result["status"] = "partial_error"
			result["error"] = err.Error()
			return result
		}
		if dryRun {
			continue
		}
		episode, _ := buildEpisodeSummaryForRangeWithArtifacts(sid, fromTurn, toTurn, chatLogs, rangeMemories, rangeEvidence)
		if err := episodeStore.SaveEpisodeSummary(ctx, &episode); err != nil {
			result["status"] = "partial_error"
			result["error"] = err.Error()
			return result
		}
		generated++
	}
	result["status"] = "ok"
	result["candidate"] = candidates
	result["generated"] = generated
	result["existing"] = existingCount
	result["skipped"] = skipped
	result["partial_skipped"] = partialSkipped
	result["blocked"] = blocked
	return result
}

func turnRangeContainsTargetTurn(fromTurn, toTurn int, targetTurns map[int]bool) bool {
	if len(targetTurns) == 0 {
		return true
	}
	for turn := range targetTurns {
		if turn >= fromTurn && turn <= toTurn {
			return true
		}
	}
	return false
}

func filterMemoriesForTurnRange(items []store.Memory, sid string, fromTurn, toTurn int) []store.Memory {
	out := []store.Memory{}
	for _, item := range items {
		if item.ChatSessionID != sid || item.TurnIndex <= 0 {
			continue
		}
		if fromTurn > 0 && item.TurnIndex < fromTurn {
			continue
		}
		if toTurn > 0 && item.TurnIndex > toTurn {
			continue
		}
		out = append(out, item)
	}
	return out
}

func filterEvidenceForTurnRange(items []store.DirectEvidence, sid string, fromTurn, toTurn int) []store.DirectEvidence {
	out := []store.DirectEvidence{}
	for _, item := range items {
		if item.ChatSessionID != sid {
			continue
		}
		start := item.SourceTurnStart
		end := item.SourceTurnEnd
		if start <= 0 {
			start = item.TurnAnchor
		}
		if end <= 0 {
			end = start
		}
		if start <= 0 {
			continue
		}
		if toTurn > 0 && start > toTurn {
			continue
		}
		if fromTurn > 0 && end < fromTurn {
			continue
		}
		out = append(out, item)
	}
	return out
}
