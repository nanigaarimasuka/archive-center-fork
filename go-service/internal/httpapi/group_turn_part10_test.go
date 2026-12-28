package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

func TestIntentRoutingRuntimeConfig(t *testing.T) {
	cfg := config.Default()
	cfg.StoreMode = config.StoreModeDualShadow
	srv := NewServer(cfg)

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	body := `{"chat_session_id":"sess-irc","turn_index":1}`
	req := httptest.NewRequest(http.MethodPost, "/intent-routing/runtime-config", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if resp["status"] != "ok" {
		t.Fatalf("status = %v, want ok", resp["status"])
	}
	if resp["routing_version"] != "p58a.v1" {
		t.Fatalf("routing_version = %v, want p58a.v1", resp["routing_version"])
	}
	if resp["routing_mode"] != "per_intent_shadow" {
		t.Fatalf("routing_mode = %v, want per_intent_shadow", resp["routing_mode"])
	}
	if resp["default_route"] != "single_query_shared" {
		t.Fatalf("default_route = %v, want single_query_shared", resp["default_route"])
	}

	intents, ok := resp["intents"].([]any)
	if !ok {
		t.Fatalf("intents is not an array")
	}
	if len(intents) != 4 {
		t.Fatalf("intents len = %d, want 4", len(intents))
	}
}

func TestPrepareTurnArcDeliveryPath(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	fake := &turnRecordingStore{
		returnMemories: []store.Memory{
			{ID: 1, ChatSessionID: "sess-arc", TurnIndex: 2, SummaryJSON: `{"turn_summary":"A warm evening"}`, Importance: 0.9},
		},
		returnResumePack: &store.ResumePack{
			PackStatus:    "ready",
			AssembledText: "Session resume text.",
			Arc: &store.ArcSummary{
				ID:            1,
				ChatSessionID: "sess-arc",
				FromTurn:      1,
				ToTurn:        20,
				ArcName:       "The Great Arc",
				CoreConflict:  "Man vs Nature",
				CreatedAt:     &now,
			},
		},
	}

	cfg := config.Default()
	cfg.StoreMode = config.StoreModeDualShadow
	srv := NewServer(cfg)
	srv.Store = fake

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	body := `{"chat_session_id":"sess-arc","turn_index":3,"raw_user_input":"Continue The Great Arc and its Man vs Nature conflict.","settings":{"injection_enabled":true,"input_context_enabled":true,"max_injection_chars":500,"max_input_context_chars":400,"top_k":2}}`
	req := httptest.NewRequest(http.MethodPost, "/prepare-turn", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	servePreparedTurn(t, srv, rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}

	ip, ok := resp["injection_pack"].(map[string]any)
	if !ok {
		t.Fatalf("injection_pack is not an object")
	}

	if ip["arc_delivered"] != true {
		t.Fatalf("injection_pack.arc_delivered = %v, want true", ip["arc_delivered"])
	}

	at, ok := ip["arc_text"].(string)
	if !ok || at == "" {
		t.Fatalf("injection_pack.arc_text missing or empty")
	}
}

func TestPrepareTurnBudgetDecisionsT1a(t *testing.T) {
	fake := &turnRecordingStore{
		returnMemories: []store.Memory{
			{ID: 1, ChatSessionID: "sess-bd", TurnIndex: 2, SummaryJSON: `{"turn_summary":"test"}`, Importance: 0.9},
		},
	}

	cfg := config.Default()
	cfg.StoreMode = config.StoreModeDualShadow
	srv := NewServer(cfg)
	srv.Store = fake

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	body := `{"chat_session_id":"sess-bd","turn_index":3,"raw_user_input":"hello","settings":{"injection_enabled":true,"input_context_enabled":true,"max_injection_chars":500,"max_input_context_chars":400,"top_k":2}}`
	req := httptest.NewRequest(http.MethodPost, "/prepare-turn", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	servePreparedTurn(t, srv, rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}

	ip, ok := resp["injection_pack"].(map[string]any)
	if !ok {
		t.Fatalf("injection_pack is not an object")
	}

	bd, ok := ip["budget_decisions"].(map[string]any)
	if !ok {
		t.Fatalf("budget_decisions is not an object")
	}

	if bd["t1a_enforced_ready"] != true {
		t.Fatalf("t1a_enforced_ready = %v, want true", bd["t1a_enforced_ready"])
	}
	if bd["t1a_transition"] != "policy_only_to_enforced_shadow" {
		t.Fatalf("t1a_transition = %v, want policy_only_to_enforced_shadow", bd["t1a_transition"])
	}
}

func TestPrepareTurnThreeHundredTurnRelationshipRecallKeepsCurrentState(t *testing.T) {
	chatLogs := make([]store.ChatLog, 0, 300)
	for i := 1; i <= 300; i++ {
		role := "user"
		if i%2 == 0 {
			role = "assistant"
		}
		chatLogs = append(chatLogs, store.ChatLog{
			ID:            int64(i),
			ChatSessionID: "sess-rel300",
			TurnIndex:     i,
			Role:          role,
			Content:       fmt.Sprintf("turn %03d old archive corridor scene", i),
		})
	}
	fake := &turnRecordingStore{
		returnChatLogs: chatLogs,
		returnMemories: []store.Memory{
			{ID: 1, ChatSessionID: "sess-rel300", TurnIndex: 42, SummaryJSON: `{"turn_summary":"old unrelated archive corridor memory"}`, Importance: 0.35},
		},
		returnCharStates: []store.CharacterState{{
			ChatSessionID:     "sess-rel300",
			CharacterName:     "Chloe",
			StatusJSON:        `{"mood":"guarded but attentive"}`,
			RelationshipsJSON: `{"Hero":{"affection":82,"tension":18,"last_change":"Chloe chose to trust Hero in the current scene"}}`,
			TurnIndex:         300,
		}},
	}

	cfg := config.Default()
	cfg.StoreMode = config.StoreModeDualShadow
	srv := NewServer(cfg)
	srv.Store = fake

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	body := `{"chat_session_id":"sess-rel300","turn_index":301,"raw_user_input":"Continue the current relationship scene with Chloe and Hero.","settings":{"injection_enabled":true,"input_context_enabled":true,"max_injection_chars":900,"max_input_context_chars":500,"top_k":5}}`
	req := httptest.NewRequest(http.MethodPost, "/prepare-turn", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	servePreparedTurn(t, srv, rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	ip, ok := resp["injection_pack"].(map[string]any)
	if !ok {
		t.Fatalf("injection_pack is not an object")
	}
	characterText, _ := ip["character_text"].(string)
	if !strings.Contains(characterText, "Chloe") || !strings.Contains(characterText, "relationships") || !strings.Contains(characterText, "affection") || !strings.Contains(characterText, "82") {
		t.Fatalf("character_text did not preserve current relationship state after 300 turns: %q", characterText)
	}
	trace, ok := resp["trace_preview"].(map[string]any)
	if !ok {
		t.Fatalf("trace_preview is not an object")
	}
	evidenceCounts, ok := trace["evidence_counts"].(map[string]any)
	if !ok {
		t.Fatalf("trace_preview.evidence_counts is not an object")
	}
	if evidenceCounts["chat_logs"].(float64) != 300 {
		t.Fatalf("chat_logs = %v, want 300", evidenceCounts["chat_logs"])
	}
	counts, ok := ip["counts"].(map[string]any)
	if !ok {
		t.Fatalf("counts is not an object")
	}
	rfb, ok := counts["relationship_first_budget"].(map[string]any)
	if !ok || rfb["structure"] != "relationship_first" {
		t.Fatalf("relationship_first_budget missing or wrong: %#v", counts["relationship_first_budget"])
	}
}

func TestPrepareTurnInjectionPackBudgetDecisionsOffMode(t *testing.T) {
	fake := &turnRecordingStore{}

	cfg := config.Default()
	cfg.StoreMode = config.StoreModeDualShadow
	srv := NewServer(cfg)
	srv.Store = fake

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	body := `{"chat_session_id":"sess-bd-off","turn_index":1,"raw_user_input":"hello","settings":{"injection_enabled":false,"input_context_enabled":false,"max_injection_chars":500,"max_input_context_chars":400,"top_k":2}}`
	req := httptest.NewRequest(http.MethodPost, "/prepare-turn", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	servePreparedTurn(t, srv, rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}

	ip, ok := resp["injection_pack"].(map[string]any)
	if !ok {
		t.Fatalf("injection_pack is not an object")
	}

	bd, ok := ip["budget_decisions"].(map[string]any)
	if !ok {
		t.Fatalf("budget_decisions is not an object")
	}

	if bd["version"] != "t1c.v1" {
		t.Fatalf("version = %v, want t1c.v1", bd["version"])
	}
	if bd["mode"] != "read_only_surface" {
		t.Fatalf("mode = %v, want read_only_surface", bd["mode"])
	}
	if bd["status"] != "off" {
		t.Fatalf("status = %v, want off", bd["status"])
	}
	if bd["decision_count"] != float64(0) {
		t.Fatalf("decision_count = %v, want 0", bd["decision_count"])
	}
	if bd["source_mapping"] != "recall_result.intent_execution_shadow.budget_enforcement" {
		t.Fatalf("source_mapping = %v, want recall_result.intent_execution_shadow.budget_enforcement", bd["source_mapping"])
	}
	if bd["source_event"] != "budget_enforcement" {
		t.Fatalf("source_event = %v, want budget_enforcement", bd["source_event"])
	}
	decisions, ok := bd["decisions"].([]any)
	if !ok {
		t.Fatalf("decisions is not an array")
	}
	if len(decisions) != 0 {
		t.Fatalf("decisions len = %d, want 0", len(decisions))
	}
}

func TestPrepareTurnInjectionPackBudgetDecisionsReadyMode(t *testing.T) {
	fake := &turnRecordingStore{
		returnMemories: []store.Memory{
			{ID: 1, ChatSessionID: "sess-bd-ready", TurnIndex: 2, SummaryJSON: `{"turn_summary":"A warm evening in the garden"}`, Importance: 0.9, PlaceWing: "East", PlaceRoom: "Garden"},
			{ID: 2, ChatSessionID: "sess-bd-ready", TurnIndex: 3, SummaryJSON: `{"turn_summary":"The door creaks open"}`, Importance: 0.8, PlaceWing: "North", PlaceRoom: "Hall"},
		},
		returnEvidence: []store.DirectEvidence{
			{ID: 1, ChatSessionID: "sess-bd-ready", TurnAnchor: 2, EvidenceText: "The red wax seal was broken.", EvidenceKind: "item"},
		},
		returnChatLogs: []store.ChatLog{
			{ID: 1, ChatSessionID: "sess-bd-ready", TurnIndex: 1, Role: "user", Content: "Hello there"},
		},
	}

	cfg := config.Default()
	cfg.StoreMode = config.StoreModeDualShadow
	srv := NewServer(cfg)
	srv.Store = fake

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	body := `{"chat_session_id":"sess-bd-ready","turn_index":4,"raw_user_input":"continue","settings":{"injection_enabled":true,"input_context_enabled":true,"max_injection_chars":500,"max_input_context_chars":400,"top_k":2}}`
	req := httptest.NewRequest(http.MethodPost, "/prepare-turn", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	servePreparedTurn(t, srv, rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}

	ip, ok := resp["injection_pack"].(map[string]any)
	if !ok {
		t.Fatalf("injection_pack is not an object")
	}

	bd, ok := ip["budget_decisions"].(map[string]any)
	if !ok {
		t.Fatalf("budget_decisions is not an object")
	}

	if bd["version"] != "t1c.v1" {
		t.Fatalf("version = %v, want t1c.v1", bd["version"])
	}
	if bd["mode"] != "read_only_surface" {
		t.Fatalf("mode = %v, want read_only_surface", bd["mode"])
	}
	if bd["status"] != "ready" {
		t.Fatalf("status = %v, want ready", bd["status"])
	}
	decisionCount, ok := bd["decision_count"].(float64)
	if !ok || decisionCount <= 0 {
		t.Fatalf("decision_count = %v, want > 0", bd["decision_count"])
	}
	decisions, ok := bd["decisions"].([]any)
	if !ok {
		t.Fatalf("decisions is not an array")
	}
	if len(decisions) == 0 {
		t.Fatalf("decisions len = 0, want > 0")
	}

	if bd["source_mapping"] != "recall_result.intent_execution_shadow.budget_enforcement" {
		t.Fatalf("source_mapping = %v, want recall_result.intent_execution_shadow.budget_enforcement", bd["source_mapping"])
	}
	if bd["source_event"] != "budget_enforcement" {
		t.Fatalf("source_event = %v, want budget_enforcement", bd["source_event"])
	}
	sourceCounters, ok := bd["source_counters"].([]any)
	if !ok || len(sourceCounters) == 0 {
		t.Fatalf("source_counters = %v, want non-empty array", bd["source_counters"])
	}

	requiredFields := []string{"intent", "tier", "document_id", "decision", "reason", "cap_scope", "char_cost", "running_total_chars", "cap_chars"}
	for i, d := range decisions {
		dec, ok := d.(map[string]any)
		if !ok {
			t.Fatalf("decision[%d] is not an object", i)
		}
		for _, field := range requiredFields {
			if _, ok := dec[field]; !ok {
				t.Fatalf("decision[%d] missing field %s", i, field)
			}
		}
	}
}
