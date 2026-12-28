package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func anySliceToStringSlice(items []any) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, fmt.Sprint(item))
	}
	return out
}

func TestSessionExportIncludesGuidanceSnapshot(t *testing.T) {
	spJSON, _ := json.Marshal(map[string]any{"current_arc": "Arc A"})
	dirJSON, _ := json.Marshal(map[string]any{"scene_mandate": "Continue"})
	warnJSON, _ := json.Marshal([]any{})

	fake := &narrativeFakeStore{
		chatLogs: []store.ChatLog{
			{ID: 1, ChatSessionID: "sess-export-gs", TurnIndex: 1, Role: "user", Content: "hello"},
		},
		guidancePlanState: &store.GuidancePlanState{
			ChatSessionID: "sess-export-gs",
			StoryPlanJSON: string(spJSON),
			DirectorJSON:  string(dirJSON),
			StateStatus:   "ready",
			LastTurn:      7,
			WarningsJSON:  string(warnJSON),
		},
	}
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.Store = fake
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodGet, "/sessions/sess-export-gs/export", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp["status"] != "ok" {
		t.Fatalf("status = %v, want ok", resp["status"])
	}
	gs, ok := resp["guidance_snapshot"].(map[string]any)
	if !ok {
		t.Fatalf("guidance_snapshot is not an object: %v", resp["guidance_snapshot"])
	}
	if gs["state_status"] != "active" {
		t.Fatalf("guidance_snapshot.state_status = %v, want active", gs["state_status"])
	}
	if gs["last_turn"] != float64(7) {
		t.Fatalf("guidance_snapshot.last_turn = %v, want 7", gs["last_turn"])
	}
	plan, ok := gs["story_plan"].(map[string]any)
	if !ok {
		t.Fatal("guidance_snapshot.story_plan is not an object")
	}
	if plan["current_arc"] != "Arc A" {
		t.Fatalf("current_arc = %v, want Arc A", plan["current_arc"])
	}
}

// TestSeq13P222ExportPackageLogicalEventDecisionMarkers verifies P222:
// Export endpoint returns a logical event package with portability contract,
// manual-first deferred copy detection, lineage surfaces, artifact exclusions,
// Chroma-compatible retrieval lane defaults, and selective rebuild handoff.
func TestSeq13P222ExportPackageLogicalEventDecisionMarkers(t *testing.T) {
	fake := &narrativeFakeStore{
		chatLogs: []store.ChatLog{
			{ID: 1, ChatSessionID: "sess-p222", TurnIndex: 1, Role: "user", Content: "hello"},
		},
	}
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.Store = fake
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodGet, "/sessions/sess-p222/export", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["export_version"] != "1.1" {
		t.Fatalf("export_version = %v, want 1.1", resp["export_version"])
	}
	contract, ok := resp["portability_contract"].(map[string]any)
	if !ok {
		t.Fatalf("portability_contract missing")
	}
	if contract["package_mode"] != "logical_event_package" {
		t.Fatalf("package_mode = %v, want logical_event_package", contract["package_mode"])
	}
	if contract["db_snapshot_policy"] != "admin_full_profile_explicit_only" {
		t.Fatalf("db_snapshot_policy = %v, want admin_full_profile_explicit_only", contract["db_snapshot_policy"])
	}
	if contract["db_snapshot_default_included"] != false {
		t.Fatalf("db_snapshot_default_included = %v, want false", contract["db_snapshot_default_included"])
	}
	if contract["runtime_artifact_policy"] != "exclude_cache_temp_logs_downloads_git_runtime_proofs" {
		t.Fatalf("runtime_artifact_policy = %v", contract["runtime_artifact_policy"])
	}
	if contract["vector_artifact_policy"] != "exclude_from_default_package_rebuildable_retrieval_artifact" {
		t.Fatalf("vector_artifact_policy = %v", contract["vector_artifact_policy"])
	}
	if contract["canonical_truth_authority"] != "mariadb_store" {
		t.Fatalf("canonical_truth_authority = %v, want mariadb_store", contract["canonical_truth_authority"])
	}
	if contract["vector_retrieval_lane"] != "chromadb_only" {
		t.Fatalf("vector_retrieval_lane = %v, want chromadb_only", contract["vector_retrieval_lane"])
	}
	if contract["vector_engine_policy"] != "chromadb_only" {
		t.Fatalf("vector_engine_policy = %v, want chromadb_only", contract["vector_engine_policy"])
	}
	if contract["manual_first"] != true {
		t.Fatalf("manual_first = %v, want true", contract["manual_first"])
	}
	if contract["auto_copy_detection"] != "deferred" {
		t.Fatalf("auto_copy_detection = %v, want deferred", contract["auto_copy_detection"])
	}
	if contract["session_origin"] != "sess-p222" {
		t.Fatalf("session_origin = %v, want sess-p222", contract["session_origin"])
	}
	portable, ok := contract["portable_units"].([]any)
	if !ok || len(portable) == 0 {
		t.Fatalf("portable_units missing or empty")
	}
	lineage, ok := contract["lineage_surfaces"].([]any)
	if !ok || len(lineage) == 0 {
		t.Fatalf("lineage_surfaces missing or empty")
	}
	handoff, ok := contract["rebuild_handoff"].(map[string]any)
	if !ok {
		t.Fatalf("rebuild_handoff missing")
	}
	if handoff["dirty_event_type"] != "backfill_import" {
		t.Fatalf("rebuild_handoff.dirty_event_type = %v, want backfill_import", handoff["dirty_event_type"])
	}
	if handoff["rebuild_mode"] != "selective" {
		t.Fatalf("rebuild_handoff.rebuild_mode = %v, want selective", handoff["rebuild_mode"])
	}
	if handoff["start_point"] != "next_prepare_turn_fetch" {
		t.Fatalf("rebuild_handoff.start_point = %v, want next_prepare_turn_fetch", handoff["start_point"])
	}
}

func TestSessionStateIncludesGuidanceSnapshot(t *testing.T) {
	spJSON, _ := json.Marshal(map[string]any{"current_arc": "State Arc"})
	dirJSON, _ := json.Marshal(map[string]any{"scene_mandate": "Keep state aligned"})
	fake := &narrativeFakeStore{
		activeStates: []store.ActiveState{
			{ID: 1, ChatSessionID: "sess-state-gs", StateType: "scene_state", Content: "{}", TurnIndex: 3},
		},
		guidancePlanState: &store.GuidancePlanState{
			ChatSessionID: "sess-state-gs",
			StoryPlanJSON: string(spJSON),
			DirectorJSON:  string(dirJSON),
			StateStatus:   "ready",
			LastTurn:      3,
		},
	}
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.Store = fake
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodGet, "/session-state/sess-state-gs", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	gs, ok := resp["guidance_snapshot"].(map[string]any)
	if !ok {
		t.Fatalf("guidance_snapshot missing: %#v", resp)
	}
	if gs["state_status"] != "active" || gs["last_turn"] != float64(3) {
		t.Fatalf("guidance_snapshot mismatch: %#v", gs)
	}
	meta := resp["section_meta"].(map[string]any)
	gsMeta := meta["guidance_snapshot"].(map[string]any)
	if gsMeta["ready"] != true {
		t.Fatalf("guidance_snapshot meta not ready: %#v", gsMeta)
	}
}
