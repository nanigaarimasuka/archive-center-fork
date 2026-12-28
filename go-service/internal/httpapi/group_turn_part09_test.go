package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

func TestPrepareTurnCanonicalStateHardFloorFiltersStaleLayers(t *testing.T) {
	fake := &turnRecordingStore{
		returnCanonicalLayers: []store.CanonicalStateLayer{
			{ID: 1, ChatSessionID: "sess-hs-prep", LayerType: "relationship_state", Content: "Mina currently trusts Rowan.", SourceStateType: "relationship_state", TurnIndex: 20, SourceTurn: 20, LastVerifiedTurn: 20, Confidence: 0.9},
			{ID: 2, ChatSessionID: "sess-hs-prep", LayerType: "relationship_state", Content: "Stale rumor says Mina distrusts Rowan.", SourceStateType: "stale_relationship_state", TurnIndex: 10, SourceTurn: 10, LastVerifiedTurn: 10, Confidence: 0.95},
			{ID: 3, ChatSessionID: "sess-hs-prep", LayerType: "settings_state", Content: "Low confidence setting should not promote.", SourceStateType: "settings_state", TurnIndex: 21, SourceTurn: 21, LastVerifiedTurn: 21, Confidence: 0.3},
		},
		returnChatLogs: []store.ChatLog{{ID: 1, ChatSessionID: "sess-hs-prep", TurnIndex: 21, Role: "assistant", Content: "They pause at the archive gate."}},
	}
	cfg := config.Default()
	cfg.StoreMode = config.StoreModeDualShadow
	srv := NewServer(cfg)
	srv.Store = fake

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	body := `{"chat_session_id":"sess-hs-prep","turn_index":22,"raw_user_input":"Mina and Rowan continue at the archive gate.","settings":{"max_injection_chars":900,"max_input_context_chars":300,"injection_enabled":true,"input_context_enabled":true}}`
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
	injectionPack, ok := resp["injection_pack"].(map[string]any)
	if !ok {
		t.Fatalf("injection_pack is not an object")
	}
	canonText, _ := injectionPack["canon_text"].(string)
	if !strings.Contains(canonText, "currently trusts Rowan") {
		t.Fatalf("canon_text missing verified canonical state: %q", canonText)
	}
	if strings.Contains(canonText, "Stale rumor") || strings.Contains(canonText, "Low confidence") {
		t.Fatalf("canon_text included stale/low-confidence layer: %q", canonText)
	}
	budget, ok := injectionPack["budget_decisions"].(map[string]any)
	if !ok {
		t.Fatalf("budget_decisions is not an object")
	}
	if budget["canonical_state_hard_floor_enabled"] != true {
		t.Fatalf("canonical hard floor flag = %v, want true", budget["canonical_state_hard_floor_enabled"])
	}
	counts, ok := resp["counts"].(map[string]any)
	if ok && counts["canonical_state_layers_filtered_count"] != float64(2) {
		t.Fatalf("canonical_state_layers_filtered_count = %v, want 2", counts["canonical_state_layers_filtered_count"])
	}
}

func TestPrepareTurnTM1aCanonicalConsistencyInputsSurface(t *testing.T) {
	fake := &turnRecordingStore{
		returnMemories: []store.Memory{{
			ID:            1,
			ChatSessionID: "sess-tm1a",
			TurnIndex:     96,
			SummaryJSON:   `{"turn_summary":"Mina waits in the reading alcove after Rowan's promise.","locations":["archive room"]}`,
			Importance:    0.88,
			PlaceWing:     "North Wing",
			PlaceRoom:     "Scene Room",
		}},
		returnCharStates: []store.CharacterState{{
			ChatSessionID:     "sess-tm1a",
			CharacterName:     "Mina",
			StatusJSON:        `{"mood":"watchful"}`,
			RelationshipsJSON: `{"Rowan":{"trust":74,"last_change":"Rowan promised to return with evidence"}}`,
			TurnIndex:         97,
		}},
		returnPendingThreads: []store.PendingThread{{
			ChatSessionID: "sess-tm1a",
			ThreadKey:     "rowan-answer",
			Description:   "Rowan still owes Mina an answer about the hidden archive key.",
			Status:        "open",
			SourceTurn:    97,
		}},
		returnCanonicalLayers: []store.CanonicalStateLayer{{
			ID:               1,
			ChatSessionID:    "sess-tm1a",
			LayerType:        "scene_state",
			Content:          `{"location":"North Wing / Scene Room","pressure":"low"}`,
			SourceStateType:  "scene_state",
			TurnIndex:        97,
			SourceTurn:       97,
			LastVerifiedTurn: 97,
			Confidence:       0.92,
		}},
	}
	cfg := config.Default()
	cfg.StoreMode = config.StoreModeDualShadow
	srv := NewServer(cfg)
	srv.Store = fake

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	body := `{"chat_session_id":"sess-tm1a","turn_index":98,"raw_user_input":"Mina and Rowan continue from the North Wing archive room while Rowan still owes Mina an answer.","settings":{"injection_enabled":true,"input_context_enabled":true,"max_injection_chars":1200,"max_input_context_chars":500,"top_k":5}}`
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
	memoryText, _ := ip["memory_text"].(string)
	if !strings.Contains(memoryText, "Mina waits") || !strings.Contains(memoryText, "archive_wing=North Wing") || !strings.Contains(memoryText, "archive_room=Scene Room") {
		t.Fatalf("memory_text did not preserve scene archive placement: %q", memoryText)
	}
	characterText, _ := ip["character_text"].(string)
	if !strings.Contains(characterText, "Mina") || !strings.Contains(characterText, "Rowan") || !strings.Contains(characterText, "trust") || !strings.Contains(characterText, "74") {
		t.Fatalf("character_text did not preserve relationships_json: %q", characterText)
	}
	pendingText, _ := ip["pending_thread_text"].(string)
	if !strings.Contains(pendingText, "status=open") || !strings.Contains(pendingText, "owes Mina an answer") {
		t.Fatalf("pending_thread_text did not preserve open unresolved thread: %q", pendingText)
	}
	canonText, _ := ip["canon_text"].(string)
	if !strings.Contains(canonText, "scene_state") || !strings.Contains(canonText, "North Wing") || !strings.Contains(canonText, "Scene Room") {
		t.Fatalf("canon_text did not preserve verified scene_state layer: %q", canonText)
	}
	counts, ok := ip["counts"].(map[string]any)
	if !ok {
		t.Fatalf("counts is not an object")
	}
	if counts["character_state_count"] != float64(1) || counts["pending_thread_count"] != float64(1) || counts["canonical_state_scene_layers_count"] != float64(1) {
		t.Fatalf("counts missing TM-1a surfaces: %#v", counts)
	}
	if len(fake.savedChatLogs) != 0 || len(fake.savedMemories) != 0 || len(fake.savedCanonicalLayers) != 0 {
		t.Fatalf("prepare-turn TM-1a verification should be read-only, writes logs=%d memories=%d canonical=%d", len(fake.savedChatLogs), len(fake.savedMemories), len(fake.savedCanonicalLayers))
	}
}

func TestPrepareTurnStoreBackedAssemblySagaEvidence(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	fake := &turnRecordingStore{
		returnMemories: []store.Memory{
			{ID: 1, ChatSessionID: "sess-saga", TurnIndex: 2, SummaryJSON: `{"turn_summary":"A warm evening"}`, Importance: 0.9},
		},
		returnResumePack: &store.ResumePack{
			PackStatus:    "ready",
			AssembledText: "Session resume text.",
			Saga: &store.SagaDigest{
				ID:            1,
				ChatSessionID: "sess-saga",
				FromTurn:      1,
				ToTurn:        20,
				EraLabel:      "Era One",
				SagaSummary:   "An epic saga of mystery and discovery.",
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

	body := `{"chat_session_id":"sess-saga","turn_index":3,"raw_user_input":"Recall the epic saga of mystery and discovery.","settings":{"injection_enabled":true,"input_context_enabled":true,"max_injection_chars":500,"max_input_context_chars":400,"top_k":2}}`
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

	injectionPack, ok := resp["injection_pack"].(map[string]any)
	if !ok {
		t.Fatalf("injection_pack is not an object")
	}

	sagaText, ok := injectionPack["saga_text"].(string)
	if !ok || sagaText == "" {
		t.Fatalf("injection_pack.saga_text missing or empty: %v", injectionPack["saga_text"])
	}
	if !strings.Contains(sagaText, "saga") && !strings.Contains(sagaText, "epic") {
		t.Fatalf("saga_text does not contain saga material: %q", sagaText)
	}

	if injectionPack["saga_delivered"] != true {
		t.Fatalf("injection_pack.saga_delivered = %v, want true", injectionPack["saga_delivered"])
	}

}

func TestPrepareTurnUltraProfileCompression(t *testing.T) {
	fake := &turnRecordingStore{
		returnMemories: []store.Memory{},
		returnChatLogs: []store.ChatLog{
			{ID: 1, ChatSessionID: "sess-ultra", TurnIndex: 1, Role: "user", Content: "This is a very long chat log message that should be compressed"},
			{ID: 2, ChatSessionID: "sess-ultra", TurnIndex: 2, Role: "assistant", Content: "Response"},
		},
	}

	cfg := config.Default()
	cfg.StoreMode = config.StoreModeDualShadow
	srv := NewServer(cfg)
	srv.Store = fake

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	body := `{"chat_session_id":"sess-ultra","turn_index":3,"raw_user_input":"hello","settings":{"injection_enabled":true,"input_context_enabled":true,"max_injection_chars":500,"max_input_context_chars":400,"top_k":2},"client_meta":{"context_window_profile":"ultra"}}`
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

	ip, _ := resp["injection_text"].(string)
	if len(ip) > 500 {
		t.Fatalf("injection_text length %d > 500", len(ip))
	}
}

func TestPrepareTurnChapterHierarchyEscalationConsumed(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	fake := &turnRecordingStore{
		returnMemories: []store.Memory{
			{ID: 1, ChatSessionID: "sess-chapter-aux", TurnIndex: 58, SummaryJSON: `{"turn_summary":"The bridge plan is underway"}`, Importance: 0.9},
		},
		returnResumePack: &store.ResumePack{
			PackStatus:    "ready",
			AssembledText: "Session resume text.",
			Chapter: &store.ChapterSummary{
				ID:            1,
				ChatSessionID: "sess-chapter-aux",
				FromTurn:      41,
				ToTurn:        60,
				ChapterIndex:  3,
				ChapterTitle:  "Bridge Operation",
				SummaryText:   "Luka and the group settle the demolition plan while unresolved trust tension remains.",
				OpenLoopsJSON: `[{"text":"Whether Hank accepts the final risk tradeoff"}]`,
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

	body := `{"chat_session_id":"sess-chapter-aux","turn_index":61,"raw_user_input":"Luka continues the demolition plan while the unresolved trust tension remains.","settings":{"injection_enabled":true,"input_context_enabled":true,"max_injection_chars":900,"max_input_context_chars":400,"top_k":2}}`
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
	if ip["chapter_delivered"] != true {
		t.Fatalf("injection_pack.chapter_delivered = %v, want true", ip["chapter_delivered"])
	}
	chapterText, ok := ip["chapter_text"].(string)
	if !ok || !strings.Contains(chapterText, "Bridge Operation") {
		t.Fatalf("chapter_text missing expected chapter material: %v", ip["chapter_text"])
	}
	counts, ok := ip["counts"].(map[string]any)
	if !ok {
		t.Fatalf("counts is not an object")
	}
	escalation, ok := counts["hierarchy_escalation"].(map[string]any)
	if !ok {
		t.Fatalf("hierarchy_escalation is not an object: %#v", counts["hierarchy_escalation"])
	}
	if escalation["chapter_selected"] != true {
		t.Fatalf("hierarchy_escalation.chapter_selected = %v, want true", escalation["chapter_selected"])
	}
}
