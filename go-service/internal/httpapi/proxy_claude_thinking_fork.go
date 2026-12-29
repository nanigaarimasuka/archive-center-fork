package httpapi

import (
	"errors"
	"slices"
	"strconv"
	"strings"
)

// proxyClaudeVersion is the version in a Claude model's name; minor is -1 when
// the name has none. ok is false for a name without a version.
func proxyClaudeVersion(model string) (major, minor int, ok bool) {
	model = strings.NewReplacer(".", "-", "_", "-").Replace(strings.ToLower(strings.TrimSpace(model)))
	match := keptPattern(`claude(?:-[a-z]+)*-(\d+)(?:-(\d{1,2})(?:-|$))?`).FindStringSubmatch(model)
	if match == nil {
		return 0, 0, false
	}
	major, _ = strconv.Atoi(match[1])
	minor = -1
	if match[2] != "" {
		minor, _ = strconv.Atoi(match[2])
	}
	return major, minor, true
}

// proxyClaudeFrom47 tells the models from 4.7 on. They take no temperature but
// 1 even without thinking, and know the effort xhigh.
func proxyClaudeFrom47(model string) bool {
	major, minor, _ := proxyClaudeVersion(model)
	return major >= 5 || (major == 4 && minor >= 7)
}

func proxyClaudeThinkingMode(model string) string {
	major, minor, ok := proxyClaudeVersion(model)
	switch {
	case !ok:
		return "none"
	case major >= 5 || (major == 4 && minor >= 6):
		return "adaptive"
	case major == 4 || (major == 3 && minor == 7):
		return "manual_budget"
	}
	return "none"
}

func proxyClaudeAdaptiveEffort(model, effort string) string {
	effort = strings.ToLower(strings.TrimSpace(effort))
	switch {
	case effort == "minimal":
		return "low"
	case effort == "xhigh" && !proxyClaudeFrom47(model):
		return "max"
	case slices.Contains([]string{"low", "medium", "high", "xhigh", "max"}, effort):
		return effort
	}
	return ""
}

// proxyApplyClaudeThinking turns on the thinking the model supports, with
// maxTokens for thinking and answer together, and takes out a temperature the
// API would refuse the request for.
func proxyApplyClaudeThinking(body map[string]any, model string, budget, maxTokens int64, effort string) error {
	switch proxyClaudeThinkingMode(model) {
	case "manual_budget":
		if budget >= 1024 {
			if budget >= maxTokens {
				return &proxyLocalRequestError{Stage: "configuration", Cause: errors.New("Claude thinking budget_tokens must be smaller than max_tokens")}
			}
			body["max_tokens"] = maxTokens
			body["thinking"] = map[string]any{"type": "enabled", "budget_tokens": budget}
			delete(body, "temperature")
		}
	case "adaptive":
		if effort := proxyClaudeAdaptiveEffort(model, effort); effort != "" {
			body["max_tokens"] = maxTokens
			body["thinking"] = map[string]any{"type": "adaptive"}
			body["output_config"] = map[string]any{"effort": effort}
			delete(body, "temperature")
		}
	}
	if proxyClaudeFrom47(model) {
		delete(body, "temperature")
	}
	return nil
}
