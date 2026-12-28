package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func TestSessionCompareStoreBacked(t *testing.T) {
	now := time.Now().UTC()
	fake := &narrativeFakeStore{
		sessions: []store.SessionSummary{
			{ChatSessionID: "sess-1"},
		},
		chatLogs: []store.ChatLog{
			{ID: 1, ChatSessionID: "sess-1", TurnIndex: 1, Role: "user"},
		},
		memories: []store.Memory{
			{ID: 1, ChatSessionID: "sess-1", TurnIndex: 1},
		},
		evidence: []store.DirectEvidence{
			{ID: 1, ChatSessionID: "sess-1", EvidenceText: "Alice entered the archive."},
		},
		kgTriples: []store.KGTriple{
			{ID: 1, ChatSessionID: "sess-1", Subject: "Alice", Predicate: "entered", Object: "archive"},
		},
		storylines: []store.Storyline{
			{ID: 1, ChatSessionID: "sess-1", Name: "Archive arrival", Status: "active", CurrentContext: "Archive arrival", KeyPointsJSON: `["arc"]`, OngoingTensionsJSON: `["answer pending"]`, Confidence: 0.8, EvidenceCount: 2, LastEvidenceTurn: 8, FirstTurn: 4, LastTurn: 8, UpdatedAt: now},
		},
		worldRules: []store.WorldRule{
			{ID: 1, ChatSessionID: "sess-1", Key: "archive_rules"},
		},
		characterStates: []store.CharacterState{
			{ID: 1, ChatSessionID: "sess-1", CharacterName: "Alice"},
		},
		pendingThreads: []store.PendingThread{
			{ID: 1, ChatSessionID: "sess-1", ThreadKey: "door", Status: "open"},
		},
		activeStates: []store.ActiveState{
			{ID: 1, ChatSessionID: "sess-1", StateType: "scene_state"},
		},
		canonicalStateLayers: []store.CanonicalStateLayer{
			{ID: 1, ChatSessionID: "sess-1", LayerType: "scene_state"},
		},
		episodeSummaries: []store.EpisodeSummary{
			{ID: 1, ChatSessionID: "sess-1", FromTurn: 1, ToTurn: 8, SummaryText: "Alice explores the archive.", KeyEntities: "Alice"},
			{ID: 2, ChatSessionID: "sess-1", FromTurn: 9, ToTurn: 12, SummaryText: "Bob waits outside.", KeyEntities: "Bob"},
		},
		resumePack: &store.ResumePack{
			PackStatus: "ok",
			Chapter: &store.ChapterSummary{
				ID:           10,
				FromTurn:     1,
				ToTurn:       12,
				ChapterTitle: "Archive Gate",
				SummaryText:  "Alice explores the archive.",
			},
		},
	}
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.Store = fake
	srv.RegisterRoutes(mux)

	getTests := []string{
		"/sessions/compare?session_ids=sess-1,sess-2&preview_limit=5",
	}
	for _, path := range getTests {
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
				t.Fatalf("status = %v, want ok", resp["status"])
			}
			if _, ok := resp["store_status"]; ok {
				t.Fatalf("store_status should be omitted on Python-compatible compare response: %#v", resp)
			}
		})
	}
}

func TestRemainingReadPlaceholdersErrNotEnabledFallback(t *testing.T) {
	fake := &narrativeFakeStore{errNotEnabled: true}
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.Store = fake
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodGet, "/sessions/compare", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["status"] != "error" || resp["detail"] != "At least 2 session_ids are required." {
		t.Fatalf("unexpected compare fallback response: %#v", resp)
	}
}
