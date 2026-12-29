package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func (s *Server) handleSessionsList(w http.ResponseWriter, r *http.Request) {
	sessions, err := s.Store.ListSessions(r.Context())
	if err != nil {
		if errors.Is(err, store.ErrNotEnabled) {
			writeJSON(w, http.StatusOK, map[string]any{
				"status":   "ok",
				"sessions": []any{},
				"count":    0,
			})
			return
		}
		writeInternalError(w, err.Error())
		return
	}
	if sessions == nil {
		sessions = []store.SessionSummary{}
	}
	// Convert to JSON-friendly maps to match Python 0.8 snake_case keys
	out := make([]map[string]any, 0, len(sessions))
	for _, sess := range sessions {
		m := map[string]any{
			"chat_session_id":  sess.ChatSessionID,
			"chat_logs_count":  sess.ChatLogsCount,
			"memories_count":   sess.MemoriesCount,
			"kg_triples_count": sess.KGTriplesCount,
			"last_activity":    formatNaiveUTCTime(sess.LastActivity),
		}
		out = append(out, m)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "ok",
		"sessions": out,
		"count":    len(out),
	})
}

func writeSessionExportError(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotEnabled) {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":                  "ok",
			"chat_session_id":         "",
			"export_version":          "1.1",
			"exported_at":             formatUTCISOOffset(time.Now()),
			"summary":                 map[string]int{},
			"portability_contract":    map[string]any{},
			"chat_logs":               []any{},
			"effective_inputs":        []any{},
			"memories":                []any{},
			"direct_evidence_records": []any{},
			"canonical_state_layers":  []any{},
			"kg_triples":              []any{},
			"chapter_summaries":       []any{},
			"arc_summaries":           []any{},
			"saga_digests":            []any{},
			"guidance_snapshot":       map[string]any{},
			"embedding_provenance":    map[string]any{},
			"lineage_summary":         map[string]any{},
		})
		return
	}
	writeInternalError(w, err.Error())
}

func sessionExportEffectiveInputMap(input store.EffectiveInput) map[string]any {
	return map[string]any{
		"id":              input.ID,
		"chat_session_id": input.ChatSessionID,
		"turn_index":      input.TurnIndex,
		"effective_input": input.EffectiveInput,
		"created_at":      formatNaiveUTCTime(input.CreatedAt),
	}
}

func sessionExportDirectEvidenceMap(item store.DirectEvidence) map[string]any {
	return map[string]any{
		"id":                   item.ID,
		"chat_session_id":      item.ChatSessionID,
		"evidence_kind":        item.EvidenceKind,
		"evidence_text":        item.EvidenceText,
		"source_turn_start":    item.SourceTurnStart,
		"source_turn_end":      item.SourceTurnEnd,
		"turn_anchor":          item.TurnAnchor,
		"source_message_ids":   sessionExportJSONValue(item.SourceMessageIDsJSON, []any{}),
		"source_hash":          item.SourceHash,
		"archive_state":        item.ArchiveState,
		"capture_stage":        item.CaptureStage,
		"capture_verification": item.CaptureVerification,
		"committed_gate":       item.CommittedGate,
		"lineage":              sessionExportJSONValue(item.LineageJSON, map[string]any{}),
		"repair_needed":        item.RepairNeeded,
		"tombstoned":           item.Tombstoned,
		"superseded_by_id":     item.SupersededByID,
		"created_at":           formatNaiveUTCTime(item.CreatedAt),
	}
}

func sessionExportJSONValue(raw string, fallback any) any {
	text := strings.TrimSpace(raw)
	if text == "" {
		return fallback
	}
	var decoded any
	if err := json.Unmarshal([]byte(text), &decoded); err != nil {
		return fallback
	}
	return decoded
}

// classifyMemoryEmbeddingStatus returns the embedding lifecycle status for a memory row
// against the current project embedding model. This implements EM-1a/EM-1b provenance.
func classifyMemoryEmbeddingStatus(m store.Memory, currentModel any) string {
	cm := ""
	if s, ok := currentModel.(string); ok {
		cm = strings.TrimSpace(s)
	}
	embeddingEmpty := strings.TrimSpace(m.Embedding) == ""
	model := strings.TrimSpace(m.EmbeddingModel)
	modelEmpty := model == ""
	if cm == "" {
		return "project_model_unset"
	}
	if embeddingEmpty && modelEmpty {
		return "missing_embedding_and_model"
	}
	if embeddingEmpty {
		return "missing_embedding_vector"
	}
	if modelEmpty {
		return "missing_embedding_model"
	}
	if model != cm {
		return "model_mismatch"
	}
	return "current_model_match"
}

func memoryEmbeddingNeedsReembed(status string) any {
	switch status {
	case "missing_embedding_and_model", "missing_embedding_vector", "missing_embedding_model", "model_mismatch":
		return true
	case "current_model_match":
		return false
	default:
		return nil
	}
}

func memoryEmbeddingRetrievalFallback(status string) string {
	switch status {
	case "current_model_match":
		return "embedding_current"
	case "model_mismatch", "missing_embedding_model":
		return "hybrid_degrade"
	case "missing_embedding_vector", "missing_embedding_and_model":
		return "importance_only"
	default:
		return "store_only_project_model_unset"
	}
}

func formatUTCISOOffset(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000000+00:00")
}

// buildL3GuidanceSnapshot reads GuidancePlanState from store and normalizes
// the L-3 contract response shape. Returns the snapshot map and a bool
// indicating whether a cached state was found.
