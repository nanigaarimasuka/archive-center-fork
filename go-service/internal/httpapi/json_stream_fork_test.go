package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func TestLargeJSONHasTheSameBytes(t *testing.T) {
	var noRows []store.Memory
	for name, object := range map[string]map[string]any{
		"empty": {},
		"nested": {
			"plan": map[string]any{"items": []any{map[string]any{"b": 1, "a": []any{}}, nil, "x", 2.5}, "none": map[string]any(nil), "empty": map[string]any{}},
			"rows": []map[string]any{nil, {"deep": map[string]any{"list": []map[string]any{{"k": "<"}}}}}, "typed": map[string]string{"q": "&"},
		},
		"mixed": {
			"b": []store.Memory{{ID: 1, SummaryJSON: `<a&"b">`}, {ID: 2}}, "a": "x\u2028<", "none": noRows,
			"empty": []store.Memory{}, "maps": []map[string]any{{"z": 1, "a": nil}}, "raw": json.RawMessage(`{"k":[1, 2]}`),
			"words": []string{"p", "q"}, "bytes": []byte("hi"), "n": nil, "<key>": 1.5,
		},
	} {
		want, got := httptest.NewRecorder(), httptest.NewRecorder()
		writeJSON(want, 200, object)
		writeLargeJSON(got, 200, object)
		if got.Body.String() != want.Body.String() || got.Header().Get("Content-Type") != want.Header().Get("Content-Type") {
			t.Errorf("%s:\n got %s\nwant %s", name, got.Body, want.Body)
		}
	}
}
