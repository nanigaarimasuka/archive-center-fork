package httpapi

import (
	"testing"
)

func seq165Slice(t *testing.T, parent map[string]any, key string) []string {
	t.Helper()
	value, ok := parent[key].([]any)
	if !ok {
		t.Fatalf("missing %s slice", key)
	}
	out := make([]string, 0, len(value))
	for _, v := range value {
		s, ok := v.(string)
		if !ok {
			t.Fatalf("non-string element in %s: %v", key, v)
		}
		out = append(out, s)
	}
	return out
}

func sliceContains(slice []string, item string) bool {
	for _, s := range slice {
		if s == item {
			return true
		}
	}
	return false
}
