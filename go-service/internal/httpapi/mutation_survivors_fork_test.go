package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func TestHowADiscoveryEnds(t *testing.T) {
	found, seen := []map[string]any{{"id": 1}}, []any{"a"}
	for _, test := range []struct {
		d                                 sourceDiscovery
		conflicts, uncertainties, missing int
		want                              string
	}{
		{sourceDiscovery{saturated: true, candidates: found, observations: seen}, 0, 3, 0, "ready_for_admission coverage_saturation"},
		{sourceDiscovery{saturated: true, observations: seen}, 0, 0, 0, "insufficient_source_coverage insufficient_source_coverage"},
		{sourceDiscovery{saturated: true, candidates: found, observations: seen}, 0, 0, 1, "insufficient_source_coverage insufficient_source_coverage"},
		{sourceDiscovery{saturated: true, candidates: found, observations: seen}, 1, 0, 0, "awaiting_exception_review exception_review_required"},
		{sourceDiscovery{observations: seen}, 0, 1, 0, "awaiting_exception_review exception_review_required"},
		{sourceDiscovery{observations: seen, extractionCutOff: true, timedOut: true}, 1, 1, 0, "insufficient_source_coverage analysis_backlog_remaining"},
		{sourceDiscovery{observations: seen, timedOut: true}, 1, 1, 0, "insufficient_source_coverage operational_limit_reached"},
		{sourceDiscovery{}, 1, 1, 0, "insufficient_source_coverage search_provider_required"},
		{sourceDiscovery{input: store.SourceDiscoveryInput{Sources: make([]store.SourceDiscoverySource, 1)}}, 1, 1, 0, "blocked_by_access_policy all_sources_blocked_or_failed"},
	} {
		if state, reason := test.d.state(test.conflicts, test.uncertainties, test.missing); state+" "+reason != test.want {
			t.Errorf("%d conflicts, %d uncertainties, %d missing: %s %s, want %s", test.conflicts, test.uncertainties, test.missing, state, reason, test.want)
		}
	}
}

func TestExternalStatusValuesNeedAnOwner(t *testing.T) {
	value := func(key, scope, id string) statusExternalRuntimeValue {
		return statusExternalRuntimeValue{StatusKey: key, OwnerScope: scope, OwnerID: id, ValueJSON: json.RawMessage("1")}
	}
	got := statusNormalizeExternalValues([]statusExternalRuntimeValue{value("hp", "character", ""), value("hp", "", "mina"), value("", "character", "mina"), value(" hp ", "character", " mina ")})
	if len(got) != 1 || got[0].StatusKey != "hp" || got[0].OwnerID != "mina" {
		t.Errorf("%+v", got)
	}
}

func TestWhatIsSaidAboutACopiedSession(t *testing.T) {
	for status, want := range map[string]string{"copied": "copy_phase_only", "resumed": "resume_current_state_revalidated"} {
		warnings := (&Server{}).finishSessionMigration(store.SessionMigrationCompleteRequest{}, &store.SessionMigrationResumeContext{}, &store.SessionMigrationCompleteResult{Status: status})
		if !strings.HasPrefix(warnings[0], want) || (status != "copied") != (len(warnings) == 1) {
			t.Errorf("%s: %q", status, warnings)
		}
	}
}

func TestEmbeddingRefusalIsToldInTheProvidersWords(t *testing.T) {
	for _, test := range []struct {
		status       int
		answer, want string
	}{
		{404, `{"error":{"message":" retired model "}}`, "404 it: retired model"},
		{404, `{"error":{"message":"` + strings.Repeat("가", 400) + `"}}`, "404 it: " + strings.Repeat("가", 297) + "..."},
		{401, `{"error":{"message":"wrong key k-123"}}`, "401 it: wrong key [redacted]"},
		{404, `{"error":{"message":"Not Found"}}`, "404 it"}, {404, "{}", "404 it"}, {404, "", "404 it"}, {404, "<html>", "404 it"}, {404, "[1]", "404 it"}, {404, "null", "404 it"},
		{599, "{}", "599 it"},
	} {
		err := newEmbeddingStatusError(&http.Response{StatusCode: test.status, Status: fmt.Sprint(test.status, " it")}, []byte(test.answer), " k-123 ")
		if err.code != test.status || err.Error() != "embedding upstream returned "+test.want {
			t.Errorf("%d %s: %d %s", test.status, test.answer, err.code, err)
		}
	}
}

func TestStatusesThatAreNoAnswer(t *testing.T) {
	for _, provider := range [][2]string{{"custom", "https://b.example/v1/responses"}, {"custom", "https://b.example/v1"}} {
		for _, status := range []int{199, 300} {
			answerWith(t, fmt.Sprintf(`%d {"choices":[{"message":{"content":"ok"}}],"output_text":"ok"}`, status))
			if _, got, err := askOnce(proxyRequest(provider[0], provider[1], "m"), publisherPolicy); got != status || err == nil {
				t.Errorf("%s: %d %v", provider[1], got, err)
			}
		}
	}
	// Only a refused request is asked again with the older limit, not one that failed.
	req := proxyRequest("custom", "https://b.example/v1", "m")
	req.ExtraBodyJSON = strPtr(`{"max_completion_tokens":900}`)
	answerWith(t, `500 {"error":{"message":"Unsupported parameter: max_completion_tokens"}}`)
	if _, status, err := callProxyProviderOnce(t.Context(), req, publisherPolicy, newLLMRetryBudget(1)); status != 500 || err == nil {
		t.Errorf("%d %v", status, err)
	}
}

func TestDeepSeekThinkingIsOnlyForDeepSeek(t *testing.T) {
	for transport, want := range map[string]any{"deepseek": "high", "other": nil} {
		effort := "high"
		call := &proxyOpenAILikeCall{provider: "x", model: "deepseek-v4", body: map[string]any{}}
		call.req.ReasoningEffort = &effort
		if call.setReasoning(transport); call.body["reasoning_effort"] != want {
			t.Errorf("%s: %v", transport, call.body)
		}
	}
}

func TestExplorerNamesTheRefusedRoute(t *testing.T) {
	for path, want := range map[string]string{
		"PATCH /explorer/direct-evidence/7":           "PATCH /explorer/direct-evidence/{record_id} is not",
		"PATCH /explorer/direct-evidence/7/tombstone": "PATCH /explorer/direct-evidence/{record_id}/tombstone is not",
	} {
		method, url, _ := strings.Cut(path, " ")
		if code, answer := explorerCall(t, newExplorerStore(), nil, method, url, `{"chat_session_id":"s"}`); code != 503 || !strings.HasPrefix(fmt.Sprint(answer["error"]), want) {
			t.Errorf("%s: %d %v", path, code, answer)
		}
	}
}

func TestEvidenceVectorFollowsWhetherItIsUsed(t *testing.T) {
	for body, changed := range map[string]bool{
		`"tombstoned":true`: true, `"tombstoned":false`: false, `"evidence_text":"b"`: true, `"evidence_text":"a"`: false, `"committed_gate":"x"`: false,
	} {
		st := newExplorerStore()
		st.evidence = []store.DirectEvidence{{ID: 7, ChatSessionID: "s", EvidenceText: "a"}}
		code, answer := explorerCall(t, explorerRows{st}, nil, "PATCH", "/explorer/direct-evidence/7", `{"chat_session_id":"s",`+body+`}`)
		if same := reflect.DeepEqual(answer["vector_sync"], parseJSONMap(jsonText(t, vectorTextUnchanged()))); code != 200 || same == changed {
			t.Errorf("%s: %d %v", body, code, answer)
		}
	}
}

// onlySources knows the sources of a turn but cannot keep work for later.
type onlySources struct {
	store.Store
	store.ActiveSourceRevisionLister
}

func TestVectorWorkNeedsAPlaceToKeepIt(t *testing.T) {
	got := (&Server{Store: onlySources{Store: store.NewNoopStore()}}).enqueueEditedMemoryVector(t.Context(), "s", store.Memory{ID: 7, TurnIndex: 4, SummaryJSON: "{}"}, time.Now())
	if got["reason"] != "durable_vector_sync_unavailable" {
		t.Errorf("%v", got)
	}
}

func TestDeletedMemoryTellsWhetherItHadAVector(t *testing.T) {
	for embedding, want := range map[string]bool{" ": false, "[1]": true} {
		st := newExplorerStore()
		st.memories = []store.Memory{{ID: 7, ChatSessionID: "s", Embedding: embedding}}
		explorerCall(t, explorerRows{st}, nil, "DELETE", "/explorer/memories/7?chat_session_id=s", "")
		if got := parseJSONMap(st.written[0].DetailsJSON)["previous"].(fields)["embedding_set"]; got != want {
			t.Errorf("%q: %v", embedding, got)
		}
	}
}

func TestExplorerTurnsAreLimited(t *testing.T) {
	for _, test := range []struct {
		from, to int
		want     string
	}{{0, 0, "[{s 0 0}]"}, {3, 0, "[{s 3 0}]"}, {0, 5, "[{s 0 5}]"}, {3, 5, "[{s 3 5}]"}, {6, 5, "[]"}, {-2, -3, "[{s 0 0}]"}} {
		if got := fmt.Sprint(explorerHistoryScope(t.Context(), store.NewNoopStore(), "s", test.from, test.to).Segments); got != test.want {
			t.Errorf("%d to %d: %s", test.from, test.to, got)
		}
	}
	for _, test := range []struct {
		segment  prepareTurnHistorySegment
		from, to int
		want     prepareTurnHistorySegment
	}{
		{prepareTurnHistorySegment{"p", 2, 8}, 1, 9, prepareTurnHistorySegment{"p", 2, 8}},
		{prepareTurnHistorySegment{"p", 2, 8}, 3, 7, prepareTurnHistorySegment{"p", 3, 7}},
		{prepareTurnHistorySegment{"p", 2, 8}, 0, 0, prepareTurnHistorySegment{"p", 2, 8}},
		{prepareTurnHistorySegment{"p", 2, 0}, 0, 4, prepareTurnHistorySegment{"p", 2, 4}},
	} {
		if got := test.segment.limited(test.from, test.to); got != test.want {
			t.Errorf("%+v from %d to %d: %+v", test.segment, test.from, test.to, got)
		}
	}
}

func TestInheritedRowsCannotBeChanged(t *testing.T) {
	for _, test := range []struct {
		selected, source string
		inherited        bool
	}{{"a", "a", false}, {" a ", "a", false}, {"a", "b", true}, {"", "b", false}, {"a", " ", false}, {"", "", false}} {
		got := explorerHistoryItem(map[string]any{}, test.selected, test.source)
		want := map[string]any{"history_ownership": "current_branch", "inherited": test.inherited, "mutation_allowed": !test.inherited, "source_session_id": strings.TrimSpace(test.source)}
		if test.inherited {
			want["history_ownership"] = "inherited"
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%+v: %v", test, got)
		}
	}
}

// rangeReads is a store that can read turns directly, or says it cannot.
type rangeReads struct {
	*explorerStore
	store.PrepareTurnRangeStore
	err error
}

func (s rangeReads) ListMemoriesRange(context.Context, string, int, int, []int64) ([]store.Memory, error) {
	return []store.Memory{{ID: 1, TurnIndex: 3}}, s.err
}
func (s rangeReads) ListEvidenceRange(context.Context, string, int, int, []int64) ([]store.DirectEvidence, error) {
	return []store.DirectEvidence{{ID: 1, TurnAnchor: 3}}, s.err
}
func (s rangeReads) ListKGTriplesRange(context.Context, string, int, int) ([]store.KGTriple, error) {
	return []store.KGTriple{{ID: 1, SourceTurn: 3}}, s.err
}

func TestExplorerReadsTurnsDirectlyIfItCan(t *testing.T) {
	st := newExplorerStore()
	st.memories = []store.Memory{{ID: 2, TurnIndex: 3}, {ID: 3, TurnIndex: 9}}
	st.evidence = []store.DirectEvidence{{ID: 2, TurnAnchor: 3, SourceTurnEnd: 9, SourceTurnStart: 9}, {ID: 3, SourceTurnEnd: 4, SourceTurnStart: 9}, {ID: 4, SourceTurnStart: 5}, {ID: 5}, {ID: 6, TurnAnchor: 9, SourceTurnEnd: 3}}
	st.triples = []store.KGTriple{{ID: 2, SourceTurn: 3}, {ID: 3, SourceTurn: 9}}
	segments := []prepareTurnHistorySegment{{"s", 2, 5}}
	for _, test := range []struct {
		err  error
		want string
	}{{nil, "[1] [1] [1] <nil>"}, {store.ErrNotEnabled, "[2] [2 3 4] [2] <nil>"}, {errBroken, "[] [] [] disk full"}} {
		reads := rangeReads{explorerStore: st, err: test.err}
		memories, first := listExplorerHistoryMemories(t.Context(), reads, segments)
		evidence, second := listExplorerHistoryEvidence(t.Context(), reads, segments)
		triples, third := listExplorerHistoryKGTriples(t.Context(), reads, segments)
		ids := [3][]int64{}
		for _, row := range memories {
			ids[0] = append(ids[0], row.ID)
		}
		for _, row := range evidence {
			ids[1] = append(ids[1], row.ID)
		}
		for _, row := range triples {
			ids[2] = append(ids[2], row.ID)
		}
		if got := fmt.Sprint(ids[0], ids[1], ids[2], " ", first); got != test.want || first != second || second != third {
			t.Errorf("%v: %s, %v %v", test.err, got, second, third)
		}
	}
}

func TestOnlySuccessIsNoFailure(t *testing.T) {
	for status, want := range map[int]bool{199: true, 200: false, 299: false, 300: true, 0: true} {
		if proxyFailed(status) != want {
			t.Errorf("%d", status)
		}
	}
}

func TestProviderAnswersWithoutUsage(t *testing.T) {
	for answer, want := range map[string]any{`{"output_text":"ok"}`: nil, `{"output_text":"ok","usage":{}}`: nil, `{"output_text":"ok","usage":{"input_tokens":2}}`: map[string]any{"input_tokens": 2.0}} {
		answerWith(t, "200 "+answer)
		got, _, err := askOnce(proxyRequest("custom", "https://b.example/v1/responses", "m"), publisherPolicy)
		if usage := got["usage"]; err != nil || !reflect.DeepEqual(usage, want) {
			t.Errorf("%s: %v %v", answer, usage, err)
		}
	}
}

func TestGeminiThinksOnlyWithABudget(t *testing.T) {
	asked := answerWith(t, "200 {}")
	req := proxyRequest("gemini", "", "gemini-2.5-pro")
	req.ReasoningEffort = strPtr("high")
	if _, _, err := askOnce(req, publisherPolicy); err != nil || mapFromAny((*asked)[0].body["generationConfig"])["thinkingConfig"] != nil {
		t.Errorf("%v %v", err, (*asked)[0].body)
	}
}

func TestProviderCallTellsInTheLogWhetherItFailed(t *testing.T) {
	var out strings.Builder
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	for answer, want := range map[string]string{`200 {"choices":[{"message":{"content":"ok"}}]}`: "status=200 failed=false", "500 {}": "status=500 failed=true"} {
		out.Reset()
		answerWith(t, answer)
		_, _, _ = askOnce(proxyRequest("custom", "https://b.example/v1", "m"), publisherPolicy)
		if !strings.Contains(out.String(), want) || strings.Contains(out.String(), "AI provider call failed") != strings.HasPrefix(answer, "5") {
			t.Errorf("%s: %s", answer, out.String())
		}
	}
}
