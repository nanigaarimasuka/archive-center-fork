package httpapi

import (
	"encoding/json"
	"strconv"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// resolveCurrentStoryClock resolves the current story clock from active states
// with precedence: session_state_clock -> input_current_scene_anchor -> timeline_anchor -> carry_forward.
func resolveCurrentStoryClock(
	activeStates []store.ActiveState,
	chatLogs []store.ChatLog,
	canonicalLayers []store.CanonicalStateLayer,
	statusCurrentValues ...[]store.StatusCurrentValue,
) map[string]any {
	if len(statusCurrentValues) > 0 {
		if current := storyClockCurrentProjection(statusCurrentValues[0]); len(current) > 0 {
			return current
		}
		if len(statusCurrentValues[0]) > 0 {
			return map[string]any{
				"version":           storyClockContractVersion,
				"observation_kind":  "unknown",
				"scene_scope":       "current",
				"precision":         "unknown",
				"precision_label":   "unknown",
				"resolution_source": "status_current_values_malformed",
			}
		}
	}
	// Try session_state_clock from latest active state
	for i := len(activeStates) - 1; i >= 0; i-- {
		as := activeStates[i]
		if as.StateType == "session_state_clock" && as.Content != "" {
			return map[string]any{
				"raw_value":         as.Content,
				"resolution_source": "session_state_clock",
				"precision_label":   normalizePrecisionLabel(as.Content),
				"turn_index":        as.TurnIndex,
			}
		}
	}
	// Try input_current_scene_anchor from latest active state
	for i := len(activeStates) - 1; i >= 0; i-- {
		as := activeStates[i]
		if as.StateType == "input_current_scene_anchor" && as.Content != "" {
			return map[string]any{
				"raw_value":         as.Content,
				"resolution_source": "input_current_scene_anchor",
				"precision_label":   normalizePrecisionLabel(as.Content),
				"turn_index":        as.TurnIndex,
			}
		}
	}
	// Try timeline_anchor from canonical layers
	for i := len(canonicalLayers) - 1; i >= 0; i-- {
		cl := canonicalLayers[i]
		if cl.LayerType == "timeline_anchor" && cl.Content != "" {
			return map[string]any{
				"raw_value":         cl.Content,
				"resolution_source": "timeline_anchor",
				"precision_label":   normalizePrecisionLabel(cl.Content),
				"turn_index":        cl.TurnIndex,
			}
		}
	}
	// Fallback: carry_forward from latest chat log turn index
	turnIndex := 0
	if len(chatLogs) > 0 {
		turnIndex = chatLogs[len(chatLogs)-1].TurnIndex
	}
	return map[string]any{
		"raw_value":         "",
		"resolution_source": "carry_forward",
		"precision_label":   "unknown",
		"turn_index":        turnIndex,
	}
}

// normalizePrecisionLabel normalizes raw precision strings to the canonical label set.
func normalizePrecisionLabel(raw string) string {
	switch raw {
	case "exact", "precise", "specific":
		return "exact"
	case "daypart", "morning", "afternoon", "evening", "night", "dawn", "dusk":
		return "daypart"
	case "bounded_range", "coarse", "approximate", "range":
		return "bounded_range"
	case "unknown", "", "invalid", "unspecified":
		return "unknown"
	default:
		return "unknown"
	}
}

// buildTemporalRelationLedger builds the temporal relation ledger from active states.
func buildTemporalRelationLedger(activeStates []store.ActiveState) []map[string]any {
	entries := []map[string]any{}
	for _, as := range activeStates {
		if as.StateType != "temporal_relation" {
			continue
		}
		entry := normalizeRelationEntry(as)
		if entry != nil {
			entries = append(entries, entry)
		}
	}
	return entries
}

// normalizeRelationEntry normalizes a single temporal relation active state into
// canonical snake_case schema.
func normalizeRelationEntry(as store.ActiveState) map[string]any {
	if as.Content == "" {
		return nil
	}
	// Parse content as JSON if possible
	var parsed map[string]any
	if err := json.Unmarshal([]byte(as.Content), &parsed); err != nil {
		// Fallback: treat content as raw relation text
		return map[string]any{
			"relative_label":           as.Content,
			"anchor":                   "unknown",
			"offset_value_min":         nil,
			"offset_value_max":         nil,
			"offset_unit":              "unknown",
			"precision":                "unknown",
			"source_turn":              as.TurnIndex,
			"target_kind":              "recalled_event",
			"valid_from_turn":          nil,
			"valid_to_turn":            nil,
			"range_kind":               "unknown",
			"bounded_range":            false,
			"anchor_resolution_status": "carry_forward",
			"policy_version":           "s19-t2.v1",
		}
	}

	// Extract fields with both snake_case and camelCase/legacy key support
	relativeLabel := seq19StringFromMap(parsed, "relative_label", "relativeLabel", "label")
	anchor := seq19StringFromMap(parsed, "anchor", "anchorRef", "anchor_ref")
	if anchor == "" {
		anchor = "unknown"
	}
	offsetUnit := seq19StringFromMap(parsed, "offset_unit", "offsetUnit", "unit")
	if offsetUnit == "" {
		offsetUnit = "unknown"
	}
	precision := seq19StringFromMap(parsed, "precision", "precisionLabel", "precision_label")
	if precision == "" {
		precision = "unknown"
	}
	// Degrade invalid/unknown precision
	precision = normalizePrecisionLabel(precision)

	targetKind := seq19StringFromMap(parsed, "target_kind", "targetKind", "kind")
	if targetKind == "" {
		targetKind = "recalled_event"
	}

	// Validate target_kind against allowed values
	allowedTargets := []string{"current_scene", "recalled_event", "planned_event", "hypothetical", "background_fact"}
	validTarget := false
	for _, t := range allowedTargets {
		if t == targetKind {
			validTarget = true
			break
		}
	}
	if !validTarget {
		targetKind = "recalled_event"
	}

	// Extract offset values
	offsetMin := seq19NumberFromMap(parsed, "offset_value_min", "offsetValueMin", "offset_min")
	offsetMax := seq19NumberFromMap(parsed, "offset_value_max", "offsetValueMax", "offset_max")

	// Extract valid_from/to turns
	validFrom := seq19NumberFromMap(parsed, "valid_from_turn", "validFromTurn", "from_turn")
	validTo := seq19NumberFromMap(parsed, "valid_to_turn", "validToTurn", "to_turn")

	// Determine range_kind and bounded_range
	rangeKind := "unknown"
	boundedRange := false
	if offsetMin != nil && offsetMax != nil {
		minVal, ok1 := seq19ToFloat64(offsetMin)
		maxVal, ok2 := seq19ToFloat64(offsetMax)
		if ok1 && ok2 && minVal != maxVal {
			rangeKind = "bounded"
			boundedRange = true
		} else if ok1 && ok2 && minVal == maxVal {
			rangeKind = "exact"
			boundedRange = false
		}
	} else if offsetMin != nil {
		rangeKind = "exact"
		boundedRange = false
	}

	// Missing anchor degradation
	anchorStatus := "resolved"
	if anchor == "" || anchor == "unknown" || anchor == "current_story_clock" && relativeLabel == "" {
		anchorStatus = "carry_forward"
		precision = "unknown"
		rangeKind = "unknown"
		boundedRange = false
	}

	return map[string]any{
		"relative_label":           relativeLabel,
		"anchor":                   anchor,
		"offset_value_min":         offsetMin,
		"offset_value_max":         offsetMax,
		"offset_unit":              offsetUnit,
		"precision":                precision,
		"source_turn":              as.TurnIndex,
		"target_kind":              targetKind,
		"valid_from_turn":          validFrom,
		"valid_to_turn":            validTo,
		"range_kind":               rangeKind,
		"bounded_range":            boundedRange,
		"anchor_resolution_status": anchorStatus,
		"policy_version":           "s19-t2.v1",
	}
}

// seq19StringFromMap extracts a string value from a map trying multiple keys.
func seq19StringFromMap(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok {
				return s
			}
		}
	}
	return ""
}

// seq19NumberFromMap extracts a numeric value from a map trying multiple keys.
func seq19NumberFromMap(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			switch val := v.(type) {
			case float64:
				return val
			case int:
				return float64(val)
			case int64:
				return float64(val)
			case string:
				if f, err := strconv.ParseFloat(val, 64); err == nil {
					return f
				}
			}
		}
	}
	return nil
}

// seq19ToFloat64 converts an any value to float64.
func seq19ToFloat64(v any) (float64, bool) {
	switch val := v.(type) {
	case float64:
		return val, true
	case int:
		return float64(val), true
	case int64:
		return float64(val), true
	}
	return 0, false
}

// buildTemporalSupportPacket exposes the backend-first temporal support packet.
func buildTemporalSupportPacket(currentClock map[string]any, ledger []map[string]any) map[string]any {
	packetText := "[Temporal Packet] current_clock=unknown; no progression"
	precisionLabel, _ := currentClock["precision_label"].(string)
	if precisionLabel != "" && precisionLabel != "unknown" {
		packetText = "[Temporal Packet] current_story_clock=" +
			mustCompactJSON(storyClockPromptProjection(currentClock)) +
			"; ledger_count=" + strconv.Itoa(len(ledger))
	}
	return map[string]any{
		"version":         "s19-p53.v1",
		"role":            "temporal_support_packet",
		"truth_authority": false,
		"temporal_packet": map[string]any{
			"current_story_clock":      currentClock,
			"temporal_relation_ledger": ledger,
			"packet_summary":           packetText,
		},
		"temporal_packet_text": packetText,
		"policy_version":       "s19-et.v2",
		"mode":                 "temporal_support_packet_definition",
	}
}

func storyClockPromptProjection(currentClock map[string]any) map[string]any {
	out := map[string]any{}
	for _, key := range []string{
		"version", "observation_kind", "source_observation_kind", "scene_scope",
		"precision", "absolute", "partial", "relative", "range", "sequence",
		"duration", "source_turn", "calendar",
	} {
		if value, ok := currentClock[key]; ok {
			out[key] = value
		}
	}
	return out
}

// buildTemporalPacketTruthBoundaryContract exposes the explicit VX replay
// contract: temporal packet truth-boundary and precedence are
// now explicit on the backend packet builder owner path.
