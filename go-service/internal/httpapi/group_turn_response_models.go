package httpapi

import (
	"fmt"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// buildProgressionLedger assembles the JS-adapter-consumable progression_ledger bundle.
func buildProgressionLedger(sid string, degraded bool, storylines []store.Storyline, worldRules []store.WorldRule, pendingThreads []store.PendingThread, episodeSums []store.EpisodeSummary, recallLimit int) map[string]any {
	recallLimit = prepareTurnRecallLimit(recallLimit)
	status := "ready"
	if degraded {
		status = "degraded"
	}
	lastTurn := progressionLedgerLatestTurn(storylines, pendingThreads, episodeSums)
	lifecycleModel := map[string]any{
		"status":         "active",
		"states":         []string{"latent", "active", "escalating", "aftermath", "resolved", "dormant"},
		"pressure_scale": map[string]any{"min": 0, "max": 3},
		"decay_rules":    map[string]any{"latent": 5, "active": 4, "escalating": 3, "aftermath": 2, "resolved": 1, "dormant": 0},
		"mode":           "deterministic_no_llm",
	}
	doNotResolveGuard := map[string]any{
		"status":                "active",
		"mode":                  "deterministic_no_llm",
		"min_turn_gap":          2,
		"protected_entry_types": []string{"unresolved_tension", "payoff"},
		"protected_sources":     []string{"storyline.ongoing_tensions", "pending_thread.promise", "pending_thread.open_question"},
		"long_horizon_tokens":   []string{"promise", "payoff", "callback", "debt", "oath", "answer", "thread", "unresolved"},
	}
	unresolvedTensions := progressionLedgerUnresolvedTensions(storylines, pendingThreads, lifecycleModel, doNotResolveGuard, lastTurn, recallLimit)
	consequences := progressionLedgerConsequences(worldRules, episodeSums, lifecycleModel, lastTurn, recallLimit)
	payoffs := progressionLedgerPayoffs(storylines, pendingThreads, lifecycleModel, doNotResolveGuard, lastTurn, recallLimit)
	sceneDeltas := progressionLedgerSceneDeltas(episodeSums, lifecycleModel, lastTurn, recallLimit)
	worldPressure := progressionLedgerWorldPressure(worldRules, pendingThreads, storylines, lastTurn, recallLimit)
	lastAdvancedTurn := any(nil)
	lastValidatedTurn := any(nil)
	if lastTurn > 0 {
		lastAdvancedTurn = lastTurn
		if status == "ready" {
			lastValidatedTurn = lastTurn
		}
	}
	return map[string]any{
		"status":                               status,
		"chat_session_id":                      sid,
		"storyline_count":                      len(storylines),
		"world_rule_count":                     len(worldRules),
		"pending_thread_count":                 len(pendingThreads),
		"episode_count":                        len(episodeSums),
		"would_write":                          false,
		"ledger_policy_version":                "lw1h.v1",
		"ledger_mode":                          "deterministic_no_llm",
		"last_advanced_turn":                   lastAdvancedTurn,
		"last_validated_turn":                  lastValidatedTurn,
		"unresolved_tensions":                  unresolvedTensions,
		"consequences":                         consequences,
		"payoffs":                              payoffs,
		"scene_deltas":                         sceneDeltas,
		"world_pressure_policy_version":        "lw1d.v1",
		"world_pressure":                       worldPressure,
		"continuity_precedence_policy_version": "lw1e.v1",
		"supporting_precedence_guard": map[string]any{
			"status":                                   "supporting_only",
			"supporting_only":                          true,
			"cannot_override_current_user_input":       true,
			"cannot_override_verified_direct_evidence": true,
			"precedence_ceiling":                       "below_current_user_input_and_verified_direct_evidence",
			"allowed_usage":                            []string{"continuity_hint", "narrative_support"},
			"disallowed_usage":                         []string{"truth_overwrite", "canonical_override"},
		},
		"compatibility_policy_version": "lw1f.v1",
		"compatibility_contract": map[string]any{
			"status":           "compatible",
			"targets":          []string{"chapter_summary", "arc_summary", "continuity_pack"},
			"shape_mode":       "additive_non_breaking",
			"consumer_safe":    true,
			"adapter_required": false,
		},
		"lifecycle_policy_version":      "lw1g.v1",
		"lifecycle_model":               lifecycleModel,
		"do_not_resolve_policy_version": "lw1h.v1",
		"do_not_resolve_guard":          doNotResolveGuard,
	}
}

func progressionLedgerLatestTurn(storylines []store.Storyline, pendingThreads []store.PendingThread, episodeSums []store.EpisodeSummary) int {
	latest := 0
	for _, sl := range storylines {
		latest = maxInt(latest, sl.LastTurn)
		latest = maxInt(latest, sl.LastEvidenceTurn)
	}
	for _, pt := range pendingThreads {
		latest = maxInt(latest, pt.LastSeenTurn)
		latest = maxInt(latest, pt.SourceTurn)
		latest = maxInt(latest, pt.CreatedTurn)
	}
	for _, ep := range episodeSums {
		latest = maxInt(latest, ep.ToTurn)
	}
	return latest
}

func progressionLedgerUnresolvedTensions(storylines []store.Storyline, pendingThreads []store.PendingThread, lifecycleModel map[string]any, guard map[string]any, lastTurn, recallLimit int) []any {
	recallLimit = prepareTurnRecallLimit(recallLimit)
	items := []any{}
	for _, sl := range storylines {
		if sl.Suppressed || strings.EqualFold(sl.Status, "resolved") {
			continue
		}
		for _, tension := range denseJSONItems(sl.OngoingTensionsJSON, recallLimit) {
			label := normalizeStoryLedgerLabel(tension)
			if label == "" {
				continue
			}
			pressure, decay := lifecycleProfileForState("active", lifecycleModel)
			entry := map[string]any{
				"entry_type":         "unresolved_tension",
				"label":              label,
				"source":             "storyline.ongoing_tensions",
				"status":             "open",
				"lifecycle_state":    "active",
				"pressure_score":     pressure,
				"decay_turns":        decay,
				"deterministic":      true,
				"source_record_id":   sl.ID,
				"source_message_ids": []any{},
				"affected_relations": []any{sl.Name},
				"affected_world":     []any{},
			}
			attachDoNotResolveFields(entry, guard, lastTurn)
			items = append(items, entry)
			if len(items) >= recallLimit {
				return items
			}
		}
	}
	for _, pt := range pendingThreads {
		if pt.Suppressed || strings.EqualFold(pt.Status, "resolved") {
			continue
		}
		label := normalizeStoryLedgerLabel(q1FirstNonEmptyString(pt.Description, pt.Title, pt.ThreadKey))
		if label == "" {
			continue
		}
		pressure, decay := lifecycleProfileForState("latent", lifecycleModel)
		entry := map[string]any{
			"entry_type":         "unresolved_tension",
			"label":              label,
			"source":             "pending_thread." + q1FirstNonEmptyString(pt.HookType, "open_question"),
			"status":             "open",
			"lifecycle_state":    "latent",
			"pressure_score":     pressure,
			"decay_turns":        decay,
			"deterministic":      true,
			"source_record_id":   pt.ID,
			"source_message_ids": []any{},
			"affected_relations": []any{q1FirstNonEmptyString(pt.Target, pt.Owner)},
			"affected_world":     []any{},
		}
		attachDoNotResolveFields(entry, guard, lastTurn)
		items = append(items, entry)
		if len(items) >= recallLimit {
			return items
		}
	}
	return items
}

func progressionLedgerConsequences(worldRules []store.WorldRule, episodeSums []store.EpisodeSummary, lifecycleModel map[string]any, lastTurn, recallLimit int) []any {
	recallLimit = prepareTurnRecallLimit(recallLimit)
	items := []any{}
	for _, wr := range worldRules {
		if wr.Suppressed {
			continue
		}
		label := normalizeStoryLedgerLabel(q1FirstNonEmptyString(wr.Key, wr.Category, wr.ScopeName))
		if label == "" {
			continue
		}
		pressure, decay := lifecycleProfileForState("escalating", lifecycleModel)
		items = append(items, map[string]any{
			"entry_type":         "consequence",
			"label":              label,
			"source":             "world_rule",
			"status":             "pending",
			"turn_hint":          maxInt(wr.SourceTurn, lastTurn),
			"lifecycle_state":    "escalating",
			"pressure_score":     pressure,
			"decay_turns":        decay,
			"deterministic":      true,
			"source_record_id":   wr.ID,
			"source_message_ids": []any{},
			"affected_relations": []any{},
			"affected_world":     []any{label},
		})
		if len(items) >= recallLimit {
			return items
		}
	}
	for _, ep := range episodeSums {
		for _, event := range denseJSONItems(ep.KeyEvents, recallLimit) {
			label := normalizeStoryLedgerLabel(event)
			if label == "" {
				continue
			}
			pressure, decay := lifecycleProfileForState("aftermath", lifecycleModel)
			items = append(items, map[string]any{
				"entry_type":         "consequence",
				"label":              label,
				"source":             "episode.key_events",
				"status":             "pending",
				"turn_hint":          ep.ToTurn,
				"lifecycle_state":    "aftermath",
				"pressure_score":     pressure,
				"decay_turns":        decay,
				"deterministic":      true,
				"source_record_id":   ep.ID,
				"source_message_ids": []any{},
				"affected_relations": []any{},
				"affected_world":     []any{},
			})
			if len(items) >= recallLimit {
				return items
			}
		}
	}
	return items
}

func progressionLedgerPayoffs(storylines []store.Storyline, pendingThreads []store.PendingThread, lifecycleModel map[string]any, guard map[string]any, lastTurn, recallLimit int) []any {
	recallLimit = prepareTurnRecallLimit(recallLimit)
	items := []any{}
	for _, pt := range pendingThreads {
		if pt.Suppressed {
			continue
		}
		label := normalizeStoryLedgerLabel(q1FirstNonEmptyString(pt.Description, pt.Title, pt.ThreadKey))
		if label == "" {
			continue
		}
		state := "pending"
		lifecycleState := "active"
		if strings.EqualFold(pt.Status, "resolved") {
			state = "completed"
			lifecycleState = "resolved"
		} else if strings.EqualFold(pt.Status, "cancelled") || strings.EqualFold(pt.Status, "invalid") || strings.EqualFold(pt.Status, "suppressed") {
			state = "invalid"
			lifecycleState = "dormant"
		}
		pressure, decay := lifecycleProfileForState(lifecycleState, lifecycleModel)
		entry := map[string]any{
			"entry_type":         "payoff",
			"label":              label,
			"source":             "pending_thread." + q1FirstNonEmptyString(pt.HookType, "promise"),
			"status":             state,
			"payoff_state":       state,
			"lifecycle_state":    lifecycleState,
			"pressure_score":     pressure,
			"decay_turns":        decay,
			"deterministic":      true,
			"source_record_id":   pt.ID,
			"source_message_ids": []any{},
			"affected_relations": []any{q1FirstNonEmptyString(pt.Target, pt.Owner)},
			"affected_world":     []any{},
		}
		attachDoNotResolveFields(entry, guard, lastTurn)
		items = append(items, entry)
		if len(items) >= recallLimit {
			return items
		}
	}
	for _, sl := range storylines {
		if sl.Suppressed || strings.EqualFold(sl.Status, "resolved") {
			continue
		}
		for _, tension := range denseJSONItems(sl.OngoingTensionsJSON, recallLimit) {
			label := normalizeStoryLedgerLabel(tension)
			if label == "" {
				continue
			}
			pressure, decay := lifecycleProfileForState("latent", lifecycleModel)
			entry := map[string]any{
				"entry_type":         "payoff",
				"label":              label,
				"source":             "storyline.ongoing_tensions",
				"status":             "pending",
				"payoff_state":       "pending",
				"lifecycle_state":    "latent",
				"pressure_score":     pressure,
				"decay_turns":        decay,
				"deterministic":      true,
				"source_record_id":   sl.ID,
				"source_message_ids": []any{},
				"affected_relations": []any{sl.Name},
				"affected_world":     []any{},
			}
			attachDoNotResolveFields(entry, guard, lastTurn)
			items = append(items, entry)
			if len(items) >= recallLimit {
				return items
			}
		}
	}
	return items
}

func progressionLedgerSceneDeltas(episodeSums []store.EpisodeSummary, lifecycleModel map[string]any, lastTurn, recallLimit int) []any {
	recallLimit = prepareTurnRecallLimit(recallLimit)
	items := []any{}
	for _, ep := range episodeSums {
		label := normalizeStoryLedgerLabel(q1FirstNonEmptyString(ep.SummaryText, fmt.Sprintf("Episode %d-%d", ep.FromTurn, ep.ToTurn)))
		if label == "" {
			continue
		}
		pressure, decay := lifecycleProfileForState("active", lifecycleModel)
		items = append(items, map[string]any{
			"entry_type":         "scene_delta",
			"label":              truncateRunes(label, 180),
			"source":             "episode_summary",
			"status":             "observed",
			"turn_hint":          maxInt(ep.ToTurn, lastTurn),
			"lifecycle_state":    "active",
			"pressure_score":     pressure,
			"decay_turns":        decay,
			"deterministic":      true,
			"source_record_id":   ep.ID,
			"source_message_ids": []any{},
			"affected_relations": []any{},
			"affected_world":     []any{},
		})
		if len(items) >= recallLimit {
			return items
		}
	}
	return items
}

func progressionLedgerWorldPressure(worldRules []store.WorldRule, pendingThreads []store.PendingThread, storylines []store.Storyline, lastTurn, recallLimit int) map[string]any {
	recallLimit = prepareTurnRecallLimit(recallLimit)
	storyPlan := map[string]any{
		"next_beats":      []string{},
		"execution_notes": []string{},
		"guardrails":      []string{},
		"current_arc":     "",
	}
	director := map[string]any{
		"world_guardrails":  []string{},
		"resolved_outcomes": []string{},
	}
	for _, wr := range worldRules {
		if len(asStringSlice(director["world_guardrails"])) >= recallLimit {
			break
		}
		if wr.Suppressed {
			continue
		}
		label := q1FirstNonEmptyString(wr.Key, wr.Category, wr.ScopeName)
		if label != "" {
			director["world_guardrails"] = append(asStringSlice(director["world_guardrails"]), label)
		}
	}
	for _, pt := range pendingThreads {
		if len(asStringSlice(storyPlan["next_beats"])) >= recallLimit {
			break
		}
		if pt.Suppressed || strings.EqualFold(pt.Status, "resolved") {
			continue
		}
		label := q1FirstNonEmptyString(pt.Description, pt.Title, pt.ThreadKey)
		if label != "" {
			storyPlan["next_beats"] = append(asStringSlice(storyPlan["next_beats"]), label)
		}
	}
	for _, sl := range storylines {
		if len(asStringSlice(storyPlan["execution_notes"])) >= recallLimit && len(asStringSlice(director["resolved_outcomes"])) >= recallLimit {
			break
		}
		if sl.Suppressed {
			continue
		}
		if strings.EqualFold(sl.Status, "resolved") {
			director["resolved_outcomes"] = append(asStringSlice(director["resolved_outcomes"]), sl.Name)
			continue
		}
		if sl.Name != "" {
			storyPlan["execution_notes"] = append(asStringSlice(storyPlan["execution_notes"]), sl.Name)
		}
	}
	return buildWorldPressure(storyPlan, director, asStringSlice(storyPlan["next_beats"]), asStringSlice(director["resolved_outcomes"]), lastTurn)
}

func progressionLedgerTracePreviewFields(ledger map[string]any) map[string]any {
	unresolved := lenAnySlice(ledger["unresolved_tensions"])
	consequences := lenAnySlice(ledger["consequences"])
	payoffs := lenAnySlice(ledger["payoffs"])
	sceneDeltas := lenAnySlice(ledger["scene_deltas"])
	worldPressure, _ := ledger["world_pressure"].(map[string]any)
	lifecycleModel, _ := ledger["lifecycle_model"].(map[string]any)
	supportingGuard, _ := ledger["supporting_precedence_guard"].(map[string]any)
	compatibility, _ := ledger["compatibility_contract"].(map[string]any)
	return map[string]any{
		"story_ledger_mode":                                     ledger["ledger_mode"],
		"story_ledger_policy_version":                           ledger["ledger_policy_version"],
		"unresolved_tensions_count":                             unresolved,
		"consequences_count":                                    consequences,
		"payoffs_count":                                         payoffs,
		"scene_deltas_count":                                    sceneDeltas,
		"payoff_pending_count":                                  countLedgerPayoffState(ledger["payoffs"], "pending"),
		"payoff_completed_count":                                countLedgerPayoffState(ledger["payoffs"], "completed"),
		"payoff_invalid_count":                                  countLedgerPayoffState(ledger["payoffs"], "invalid"),
		"world_pressure_ready":                                  worldPressure != nil,
		"world_pressure_policy_version":                         ledger["world_pressure_policy_version"],
		"world_pressure_factions_count":                         lenAnySlice(worldPressure["factions"]),
		"world_pressure_regions_count":                          lenAnySlice(worldPressure["regions"]),
		"world_pressure_offscreen_threads_count":                lenAnySlice(worldPressure["offscreen_threads"]),
		"world_pressure_public_pressure_count":                  lenAnySlice(worldPressure["public_pressure"]),
		"world_pressure_timeline_count":                         lenAnySlice(worldPressure["timeline"]),
		"continuity_precedence_policy_version":                  ledger["continuity_precedence_policy_version"],
		"supporting_precedence_guard_ready":                     supportingGuard != nil,
		"supporting_precedence_supporting_only":                 supportingGuard["supporting_only"],
		"supporting_precedence_blocks_user_input_override":      supportingGuard["cannot_override_current_user_input"],
		"supporting_precedence_blocks_direct_evidence_override": supportingGuard["cannot_override_verified_direct_evidence"],
		"compatibility_policy_version":                          ledger["compatibility_policy_version"],
		"compatibility_ready":                                   compatibility != nil,
		"compatibility_targets_count":                           lenAnySlice(compatibility["targets"]),
		"compatibility_consumer_safe":                           compatibility["consumer_safe"],
		"lifecycle_policy_version":                              ledger["lifecycle_policy_version"],
		"lifecycle_ready":                                       lifecycleModel != nil,
		"lifecycle_states_count":                                lenAnySlice(lifecycleModel["states"]),
		"lifecycle_decay_rules_count":                           lenAnyMap(lifecycleModel["decay_rules"]),
		"lifecycle_entry_count":                                 unresolved + consequences + payoffs + sceneDeltas,
		"lifecycle_latent_count":                                countLedgerLifecycleState(ledger, "latent"),
		"lifecycle_active_count":                                countLedgerLifecycleState(ledger, "active"),
		"lifecycle_escalating_count":                            countLedgerLifecycleState(ledger, "escalating"),
		"lifecycle_aftermath_count":                             countLedgerLifecycleState(ledger, "aftermath"),
		"lifecycle_resolved_count":                              countLedgerLifecycleState(ledger, "resolved"),
		"lifecycle_dormant_count":                               countLedgerLifecycleState(ledger, "dormant"),
		"do_not_resolve_policy_version":                         ledger["do_not_resolve_policy_version"],
		"do_not_resolve_guard_ready":                            ledger["do_not_resolve_guard"] != nil,
		"do_not_resolve_protected_count":                        countLedgerDoNotResolve(ledger),
		"do_not_resolve_unresolved_count":                       countLedgerDoNotResolveIn(ledger["unresolved_tensions"]),
		"do_not_resolve_payoff_pending_count":                   countLedgerDoNotResolvePendingPayoffs(ledger["payoffs"]),
	}
}

func lenAnySlice(value any) int {
	switch v := value.(type) {
	case []any:
		return len(v)
	case []string:
		return len(v)
	case []map[string]any:
		return len(v)
	default:
		return 0
	}
}

func lenAnyMap(value any) int {
	switch v := value.(type) {
	case map[string]any:
		return len(v)
	case map[string]int:
		return len(v)
	default:
		return 0
	}
}

func ledgerEntryMaps(value any) []map[string]any {
	out := []map[string]any{}
	if items, ok := value.([]any); ok {
		for _, raw := range items {
			if item, ok := raw.(map[string]any); ok {
				out = append(out, item)
			}
		}
	}
	return out
}

func countLedgerPayoffState(value any, state string) int {
	count := 0
	for _, item := range ledgerEntryMaps(value) {
		if strings.EqualFold(asString(item["payoff_state"]), state) || strings.EqualFold(asString(item["status"]), state) {
			count++
		}
	}
	return count
}

func countLedgerLifecycleState(ledger map[string]any, state string) int {
	count := 0
	for _, key := range []string{"unresolved_tensions", "consequences", "payoffs", "scene_deltas"} {
		for _, item := range ledgerEntryMaps(ledger[key]) {
			if strings.EqualFold(asString(item["lifecycle_state"]), state) {
				count++
			}
		}
	}
	return count
}

func countLedgerDoNotResolve(ledger map[string]any) int {
	return countLedgerDoNotResolveIn(ledger["unresolved_tensions"]) + countLedgerDoNotResolveIn(ledger["payoffs"])
}

func countLedgerDoNotResolveIn(value any) int {
	count := 0
	for _, item := range ledgerEntryMaps(value) {
		if item["do_not_resolve_yet"] == true {
			count++
		}
	}
	return count
}

func countLedgerDoNotResolvePendingPayoffs(value any) int {
	count := 0
	for _, item := range ledgerEntryMaps(value) {
		if item["do_not_resolve_yet"] == true && strings.EqualFold(asString(item["payoff_state"]), "pending") {
			count++
		}
	}
	return count
}
