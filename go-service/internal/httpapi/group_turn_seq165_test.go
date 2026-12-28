package httpapi

import (
	"testing"
)

func seq165Map(t *testing.T, parent map[string]any, key string) map[string]any {
	t.Helper()
	value, ok := parent[key].(map[string]any)
	if !ok {
		t.Fatalf("missing %s map", key)
	}
	return value
}

func seq165FindSlot(t *testing.T, slots []any, name string) map[string]any {
	t.Helper()
	for _, raw := range slots {
		slot, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if slot["name"] == name {
			return slot
		}
	}
	t.Fatalf("slot %q not found in %v", name, slots)
	return nil
}
