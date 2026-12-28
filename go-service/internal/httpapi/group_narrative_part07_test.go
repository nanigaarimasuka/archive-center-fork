package httpapi

import (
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

func TestChapterSummaryStoreAndExportContract(t *testing.T) {
	cs := store.ChapterSummary{
		ID:                      1,
		ChatSessionID:           "sess-p174",
		FromTurn:                1,
		ToTurn:                  60,
		ChapterIndex:            1,
		ChapterTitle:            "Gate",
		SummaryText:             "Alice opens the gate.",
		OpenLoopsJSON:           `["gate"]`,
		RelationshipChangesJSON: `["Alice trusts Bob"]`,
		WorldChangesJSON:        `["gate opens"]`,
		CallbackCandidatesJSON:  `["sealed ledger"]`,
		ResumeText:              "Resume for turns 1-60.",
		EmbeddingVector:         "vec",
		EmbeddingModel:          "model",
	}
	if cs.ChatSessionID != "sess-p174" || cs.FromTurn != 1 || cs.ToTurn != 60 {
		t.Fatalf("ChapterSummary contract fields mismatch: %+v", cs)
	}
	rp := store.ResumePack{Chapter: &cs}
	if rp.Chapter == nil || rp.Chapter.ChapterTitle != "Gate" {
		t.Fatalf("ResumePack.Chapter link broken")
	}
}

func TestEpisodeRegenerateReplacesExistingRange(t *testing.T) {
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.Cfg.StoreMode = config.StoreModeMariaDBAuthority
	fake := &narrativeFakeStore{
		chatLogs: []store.ChatLog{
			{ID: 1, ChatSessionID: "sess-regen", TurnIndex: 1, Role: "user", Content: "Alice reaches the broken bridge.", CreatedAt: time.Unix(10, 0)},
			{ID: 2, ChatSessionID: "sess-regen", TurnIndex: 2, Role: "assistant", Content: "Bob repairs a cable while the bridge remains unsafe.", CreatedAt: time.Unix(11, 0)},
		},
		episodeSummaries: []store.EpisodeSummary{
			{ID: 7, ChatSessionID: "sess-regen", FromTurn: 1, ToTurn: 2, SummaryText: "old truncated episode"},
		},
	}
	srv.Store = fake
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodPost, "/episodes/regenerate", strings.NewReader(`{"chat_session_id":"sess-regen","from_turn":1,"to_turn":2}`))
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
	if resp["status"] != "ok" || resp["code"] != "episode_regenerated" || resp["saved"] != true {
		t.Fatalf("expected regenerated ok response, got %#v", resp)
	}
	if got := fmt.Sprint(fake.deletedEpisodeRanges); !strings.Contains(got, "sess-regen:1:2") {
		t.Fatalf("range delete not recorded: %s", got)
	}
	if len(fake.savedEpisodeSummaries) != 1 {
		t.Fatalf("savedEpisodeSummaries = %d, want 1", len(fake.savedEpisodeSummaries))
	}
	if strings.Contains(fake.savedEpisodeSummaries[0].SummaryText, "old truncated") {
		t.Fatalf("regenerated summary kept old text: %+v", fake.savedEpisodeSummaries[0])
	}
}

func TestEpisodeDeleteRemovesByID(t *testing.T) {
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.Cfg.StoreMode = config.StoreModeMariaDBAuthority
	fake := &narrativeFakeStore{
		episodeSummaries: []store.EpisodeSummary{
			{ID: 42, ChatSessionID: "sess-del", FromTurn: 1, ToTurn: 2, SummaryText: "delete me"},
		},
	}
	srv.Store = fake
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodDelete, "/episodes/42", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["status"] != "ok" || resp["deleted"] != true || fake.deletedEpisodeID != 42 {
		t.Fatalf("delete response/store mismatch: resp=%#v deleted=%d", resp, fake.deletedEpisodeID)
	}
	if len(fake.episodeSummaries) != 0 {
		t.Fatalf("episode not removed: %+v", fake.episodeSummaries)
	}
}

func TestChapterExportAndSnapshotSurfacesIncludeChapters(t *testing.T) {
	mux := http.NewServeMux()
	srv := setupTestServer()
	fake := &narrativeFakeStore{
		chapterSummaries: []store.ChapterSummary{
			{ChatSessionID: "sess-exp", FromTurn: 1, ToTurn: 60, ChapterIndex: 1, ChapterTitle: "Gate", SummaryText: "Open.", ResumeText: "Resume."},
		},
	}
	srv.Store = fake
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodGet, "/sessions/sess-exp/export", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("export status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var exp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &exp); err != nil {
		t.Fatalf("decode export: %v", err)
	}
	contract, ok := exp["portability_contract"].(map[string]any)
	if !ok {
		t.Fatalf("portability_contract missing")
	}
	portable, ok := contract["portable_units"].([]any)
	if !ok {
		t.Fatalf("portable_units missing")
	}
	found := false
	for _, u := range portable {
		if u == "chapter_summaries" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("chapter_summaries not in portable_units: %v", portable)
	}
	if _, ok := exp["chapter_summaries"]; !ok {
		t.Fatalf("chapter_summaries missing in export response")
	}

	req2 := httptest.NewRequest(http.MethodGet, "/session-state/sess-exp", nil)
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("state status = %d, want 200: %s", rec2.Code, rec2.Body.String())
	}
	var st map[string]any
	if err := json.Unmarshal(rec2.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	if _, ok := st["chapter_summaries"]; !ok {
		t.Fatalf("chapter_summaries missing in session state")
	}
}
