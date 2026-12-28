package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func (s *Server) buildL3GuidanceSnapshot(ctx context.Context, sid string) (map[string]any, bool) {
	warnings := []any{}
	snapshot := map[string]any{
		"state_status":     "no_state",
		"last_turn":        -1,
		"story_plan":       map[string]any{},
		"director":         map[string]any{},
		"compact_records":  []any{},
		"maintenance_last": nil,
		"warnings":         warnings,
	}

	gps, ok := s.Store.(store.GuidancePlanStateStore)
	if !ok {
		warnings = append(warnings, "GuidancePlanStateStore not available; safe degrade to no_state.")
		snapshot["warnings"] = warnings
		return snapshot, false
	}

	cached, err := gps.GetGuidancePlanState(ctx, sid)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrNotEnabled) {
			warnings = append(warnings, "No cached guidance plan state found; safe degrade to no_state.")
		} else {
			warnings = append(warnings, fmt.Sprintf("GuidancePlanState read error: %v; safe degrade to no_state.", err))
		}
		snapshot["warnings"] = warnings
		return snapshot, false
	}
	if cached == nil {
		warnings = append(warnings, "Cached guidance plan state is nil; safe degrade to no_state.")
		snapshot["warnings"] = warnings
		return snapshot, false
	}

	var storyPlan map[string]any
	var director map[string]any
	if cached.StoryPlanJSON != "" {
		_ = json.Unmarshal([]byte(cached.StoryPlanJSON), &storyPlan)
	}
	if cached.DirectorJSON != "" {
		_ = json.Unmarshal([]byte(cached.DirectorJSON), &director)
	}
	if storyPlan == nil {
		storyPlan = map[string]any{}
	}
	if director == nil {
		director = map[string]any{}
	}

	var cachedWarnings []any
	if cached.WarningsJSON != "" {
		_ = json.Unmarshal([]byte(cached.WarningsJSON), &cachedWarnings)
	}
	if cachedWarnings == nil {
		cachedWarnings = []any{}
	}

	stateStatus := strings.TrimSpace(cached.StateStatus)
	if stateStatus == "empty" {
		cachedWarnings = append(cachedWarnings, "rebuild will be triggered by next GET /narrative-control call")
	} else {
		stateStatus = "active"
	}

	lastTurn := cached.LastTurn
	if lastTurn < 0 {
		lastTurn = -1
	}

	snapshot = map[string]any{
		"state_status":     stateStatus,
		"last_turn":        lastTurn,
		"story_plan":       storyPlan,
		"director":         director,
		"compact_records":  []any{},
		"maintenance_last": nil,
		"warnings":         cachedWarnings,
	}

	return snapshot, true
}

func generatedAt() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

func nonNilSlice[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}

func asString(value any) string {
	if s, ok := value.(string); ok {
		return s
	}
	return ""
}

func asStringSlice(value any) []string {
	if items, ok := value.([]string); ok {
		return items
	}
	if items, ok := value.([]any); ok {
		out := make([]string, 0, len(items))
		for _, item := range items {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	}
	return []string{}
}

// asAnySlice coerces a value to []any, returning an empty slice on failure.
func asAnySlice(value any) []any {
	if items, ok := value.([]any); ok {
		return items
	}
	if items, ok := value.([]string); ok {
		out := make([]any, 0, len(items))
		for _, item := range items {
			out = append(out, item)
		}
		return out
	}
	return []any{}
}

func openNarrativeThreads(items []store.PendingThread) []store.PendingThread {
	out := []store.PendingThread{}
	for _, item := range items {
		if item.Suppressed {
			continue
		}
		status := strings.TrimSpace(item.Status)
		if status != "" && status != "open" {
			continue
		}
		out = append(out, item)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Pinned != out[j].Pinned {
			return out[i].Pinned
		}
		if out[i].LastSeenTurn != out[j].LastSeenTurn {
			return out[i].LastSeenTurn > out[j].LastSeenTurn
		}
		return out[i].ID > out[j].ID
	})
	return out
}

func appendUniqueString(items []string, value string) []string {
	value = strings.TrimSpace(value)
	if value == "" || containsString(items, value) {
		return items
	}
	return append(items, value)
}

func containsString(items []string, value string) bool {
	for _, item := range items {
		if item == value {
			return true
		}
	}
	return false
}
