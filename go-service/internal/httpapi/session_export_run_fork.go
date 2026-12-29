package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func (s *Server) handleSessionExport(w http.ResponseWriter, r *http.Request) {
	sid := strings.TrimSpace(r.PathValue("chat_session_id"))
	if sid == "" {
		writeError(w, http.StatusBadRequest, "missing_param", "chat_session_id is required")
		return
	}
	run := &sessionExportRun{server: s, ctx: r.Context(), sid: sid}
	if err := run.readRows(); err != nil {
		writeSessionExportError(w, err)
		return
	}
	run.readSummaries()
	summary := run.summary()
	s.saveAuditLogBestEffort(run.ctx, &store.AuditLog{
		ChatSessionID: sid,
		EventType:     "export",
		TargetType:    "session",
		TargetID:      0,
		Summary:       "Session export generated",
		DetailsJSON:   mustCompactJSON(map[string]any{"export_version": "1.1", "summary": summary}),
		Source:        "session_export",
		CreatedAt:     time.Now().UTC(),
	})
	writeLargeJSON(w, http.StatusOK, run.response(summary))
}

// sessionExportRun collects what an export of a session holds.
type sessionExportRun struct {
	server *Server
	ctx    context.Context
	sid    string

	chatLogs        []store.ChatLog
	effectiveInputs []map[string]any
	memories        []store.Memory
	evidence        []store.DirectEvidence
	kgTriples       []store.KGTriple
	canonicalLayers []store.CanonicalStateLayer

	chapterSummaries, arcSummaries, sagaDigests []map[string]any
}

// readRows reads the rows an export cannot do without.
func (run *sessionExportRun) readRows() (err error) {
	st := run.server.Store
	if run.chatLogs, err = st.ListChatLogs(run.ctx, run.sid, 0, 0); err != nil {
		return err
	}
	if err = run.readEffectiveInputs(); err != nil {
		return err
	}
	if run.memories, err = st.ListMemories(run.ctx, run.sid, 0, 0); err != nil {
		return err
	}
	if run.evidence, err = st.ListEvidence(run.ctx, run.sid); err != nil {
		return err
	}
	run.kgTriples, err = st.ListKGTriples(run.ctx, run.sid)
	return err
}

// readEffectiveInputs reads what was sent to the model in each logged turn.
func (run *sessionExportRun) readEffectiveInputs() error {
	run.effectiveInputs = []map[string]any{}
	seenTurns := map[int]bool{}
	inputOfTurn := run.server.effectiveInputReader(run.ctx, run.sid)
	for _, log := range run.chatLogs {
		if log.TurnIndex <= 0 || seenTurns[log.TurnIndex] {
			continue
		}
		seenTurns[log.TurnIndex] = true
		input, err := inputOfTurn(log.TurnIndex)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if input != nil {
			run.effectiveInputs = append(run.effectiveInputs, sessionExportEffectiveInputMap(*input))
		}
	}
	return nil
}

// readSummaries reads the canonical layers and the newest chapter, arc and
// saga. An export without them is still useful.
func (run *sessionExportRun) readSummaries() {
	layers, _ := run.server.Store.ListCanonicalStateLayers(run.ctx, run.sid, "")
	run.canonicalLayers = nonNilSlice(layers)
	run.chapterSummaries, run.arcSummaries, run.sagaDigests = []map[string]any{}, []map[string]any{}, []map[string]any{}
	pack, _ := run.server.Store.GetResumePack(run.ctx, run.sid, "resume")
	if pack == nil {
		return
	}
	if pack.Chapter != nil {
		run.chapterSummaries = append(run.chapterSummaries, map[string]any{
			"id":              pack.Chapter.ID,
			"chat_session_id": run.sid,
			"from_turn":       pack.Chapter.FromTurn,
			"to_turn":         pack.Chapter.ToTurn,
			"chapter_index":   pack.Chapter.ChapterIndex,
			"chapter_title":   pack.Chapter.ChapterTitle,
			"resume_text":     pack.Chapter.ResumeText,
			"summary_text":    pack.Chapter.SummaryText,
			"source":          "resume_pack_chapter",
		})
	}
	if pack.Arc != nil {
		run.arcSummaries = append(run.arcSummaries, map[string]any{
			"id":              pack.Arc.ID,
			"chat_session_id": run.sid,
			"from_turn":       pack.Arc.FromTurn,
			"to_turn":         pack.Arc.ToTurn,
			"arc_index":       pack.Arc.ArcIndex,
			"arc_name":        pack.Arc.ArcName,
			"arc_status":      pack.Arc.ArcStatus,
			"arc_resume_text": pack.Arc.ArcResumeText,
			"core_conflict":   pack.Arc.CoreConflict,
			"source":          "resume_pack_arc",
		})
	}
	if pack.Saga != nil {
		run.sagaDigests = append(run.sagaDigests, map[string]any{
			"id":               pack.Saga.ID,
			"chat_session_id":  run.sid,
			"from_turn":        pack.Saga.FromTurn,
			"to_turn":          pack.Saga.ToTurn,
			"era_label":        pack.Saga.EraLabel,
			"resume_pack_text": pack.Saga.ResumePackText,
			"saga_summary":     pack.Saga.SagaSummary,
			"source":           "resume_pack_saga",
		})
	}
}

func (run *sessionExportRun) summary() map[string]int {
	return map[string]int{
		"chat_logs_count":                len(run.chatLogs),
		"effective_inputs_count":         len(run.effectiveInputs),
		"memories_count":                 len(run.memories),
		"direct_evidence_records_count":  len(run.evidence),
		"canonical_state_layers_count":   len(run.canonicalLayers),
		"kg_triples_count":               len(run.kgTriples),
		"chapter_summaries_count":        len(run.chapterSummaries),
		"arc_summaries_count":            len(run.arcSummaries),
		"saga_digests_count":             len(run.sagaDigests),
		"guidance_compact_records_count": 0,
	}
}

// embeddingProvenance tells which memories were embedded with the model in use.
func (run *sessionExportRun) embeddingProvenance() map[string]any {
	identity := run.server.currentEmbeddingModelIdentity()
	statusCounts, needsReembed := map[string]int{}, 0
	for _, m := range run.memories {
		status := classifyMemoryEmbeddingStatus(m, identity.Model)
		statusCounts[status]++
		if memoryEmbeddingNeedsReembed(status) == true {
			needsReembed++
		}
	}
	return map[string]any{
		"policy_version":                  "em1a.v1",
		"needs_reembed_policy_version":    "em1b.v1",
		"current_project_embedding_model": identity.Model,
		"current_embedding_model_source":  identity.Source,
		"memory_status_counts":            statusCounts,
		"needs_reembed_count":             needsReembed,
	}
}

// lineageSummary counts the rows that name where they come from.
func (run *sessionExportRun) lineageSummary() map[string]any {
	hashed, tombstoned, superseded, withTurn, withRecord := 0, 0, 0, 0, 0
	for _, e := range run.evidence {
		if strings.TrimSpace(e.SourceHash) != "" {
			hashed++
		}
		if e.Tombstoned {
			tombstoned++
		}
		if e.SupersededByID > 0 {
			superseded++
		}
	}
	for _, layer := range run.canonicalLayers {
		if layer.SourceTurn > 0 {
			withTurn++
		}
		if layer.SourceRecord > 0 {
			withRecord++
		}
	}
	return map[string]any{
		"direct_evidence_source_hash_count":         hashed,
		"direct_evidence_tombstoned_count":          tombstoned,
		"direct_evidence_superseded_count":          superseded,
		"canonical_layers_with_source_turn_count":   withTurn,
		"canonical_layers_with_source_record_count": withRecord,
	}
}

func (run *sessionExportRun) response(summary map[string]int) map[string]any {
	evidence := make([]map[string]any, 0, len(run.evidence))
	for _, item := range run.evidence {
		evidence = append(evidence, sessionExportDirectEvidenceMap(item))
	}
	guidanceSnapshot, _ := run.server.buildL3GuidanceSnapshot(run.ctx, run.sid)
	response := map[string]any{
		"status":                  "ok",
		"chat_session_id":         run.sid,
		"export_version":          "1.1",
		"exported_at":             formatUTCISOOffset(time.Now()),
		"summary":                 summary,
		"portability_contract":    sessionExportPortabilityContract(run.sid),
		"chat_logs":               run.chatLogs,
		"effective_inputs":        run.effectiveInputs,
		"memories":                run.memories,
		"direct_evidence_records": evidence,
		"canonical_state_layers":  run.canonicalLayers,
		"kg_triples":              run.kgTriples,
		"chapter_summaries":       run.chapterSummaries,
		"arc_summaries":           run.arcSummaries,
		"saga_digests":            run.sagaDigests,
		"guidance_snapshot":       guidanceSnapshot,
		"embedding_provenance":    run.embeddingProvenance(),
		"lineage_summary":         run.lineageSummary(),
	}
	if settings, found, err := run.server.storedBodyTrackingConfig(run.sid); err != nil {
		response["warnings"] = []string{"body_tracking_settings_export_failed: " + err.Error()}
	} else if found {
		response["body_tracking_settings"] = map[string]any{
			"contract_version": "body_tracking_settings.v1",
			"config":           settings,
		}
	}
	return response
}

// sessionExportPortabilityContract tells an importer what the export holds and
// what it has to build again.
func sessionExportPortabilityContract(sid string) map[string]any {
	return map[string]any{
		"package_policy_version":         "sp1a.v1",
		"rebuild_handoff_policy_version": "sp1d.v1",
		"operation_policy_version":       "sp1e.v1",
		"package_mode":                   "logical_event_package",
		"db_snapshot_policy":             "admin_full_profile_explicit_only",
		"db_snapshot_default_included":   false,
		"runtime_artifact_policy":        "exclude_cache_temp_logs_downloads_git_runtime_proofs",
		"vector_artifact_policy":         "exclude_from_default_package_rebuildable_retrieval_artifact",
		"canonical_truth_authority":      "mariadb_store",
		"vector_retrieval_lane":          "chromadb_only",
		"vector_engine_policy":           "chromadb_only",
		"manual_first":                   true,
		"auto_copy_detection":            "deferred",
		"session_origin":                 sid,
		"portable_units":                 []string{"chat_logs", "effective_inputs", "memories", "direct_evidence_records", "canonical_state_layers", "kg_triples", "chapter_summaries", "arc_summaries", "saga_digests", "guidance_snapshot"},
		"lineage_surfaces": []string{
			"direct_evidence_records.source_hash",
			"direct_evidence_records.source_turn_start",
			"direct_evidence_records.source_turn_end",
			"direct_evidence_records.turn_anchor",
			"direct_evidence_records.lineage",
			"direct_evidence_records.tombstoned",
			"direct_evidence_records.superseded_by_id",
			"canonical_state_layers.source_turn",
			"canonical_state_layers.source_record",
			"canonical_state_layers.last_verified_turn",
		},
		"rebuild_handoff": map[string]any{
			"dirty_event_type": "backfill_import",
			"rebuild_mode":     "selective",
			"start_point":      "next_prepare_turn_fetch",
			"source_rows":      []string{"chat_logs", "effective_input_logs", "direct_evidence_records", "canonical_state_layers"},
			"rebuild_targets":  []string{"direct_evidence", "canonical_state", "dense_summary", "sidecar"},
			"inherited_runtime_policy_versions": map[string]string{
				"dirty_matrix":        "or1h.v1",
				"rebuild":             "or1i.v1",
				"stale_serving_guard": "or1j.v1",
			},
		},
	}
}
