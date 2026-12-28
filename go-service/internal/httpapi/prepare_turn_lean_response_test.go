package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestLeanPrepareTurnMemoryDeliveryPlanListsDeliveredItemsWithoutDiagnosticText(t *testing.T) {
	item := map[string]any{"canonical_fact_id": "f1", "selection_status": "selected", "chars": 12,
		"rendered_text": "line", "minimum_context_text": "reading", "knowledge_boundaries": []any{"b"}}
	summary := map[string]any{"summary_id": "s1", "selection_status": "selected", "rendered_text": "turn", "knowledge_boundaries": []any{"b"}}
	plan := map[string]any{"contract_version": "v", "classes": []any{"long_term_memory"},
		"priority_items":     []any{item, map[string]any{"canonical_fact_id": "f2", "selection_status": "deferred"}},
		"turn_summary_items": []map[string]any{{"summary_id": "s0", "selection_status": "deferred"}, {"summary_id": "s2"}, summary}}

	lean := leanPrepareTurnMemoryDeliveryPlan(plan)

	gotItem := lean["priority_items"].([]any)[0].(map[string]any)
	if !reflect.DeepEqual(gotItem, map[string]any{"canonical_fact_id": "f1", "selection_status": "selected", "chars": 12}) {
		t.Fatalf("lean item = %#v", gotItem)
	}
	gotSummary := lean["turn_summary_items"].([]any)[0].(map[string]any)
	if !reflect.DeepEqual(gotSummary, map[string]any{"summary_id": "s1", "selection_status": "selected"}) {
		t.Fatalf("lean summary = %#v", gotSummary)
	}
	if lean["contract_version"] != "v" || !reflect.DeepEqual(lean["classes"], []any{"long_term_memory"}) {
		t.Fatalf("plan fields changed: %#v", lean)
	}
	if mapFromAny(lean["response_detail"])["mode"] != "lean" {
		t.Fatalf("response_detail missing: %#v", lean["response_detail"])
	}
	if len(lean["priority_items"].([]any)) != 1 || len(lean["turn_summary_items"].([]any)) != 1 {
		t.Fatalf("undelivered items are listed: %#v", lean)
	}
	if got := mapFromAny(lean["response_detail"])["omitted_items"]; !reflect.DeepEqual(got, map[string]any{"priority_items": 1, "turn_summary_items": 2}) {
		t.Fatalf("omitted_items = %#v", got)
	}
	if len(plan["priority_items"].([]any)) != 2 {
		t.Fatal("source plan items were removed")
	}
	// Internal plans keep their texts for server-side readers.
	if item["rendered_text"] != "line" || item["minimum_context_text"] != "reading" || summary["rendered_text"] != "turn" {
		t.Fatal("source plan items were modified")
	}
	if _, ok := plan["response_detail"]; ok {
		t.Fatal("source plan was modified")
	}
}

func TestWithoutNestedKeyClonesOnlyTheChangedPath(t *testing.T) {
	trace := map[string]any{"memory_language_trace": map[string]any{"x": 1}, "kept": true}
	sibling := map[string]any{"n": 1}
	counts := map[string]any{"language_aware_injection": trace, "other": sibling}
	root := map[string]any{"counts": counts, "status": "ok"}

	out := withoutNestedKey(root, []string{"counts", "language_aware_injection"}, "memory_language_trace")

	gotTrace := out["counts"].(map[string]any)["language_aware_injection"].(map[string]any)
	if _, ok := gotTrace["memory_language_trace"]; ok || gotTrace["kept"] != true {
		t.Fatalf("trace = %#v", gotTrace)
	}
	if _, ok := trace["memory_language_trace"]; !ok {
		t.Fatal("source map was modified")
	}
	if reflect.ValueOf(out["counts"].(map[string]any)["other"]).Pointer() != reflect.ValueOf(sibling).Pointer() {
		t.Fatal("unchanged sibling was copied")
	}
	if same := withoutNestedKey(root, []string{"counts", "missing"}, "memory_language_trace"); reflect.ValueOf(same).Pointer() != reflect.ValueOf(root).Pointer() {
		t.Fatal("missing path should return the same map")
	}
}

func TestCandidateMapIsShortOnlyForUndeliveredCandidatesOutsideDebugMode(t *testing.T) {
	deferred := prepareTurnPriorityMemoryCandidate{CanonicalFactID: "f1", SourceTable: "memories", SourceRowID: int64(3), CompleteText: "text",
		FinalScore: .4, FinalRank: 9, SelectionStatus: "deferred", SelectionReason: "below_relevance_floor"}
	selected := deferred
	selected.SelectionStatus, selected.SelectionReason = "selected", "lane_priority_rank"
	full, lean := &prepareTurnRequestPreparation{}, &prepareTurnRequestPreparation{leanItems: true}

	for name, got := range map[string]map[string]any{"debug": full.candidateMap(deferred, true), "no preparation": (*prepareTurnRequestPreparation)(nil).candidateMap(deferred, true)} {
		if !reflect.DeepEqual(got, prepareTurnPriorityCandidateMap(deferred, true)) {
			t.Fatalf("%s: candidate was shortened", name)
		}
	}
	if !reflect.DeepEqual(lean.candidateMap(selected, true), prepareTurnPriorityCandidateMap(selected, true)) {
		t.Fatal("a delivered candidate was shortened")
	}
	short, want := lean.candidateMap(deferred, true), prepareTurnPriorityCandidateMap(deferred, true)
	if len(short) != 7 {
		t.Fatalf("short item = %#v", short)
	}
	for key, value := range short {
		if !reflect.DeepEqual(value, want[key]) {
			t.Fatalf("%s = %#v, want %#v", key, value, want[key])
		}
	}
}

func TestWithoutRenderBlockTextsKeepsEverythingElse(t *testing.T) {
	blocks := []map[string]any{}
	appendPrepareTurnRenderBlock(&blocks, "related_memories", "Related Memories", "store.memories", "기억 text", 2, true, false, 0)
	appendPrepareTurnRenderBlock(&blocks, "saga_recall", "Saga Recall", "store.saga_digests", "", 0, true, false, 0)
	model := map[string]any{"contract_version": "input_transparency_render.v1", "blocks": blocks}

	lean := withoutRenderBlockTexts(model)

	got := lean["blocks"].([]map[string]any)
	want := map[string]any{"key": "related_memories", "title": "Related Memories", "source": "store.memories",
		"status": "included", "count": 2, "chars": 7, "truncated": false}
	if len(got) != 2 || !reflect.DeepEqual(got[0], want) || lean["contract_version"] != model["contract_version"] {
		t.Fatalf("lean model = %#v", lean)
	}
	if blocks[0]["text"] != "기억 text" {
		t.Fatal("source blocks were modified")
	}
}

func TestPrepareTurnSendsRenderBlockTextsOnlyInDebugMode(t *testing.T) {
	request := func(debug string) map[string]any {
		mux := http.NewServeMux()
		setupTestServer().RegisterRoutes(mux)
		r := httptest.NewRequest(http.MethodPost, "/prepare-turn", strings.NewReader(`{
			"chat_session_id":"lean-render-blocks",
			"raw_user_input":"Continue the current scene.",
			"response_projection":"prepare_turn.production_compact.v1",
			"settings":{"guide_strength":"none"}
		}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(clientDebugHeader, debug)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		var response map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != http.StatusOK {
			t.Fatalf("debug=%s: status %d, %v", debug, w.Code, err)
		}
		return response
	}
	full, lean := request("1"), request("0")
	leanPack := mapFromAny(lean["injection_pack"])
	if full["payload_application_plan"] == nil || !reflect.DeepEqual(full["payload_application_plan"], leanPack["payload_application_plan"]) {
		t.Fatal("the text sent to the AI depends on debug mode")
	}
	for _, key := range []string{"payload_application_plan", "source_to_payload_lineage", "memory_transport_plan"} {
		if leanPack[key] == nil || lean[key] != nil {
			t.Fatalf("%s: in the pack %t, also at the top level %t; want it once, in the pack", key, leanPack[key] != nil, lean[key] != nil)
		}
	}
	baseline := mapFromAny(mapFromAny(leanPack["source_to_payload_lineage"])["memory_injection_baseline"])
	if baseline["baseline_id"] == nil || baseline["surfaces"] == nil {
		t.Fatalf("the baseline lost what the plugin reads: %#v", baseline)
	}
	fullBlocks := sliceFromAny(mapFromAny(full["input_transparency_model"])["blocks"])
	leanBlocks := sliceFromAny(mapFromAny(lean["input_transparency_model"])["blocks"])
	if len(fullBlocks) == 0 || len(fullBlocks) != len(leanBlocks) {
		t.Fatalf("blocks: debug %d, normal %d", len(fullBlocks), len(leanBlocks))
	}
	if mapFromAny(fullBlocks[0])["text"] != "Continue the current scene." {
		t.Fatalf("debug mode lost a text: %#v", fullBlocks[0])
	}
	for i := range fullBlocks {
		want := mapFromAny(fullBlocks[i])
		delete(want, "text")
		if !reflect.DeepEqual(mapFromAny(leanBlocks[i]), want) {
			t.Fatalf("normal block = %#v, want %#v", leanBlocks[i], want)
		}
	}
}
