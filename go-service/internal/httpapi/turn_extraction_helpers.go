package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func chatCompletionText(resp map[string]any) string {
	choices := sliceFromAny(resp["choices"])
	if len(choices) == 0 {
		return ""
	}
	choice := mapFromAny(choices[0])
	msg := mapFromAny(choice["message"])
	if text := chatMessageText(msg["content"]); text != "" {
		return text
	}
	return extractionStringFromAny(choice["text"])
}

// chatMessageText is the text of a message, which is one string or a list of
// parts. Parts of other kinds, such as reasoning, are left out.
func chatMessageText(content any) string {
	if text, ok := content.(string); ok {
		return text
	}
	var builder strings.Builder
	for _, rawPart := range sliceFromAny(content) {
		if text, ok := rawPart.(string); ok {
			builder.WriteString(text)
			continue
		}
		part := mapFromAny(rawPart)
		switch strings.ToLower(strings.TrimSpace(extractionStringFromAny(part["type"]))) {
		case "", "text", "output_text":
			builder.WriteString(extractionStringFromAny(part["text"]))
		}
	}
	return builder.String()
}

// canonicalCompleteTurnIndex is the turn a new answer is saved as: the one that
// was asked for, or the next free one if the chat is already past it.
func canonicalCompleteTurnIndex(ctx context.Context, st store.Store, sid string, requested int) int {
	requested = max(requested, 1)
	logs, err := st.ListChatLogs(store.WithRowOutline(ctx), sid, 0, 0)
	if err != nil {
		slog.Warn("the turns that are taken could not be read", "turn", requested, "error", err)
		return requested
	}
	latest := 0
	for _, log := range logs {
		if log.ChatSessionID == sid {
			latest = max(latest, log.TurnIndex)
		}
	}
	if requested <= latest {
		return latest + 1
	}
	return requested
}

func mapFromAny(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func sliceFromAny(v any) []any {
	if a, ok := v.([]any); ok {
		return a
	}
	return []any{}
}

func stringsFromAny(v any) []string {
	out := []string{}
	add := func(text string) {
		if text = strings.TrimSpace(text); text != "" {
			out = append(out, text)
		}
	}
	switch items := v.(type) {
	case []string:
		for _, item := range items {
			add(item)
		}
	case string:
		add(items)
	default:
		for _, item := range sliceFromAny(v) {
			add(extractionStringFromAny(item))
		}
	}
	return out
}

func stringFromMap(m map[string]any, key string) string {
	return strings.TrimSpace(extractionStringFromAny(m[key]))
}

func boolFromAny(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "true", "yes", "y", "1", "on":
			return true
		}
	case int:
		return t != 0
	case int64:
		return t != 0
	case float64:
		return t != 0
	case json.Number:
		n, err := t.Float64()
		return err == nil && n != 0
	}
	return false
}

func extractionStringFromAny(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case fmt.Stringer:
		return t.String()
	case nil:
		return ""
	case float64: // Sprint would write a million as 1e+06.
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		return fmt.Sprint(t)
	}
}

func int64FromMap(m map[string]any, key string, fallback int64) int64 {
	return int64(intFromAny(m[key], int(fallback)))
}

func intFromAny(v any, fallback int) int {
	switch t := v.(type) {
	case int:
		return t
	case int64:
		return int(t)
	case float64:
		return int(t)
	case json.Number:
		if n, err := t.Int64(); err == nil {
			return int(n)
		}
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(t)); err == nil {
			return n
		}
	}
	return fallback
}

func floatFromMap(m map[string]any, key string, fallback float64) float64 {
	return extractionFloatFromAny(m[key], fallback)
}

func extractionFloatFromAny(v any, fallback float64) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case float32:
		return float64(t)
	case int:
		return float64(t)
	case int64:
		return float64(t)
	case json.Number:
		if n, err := t.Float64(); err == nil {
			return n
		}
	case string:
		if n, err := strconv.ParseFloat(strings.TrimSpace(t), 64); err == nil {
			return n
		}
	}
	return fallback
}

func clampFloat(v, low, high float64) float64 {
	return max(low, min(v, high))
}

func extractionFirstNonEmpty(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

func sanitizeKGPredicate(v string) string {
	return strings.TrimSpace(v)
}

func sanitizeKGPart(v string) string {
	return strings.TrimSpace(v)
}

// sanitizeEvidenceExcerptForTurn returns the excerpt if it is a part of the
// turn, apart from the spaces, and not all of it.
func sanitizeEvidenceExcerptForTurn(excerpt string, turnContent string) string {
	text := truncatePlainForPreview(excerpt, 500)
	compactText := strings.Join(strings.Fields(text), " ")
	compactTurn := strings.Join(strings.Fields(turnContent), " ")
	if compactText == compactTurn || !strings.Contains(compactTurn, compactText) {
		return ""
	}
	return text
}

func sanitizeCriticStorageText(text string) string {
	cleaned := filterCompleteMarkerPattern.ReplaceAllString(text, "")
	cleaned = closedThoughtTagPattern.ReplaceAllString(cleaned, "")
	cleaned = openThoughtTagPattern.ReplaceAllString(cleaned, "")
	cleaned = thoughtLinePrefixPattern.ReplaceAllString(cleaned, "")
	return strings.TrimSpace(cleaned)
}

func isPlaceholderKGPart(v string) bool {
	return strings.TrimSpace(v) == "" || placeholderKGPartPattern.MatchString(v)
}

func sanitizeParticipantActorName(value string) string {
	if isPlaceholderKGPart(value) {
		return ""
	}
	return strings.TrimSpace(value)
}

func relationshipPairParts(value string) []string {
	separator := ""
	for _, sep := range []string{"<->", "↔", "->", "→", "/", "|", "&"} {
		if strings.Contains(value, sep) {
			separator = sep
			break
		}
	}
	if separator == "" {
		return stringsFromAny(value)
	}
	return stringsFromAny(strings.Split(value, separator))
}

func sanitizeStateDeltasForParticipant(raw any) map[string]any {
	out := cloneMapAny(mapFromAny(raw))
	changes, given := out["relationship_changes"]
	if !given {
		return out
	}
	cleaned := []any{}
	for _, item := range sliceFromAny(changes) {
		rel := cloneMapAny(mapFromAny(item))
		left, right := relationshipChangeActors(rel)
		left, right = sanitizeParticipantActorName(left), sanitizeParticipantActorName(right)
		if left == "" || right == "" {
			continue
		}
		identity := cloneMapAny(mapFromAny(rel["identity"]))
		rel["from"], rel["to"] = left, right
		identity["left_entity"], identity["right_entity"] = left, right
		for _, side := range []map[string]any{rel, identity} {
			delete(side, "pair")
			delete(side, "pair_key")
		}
		rel["identity"] = identity
		cleaned = append(cleaned, rel)
	}
	delete(out, "relationship_changes")
	if len(cleaned) > 0 {
		out["relationship_changes"] = cleaned
	}
	return out
}

func relationshipChangeActors(rel map[string]any) (string, string) {
	identity := mapFromAny(rel["identity"])
	left := extractionFirstNonEmpty(
		stringFromMap(rel, "from"),
		stringFromMap(rel, "source"),
		stringFromMap(identity, "left_entity"),
		stringFromMap(identity, "source"),
	)
	right := extractionFirstNonEmpty(
		stringFromMap(rel, "to"),
		stringFromMap(rel, "target"),
		stringFromMap(identity, "right_entity"),
		stringFromMap(identity, "target"),
	)
	// A pair names whoever is still missing, in its order.
	for _, key := range []string{"pair", "pair_key"} {
		for _, part := range relationshipPairParts(extractionFirstNonEmpty(stringFromMap(rel, key), stringFromMap(identity, key))) {
			if left == "" {
				left = part
			} else if right == "" {
				right = part
			}
		}
	}
	return left, right
}

var notInKey = regexp.MustCompile(`[^\p{L}\p{M}\p{N}_]+`)

// stableKey is the key of a rule, thread or memory that was given none, made
// from its text: up to 80 letters and digits of any script.
func stableKey(prefix, text string) string {
	key := strings.Trim(notInKey.ReplaceAllString(strings.ToLower(text), "_"), "_")
	if key == "" {
		key = "item"
	}
	return prefix + "_" + truncatePlainForPreview(key, 80)
}

// operationKey names an operation by all of what it does. Unlike stableKey it
// tells operations apart that only differ after the first letters.
func operationKey(kind string, parts ...string) string {
	return fmt.Sprintf("%s_%x", kind, sha256.Sum256([]byte(strings.Join(parts, "\x00"))))
}

// normalizeRelationshipStateV2 ensures v1 relationship_memory payloads stay intact
// while injecting safe minimal defaults for missing v2 additive sections (P518).
func normalizeRelationshipStateV2(raw map[string]any) map[string]any {
	out := map[string]any{}
	for _, key := range []string{
		"identity", "core_state", "dynamics", "context", "history", "verification",
		"desire", "fear", "wound", "mask", "bond", "fixation",
	} {
		out[key] = map[string]any{}
	}
	maps.Copy(out, raw)
	return out
}

func worldRuleItemsForSave(extraction map[string]any) []any {
	out := []any{}
	seen := map[string]bool{}
	rules := slices.Concat(sliceFromAny(extraction["world_rules"]), sliceFromAny(mapFromAny(extraction["world_state"])["rules"]))
	for _, raw := range rules {
		rule := cloneMapAny(mapFromAny(raw))
		if len(rule) == 0 {
			// Not an object: the rule itself.
			if _, object := raw.(map[string]any); object {
				continue
			}
			rule = map[string]any{"value": strings.TrimSpace(extractionStringFromAny(raw))}
		}
		value := extractionFirstNonEmpty(
			stringFromMap(rule, "value"),
			stringFromMap(rule, "value_json"),
			stringFromMap(rule, "description"),
			stringFromMap(rule, "summary"),
		)
		key := extractionFirstNonEmpty(stringFromMap(rule, "key"), stringFromMap(rule, "name"))
		if key == "" {
			if value == "" {
				continue
			}
			key = stableKey("world_rule", value)
			rule["key"] = key
		}
		scope := store.NormalizeWorldRuleScope(stringFromMap(rule, "scope"))
		if scope != "" {
			rule["scope"] = scope
		}
		signature := strings.ToLower(strings.Join([]string{scope, stringFromMap(rule, "scope_name"), stringFromMap(rule, "category"), key, value}, "\x00"))
		if !seen[signature] {
			seen[signature] = true
			out = append(out, rule)
		}
	}
	return out
}

// extractWorldStatePayload builds a minimal world_state snapshot from critic extraction.
// It prefers an explicit world_state map, then falls back to world_rules array (P469).
func extractWorldStatePayload(extraction map[string]any) (map[string]any, bool) {
	if ws := mapFromAny(extraction["world_state"]); len(ws) > 0 {
		return ws, true
	}
	rules := sliceFromAny(extraction["world_rules"])
	if len(rules) == 0 {
		return nil, false
	}
	out := map[string]any{"rules": rules, "version": "world_state.v1"}
	for _, key := range []string{"faction_status", "region_pressure", "offscreen_threads"} {
		if v, ok := extraction[key]; ok {
			out[key] = v
		}
	}
	return out, true
}

// mapKeyToCanonicalLayerType maps extraction keys to canonical layer types (P358).
func mapKeyToCanonicalLayerType(key string) string {
	switch key {
	case "relationship_memory":
		return "relationship_state"
	case "state_deltas":
		return "scene_state"
	case "entities":
		return "entity_state"
	case "world_rules", "world_state":
		return "world_state"
	default:
		return key
	}
}

func canonicalStatePromotionAllowed(raw any, confidence float64) bool {
	if confidence < 0.7 {
		return false
	}
	payload := mapFromAny(raw)
	status := strings.ToLower(strings.TrimSpace(extractionFirstNonEmpty(
		stringFromMap(payload, "verification"),
		stringFromMap(payload, "capture_verification"),
		stringFromMap(payload, "promotion_status"),
		stringFromMap(payload, "status"),
	)))
	switch status {
	case "pending", "rejected", "unverified", "repair_queue", "hold", "manual_review":
		return false
	}
	switch v := payload["verified"].(type) {
	case bool:
		return v
	case string:
		v = strings.ToLower(strings.TrimSpace(v))
		return v == "true" || v == "verified"
	}
	return true
}

// extractConfidenceForStateKey extracts confidence from critic extraction for a given state key (P407).
func extractConfidenceForStateKey(extraction map[string]any, key string) float64 {
	confidence := func(state map[string]any, otherwise float64) float64 {
		return clampFloat(extractionFloatFromAny(state["confidence"], otherwise), 0, 1)
	}
	switch key {
	case "relationship_memory", "state_deltas":
		return confidence(mapFromAny(extraction[key]), 0.7)
	case "world_rules", "world_state":
		state, _ := extractWorldStatePayload(extraction)
		return confidence(state, 0.75)
	}
	return 0.7
}
