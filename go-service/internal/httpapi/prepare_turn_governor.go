package httpapi

import (
	"strings"
)

func resolvePrepareTurnMemoryBudget(manualMax int, clientMeta map[string]any) (int, map[string]any) {
	if manualMax < 0 {
		manualMax = 0
	}
	observation := mapFromAny(clientMeta["memory_budget_observation"])
	extra := intFromAny(observation["extra_chars"], 0)
	if extra < 0 {
		extra = 0
	}
	configured := manualMax + extra
	currentTokens := intFromAny(observation["current_chat_tokens"], 0)
	contextWindowTokens := intFromAny(observation["context_window_tokens"], 0)
	currentChatChars := intFromAny(observation["current_chat_chars"], 0)
	tokenSource := strings.TrimSpace(extractionStringFromAny(observation["token_source"]))
	contextWindowSource := strings.TrimSpace(extractionStringFromAny(observation["context_window_source"]))

	effective := configured
	availableContextChars := 0
	calculation := "configured_ui_budget"
	if currentTokens > 0 && contextWindowTokens > 0 && currentChatChars > 0 {
		remainingTokens := contextWindowTokens - currentTokens
		if remainingTokens <= 0 {
			effective = 0
			calculation = "observed_context_exhausted"
		} else {
			availableContextChars = int(float64(remainingTokens) * (float64(currentChatChars) / float64(currentTokens)))
			demandBound := maxInt(configured, currentChatChars)
			effective = minInt(availableContextChars, demandBound)
			calculation = "observed_capacity_request_demand"
		}
	}
	if effective < 0 {
		effective = 0
	}
	return effective, map[string]any{
		"contract_version":          "memory_budget_resolution.v1",
		"owner":                     "go",
		"manual_max_chars":          manualMax,
		"extra_chars":               extra,
		"configured_budget_chars":   configured,
		"effective_budget_chars":    effective,
		"current_chat_tokens":       currentTokens,
		"context_window_tokens":     contextWindowTokens,
		"current_chat_chars":        currentChatChars,
		"available_context_chars":   availableContextChars,
		"token_source":              nilIfEmpty(tokenSource),
		"context_window_source":     nilIfEmpty(contextWindowSource),
		"calculation":               calculation,
		"fixed_thresholds_applied":  false,
		"fixed_ratio_applied":       false,
		"calculation_in_javascript": false,
	}
}
