package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// SEQ-16-P166: inspectable retrieval — every search item must carry a
// signal_mix_source_tag, and the top-level signal_mix_summary must reflect
// the per-source breakdown. This is the only contract test in this file
// that targets the /search route (P166's primary surface).
func TestSeq16P166SignalMixSourceTagConfirm(t *testing.T) {
	srv := setupTestServer()
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	body := `{"chat_session_id":"seq16-p166","user_input":"door archive","top_k":5}`
	req := httptest.NewRequest(http.MethodPost, "/search", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	summary, ok := resp["signal_mix_summary"].(map[string]any)
	if !ok {
		t.Fatalf("missing signal_mix_summary on /search")
	}
	if summary["tagging_version"] != "p166a.v1" {
		t.Fatalf("expected tagging_version p166a.v1, got %v", summary["tagging_version"])
	}
	if summary["tagging_policy"] != "tag_derived_from_source_field" {
		t.Fatalf("unexpected tagging_policy: %v", summary["tagging_policy"])
	}
	if _, ok := summary["memory_signal_count"].(float64); !ok {
		t.Fatalf("memory_signal_count must be numeric: %v", summary)
	}
	if _, ok := summary["chat_log_signal_count"].(float64); !ok {
		t.Fatalf("chat_log_signal_count must be numeric: %v", summary)
	}
	if _, ok := summary["total_signal_count"].(float64); !ok {
		t.Fatalf("total_signal_count must be numeric: %v", summary)
	}

	items, _ := resp["items"].([]any)
	for i, raw := range items {
		m, _ := raw.(map[string]any)
		if m == nil {
			continue
		}
		tag, ok := m["signal_mix_source_tag"]
		if !ok {
			t.Fatalf("item[%d] missing signal_mix_source_tag", i)
		}

		switch tag {
		case "primary_signal_memory", "fallback_signal_chat_log", "support_signal_evidence", "support_signal_kg", "support":
		default:
			t.Fatalf("item[%d] has unknown signal_mix_source_tag: %v", i, tag)
		}
	}
}
