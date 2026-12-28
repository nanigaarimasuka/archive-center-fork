package httpapi

import (
	"fmt"
	"strings"
)

func normalizeStoryLedgerLabel(raw any) string {
	text := strings.TrimSpace(fmt.Sprintf("%v", raw))
	return text
}

func lifecycleProfileForState(state string, lifecycleModel map[string]any) (int, int) {
	pressureMap := map[string]int{"latent": 1, "active": 2, "escalating": 3, "aftermath": 1, "resolved": 0, "dormant": 0}
	pressure := pressureMap[state]
	if pressure == 0 && state != "resolved" && state != "dormant" {
		pressure = 1
	}
	decayRules, _ := lifecycleModel["decay_rules"].(map[string]any)
	decay := 2
	if dr, ok := decayRules[state]; ok {
		if di, ok := dr.(int); ok {
			decay = di
		}
	}
	return pressure, decay
}

func buildWorldPressure(storyPlanData map[string]any, directorData map[string]any, pendingBeats []string, consumedBeats []string, lastTurn int) map[string]any {
	buckets := map[string][]map[string]any{
		"factions":          {},
		"regions":           {},
		"offscreen_threads": {},
		"public_pressure":   {},
	}
	appendBucket := func(bucket string, label string, source string, pressureState string) {
		if label == "" {
			return
		}
		for _, item := range buckets[bucket] {
			if item["label"] == label {
				return
			}
		}
		buckets[bucket] = append(buckets[bucket], map[string]any{
			"label":          label,
			"source":         source,
			"pressure_state": pressureState,
			"deterministic":  true,
		})
	}
	for _, raw := range asStringSlice(directorData["world_guardrails"]) {
		label := normalizeStoryLedgerLabel(raw)
		appendBucket(classifyWorldPressureBucket(label), label, "director.world_guardrails", "active")
	}
	for _, raw := range asStringSlice(storyPlanData["execution_notes"]) {
		label := normalizeStoryLedgerLabel(raw)
		appendBucket(classifyWorldPressureBucket(label), label, "story_plan.execution_notes", "escalating")
	}
	for _, beat := range pendingBeats {
		label := normalizeStoryLedgerLabel(beat)
		appendBucket("offscreen_threads", label, "story_plan.next_beats", "latent")
	}
	for _, beat := range consumedBeats {
		label := normalizeStoryLedgerLabel(beat)
		appendBucket("public_pressure", label, "director.resolved_outcomes", "aftermath")
	}
	return map[string]any{
		"status":            "structured_support",
		"factions":          mapSliceToAny(buckets["factions"])[:minInt(len(buckets["factions"]), 10)],
		"regions":           mapSliceToAny(buckets["regions"])[:minInt(len(buckets["regions"]), 10)],
		"offscreen_threads": mapSliceToAny(buckets["offscreen_threads"])[:minInt(len(buckets["offscreen_threads"]), 10)],
		"public_pressure":   mapSliceToAny(buckets["public_pressure"])[:minInt(len(buckets["public_pressure"]), 10)],
		"timeline": []any{
			map[string]any{
				"turn":              lastTurn,
				"marker":            "world_pressure_snapshot",
				"factions":          len(buckets["factions"]),
				"regions":           len(buckets["regions"]),
				"offscreen_threads": len(buckets["offscreen_threads"]),
				"public_pressure":   len(buckets["public_pressure"]),
			},
		},
	}
}

func isLongHorizonCandidate(label string, source string, guard map[string]any) bool {
	normalized := strings.TrimSpace(strings.ToLower(label))
	sourceKey := strings.TrimSpace(strings.ToLower(source))
	if normalized == "" {
		return false
	}
	tokens := []string{}
	if raw, ok := guard["long_horizon_tokens"].([]string); ok {
		for _, item := range raw {
			t := strings.TrimSpace(strings.ToLower(item))
			if t != "" {
				tokens = append(tokens, t)
			}
		}
	}
	for _, token := range tokens {
		if token != "" && strings.Contains(normalized, token) {
			return true
		}
	}
	protectedSources := map[string]bool{}
	if raw, ok := guard["protected_sources"].([]string); ok {
		for _, item := range raw {
			s := strings.TrimSpace(strings.ToLower(item))
			if s != "" {
				protectedSources[s] = true
			}
		}
	}
	return protectedSources[sourceKey]
}

func attachDoNotResolveFields(entry map[string]any, guard map[string]any, lastTurn int) {
	label := asString(entry["label"])
	source := asString(entry["source"])
	shouldProtect := isLongHorizonCandidate(label, source, guard)
	minTurnGap := 0
	if v, ok := guard["min_turn_gap"].(int); ok {
		minTurnGap = v
	}
	baseTurn := lastTurn
	if baseTurn < 0 {
		baseTurn = 0
	}
	if shouldProtect {
		entry["do_not_resolve_yet"] = true
		entry["resolve_guard_reason"] = "long_horizon_candidate"
		entry["resolve_earliest_turn"] = baseTurn + minTurnGap
	} else {
		entry["do_not_resolve_yet"] = false
		entry["resolve_guard_reason"] = nil
		entry["resolve_earliest_turn"] = nil
	}
}

func classifyWorldPressureBucket(label string) string {
	lowered := strings.ToLower(label)
	if strings.Contains(lowered, "faction") || strings.Contains(lowered, "guild") || strings.Contains(lowered, "clan") || strings.Contains(lowered, "house") || strings.Contains(lowered, "family") || strings.Contains(lowered, "group") {
		return "factions"
	}
	if strings.Contains(lowered, "region") || strings.Contains(lowered, "city") || strings.Contains(lowered, "village") || strings.Contains(lowered, "harbor") || strings.Contains(lowered, "capital") || strings.Contains(lowered, "area") || strings.Contains(lowered, "town") {
		return "regions"
	}
	if strings.Contains(lowered, "offscreen") || strings.Contains(lowered, "elsewhere") || strings.Contains(lowered, "distant") {
		return "offscreen_threads"
	}
	if strings.Contains(lowered, "public") || strings.Contains(lowered, "rumor") || strings.Contains(lowered, "panic") || strings.Contains(lowered, "trust") {
		return "public_pressure"
	}
	return "public_pressure"
}

func characterEventPriority(eventType string) int {
	switch eventType {
	case "relationship_shift":
		return 0
	case "personality_change":
		return 1
	case "appearance_change":
		return 2
	case "status_change":
		return 3
	default:
		return 4
	}
}

func firstNonEmptyString(items []string) string {
	for _, s := range items {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}
