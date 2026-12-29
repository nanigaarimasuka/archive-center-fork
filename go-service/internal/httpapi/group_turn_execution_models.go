package httpapi

import (
	"slices"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/dto"
)

// buildWritebackPlan assembles the JS-adapter-consumable writeback_plan bundle.
func buildWritebackPlan(sid string, turnIndex int, storeWriteEnabled bool, writeSource string, req dto.M4CompleteTurnRequest) map[string]any {
	preview := ""
	if req.UserInput != nil {
		preview = strings.TrimSpace(*req.UserInput)
	}
	if req.AssistantContent != nil {
		if preview != "" {
			preview += " | "
		}
		preview += strings.TrimSpace(*req.AssistantContent)
	}
	preview = truncateRunes(preview, 200)

	return map[string]any{
		"status":              "ready",
		"chat_session_id":     sid,
		"turn_index":          turnIndex,
		"store_write_enabled": storeWriteEnabled,
		"would_write":         storeWriteEnabled,
		"write_source":        writeSource,
		"targets": []string{
			"chat_logs",
			"effective_inputs",
			"memories",
			"direct_evidence",
			"kg_triples",
			"entities",
			"narrative_state",
		},
		"content_preview": preview,
		"notes":           writebackPlanNote(storeWriteEnabled, writeSource),
	}
}

// buildInputTransparency assembles the JS-adapter-consumable input_transparency bundle.
func buildInputTransparency(sid string, turnIndex int, text string, storeWriteEnabled bool, writeSource string) map[string]any {
	return map[string]any{
		"status":                "ready",
		"chat_session_id":       sid,
		"turn_index":            turnIndex,
		"effective_input_chars": len([]rune(text)),
		"preview":               truncateRunes(text, 200),
		"store_write_enabled":   storeWriteEnabled,
		"would_write":           storeWriteEnabled,
		"write_source":          writeSource,
		"notes":                 inputTransparencyNote(storeWriteEnabled, writeSource),
	}
}

func writebackPlanNote(storeWriteEnabled bool, writeSource string) string {
	if !storeWriteEnabled {
		return "R1 read-shadow writeback plan: no Store writes are enabled for this request."
	}
	return "Store write path is enabled for " + writeSource + "; this bundle reflects the targets written or attempted by the turn handler."
}

func inputTransparencyNote(storeWriteEnabled bool, writeSource string) string {
	if !storeWriteEnabled {
		return "R1 read-shadow input transparency: no Store writes are enabled for this request."
	}
	return "Store write path is enabled for " + writeSource + "; input transparency persistence was attempted by the handler."
}

// buildRepairReplayPlan assembles the JS-adapter-consumable repair_replay_plan bundle.
func buildRepairReplayPlan(sid string, req dto.ChatLogRepairReplayRequest, mutationEnabled bool, source string) map[string]any {
	entries := []map[string]any{}
	for i, e := range req.Entries {
		if i >= 3 {
			break
		}
		preview := ""
		if e.AssistantContent != nil {
			preview = truncateRunes(strings.TrimSpace(*e.AssistantContent), 120)
		}
		entries = append(entries, map[string]any{
			"index":   i,
			"preview": preview,
		})
	}
	status := "shadow_plan"
	notes := "R1 read-shadow repair-replay plan: no replay or write triggered."
	wouldReplay := false
	wouldWrite := false
	if mutationEnabled {
		status = "mutation_ready"
		notes = "Store write path is enabled; repair-replay checks missing raw chat_log roles and inserts only missing rows."
		wouldReplay = len(req.Entries) > 0
		wouldWrite = wouldReplay && !(req.DryRun != nil && *req.DryRun)
		if strings.TrimSpace(source) == "" {
			source = "store_write"
		}
	} else {
		source = "go_r1_read_shadow"
	}
	return map[string]any{
		"status":                  status,
		"source":                  source,
		"chat_session_id":         sid,
		"entries_count":           len(req.Entries),
		"dry_run":                 req.DryRun != nil && *req.DryRun,
		"would_replay":            wouldReplay,
		"would_write":             wouldWrite,
		"mutation_enabled":        mutationEnabled,
		"sync_replay_gate":        true,
		"save_update_delete_gate": true,
		"write_scope":             "chat_log_effective_input_memory_evidence_kg",
		"delete_scope":            "rollback_delete_gate_only",
		"canonical_input_source":  "sqlite_store",
		"entries_preview":         entries,
		"notes":                   notes,
	}
}

// buildRollbackPlan assembles the JS-adapter-consumable rollback_plan bundle.
func buildRollbackPlan(sid string, turnIndex int, reqSource string) map[string]any {
	return map[string]any{
		"status":                      "shadow_plan",
		"source":                      "go_r1_read_shadow",
		"chat_session_id":             sid,
		"turn_index":                  turnIndex,
		"req_source":                  reqSource,
		"would_delete":                false,
		"would_write":                 false,
		"mutation_enabled":            false,
		"reason":                      "R1 shadow mode: rollback not executed",
		"sync_replay_gate":            true,
		"save_update_delete_gate":     true,
		"stale_vector_replay_gate":    true,
		"rollback_vector_delete_gate": true,
		"rebuild_replay_gate":         false,
		"vector_doc_delete_policy":    "canonical_row_first_then_vector",
		"stale_summary_policy":        "tombstone_before_rebuild",
		"turn_delete_policy":          "tail_from_earliest_deleted_turn",
		"hierarchy_invalidation":      "delete_overlapping_episode_chapter_arc_saga_ranges",
		"step23_invalidation":         "delete_turn_scoped_support_records_from_from_turn",
		"rebuild_owner":               "chroma_shadow_orchestrator",
		"cleanup_surfaces": []string{
			"chat_logs",
			"effective_inputs",
			"memories",
			"subjective_entity_memories",
			"direct_evidence",
			"kg_triples",
			"critic_feedback",
			"character_events",
			"entities",
			"trust_states",
			"storylines",
			"world_rules",
			"character_states",
			"pending_threads",
			"active_states",
			"canonical_state_layers",
			"episode_summaries",
			"guidance_plan_states",
			"chapter_summaries",
			"arc_summaries",
			"saga_digests",
			"session_active_scopes",
			"consequence_records",
			"psychology_branches",
			"theme_offscreen_carries",
			"capture_verification_records",
		},
		"notes": "R1 read-shadow rollback plan: no deletion or write triggered.",
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func q1FirstNonEmptyString(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// uniqueSortedInts returns the positive values, each once, in order.
func uniqueSortedInts(values []int) []int {
	out := make([]int, 0, len(values))
	for _, value := range values {
		if value > 0 {
			out = append(out, value)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
