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
