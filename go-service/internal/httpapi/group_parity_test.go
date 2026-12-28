package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSessionStateKeyShape(t *testing.T) {
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodGet, "/session-state/sess-123", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
	}

	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode: %v", err)
	}

	expected := []string{
		"active_states", "canonical_state_layer", "chapter_summaries", "characters",
		"chat_session_id", "generated_at", "pending_threads", "section_meta",
		"snapshot_status", "status", "storylines", "warnings", "world_rules",
	}
	for _, k := range expected {
		if _, ok := resp[k]; !ok {
			t.Errorf("missing key %q", k)
		}
	}
	if _, ok := resp["note"]; ok {
		t.Error("unexpected note key")
	}
}

func TestLongSessionHealthKeyShape(t *testing.T) {
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodGet, "/long-session-health/sess-123", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
	}

	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode: %v", err)
	}

	expected := []string{"status", "session_id", "chat_session_id", "snapshot", "maintenance_pipeline", "benchmarks", "surface_version", "warnings"}
	for _, k := range expected {
		if _, ok := resp[k]; !ok {
			t.Errorf("missing key %q", k)
		}
	}
	if _, ok := resp["note"]; ok {
		t.Error("unexpected note key")
	}
	if resp["surface_version"] != "r3d.v1" {
		t.Errorf("surface_version = %v, want r3d.v1", resp["surface_version"])
	}
	pipeline, ok := resp["maintenance_pipeline"].(map[string]any)
	if !ok {
		t.Fatalf("maintenance_pipeline is not an object")
	}
	for _, key := range []string{"chapter_summary_generation_enqueue", "stale_arc_refresh", "saga_digest_rebuild", "index_sync_dirty_row_flush", "rollback_stale_summary_discard"} {
		if _, ok := pipeline[key]; !ok {
			t.Errorf("maintenance_pipeline missing key %q", key)
		}
	}
}

func TestFakeID404Routes(t *testing.T) {
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.RegisterRoutes(mux)

	cases := []string{
		"/sessions/fake-id",
		"/session/fake-id",
		"/explorer/fake-id",
	}

	for _, path := range cases {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: expected status %d, got %d", path, http.StatusNotFound, rec.Code)
			continue
		}

		var resp map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("%s: failed to decode: %v", path, err)
		}

		if _, ok := resp["detail"]; !ok {
			t.Errorf("%s: missing detail key", path)
		}
		if resp["detail"] != "Not Found" {
			t.Errorf("%s: detail = %v, want Not Found", path, resp["detail"])
		}
		for k := range resp {
			if k != "detail" {
				t.Errorf("%s: unexpected key %q", path, k)
			}
		}
	}
}

func TestSpecificRoutesNotShadowed(t *testing.T) {
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.RegisterRoutes(mux)

	cases := []struct {
		path   string
		method string
		want   int
	}{
		{"/explorer/chat_logs", http.MethodGet, http.StatusOK},
		{"/explorer/memories", http.MethodGet, http.StatusOK},
		{"/sessions", http.MethodGet, http.StatusOK},
		{"/sessions/sess-123/export", http.MethodGet, http.StatusOK},
		{"/session/sess-123/active-scope", http.MethodGet, http.StatusOK},
	}

	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != tc.want {
			t.Errorf("%s %s: expected status %d, got %d", tc.method, tc.path, tc.want, rec.Code)
		}
	}
}

func TestStorylinesReferenceTurnNil(t *testing.T) {
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodGet, "/storylines/sess-123", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
	}

	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode: %v", err)
	}

	if resp["reference_turn"] != nil {
		t.Errorf("reference_turn = %v, want nil", resp["reference_turn"])
	}
}

func TestPendingThreadsStatusFilter(t *testing.T) {
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodGet, "/pending-threads/sess-123", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
	}

	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode: %v", err)
	}

	if resp["status_filter"] != "open+paused" {
		t.Errorf("status_filter = %v, want open+paused", resp["status_filter"])
	}
}
