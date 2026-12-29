package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/dto"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

func answerEmbeddingsForTest(t *testing.T, status int, body string) *int {
	t.Helper()
	calls := 0
	old := proxyHTTPClient
	proxyHTTPClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: status, Status: http.StatusText(status), Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	t.Cleanup(func() { proxyHTTPClient = old })
	return &calls
}

func TestNormalizeScopeRefusesContradictions(t *testing.T) {
	for _, tc := range []struct {
		req adminSessionNormalizeRequest
		ok  bool
	}{
		{adminSessionNormalizeRequest{}, true},
		{adminSessionNormalizeRequest{FromTurn: 3}, true},
		{adminSessionNormalizeRequest{ToTurn: 3, VectorOnly: true}, true},
		{adminSessionNormalizeRequest{FromTurn: 3, ToTurn: 3, RedoTurns: true}, true},
		{adminSessionNormalizeRequest{FromTurn: 4, ToTurn: 3}, false},
		{adminSessionNormalizeRequest{FromTurn: -1}, false},
		{adminSessionNormalizeRequest{FromTurn: 1, ReplayFromTurn: 1}, false},
		{adminSessionNormalizeRequest{RedoTurns: true}, false},
		{adminSessionNormalizeRequest{FromTurn: 3, RedoTurns: true}, false},
		{adminSessionNormalizeRequest{FromTurn: 3, ToTurn: 4, RedoTurns: true, VectorOnly: true}, false},
	} {
		if got := tc.req.scopeError(); (got == "") != tc.ok {
			t.Fatalf("scopeError(%+v) = %q, want ok=%v", tc.req, got, tc.ok)
		}
	}
	srv := turnEditTestServer(&turnRecordingStore{})
	rec := httptest.NewRecorder()
	srv.handleAdminSessionNormalize(rec, httptest.NewRequest(http.MethodPost, "/admin/session-normalize", strings.NewReader(`{"chat_session_id":"s","from_turn":5,"to_turn":2}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("backwards range status = %d: %s", rec.Code, rec.Body)
	}
}

func TestNormalizeRangeDerivesOnlyItsMissingTurns(t *testing.T) {
	const sid = "sess-range"
	run := func(req adminSessionNormalizeRequest) (*canonicalRawReplaySessionNormalizeStore, map[string]any) {
		t.Helper()
		worker := &memoryAdmissionWorkerStore{Store: store.NewNoopStore()}
		for turn := 1; turn <= 4; turn++ {
			worker.logs = append(worker.logs,
				store.ChatLog{ChatSessionID: sid, TurnIndex: turn, Role: "user", Content: "The traveler reaches the gate."},
				store.ChatLog{ChatSessionID: sid, TurnIndex: turn, Role: "assistant", Content: "The guard refuses entry until dawn."})
		}
		fake := &canonicalRawReplaySessionNormalizeStore{memoryAdmissionWorkerStore: worker, sources: map[string]*store.MemorySourceRevision{}}
		cfg := config.Default()
		cfg.StoreMode = config.StoreModeMariaDBAuthority
		srv := NewServer(cfg)
		srv.Store, srv.StoreOpenError = fake, nil
		req.SkipReindex = !req.VectorOnly
		req.ClientMeta = map[string]any{"critic": map[string]any{
			"api_key": "k", "endpoint": "https://api.example.com/v1", "model": "critic", "provider": "openai", "timeout_ms": 45000,
		}}
		result, err := srv.runAdminSessionNormalize(context.Background(), sid, req, nil)
		if err != nil {
			t.Fatal(err)
		}
		return fake, result
	}
	content := criticWireJSONForTest(map[string]any{"turn_summary": "The guard refused entry until dawn.", "importance_score": 6})
	calls := answerEmbeddingsForTest(t, http.StatusOK, mustCompactJSON(map[string]any{
		"choices": []any{map[string]any{"message": map[string]any{"content": content}}},
	}))

	fake, result := run(adminSessionNormalizeRequest{FromTurn: 2, ToTurn: 3})
	turns := []int{}
	for _, admission := range fake.admissions {
		turns = append(turns, admission.TurnIndex)
	}
	if !reflect.DeepEqual(turns, []int{2, 3}) || result["from_turn"] != 2 || result["to_turn"] != 3 {
		t.Fatalf("admitted turns = %v, result = %+v", turns, result["rescan"])
	}

	*calls = 0
	fake, result = run(adminSessionNormalizeRequest{FromTurn: 9})
	if *calls != 0 || len(fake.admissions) != 0 || mapFromAny(result["rescan"])["reason"] != "no_stored_turns_in_range" {
		t.Fatalf("an empty range fell back to the session: calls=%d rescan=%+v", *calls, result["rescan"])
	}

	user, assistant := "u", "a"
	fake, result = run(adminSessionNormalizeRequest{VectorOnly: true, RepairEntries: []dto.ChatLogRepairEntryRequest{{TurnIndex: 1, UserContent: &user, AssistantContent: &assistant}}})
	if *calls != 0 || len(fake.admissions) != 0 || result["vector_only"] != true || mapFromAny(result["reindex"])["status"] == "skipped" {
		t.Fatalf("vector-only touched more than vectors: calls=%d result=%+v", *calls, result)
	}
}

func TestRedoTurnsClearsEachTurnOfTheRangeAlone(t *testing.T) {
	fake := &turnEditFakeStore{adminEpisodeBackfillStore: &adminEpisodeBackfillStore{turnRecordingStore: &turnRecordingStore{}}}
	for turn := 3; turn <= 6; turn++ {
		fake.logs = append(fake.logs, store.ChatLog{TurnIndex: turn, Role: "user", Content: "stored user"})
		if turn != 5 {
			fake.logs = append(fake.logs, store.ChatLog{TurnIndex: turn, Role: "assistant", Content: "stored reply"})
		}
	}
	later := store.HistoricalTurnReviewItem{Kind: "pending_thread", TurnIndex: 3, OtherTurn: 6, Reason: "changed_later"}
	fake.review = map[int][]store.HistoricalTurnReviewItem{3: {later, {Kind: "storyline", TurnIndex: 3, OtherTurn: 4}}}
	srv := turnEditTestServer(fake)
	entries := []dto.ChatLogRepairEntryRequest{
		{TurnIndex: 4, UserContent: strPtr("risu user"), AssistantContent: strPtr("risu reply")},
		{TurnIndex: 6, UserContent: strPtr("outside"), AssistantContent: strPtr("outside")},
	}
	req := adminSessionNormalizeRequest{FromTurn: 3, ToTurn: 5, RedoTurns: true, MaxItems: 1}.scoped()
	if req.MaxItems != 0 {
		t.Fatal("a limit would leave cleared turns without memories")
	}
	result, err := srv.normalizeTurnEdits(context.Background(), "sess", req, entries, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(result["edited_turns"], []int{3, 4}) || len(fake.edits) != 2 || len(fake.replayFrom) != 0 {
		t.Fatalf("result = %+v, edits = %+v", result, fake.edits)
	}
	if fake.edits[0].UserContent != "stored user" || fake.edits[1].AssistantContent != "risu reply" {
		t.Fatalf("edits = %+v", fake.edits)
	}
	if skipped := result["skipped"].([]map[string]any); len(skipped) != 1 || skipped[0]["turn_index"] != 5 {
		t.Fatalf("skipped = %+v, want the turn without a reply", skipped)
	}
	if !reflect.DeepEqual(result["review_items"], []store.HistoricalTurnReviewItem{later}) {
		t.Fatalf("review_items = %+v, want only what a later turn shares", result["review_items"])
	}

	req.DryRun = true
	if dry, _ := srv.normalizeTurnEdits(context.Background(), "sess", req, entries, nil, nil); len(fake.edits) != 2 || !reflect.DeepEqual(dry["candidates"], []int{3, 4}) {
		t.Fatalf("dry run = %+v, edits = %d", dry, len(fake.edits))
	}
}

func TestReindexRangeLeavesOtherTurnsOut(t *testing.T) {
	const sid = "sess-reindex-range"
	extraction := map[string]any{"turn_summary": "The brass key remains on the table.", "importance_score": 6}
	st := newAdminCanonicalReplayTestStore(sid, 3, extraction)
	srv := NewServer(config.Default())
	srv.Store = st
	for _, tc := range []struct {
		turns normalizeTurnRange
		want  int
	}{{normalizeTurnRange{}, 1}, {normalizeTurnRange{From: 3, To: 3}, 1}, {normalizeTurnRange{To: 2}, 0}, {normalizeTurnRange{From: 4}, 0}} {
		candidates, _, _, err := srv.adminCanonicalMemoryReplayCandidates(context.Background(), sid, 0, tc.turns)
		found := len(candidates)
		if err != nil || found != tc.want {
			t.Fatalf("range %+v = %d candidates (%v), want %d", tc.turns, found, err, tc.want)
		}
	}
	rules := []store.WorldRule{{SourceTurn: 1}, {SourceTurn: 3}}
	if got := (normalizeTurnRange{From: 2}).keepWorldRules(rules); len(got) != 1 || got[0].SourceTurn != 3 {
		t.Fatalf("world rules = %+v", got)
	}
}

func TestEmbeddingTestReportsTheProvidersReason(t *testing.T) {
	post := func(body string) map[string]any {
		t.Helper()
		srv := NewServer(config.Default())
		rec := httptest.NewRecorder()
		srv.handleEmbeddingTest(rec, httptest.NewRequest(http.MethodPost, "/embedding/test", strings.NewReader(body)))
		if strings.Contains(rec.Body.String(), "sk-secret") {
			t.Fatal("the answer repeats the API key")
		}
		var got map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	const settings = `{"provider":"custom","api_key":"sk-secret","endpoint":"https://embed.example.com/v1/embeddings","model":"m","timeout_ms":5000}`

	calls := answerEmbeddingsForTest(t, http.StatusNotFound, `{"error":{"message":"No endpoints found for m. sk-secret","code":404}}`)
	if got := post(settings); got["status"] != "error" || !strings.Contains(stringFromMap(got, "error"), ": No endpoints found for m.") || *calls != 1 {
		t.Fatalf("failed call = %+v after %d calls", got, *calls)
	}
	answerEmbeddingsForTest(t, http.StatusOK, `{"model":"m-1","data":[{"embedding":[0.1,0.2,0.3]}]}`)
	if got := post(settings); got["status"] != "ok" || intFromAny(got["dimensions"], 0) != 3 || got["response_model"] != "m-1" {
		t.Fatalf("good call = %+v", got)
	}
	calls = answerEmbeddingsForTest(t, http.StatusOK, `{}`)
	if got := post(`{"provider":"custom"}`); got["code"] != "embedding_config_incomplete" || *calls != 0 {
		t.Fatalf("incomplete settings = %+v after %d calls", got, *calls)
	}
	answerEmbeddingsForTest(t, http.StatusOK, `{"data":[{"embedding":["a"]}]}`)
	if got := post(settings); got["status"] != "error" || got["code"] != "embedding_call_failed" || got["error"] == "" {
		t.Fatalf("an embedding without numbers = %+v", got)
	}
	if got := post(`{`); !strings.Contains(jsonText(t, got), "unexpected EOF") {
		t.Fatalf("broken request = %+v", got)
	}
}
