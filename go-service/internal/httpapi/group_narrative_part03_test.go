package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/config"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func TestCharacterStatePatchAndSpeechRoutesUseLiveStore(t *testing.T) {
	fake := &narrativeFakeStore{
		characterState: &store.CharacterState{
			ID:            4,
			ChatSessionID: "sess-char",
			CharacterName: "Chloe",
			StatusJSON:    `{"emotion":"calm"}`,
			TurnIndex:     6,
		},
		characterStates: []store.CharacterState{
			{ID: 4, ChatSessionID: "sess-char", CharacterName: "Chloe", StatusJSON: `{"emotion":"calm"}`, TurnIndex: 6},
		},
	}
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.Store = fake
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodPatch, "/characters/sess-char/Chloe", strings.NewReader(`{"status":{"emotion":"angry"},"relationships":{"Hero":{"affection":70,"tension":45}},"turn_index":7}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if len(fake.savedCharacterStates) != 1 {
		t.Fatalf("saved states = %d, want 1", len(fake.savedCharacterStates))
	}
	saved := fake.savedCharacterStates[0]
	if saved.TurnIndex != 7 || !strings.Contains(saved.StatusJSON, "angry") || !strings.Contains(saved.RelationshipsJSON, "affection") {
		t.Fatalf("saved character state = %#v", saved)
	}
	if len(fake.savedCharacterEvents) != 1 || fake.savedCharacterEvents[0].EventType != "manual_patch" {
		t.Fatalf("manual patch event = %#v", fake.savedCharacterEvents)
	}

	req = httptest.NewRequest(http.MethodPatch, "/characters/sess-char/Chloe/speech", strings.NewReader(`{"speech_style":{"default_tone":"dry","speech_notes":"short replies"}}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("speech status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if len(fake.savedCharacterStates) != 2 {
		t.Fatalf("saved states after speech = %d, want 2", len(fake.savedCharacterStates))
	}
	if !strings.Contains(fake.savedCharacterStates[1].SpeechStyleJSON, "dry") {
		t.Fatalf("speech style was not saved: %#v", fake.savedCharacterStates[1])
	}
	if len(fake.savedCharacterEvents) != 2 || fake.savedCharacterEvents[1].EventType != "speech_style_patch" {
		t.Fatalf("speech patch event = %#v", fake.savedCharacterEvents)
	}
}

func TestCharacterDeleteUsesLiveStoreAndWritesAudit(t *testing.T) {
	fake := &narrativeFakeStore{
		characterState: &store.CharacterState{
			ID:            8,
			ChatSessionID: "sess-char",
			CharacterName: "Noise",
			StatusJSON:    `{"emotion":"unknown"}`,
			TurnIndex:     9,
			CreatedAt:     time.Date(2026, 6, 1, 1, 2, 3, 0, time.UTC),
			UpdatedAt:     time.Date(2026, 6, 1, 1, 2, 4, 0, time.UTC),
		},
		characterStates: []store.CharacterState{
			{ID: 8, ChatSessionID: "sess-char", CharacterName: "Noise", TurnIndex: 9},
			{ID: 9, ChatSessionID: "sess-char", CharacterName: "Chloe", TurnIndex: 9},
		},
		characterEvents: []store.CharacterEvent{
			{ID: 1, ChatSessionID: "sess-char", CharacterName: "Noise", EventType: "snapshot"},
			{ID: 2, ChatSessionID: "sess-char", CharacterName: "Chloe", EventType: "snapshot"},
		},
	}
	cfg := config.Default()
	cfg.StoreMode = config.StoreModeMariaDBAuthority
	srv := NewServer(cfg)
	srv.Store = fake
	srv.StoreOpenError = nil

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodDelete, "/characters/sess-char/Noise", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if fake.deletedCharacterName != "Noise" {
		t.Fatalf("deletedCharacterName = %q, want Noise", fake.deletedCharacterName)
	}
	if len(fake.characterStates) != 1 || fake.characterStates[0].CharacterName != "Chloe" {
		t.Fatalf("character state delete was not scoped: %#v", fake.characterStates)
	}
	if len(fake.characterEvents) != 1 || fake.characterEvents[0].CharacterName != "Chloe" {
		t.Fatalf("character events were not scoped: %#v", fake.characterEvents)
	}
	if len(fake.auditLogs) == 0 {
		t.Fatal("expected manual_delete audit log")
	}
	audit := fake.auditLogs[0]
	if audit.EventType != "manual_delete" || audit.TargetType != "character" || audit.TargetID != 8 {
		t.Fatalf("unexpected audit: %#v", audit)
	}
	if !strings.Contains(audit.DetailsJSON, "character_events_deleted") || !strings.Contains(audit.DetailsJSON, "Noise") {
		t.Fatalf("audit details missing character delete history: %s", audit.DetailsJSON)
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["deleted"] != true || resp["audit_written"] != true {
		t.Fatalf("response missing delete/audit proof: %#v", resp)
	}
}

func TestSpeechStylePatchFlowsIntoPrepareTurnPromptWithDistinctTone(t *testing.T) {
	fake := &narrativeFakeStore{
		characterState: &store.CharacterState{
			ID:            9,
			ChatSessionID: "sess-speech-flow",
			CharacterName: "Chloe",
			StatusJSON:    `{"emotion":"focused"}`,
			TurnIndex:     11,
		},
		characterStates: []store.CharacterState{
			{ID: 9, ChatSessionID: "sess-speech-flow", CharacterName: "Chloe", StatusJSON: `{"emotion":"focused"}`, TurnIndex: 11},
		},
		activeStates: []store.ActiveState{
			{ID: 10, ChatSessionID: "sess-speech-flow", StateType: "scene", Content: `{"present_entities":["Chloe"]}`, TurnIndex: 11},
		},
	}
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.Store = fake
	srv.RegisterRoutes(mux)

	patchSpeech := func(body string) {
		req := httptest.NewRequest(http.MethodPatch, "/characters/sess-speech-flow/Chloe/speech", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("speech patch status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
	}
	prepare := func() (string, string) {
		body := `{"chat_session_id":"sess-speech-flow","turn_index":12,"raw_user_input":"How does Chloe answer the same question?","settings":{"max_injection_chars":1200,"injection_enabled":true,"input_context_enabled":false}}`
		req := httptest.NewRequest(http.MethodPost, "/prepare-turn", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		servePreparedTurn(t, srv, rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("prepare-turn status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		var resp map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode prepare-turn response: %v", err)
		}
		pack, ok := resp["injection_pack"].(map[string]any)
		if !ok {
			t.Fatalf("injection_pack missing: %+v", resp)
		}
		return extractionStringFromAny(pack["character_text"]), extractionStringFromAny(resp["injection_text"])
	}

	patchSpeech(`{"speech_style":{"default_tone":"dry","honorific_style":"plain","speech_notes":"short"}}`)
	dryCharacterText, dryInjection := prepare()
	for _, want := range []string{"speech_style", "dry", "plain", "short"} {
		if !strings.Contains(dryCharacterText, want) || !strings.Contains(dryInjection, want) {
			t.Fatalf("dry speech style %q missing from character/injection text:\ncharacter=%s\ninjection=%s", want, dryCharacterText, dryInjection)
		}
	}

	patchSpeech(`{"speech_style":{"default_tone":"warm","honorific_style":"formal","speech_notes":"careful"}}`)
	warmCharacterText, warmInjection := prepare()
	for _, want := range []string{"speech_style", "warm", "formal", "careful"} {
		if !strings.Contains(warmCharacterText, want) || !strings.Contains(warmInjection, want) {
			t.Fatalf("warm speech style %q missing from character/injection text:\ncharacter=%s\ninjection=%s", want, warmCharacterText, warmInjection)
		}
	}
	for _, old := range []string{"dry", "plain", "short"} {
		if strings.Contains(warmCharacterText, old) || strings.Contains(warmInjection, old) {
			t.Fatalf("old speech style %q leaked after second patch:\ncharacter=%s\ninjection=%s", old, warmCharacterText, warmInjection)
		}
	}
	if dryInjection == warmInjection {
		t.Fatalf("same situation should produce distinct prompt text after speech style patch")
	}

	oldClient := proxyHTTPClient
	defer func() { proxyHTTPClient = oldClient }()
	proxyHTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		body := string(raw)
		reply := ""
		switch {
		case strings.Contains(body, "dry") && strings.Contains(body, "plain") && strings.Contains(body, "short"):
			reply = "Dry. Short answer."
		case strings.Contains(body, "warm") && strings.Contains(body, "formal") && strings.Contains(body, "careful"):
			reply = "I will answer carefully in a warm, formal tone."
		default:
			t.Fatalf("proxy prompt did not carry expected speech style: %s", body)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"model":"style-replay","choices":[{"message":{"content":"` + reply + `"}}]}`)),
		}, nil
	})}
	callMainProxy := func(injection string) string {
		req := httptest.NewRequest(http.MethodPost, "/proxy/plugin-main", strings.NewReader(`{
			"endpoint":"https://api.example.com/v1",
			"api_key":"sk-style",
			"model":"style-replay",
			"provider":"openai",
			"messages":[
				{"role":"system","content":"Answer according to the supplied character speech_style."},
				{"role":"user","content":`+strconv.Quote(injection)+`}
			]
		}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("plugin-main status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		var resp map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode plugin-main response: %v", err)
		}
		choices, _ := resp["choices"].([]any)
		if len(choices) == 0 {
			t.Fatalf("plugin-main response missing choices: %+v", resp)
		}
		choice, _ := choices[0].(map[string]any)
		message, _ := choice["message"].(map[string]any)
		return extractionStringFromAny(message["content"])
	}
	dryReply := callMainProxy(dryInjection)
	warmReply := callMainProxy(warmInjection)
	if !strings.Contains(dryReply, "Dry") || !strings.Contains(dryReply, "Short") {
		t.Fatalf("dry reply did not reflect dry/short speech style: %q", dryReply)
	}
	if !strings.Contains(warmReply, "warm") || !strings.Contains(warmReply, "formal") {
		t.Fatalf("warm reply did not reflect warm/formal speech style: %q", warmReply)
	}
	if dryReply == warmReply {
		t.Fatalf("controlled provider replies should differ by speech style")
	}
}

func TestWorldRulesManualCRUDUsesLiveStore(t *testing.T) {
	fake := &narrativeFakeStore{}
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.Store = fake
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodPatch, "/world-rules/7", strings.NewReader(`{"scope":"location","scope_name":"Archive","value":"The cellar rule changed.","source_turn":10}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if len(fake.worldRulePatches) != 1 || fake.worldRulePatches[0]["scope"] != "location" || fake.worldRulePatches[0]["scope_name"] != "Archive" || fake.worldRulePatches[0]["source_turn"] != 10 || !strings.Contains(fmt.Sprint(fake.worldRulePatches[0]["value_json"]), "cellar") {
		t.Fatalf("world rule patch = %#v", fake.worldRulePatches)
	}

	req = httptest.NewRequest(http.MethodPatch, "/world-rules/7/trust", strings.NewReader(`{"pinned":true,"suppressed":false,"user_corrected":true}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("trust status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if fake.worldRuleTrustPatch["pinned"] != true || fake.worldRuleTrustPatch["suppressed"] != false || fake.worldRuleTrustPatch["user_corrected"] != true {
		t.Fatalf("world rule trust patch = %#v", fake.worldRuleTrustPatch)
	}

	req = httptest.NewRequest(http.MethodDelete, "/world-rules/7", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if fake.deletedWorldRuleID != 7 {
		t.Fatalf("deletedWorldRuleID = %d, want 7", fake.deletedWorldRuleID)
	}
}

func TestWorldRulesInheritedIncludesSessionScopedRules(t *testing.T) {
	now := time.Date(2026, 6, 25, 12, 0, 0, 0, time.UTC)
	fake := &narrativeFakeStore{
		worldRules: []store.WorldRule{
			{ID: 1, ChatSessionID: "sess-world", Scope: "root", Category: "cosmology", Key: "cassia_created_world", ValueJSON: `{"rule":"Cassia ordered chaos into the world."}`, UpdatedAt: now},
			{ID: 2, ChatSessionID: "sess-world", Scope: "session", ScopeName: "Cassia Doctrine", Category: "cosmology", Key: "apostles_borrow_divine_power", ValueJSON: `{"rule":"Apostles borrow divine power against monsters."}`, UpdatedAt: now},
			{ID: 3, ChatSessionID: "sess-world", Scope: "session", Category: "hidden", Key: "suppressed_rule", Suppressed: true, UpdatedAt: now},
			{ID: 4, ChatSessionID: "other", Scope: "session", Category: "other", Key: "other_session_rule", UpdatedAt: now},
		},
	}
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.Store = fake
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodGet, "/world-rules/sess-world/inherited?active_scope=root", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("inherited status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	var body struct {
		Status     string           `json:"status"`
		ScopeChain []string         `json:"scope_chain"`
		Rules      []map[string]any `json:"rules"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Status != "ok" {
		t.Fatalf("status = %q", body.Status)
	}
	if !reflect.DeepEqual(body.ScopeChain, []string{"root", "session"}) {
		t.Fatalf("scope chain = %#v, want root+session", body.ScopeChain)
	}
	if len(body.Rules) != 2 {
		t.Fatalf("rules = %d, want 2: %#v", len(body.Rules), body.Rules)
	}
	var sawSession bool
	for _, rule := range body.Rules {
		if rule["scope"] == "session" && rule["key"] == "apostles_borrow_divine_power" {
			sawSession = true
			if rule["inherited"] != true {
				t.Fatalf("session rule should be marked inherited under root active scope: %#v", rule)
			}
		}
	}
	if !sawSession {
		t.Fatalf("session scoped rule missing from inherited response: %#v", body.Rules)
	}
}

func TestStorylineAndWorldRuleReadExposeFreshnessFields(t *testing.T) {
	now := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	fake := &narrativeFakeStore{
		storylines: []store.Storyline{
			{
				ID:                  1,
				ChatSessionID:       "sess-fresh",
				Name:                "Rooftop Promise",
				Status:              "active",
				Confidence:          0.82,
				EvidenceCount:       4,
				LastEvidenceTurn:    11,
				KeyPointsJSON:       `[" clue ","clue","Clue"]`,
				OngoingTensionsJSON: `["answer pending","answer pending"," answer pending "]`,
				LastTurn:            12,
				UpdatedAt:           now,
			},
		},
		worldRules: []store.WorldRule{
			{
				ID:            2,
				ChatSessionID: "sess-fresh",
				Scope:         "root",
				Category:      "custom",
				Key:           "The archive cellar stays locked.",
				SourceTurn:    12,
				UpdatedAt:     now,
			},
		},
	}
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.Store = fake
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodGet, "/storylines/sess-fresh", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("storylines status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var storylineResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &storylineResp); err != nil {
		t.Fatalf("decode storylines: %v", err)
	}
	storylines, _ := storylineResp["storylines"].([]any)
	if len(storylines) != 1 {
		t.Fatalf("storyline count = %d, want 1: %#v", len(storylines), storylineResp)
	}
	storyline := storylines[0].(map[string]any)
	if storyline["last_turn"] != float64(12) || strings.TrimSpace(fmt.Sprint(storyline["updated_at"])) == "" {
		t.Fatalf("storyline freshness fields missing: %#v", storyline)
	}
	if storyline["confidence"] != float64(0.82) || storyline["evidence_count"] != float64(4) || storyline["last_evidence_turn"] != float64(11) {
		t.Fatalf("storyline quality fields missing: %#v", storyline)
	}
	if storyline["last_observed_turn"] != float64(11) || storyline["stale_after_turns"] != float64(6) {
		t.Fatalf("storyline stale snapshot fields missing: %#v", storyline)
	}
	if storyline["key_points_json"] != `["clue"]` || storyline["ongoing_tensions_json"] != `["answer pending"]` {
		t.Fatalf("storyline read path did not normalize key/tension lists: %#v", storyline)
	}

	req = httptest.NewRequest(http.MethodGet, "/world-rules/sess-fresh", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("world-rules status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var worldResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &worldResp); err != nil {
		t.Fatalf("decode world-rules: %v", err)
	}
	items, _ := worldResp["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("world-rule count = %d, want 1: %#v", len(items), worldResp)
	}
	rule := items[0].(map[string]any)
	if rule["source_turn"] != float64(12) || strings.TrimSpace(fmt.Sprint(rule["updated_at"])) == "" {
		t.Fatalf("world-rule freshness fields missing: %#v", rule)
	}
}

func TestNarrativeRoutesErrNotEnabledFallback(t *testing.T) {
	fake := &narrativeFakeStore{errNotEnabled: true}
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.Store = fake
	srv.RegisterRoutes(mux)

	tests := []string{
		"/storylines/sess-1",
		"/world-rules/sess-1",
		"/world-rules/sess-1/inherited",
		"/characters/sess-1",
		"/characters/sess-1/Alice",
		"/characters/sess-1/Alice/events",
		"/pending-threads/sess-1",
		"/episodes/sess-1",
		"/session-state/sess-1",
	}

	for _, path := range tests {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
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
				t.Errorf("status = %v, want ok", resp["status"])
			}
		})
	}
}

func TestActiveScopeHandlerStoreBacked(t *testing.T) {
	fake := &narrativeFakeStore{
		storylines: []store.Storyline{
			{ID: 1, ChatSessionID: "sess-1", Name: "Arc 1", Status: "active"},
		},
		worldRules: []store.WorldRule{
			{ID: 1, ChatSessionID: "sess-1", Scope: "global", Category: "magic", Key: "mana"},
		},
		characterStates: []store.CharacterState{
			{ID: 1, ChatSessionID: "sess-1", CharacterName: "Alice", TurnIndex: 5},
		},
		pendingThreads: []store.PendingThread{
			{ID: 1, ChatSessionID: "sess-1", ThreadKey: "hook-1", Status: "open"},
		},
		activeStates: []store.ActiveState{
			{ID: 1, ChatSessionID: "sess-1", StateType: "scene_state", Content: `{\"loc\":\"temple\"}`, TurnIndex: 7},
		},
		episodeSummaries: []store.EpisodeSummary{
			{ID: 1, ChatSessionID: "sess-1", FromTurn: 1, ToTurn: 10, SummaryText: "Alice arrives."},
		},
	}
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.Store = fake
	srv.RegisterRoutes(mux)

	tests := []struct {
		path        string
		wantCode    int
		wantSource  string
		wantPresent []string
		wantAbsent  []string
	}{
		{
			path:        "/session/sess-1/active-scope",
			wantCode:    http.StatusOK,
			wantSource:  "default",
			wantPresent: []string{"active_scope", "scope_chain", "updated_at"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != tt.wantCode {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tt.wantCode, rec.Body.String())
			}
			var resp map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if resp["status"] != "ok" {
				t.Errorf("status = %v, want ok", resp["status"])
			}
			if tt.wantSource != "" && resp["source"] != tt.wantSource {
				t.Errorf("source = %v, want %v", resp["source"], tt.wantSource)
			}
			for _, field := range tt.wantPresent {
				if _, ok := resp[field]; !ok {
					t.Errorf("missing field %s", field)
				}
			}
			for _, field := range tt.wantAbsent {
				if _, ok := resp[field]; ok {
					t.Errorf("unexpected field %s", field)
				}
			}
			if tt.path == "/session/sess-1/active-scope" && resp["active_scope"] != "root" {
				t.Errorf("active_scope = %v, want root", resp["active_scope"])
			}
		})
	}
}

func TestActiveScopeHandlerErrNotEnabledFallback(t *testing.T) {
	fake := &narrativeFakeStore{errNotEnabled: true}
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.Store = fake
	srv.RegisterRoutes(mux)

	tests := []struct {
		path             string
		wantPacketStatus string
		wantStateStatus  string
	}{
		{path: "/session/sess-1/active-scope"},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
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
				t.Errorf("status = %v, want ok", resp["status"])
			}
			if tt.wantStateStatus != "" {
				if resp["state_status"] != tt.wantStateStatus {
					t.Errorf("state_status = %v, want %v", resp["state_status"], tt.wantStateStatus)
				}
			}
			if tt.wantPacketStatus != "" {
				if resp["packet_status"] != tt.wantPacketStatus {
					t.Errorf("packet_status = %v, want %v", resp["packet_status"], tt.wantPacketStatus)
				}
			}
		})
	}
}
