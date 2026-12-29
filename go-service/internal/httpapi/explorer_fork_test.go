package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// explorerStore holds the rows of session s; fail names what cannot be read or
// written, and with which error.
type explorerStore struct {
	store.Store
	memories []store.Memory
	evidence []store.DirectEvidence
	triples  []store.KGTriple
	logs     []store.ChatLog
	audits   []store.AuditLog
	pack     *store.ResumePack
	fail     map[string]error
	reads    map[string]int
	written  []store.AuditLog
	deleted  []string
}

func newExplorerStore() *explorerStore {
	return &explorerStore{Store: store.NewNoopStore(), fail: map[string]error{}, reads: map[string]int{}}
}

// read tells whether a list can be read; "... rows" is the second reading of
// it, which gets the rows of the page in full.
func (s *explorerStore) read(name string) error {
	if s.reads[name]++; s.reads[name] == 2 && s.fail[name+" rows"] != nil {
		return s.fail[name+" rows"]
	}
	return s.fail[name]
}

func (s *explorerStore) ListMemories(context.Context, string, int, int) ([]store.Memory, error) {
	return slices.Clone(s.memories), s.read("memories")
}
func (s *explorerStore) ListEvidence(context.Context, string) ([]store.DirectEvidence, error) {
	return slices.Clone(s.evidence), s.read("evidence")
}
func (s *explorerStore) ListKGTriples(context.Context, string) ([]store.KGTriple, error) {
	return slices.Clone(s.triples), s.read("triples")
}
func (s *explorerStore) ListChatLogs(context.Context, string, int, int) ([]store.ChatLog, error) {
	return slices.Clone(s.logs), s.read("logs")
}
func (s *explorerStore) ListAuditLogs(context.Context, string, string, int) ([]store.AuditLog, error) {
	return slices.Clone(s.audits), s.fail["audits"]
}
func (s *explorerStore) SaveAuditLog(_ context.Context, a *store.AuditLog) error {
	if s.fail["audit"] == nil {
		s.written = append(s.written, *a)
	}
	return s.fail["audit"]
}
func (s *explorerStore) GetResumePack(context.Context, string, string) (*store.ResumePack, error) {
	return s.pack, s.fail["pack"]
}

// explorerRows can also change the rows.
type explorerRows struct{ *explorerStore }

func (s explorerRows) UpdateMemoryExplorerFields(context.Context, string, int64, store.MemoryExplorerPatch) error {
	return s.fail["update"]
}
func (s explorerRows) UpdateKGTripleExplorerFields(context.Context, string, int64, store.KGTripleExplorerPatch) error {
	return s.fail["update"]
}
func (s explorerRows) UpdateDirectEvidenceExplorerFields(context.Context, string, int64, store.DirectEvidenceExplorerPatch) error {
	return s.fail["update"]
}
func (s explorerRows) remove(kind string, id any) error {
	if s.fail["delete"] == nil {
		s.deleted = append(s.deleted, fmt.Sprint(kind, " ", id))
	}
	return s.fail["delete"]
}
func (s explorerRows) DeleteMemoryByID(_ context.Context, _ string, id int64) error {
	return s.remove("memory", id)
}
func (s explorerRows) DeleteDirectEvidenceByID(_ context.Context, _ string, id int64) error {
	return s.remove("evidence", id)
}
func (s explorerRows) DeleteKGTripleByID(_ context.Context, _ string, id int64) error {
	return s.remove("triple", id)
}
func (s explorerRows) DeleteCharacterByName(_ context.Context, _, name string) error {
	return s.remove("character", name)
}

// explorerSummaries has chapters, arcs and sagas numbered from 1 to count.
type explorerSummaries struct {
	*explorerStore
	store.ChapterSummaryStore
	store.ArcSummaryStore
	store.SagaDigestStore
	count int
}

func (s explorerSummaries) upTo(limit int) int { return min(s.count, limit) }

func (s explorerSummaries) SearchChapterSummaries(_ context.Context, sid, _ string, _, _, limit int) ([]store.ChapterSummary, error) {
	rows := []store.ChapterSummary{}
	for id := range s.upTo(limit) {
		rows = append(rows, store.ChapterSummary{ID: int64(id + 1), ChatSessionID: sid})
	}
	return rows, s.fail["summaries"]
}
func (s explorerSummaries) ListArcSummaries(_ context.Context, sid, status string, limit int) ([]store.ArcSummary, error) {
	rows := []store.ArcSummary{}
	for id := range s.upTo(limit) {
		rows = append(rows, store.ArcSummary{ID: int64(id + 1), ChatSessionID: sid, ArcStatus: status})
	}
	return rows, s.fail["summaries"]
}
func (s explorerSummaries) ListSagaDigests(_ context.Context, sid string, limit int) ([]store.SagaDigest, error) {
	rows := []store.SagaDigest{}
	for id := range s.upTo(limit) {
		rows = append(rows, store.SagaDigest{ID: int64(id + 1), ChatSessionID: sid})
	}
	return rows, s.fail["summaries"]
}

func explorerCall(t *testing.T, st store.Store, vectors vector.VectorStore, method, path, body string) (int, map[string]any) {
	t.Helper()
	cfg := config.Default()
	cfg.StoreMode = config.StoreModeMariaDBAuthority
	cfg.ChromaEndpoint = "http://chroma"
	mux := http.NewServeMux()
	(&Server{Cfg: cfg, Store: st, Vector: vectors}).RegisterRoutes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	answer := map[string]any{}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("%s %s: %v: %s", method, path, err, rec.Body)
	}
	return rec.Code, answer
}

func idsOf(answer map[string]any) []int {
	ids := []int{}
	for _, item := range answer["items"].([]any) {
		ids = append(ids, int(item.(map[string]any)["id"].(float64)))
	}
	return ids
}

// page tells which rows an answer shows, of how many, and if there are more.
func page(answer map[string]any) string {
	return fmt.Sprint(idsOf(answer), " of ", answer["total"], " more ", answer["has_more"], " limit ", answer["limit"], " offset ", answer["offset"])
}

func TestExplorerPages(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, 1, d, 0, 0, 0, 0, time.UTC) }
	st := newExplorerStore()
	st.memories = []store.Memory{
		{ID: 1, ChatSessionID: "s", TurnIndex: 1, CreatedAt: day(9)},
		{ID: 2, ChatSessionID: "s", TurnIndex: 2, CreatedAt: day(1)},
		{ID: 3, ChatSessionID: "s", TurnIndex: 2, CreatedAt: day(2), SummaryJSON: `{"hypamemory_import":{"score":3}}`},
		{ID: 4, ChatSessionID: "s", TurnIndex: 2, CreatedAt: day(1), SummaryJSON: `{"hypamemory_import_score":1}`},
	}
	st.evidence = []store.DirectEvidence{
		{ID: 1, ChatSessionID: "s", CreatedAt: day(1)}, {ID: 2, ChatSessionID: "s", CreatedAt: day(3)},
		{ID: 3, ChatSessionID: "s", CreatedAt: day(1)},
	}
	st.triples = []store.KGTriple{
		{ID: 1, ChatSessionID: "s", CreatedAt: day(1)}, {ID: 2, ChatSessionID: "s", CreatedAt: day(3)},
		{ID: 3, ChatSessionID: "s", CreatedAt: day(1)},
	}
	for _, test := range []struct{ path, want string }{
		{"memories?chat_session_id=s", "[3 4 2 1] of 4 more false limit 30 offset 0"},
		{"memories?chat_session_id=s&limit=2", "[3 4] of 4 more true limit 2 offset 0"},
		{"memories?chat_session_id=s&limit=2&offset=2", "[2 1] of 4 more false limit 2 offset 2"},
		{"memories?chat_session_id=s&limit=2&offset=9", "[] of 4 more false limit 2 offset 9"},
		{"memories?chat_session_id=s&limit=-1&offset=-1", "[3 4 2 1] of 4 more false limit 30 offset 0"},
		{"memories?chat_session_id=s&limit=9223372036854775807&offset=1", "[4 2 1] of 4 more false limit 9.223372036854776e+18 offset 1"},
		{"memories?chat_session_id=s&limit=x&offset=x", "[3 4 2 1] of 4 more false limit 30 offset 0"},
		{"memories?chat_session_id=s&to_turn=1", "[1] of 1 more false limit 30 offset 0"},
		{"memories?chat_session_id=s&from_turn=2", "[3 4 2] of 3 more false limit 30 offset 0"},
		{"memories?chat_session_id=s&from_turn=3&to_turn=2", "[] of 0 more false limit 30 offset 0"},
		{"memories?chat_session_id=s&source=hypamemory", "[3 4] of 2 more false limit 30 offset 0"},
		{"memories?chat_session_id=s&source=hypamemory&limit=1", "[3] of 2 more true limit 1 offset 0"},
		{"memories", "[] of 0 more false limit 30 offset 0"},
		{"direct-evidence?chat_session_id=s", "[2 3 1] of 3 more false limit 30 offset 0"},
		{"direct-evidence?chat_session_id=s&limit=1&offset=1", "[3] of 3 more true limit 1 offset 1"},
		{"direct-evidence", "[] of 0 more false limit 30 offset 0"},
		{"kg_triples?chat_session_id=s", "[2 3 1] of 3 more false limit 30 offset 0"},
		{"kg_triples?chat_session_id=s&limit=1&offset=1", "[3] of 3 more true limit 1 offset 1"},
		{"kg_triples", "[] of 0 more false limit 30 offset 0"},
	} {
		code, answer := explorerCall(t, st, nil, "GET", "/explorer/"+test.path, "")
		if code != 200 || answer["status"] != "ok" {
			t.Fatalf("%s: %d %v", test.path, code, answer)
		}
		if got := page(answer); got != test.want {
			t.Errorf("%s:\n%s, want\n%s", test.path, got, test.want)
		}
		if answer["history_scope"] == nil {
			t.Errorf("%s: no history_scope", test.path)
		}
	}
}

func TestExplorerReadsThatFail(t *testing.T) {
	for _, test := range []struct{ path, failing string }{
		{"memories", "memories"}, {"memories", "memories rows"}, {"memories&source=hypamemory", "memories"},
		{"direct-evidence", "evidence"}, {"direct-evidence", "evidence rows"}, {"direct-evidence", "logs"}, {"direct-evidence", "audits"},
		{"kg_triples", "triples"}, {"chat_logs", "logs"}, {"chat_logs", "logs rows"},
		{"chapter_summaries", "summaries"}, {"chapter_summaries", "pack"}, {"arc_summaries", "summaries"}, {"saga_digests", "summaries"},
	} {
		for _, err := range []error{errBroken, store.ErrNotEnabled} {
			st := newExplorerStore()
			st.memories = []store.Memory{{ID: 1, ChatSessionID: "s", SummaryJSON: `{"hypamemory_import":1}`}}
			st.evidence = []store.DirectEvidence{{ID: 1, ChatSessionID: "s"}}
			st.triples = []store.KGTriple{{ID: 1, ChatSessionID: "s"}}
			st.logs = []store.ChatLog{{ID: 1, ChatSessionID: "s"}}
			st.fail[test.failing] = err
			name, more, _ := strings.Cut(test.path, "&")
			code, answer := explorerCall(t, explorerSummaries{explorerStore: st}, nil, "GET", "/explorer/"+name+"?chat_session_id=s&"+more, "")
			// A page that was found and cannot be read any more is no empty list.
			want := 500
			if err != errBroken && !strings.HasSuffix(test.failing, " rows") {
				want = 200
			}
			if code != want || (want == 500) != strings.Contains(fmt.Sprint(answer), err.Error()) {
				t.Errorf("%s without %s (%v): %d %v", test.path, test.failing, err, code, answer)
			}
			if want == 200 && test.path != "direct-evidence" && test.failing != "audits" && len(idsOf(answer)) != 0 {
				t.Errorf("%s without %s: %v", test.path, test.failing, answer)
			}
		}
	}
}

func TestExplorerSummaries(t *testing.T) {
	st := explorerSummaries{explorerStore: newExplorerStore(), count: 120}
	for _, kind := range []string{"chapter_summaries", "arc_summaries", "saga_digests"} {
		for query, want := range map[string]string{
			"limit=2":            "[1 2] of 3 more true limit 2 offset 0",
			"limit=2&offset=117": "[118 119] of 120 more true limit 2 offset 117",
			"limit=2&offset=118": "[119 120] of 120 more false limit 2 offset 118",
			"limit=2&offset=500": "[] of 120 more false limit 2 offset 500",
		} {
			code, answer := explorerCall(t, st, nil, "GET", "/explorer/"+kind+"?chat_session_id=s&"+query, "")
			if got := page(answer); code != 200 || got != want {
				t.Errorf("%s %s: %d %s, want %s", kind, query, code, got, want)
			}
		}
		if _, answer := explorerCall(t, st, nil, "GET", "/explorer/"+kind+"?chat_session_id=s&limit=500", ""); answer["limit"] != 100.0 || len(idsOf(answer)) != 100 || answer["has_more"] != true {
			t.Errorf("%s: a page is at most 100 rows: %s", kind, page(answer))
		}
		if _, answer := explorerCall(t, st, nil, "GET", "/explorer/"+kind, ""); page(answer) != "[] of 0 more false limit 30 offset 0" {
			t.Errorf("%s without a session: %s", kind, page(answer))
		}
		if code, answer := explorerCall(t, newExplorerStore(), nil, "GET", "/explorer/"+kind+"?chat_session_id=s", ""); code != 200 || len(idsOf(answer)) != 0 {
			t.Errorf("%s of a store without them: %d %v", kind, code, answer)
		}
	}
	if _, answer := explorerCall(t, st, nil, "GET", "/explorer/arc_summaries?chat_session_id=s&status=open&limit=1", ""); answer["items"].([]any)[0].(map[string]any)["arc_status"] != "open" {
		t.Errorf("status: %v", answer)
	}
	// Without chapters the one of the resume pack is shown.
	st.count = 0
	for _, own := range []string{"", "t"} {
		st.pack = &store.ResumePack{Chapter: &store.ChapterSummary{ID: 7, ChatSessionID: own}}
		_, answer := explorerCall(t, st, nil, "GET", "/explorer/chapter_summaries?chat_session_id=s", "")
		item := answer["items"].([]any)[0].(map[string]any)
		if item["id"] != 7.0 || item["source"] != "resume_pack_chapter" || item["chat_session_id"] != map[string]string{"": "s", "t": "t"}[own] {
			t.Errorf("resume pack: %v", item)
		}
		if st.pack.Chapter.ChatSessionID != own {
			t.Error("the stored pack was changed")
		}
	}
	st.pack = &store.ResumePack{}
	if _, answer := explorerCall(t, st, nil, "GET", "/explorer/chapter_summaries?chat_session_id=s", ""); len(idsOf(answer)) != 0 {
		t.Errorf("a pack without a chapter: %v", answer)
	}
	if code, answer := explorerCall(t, st, nil, "GET", "/explorer/unknown", ""); code != 404 || answer["detail"] != "Not Found" {
		t.Errorf("unknown page: %d %v", code, answer)
	}
}

func TestExplorerMemoryItem(t *testing.T) {
	for model, want := range map[string]string{" m-1 ": "m-1", "Not_Configured": "", "perspective_scoped_typed_delivery": ""} {
		if got := memoryExplorerItem(store.Memory{EmbeddingModel: model, Embedding: "[0.5]"})["embedding_model"]; got != want {
			t.Errorf("model %q shown as %v", model, got)
		}
	}
	item := memoryExplorerItem(store.Memory{ID: 3, TurnIndex: 4, EmbeddingModel: "m", EmotionalBoost: 0.5, SummaryJSON: `{"summary":"a","hypamemory_import":{"n":1}}`})
	if item["embedding_model"] != "" || item["emotional_boost"] != 0.5 || item["emotional_intensity"] != nil || item["source_turn"] != 4 ||
		item["summary_preview"] != "a" || !reflect.DeepEqual(item["hypamemory_import"], fields{"n": 1.0}) {
		t.Errorf("item: %v", item)
	}
}

func TestExplorerEvidenceSummary(t *testing.T) {
	st := newExplorerStore()
	st.evidence = []store.DirectEvidence{
		{ID: 1, ChatSessionID: "s", ArchiveState: "committed"}, {ID: 2, ChatSessionID: "s", RepairNeeded: true},
		{ID: 3, ChatSessionID: "s", ArchiveState: "strange"},
	}
	st.logs = []store.ChatLog{{TurnIndex: 4}, {TurnIndex: 9}, {TurnIndex: 5}}
	_, answer := explorerCall(t, st, nil, "GET", "/explorer/direct-evidence?chat_session_id=s", "")
	if answer["latest_turn_index"] != 9.0 {
		t.Errorf("latest turn: %v", answer["latest_turn_index"])
	}
	if want := (fields{"pending_capture": 0.0, "verified_direct": 1.0, "previous_archive": 0.0, "repair_queue": 1.0}); !reflect.DeepEqual(answer["state_counts"], want) {
		t.Errorf("states: %v", answer["state_counts"])
	}
	st.logs = nil
	if _, answer = explorerCall(t, st, nil, "GET", "/explorer/direct-evidence?chat_session_id=s", ""); answer["latest_turn_index"] != nil {
		t.Errorf("without a turn: %v", answer["latest_turn_index"])
	}
}

func TestEvidenceCost(t *testing.T) {
	entry := func(id int64, event, details string) store.AuditLog {
		return store.AuditLog{ID: id, EventType: event, DetailsJSON: details}
	}
	got := directEvidenceCostMeasurement(map[string]int{"repair_queue": 4}, []store.AuditLog{
		entry(1, "critic_ingest_trace", `{"surface":"direct_evidence","trace":{"elapsed_ms":10,"inserted":1,"skipped":2,"write_chars":30}}`),
		entry(3, "critic_ingest_trace", `{"surface":" direct_evidence ","trace":{"elapsed_ms":20.00049,"inserted":2,"skipped":4,"write_chars":50}}`),
		entry(4, "critic_ingest_trace", `{"surface":"memory","trace":{"elapsed_ms":999}}`),
		entry(5, "critic_ingest_trace", `{"surface":"memory","note":"direct_evidence"}`),
		entry(6, "direct_evidence_review", `{"cost_measurement":{"latency_ms":3}}`),
		entry(7, "direct_evidence_review", `broken`),
		entry(8, "direct_evidence_revalidate", `{"cost_measurement":{"latency_ms":5}}`),
		entry(9, "direct_evidence_revalidate", `{"cost_measurement":{"latency_ms":"8"}}`),
		entry(10, "other", `{}`),
	})
	want := fields{
		"policy_version": "lc1a.v1", "audit_window_size": 9,
		"direct_evidence_write": fields{"sample_count": 2, "avg_latency_ms": 15.0, "p95_latency_ms": 10.0, "last_latency_ms": 20.0, "avg_inserted": 1.5, "avg_skipped": 3.0, "avg_write_chars": 40.0},
		"repair_queue": fields{"queue_count": 4, "review_sample_count": 2, "revalidate_sample_count": 2, "avg_review_latency_ms": 1.5,
			"avg_revalidate_latency_ms": 6.5, "last_revalidate_latency_ms": 8.0},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("cost:\n%s\nwant\n%s", jsonText(t, got), jsonText(t, want))
	}
	none := directEvidenceCostMeasurement(nil, nil)
	if none["audit_window_size"] != 0 || none["direct_evidence_write"].(fields)["avg_latency_ms"] != 0.0 || none["repair_queue"].(fields)["queue_count"] != 0 {
		t.Errorf("without entries: %v", none)
	}
	values := []float64{}
	for n := range 100 {
		values = append(values, float64(100-n))
	}
	if p95 := safeP95Float(values); p95 != 95 || values[0] != 100 {
		t.Errorf("95 %% of 1..100: %v", p95)
	}
}

func TestExplorerValues(t *testing.T) {
	for _, test := range []struct {
		value any
		want  float64
	}{
		{1.5, 1.5}, {float32(0.5), 0.5}, {2, 2}, {int64(3), 3}, {int32(4), 4}, {json.Number("5.5"), 5.5}, {json.Number("x"), 0},
		{" 6 ", 6}, {"x", 0}, {nil, 0}, {true, 0}, {[]any{1.0}, 0},
	} {
		if got := floatFromAny(test.value); got != test.want {
			t.Errorf("%#v is %v, want %v", test.value, got, test.want)
		}
	}
	for raw, want := range map[string][]any{"": {}, " ": {}, "null": {}, "{}": {}, "[": {}, ` ["a",1] `: {"a", 1.0}} {
		if got := parseJSONList(raw); !reflect.DeepEqual(got, want) {
			t.Errorf("list %q: %#v", raw, got)
		}
	}
	for raw, want := range map[string]int{"": 0, " ": 0, "null": 0, "[1]": 0, "{": 0, ` {"a":1} `: 1} {
		if got := parseJSONMap(raw); got == nil || len(got) != want {
			t.Errorf("object %q: %#v", raw, got)
		}
	}
	if stringFromAny("a") != "a" || stringFromAny(1) != "" || stringFromAny(nil) != "" {
		t.Error("stringFromAny")
	}
	many := strings.Split(strings.Repeat("a, ,", 31), ",")
	if got := nonEmptyStrings(many); len(got) != 30 || got[29] != "a" {
		t.Errorf("%d texts", len(got))
	}
	if got := nonEmptyStrings([]string{" ", " b "}); !slices.Equal(got, []string{"b"}) {
		t.Errorf("texts: %q", got)
	}
	for _, test := range []struct {
		text  string
		limit int
		want  string
	}{{" 가나다 ", 3, "가나다"}, {"가나다", 2, "가나..."}, {"", 2, ""}} {
		if got := truncateForPreview(test.text, test.limit); got != test.want {
			t.Errorf("%q cut at %d: %q", test.text, test.limit, got)
		}
	}
	if pythonTextPreview("가나다", 3) != "가나다" || pythonTextPreview("가나다", 2) != "가나..." {
		t.Error("pythonTextPreview")
	}
}

func TestMemorySummaryPreview(t *testing.T) {
	long := strings.Repeat("가", 130)
	for raw, want := range map[string]string{
		"":                                   "",
		" plain ":                            "plain",
		long:                                 long[:360],
		`{"summary":" a ","core_meaning":2}`: "a | 2",
		`{"summary":"` + long + `"}`:         long[:240],
		`{"turn_summary":"t","scene_summary":"c","emotional_shift":"e"}`:              "t | c | e",
		` {"other" :"it's", "n":[1,2],"q":"\"it's\"","u":"\ud55c\n"} `:                `{'other' : "it's", 'n': [1, 2], 'q': '"it's"', 'u': '한` + "\n'}",
		`{"summary":"{\"turn_summary\":\"x\",\"kg_triples\":[]}","core_meaning":"m"}`: "m",
		`{"it's": 1}`:   `{'it's': 1}`,
		`{"a":"it's" }`: `{'a': "it's" }`,
		"null":          "null",
		"[1]":           "[1]",
	} {
		if got := memorySummaryPreview(raw); got != want {
			t.Errorf("%s:\n%s, want\n%s", raw, got, want)
		}
	}
}

func TestEvidenceStates(t *testing.T) {
	for state, want := range map[string]string{"": "pending_capture", " Verified ": "verified_direct", "committed": "verified_direct", "direct_evidence": "verified_direct",
		"verified_direct": "verified_direct", "repair_queue": "repair_queue", "Odd": "odd"} {
		if got := normalizeDirectEvidenceArchiveState(state); got != want {
			t.Errorf("state %q: %q", state, got)
		}
	}
	for state, want := range map[string]string{"": "pending", " Rejected ": "rejected", "Odd": "odd"} {
		if got := normalizeDirectEvidenceCaptureVerification(state); got != want {
			t.Errorf("verification %q: %q", state, got)
		}
	}
	for _, test := range []struct {
		verification string
		repair       bool
		gate         string
		want         any
	}{{"verified", true, " manual ", "manual"}, {"verified", true, "", "recovery"}, {"verified", false, " ", "finalize"}, {"pending", false, "", nil}} {
		if got := resolveDirectEvidenceCommittedGate(test.verification, test.repair, test.gate); got != test.want {
			t.Errorf("gate of %v: %v", test, got)
		}
	}
	for _, test := range []struct {
		verification string
		repair       bool
		want         string
	}{{"verified", false, "a"}, {"verified", true, "repair_queue"}, {"rejected", false, "repair_queue"}, {"needs_review", false, "repair_queue"}} {
		if got := directEvidenceArchiveBucket("a", test.verification, test.repair); got != test.want {
			t.Errorf("bucket of %v: %v", test, got)
		}
	}
}

func TestEvidenceRetention(t *testing.T) {
	for _, test := range []struct {
		state, verification string
		repair              bool
		gate                string
		tombstoned          bool
		lineage             fields
		want                string
	}{
		{"", "", false, "", true, fields{"importance_tier": " High "}, "high"},
		{"", "", false, "", false, fields{"importance_tier": "odd", "retention_tier": "critical"}, "critical"},
		{"", "", false, "", false, fields{"importance": "medium"}, "medium"},
		{"verified_direct", "verified", false, "", false, fields{"importance": "low"}, "low"},
		{"", "", false, "", false, fields{"force_retain": false, "high_impact": true}, "critical"},
		{"", "", false, "", false, fields{"high_impact": "true"}, "low"},
		{"", "", false, " manual ", true, nil, "high"},
		{"verified_direct", "verified", false, "", true, nil, "low"},
		{"verified_direct", "verified", false, "", false, nil, "medium"},
		{"verified_direct", "verified", true, "", false, nil, "low"},
		{"verified_direct", "pending", false, "", false, nil, "low"},
		{"pending_capture", "verified", false, "", false, nil, "low"},
		{"previous_archive", "", false, "", false, nil, "medium"},
	} {
		if got := directEvidenceRetentionTier(test.state, test.verification, test.repair, test.gate, test.tombstoned, test.lineage); got != test.want {
			t.Errorf("%v: %s", test, got)
		}
	}
}

func TestEvidenceConflicts(t *testing.T) {
	for _, test := range []struct {
		lineage      fields
		verification string
		repair       bool
		want         float64
	}{
		{fields{"conflict_confidence": 0.7, "confidence": 0.1}, "", false, 0.7},
		{fields{"conflict_confidence": 0, "confidence": 1.0}, "", false, 1},
		{fields{"score": 70}, "", false, 0.7},
		{fields{"score": 700}, "", false, 1},
		{fields{"score": -1}, "verified", false, 0.86},
		{nil, "verified", true, 0.35}, {nil, "needs_review", false, 0.35}, {nil, "rejected", false, 0.35}, {nil, "pending", false, 0.45},
	} {
		if got := directEvidenceConflictConfidence(test.lineage, test.verification, test.repair); got != test.want {
			t.Errorf("confidence of %v: %v", test, got)
		}
	}
	for _, test := range []struct {
		lineage fields
		class   string
		high    bool
	}{
		{nil, "canonical_fact", true}, {fields{"field_class": " ", "conflict_field_class": " Mood "}, "mood", false},
		{fields{"target_field": "trust"}, "trust", true}, {fields{"field_class": 3, "target_field": "mood", "manual_review_required": true}, "mood", true},
		{fields{"field_class": "mood", "high_impact": "yes"}, "mood", false},
	} {
		class := directEvidenceConflictFieldClass(test.lineage)
		if high := directEvidenceConflictHighImpact(test.lineage, class); class != test.class || high != test.high {
			t.Errorf("%v: %s %v", test.lineage, class, high)
		}
	}
	for _, test := range []struct {
		evidence            store.DirectEvidence
		lineage             fields
		state, verification string
		confidence          float64
		want                string
	}{
		{store.DirectEvidence{Tombstoned: true}, fields{"conflict_class": " Parallel_Context "}, "", "", 1, "parallel_context"},
		{store.DirectEvidence{Tombstoned: true}, fields{"conflict_class": "odd"}, "", "", 1, "hard_contradiction"},
		{store.DirectEvidence{SupersededByID: 1}, nil, "", "", 1, "hard_contradiction"},
		{store.DirectEvidence{}, nil, "previous_archive", "rejected", 1, "hard_contradiction"},
		{store.DirectEvidence{RepairNeeded: true}, nil, "previous_archive", "", 1, "parallel_context"},
		{store.DirectEvidence{RepairNeeded: true}, nil, "", "", 1, "low_confidence_noise"},
		{store.DirectEvidence{}, nil, "", "needs_review", 1, "low_confidence_noise"},
		{store.DirectEvidence{}, nil, "", "", 0.54, "low_confidence_noise"},
		{store.DirectEvidence{}, nil, "", "", 0.55, "state_transition"},
	} {
		if got := directEvidenceConflictClassification(test.evidence, test.lineage, test.state, test.verification, test.confidence); got != test.want {
			t.Errorf("%v: %s", test, got)
		}
	}
	for _, test := range []struct {
		evidence            store.DirectEvidence
		verification, class string
		confidence          float64
		high                bool
		want                string
	}{
		{store.DirectEvidence{Tombstoned: true, SupersededByID: 1}, "", "", 1, false, "tombstone"},
		{store.DirectEvidence{SupersededByID: 1, RepairNeeded: true}, "", "", 1, false, "superseded"},
		{store.DirectEvidence{RepairNeeded: true}, "", "", 1, false, "manual_review"},
		{store.DirectEvidence{}, "needs_review", "", 1, false, "manual_review"},
		{store.DirectEvidence{}, "rejected", "", 1, false, "manual_review"},
		{store.DirectEvidence{}, "", "hard_contradiction", 0.89, true, "manual_review"},
		{store.DirectEvidence{}, "", "hard_contradiction", 0.9, true, "superseded"},
		{store.DirectEvidence{}, "", "hard_contradiction", 0.82, false, "superseded"},
		{store.DirectEvidence{}, "", "hard_contradiction", 0.81, false, "hold"},
		{store.DirectEvidence{}, "", "low_confidence_noise", 1, false, "hold"},
		{store.DirectEvidence{}, "", "parallel_context", 1, false, "hold"},
		{store.DirectEvidence{}, "", "state_transition", 0.54, false, "hold"},
		{store.DirectEvidence{}, "", "state_transition", 0.55, false, "superseded"},
	} {
		if got := directEvidenceConflictRoute(test.evidence, test.verification, test.class, test.confidence, test.high); got != test.want {
			t.Errorf("%v: %s", test, got)
		}
	}
	for _, test := range []struct {
		confidence      float64
		class           string
		review, confirm bool
	}{{0.89, "hard_contradiction", true, true}, {0.89, "state_transition", false, true}, {0.9, "state_transition", false, false}, {0.5, "parallel_context", false, false}} {
		got := directEvidenceConflictResolution(store.DirectEvidence{}, fields{"confidence": test.confidence, "conflict_class": test.class}, "", "", nil, "low")
		if got["requires_manual_review"] != test.review || got["user_confirmation_candidate"] != test.confirm {
			t.Errorf("%v: %v", test, got)
		}
	}
}

func TestExplorerEditsThatAreRefused(t *testing.T) {
	const kg, memory, evidence = "/explorer/kg_triples/7", "/explorer/memories/7", "/explorer/direct-evidence/7"
	for _, test := range []struct{ path, fields, want string }{
		{memory, `"summary_json":"{"`, "summary_json must be valid JSON"},
		{memory, `"summary_json":{}`, "summary_json must be a string"},
		{memory, `"importance":"high"`, "importance must be a finite number"},
		{memory, `"importance":1e999`, "importance must be a finite number"},
		{memory, `"archive_wing":1`, "archive_wing must be a string"},
		{memory, `"archive_room":1`, "archive_room must be a string"},
		{memory, `"importance":null`, "no supported memory fields to update"},
		{kg, `"subject":1`, "subject must be a string"},
		{kg, `"predicate":1`, "predicate must be a string"},
		{kg, `"object":1`, "object must be a string"},
		{kg, `"valid_from":1.5`, "valid_from must be an integer or null"},
		{kg, `"valid_to":"x"`, "valid_to must be an integer or null"},
		{kg, `"subject":null`, "no supported KG fields to update"},
		{evidence, `"evidence_text":1`, "evidence_text must be a string"},
		{evidence, `"repair_needed":1`, "repair_needed must be a boolean"},
		{evidence, `"tombstoned":"x"`, "tombstoned must be a boolean"},
		{evidence, `"archive_state":1`, "archive_state must be a string"},
		{evidence, `"superseded_by_id":"x"`, "superseded_by_id must be an integer or null"},
		{evidence + "/review", `"a":1`, "capture_verification is required"},
		{evidence + "/review", `"capture_verification":1`, "capture_verification must be a string"},
		{evidence + "/supersede", `"a":1`, "superseded_by_id is required"},
	} {
		st := &editedStore{Store: store.NewNoopStore()}
		code, answer := explorerCall(t, st, nil, "PATCH", test.path, `{"chat_session_id":"s",`+test.fields+`}`)
		if code != 400 || !strings.Contains(fmt.Sprint(answer), test.want) || st.edits+st.audits != 0 {
			t.Errorf("%s %s: %d after %d edits: %v", test.path, test.fields, code, st.edits, answer)
		}
	}
	for _, path := range []string{kg, memory, evidence, evidence + "/tombstone"} {
		if code, _ := explorerCall(t, newExplorerStore(), nil, "PATCH", path, `{}`); code != 503 {
			t.Errorf("%s of a store that cannot change rows: %d", path, code)
		}
		st := newExplorerStore()
		st.fail = map[string]error{"memories": errBroken, "triples": errBroken, "evidence": errBroken}
		if code, answer := explorerCall(t, explorerRows{st}, nil, "PATCH", path, `{"chat_session_id":"s"}`); code != 500 || !strings.Contains(fmt.Sprint(answer), "disk full") {
			t.Errorf("%s when the row cannot be read: %d %v", path, code, answer)
		}
		srv := &Server{Cfg: config.Default(), Store: explorerRows{newExplorerStore()}, StoreOpenError: store.ErrNotEnabled}
		if _, _, _, ok := srv.explorerEditTarget(httptest.NewRecorder(), httptest.NewRequest("PATCH", path, nil), "", ""); ok {
			t.Error("edited without a database")
		}
	}
}

func TestExplorerEditOfKGTriple(t *testing.T) {
	st := newExplorerStore()
	st.triples = []store.KGTriple{{ID: 7, ChatSessionID: "s", Subject: "a", Predicate: "b", Object: "c", ValidFrom: 1, ValidTo: 2}}
	code, answer := explorerCall(t, explorerRows{st}, nil, "PATCH", "/explorer/kg_triples/7", `{"chat_session_id":"s","object":"d","valid_from":null,"valid_to":5}`)
	if code != 200 || answer["status"] != "ok" || answer["audit_written"] != true || fmt.Sprint(answer["updated_fields"]) != "[object valid_from valid_to]" ||
		answer["target_type"] != "kg_triple" || answer["target_id"] != 7.0 || answer["chat_session_id"] != "s" || answer["source"] != "mariadb_authority" || answer["mutation_enabled"] != true {
		t.Fatalf("%d %v", code, answer)
	}
	log := st.written[0]
	details := parseJSONMap(log.DetailsJSON)
	if log.EventType != "manual_edit" || log.Source != "explorer_manual_edit" || log.TargetID != 7 || log.CreatedAt.IsZero() ||
		!reflect.DeepEqual(details["updated_values"], fields{"object": "d", "valid_from": nil, "valid_to": 5.0}) ||
		!reflect.DeepEqual(details["previous"], fields{"subject": "a", "predicate": "b", "object": "c", "valid_from": 1.0, "valid_to": 2.0}) {
		t.Errorf("log: %+v", log)
	}
	st.fail["audit"] = errBroken
	if _, answer = explorerCall(t, explorerRows{st}, nil, "PATCH", "/explorer/kg_triples/7", `{"chat_session_id":"s","object":"d"}`); answer["audit_written"] != false {
		t.Errorf("an entry that was not written: %v", answer)
	}
}

func TestExplorerEditOfEvidence(t *testing.T) {
	st := newExplorerStore()
	st.evidence = []store.DirectEvidence{{ID: 7, ChatSessionID: "s", EvidenceText: "a", RepairNeeded: true, SupersededByID: 3}}
	code, answer := explorerCall(t, explorerRows{st}, nil, "PATCH", "/explorer/direct-evidence/7",
		`{"chat_session_id":"s","repair_needed":false,"tombstoned":false,"superseded_by_id":null,"archive_state":null,"review_note":"checked"}`)
	details := parseJSONMap(st.written[0].DetailsJSON)
	if code != 200 || fmt.Sprint(answer["updated_fields"]) != "[repair_needed tombstoned superseded_by_id]" || details["review_note"] != "checked" ||
		!reflect.DeepEqual(details["updated_values"], fields{"repair_needed": false, "tombstoned": false, "superseded_by_id": nil}) ||
		details["previous"].(fields)["superseded_by_id"] != 3.0 {
		t.Errorf("%d %v %v", code, answer, details)
	}
	for raw, want := range map[string]string{"": "", "null": "", "1": "", `"a"`: "a"} {
		if got := stringFromRawField(json.RawMessage(raw)); got != want {
			t.Errorf("text of %q: %q", raw, got)
		}
	}
}

func TestExplorerChatTurns(t *testing.T) {
	st := newExplorerStore()
	for id, row := range []struct {
		turn int
		role string
	}{{1, "user"}, {1, "assistant"}, {2, " User "}, {2, "user"}, {3, "assistant"}, {4, "system"}} {
		st.logs = append(st.logs, store.ChatLog{ID: int64(id + 1), ChatSessionID: "s", TurnIndex: row.turn, Role: row.role, Content: fmt.Sprint("text ", id+1)})
	}
	_, answer := explorerCall(t, st, nil, "GET", "/explorer/chat_logs?chat_session_id=s", "")
	if got := page(answer); got != "[6 5 4 2] of 4 more false limit 30 offset 0" || answer["raw_row_total"] != 6.0 || answer["complete_turn_total"] != 1.0 || answer["incomplete_turn_total"] != 3.0 {
		t.Errorf("%s %v", got, answer)
	}
	states := []any{}
	for _, item := range answer["items"].([]any) {
		states = append(states, item.(fields)["completeness"], item.(fields)["duplicate_row_count"])
	}
	if want := "[missing_user_and_assistant 0 missing_user 0 missing_assistant 1 complete 0]"; fmt.Sprint(states) != want {
		t.Errorf("turns: %v", states)
	}
	second := answer["items"].([]any)[2].(fields)
	if second["user"].(fields)["content"] != "text 4" || second["assistant"] != nil || second["other_rows"].([]any)[0].(fields)["preview"] != "text 3" || second["raw_row_count"] != 2.0 {
		t.Errorf("a turn with two inputs: %v", second)
	}
	if _, answer = explorerCall(t, st, nil, "GET", "/explorer/chat_logs?chat_session_id=s&limit=1&offset=1&from_turn=2&to_turn=3", ""); page(answer) != "[4] of 2 more false limit 1 offset 1" {
		t.Errorf("turns 2 to 3: %s", page(answer))
	}
	// A row whose text is gone meanwhile is shown without one.
	item := explorerTurn{{ID: 1, Role: "user"}}.item(nil)
	if _, shown := item["user"].(fields)["content"]; shown {
		t.Errorf("text of a row that is gone: %v", item)
	}
}

func TestExplorerDeletes(t *testing.T) {
	for _, kind := range []struct{ name, path, table, target string }{
		{"memory", "memories", "memories", "memory"}, {"evidence", "direct-evidence", "evidence", "direct_evidence"}, {"triple", "kg_triples", "triples", "kg_triple"},
	} {
		for _, method := range []string{"DELETE", "POST"} {
			suffix := map[string]string{"POST": "/delete"}[method]
			call := func(st store.Store, vectors vector.VectorStore, id, query string) (int, map[string]any) {
				return explorerCall(t, st, vectors, method, "/explorer/"+kind.path+"/"+id+suffix+query, "")
			}
			full := func() explorerRows {
				st := newExplorerStore()
				st.memories = []store.Memory{{ID: 7, ChatSessionID: "s"}}
				st.evidence = []store.DirectEvidence{{ID: 7, ChatSessionID: "s"}}
				st.triples = []store.KGTriple{{ID: 7, ChatSessionID: "s"}}
				return explorerRows{st}
			}
			st := full()
			code, answer := call(st, nil, "7", "?chat_session_id=+s+")
			if code != 200 || answer["status"] != "ok" || answer["deleted"] != true || answer["target_type"] != kind.target || !slices.Equal(st.deleted, []string{kind.name + " 7"}) {
				t.Errorf("%s %s: %d %v", method, kind.name, code, answer)
			}
			if len(st.written) != 1 || st.written[0].EventType != "manual_delete" || st.written[0].Source != "explorer_manual_delete" || parseJSONMap(st.written[0].DetailsJSON)["previous"] == nil {
				t.Errorf("%s: log %+v", kind.name, st.written)
			}
			for _, test := range []struct {
				id, query, failing string
				err                error
				code               int
			}{
				{"x", "?chat_session_id=s", "", nil, 400}, {"0", "?chat_session_id=s", "", nil, 400}, {"7", "", "", nil, 400}, {"7", "?chat_session_id=+", "", nil, 400},
				{"8", "?chat_session_id=s", "", nil, 404}, {"7", "?chat_session_id=t", "", nil, 404},
				{"7", "?chat_session_id=s", kind.table, errBroken, 500},
				{"7", "?chat_session_id=s", "delete", errBroken, 500},
				{"7", "?chat_session_id=s", "delete", store.ErrNotFound, 404},
				{"7", "?chat_session_id=s", "delete", store.ErrNotEnabled, 503},
			} {
				st := full()
				st.fail[test.failing] = test.err
				if code, answer := call(st, nil, test.id, test.query); code != test.code || len(st.deleted)+len(st.written) != 0 {
					t.Errorf("%s %s %v: %d %v", method, kind.name, test, code, answer)
				}
			}
			if code, _ := call(newExplorerStore(), nil, "7", "?chat_session_id=s"); code != 503 {
				t.Errorf("%s of a store that cannot delete: %d", kind.name, code)
			}
			if kind.name == "triple" {
				continue
			}
			vectors := vector.NewFakeVectorStore()
			if code, answer := call(full(), vectors, "7", "?chat_session_id=s"); code != 200 || answer["status"] != "ok" || answer["vector_cleanup"].(map[string]any)["attempted"] != true {
				t.Errorf("%s with its vector: %d %v", kind.name, code, answer)
			}
			// The row is gone but its search document is not.
			if code, answer := call(full(), struct{ vector.VectorStore }{vectors}, "7", "?chat_session_id=s"); code != 200 || answer["status"] != "partial_error" || answer["deleted"] != true {
				t.Errorf("%s whose vector stays: %d %v", kind.name, code, answer)
			}
		}
	}
}

// editedVectors has the sources of a turn and takes the work for the vectors.
type editedVectors struct {
	store.Store
	store.ActiveSourceRevisionLister
	store.MemoryVectorOutboxStore
	sources []store.MemorySourceRevision
	readErr error
	saveErr error
	turn    int
	item    *store.MemoryVectorOutboxItem
}

func (s *editedVectors) ListActiveSourceRevisions(_ context.Context, _ string, from, _ int) ([]store.MemorySourceRevision, error) {
	s.turn = from
	return s.sources, s.readErr
}
func (s *editedVectors) EnqueueMemoryVectorOperation(_ context.Context, item *store.MemoryVectorOutboxItem) (bool, error) {
	s.item = item
	return s.saveErr == nil, s.saveErr
}

func TestEditedVectors(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC)
	good := store.MemorySourceRevision{SourceRevision: "r1", LifecycleState: "active", DerivedAdmissionState: "committed"}
	withdrawn, waiting := good, good
	withdrawn.LifecycleState, waiting.DerivedAdmissionState = "withdrawn", "pending"
	memory := func(st store.Store, mem store.Memory) map[string]any {
		return (&Server{Store: st}).enqueueEditedMemoryVector(context.Background(), "s", mem, at)
	}
	mem := store.Memory{ID: 7, TurnIndex: 4, SummaryJSON: `{"summary":"The gate opened"}`}
	for reason, st := range map[string]store.Store{
		"durable_vector_sync_unavailable":      newExplorerStore(),
		"active_source_revision_read_failed":   &editedVectors{readErr: errBroken},
		"active_source_revision_not_unique":    &editedVectors{sources: []store.MemorySourceRevision{good, good}},
		"active_source_revision_not_committed": &editedVectors{sources: []store.MemorySourceRevision{withdrawn}},
		"vector_sync_enqueue_failed":           &editedVectors{sources: []store.MemorySourceRevision{good}, saveErr: errBroken},
	} {
		got := memory(st, mem)
		if got["ok"] != false || got["reason"] != reason || got["document_id"] != "memory:s:7" || got["attempted"] != (reason == "vector_sync_enqueue_failed") {
			t.Errorf("%s: %v", reason, got)
		}
		if strings.HasSuffix(reason, "_failed") && got["error"] != "disk full" {
			t.Errorf("%s: %v", reason, got["error"])
		}
	}
	if got := memory(&editedVectors{sources: []store.MemorySourceRevision{waiting}}, mem); got["reason"] != "active_source_revision_not_committed" {
		t.Errorf("source not yet taken in: %v", got)
	}
	if got := memory(&editedVectors{}, mem); got["source_revision_count"] != 0 {
		t.Errorf("no source: %v", got)
	}
	st := &editedVectors{sources: []store.MemorySourceRevision{good}}
	got := memory(st, mem)
	if want := (fields{"attempted": true, "ok": true, "queued": true, "operation": "upsert", "document_id": "memory:s:7", "source_revision": "r1"}); !reflect.DeepEqual(got, want) {
		t.Errorf("queued: %v", got)
	}
	document := parseJSONMap(st.item.DocumentJSON)
	if st.turn != 4 || st.item.Status != "needs_embedding" || st.item.EmbeddingReady || st.item.SourceRevision != "r1" || !st.item.CreatedAt.Equal(at) || len(st.item.OperationKey) != 64 ||
		!strings.Contains(jsonText(t, document), "The gate opened") || !strings.Contains(jsonText(t, document), `"source_revision":"r1"`) {
		t.Errorf("work: %+v", st.item)
	}
	first := st.item.OperationKey
	if memory(st, mem); st.item.OperationKey != first {
		t.Error("the same edit has two keys")
	}
	if got := memory(st, store.Memory{ID: 7, TurnIndex: 4}); got["operation"] != "delete" || st.item.Status != "pending" || !st.item.EmbeddingReady || st.item.DocumentJSON != "" || st.item.OperationKey == first {
		t.Errorf("an emptied memory: %v %+v", got, st.item)
	}

	evidence := func(e store.DirectEvidence) map[string]any {
		return (&Server{Store: st}).enqueueEditedDirectEvidenceVector(context.Background(), "s", e, at)
	}
	row := store.DirectEvidence{ID: 9, SourceTurnEnd: 6, TurnAnchor: 5, EvidenceText: "He kept the key", ArchiveState: "committed", CaptureVerification: "verified"}
	if got := evidence(row); got["operation"] != "upsert" || got["document_id"] != "evidence:s:9" || st.turn != 6 || !strings.Contains(st.item.DocumentJSON, "He kept the key") {
		t.Errorf("evidence: %v %+v", got, st.item)
	}
	row.Tombstoned = true
	if got := evidence(row); got["operation"] != "delete" {
		t.Errorf("evidence taken out of use: %v", got)
	}
	if got := evidence(store.DirectEvidence{ID: 9}); got["reason"] != "missing_vector_document_identity" || got["ok"] != false {
		t.Errorf("evidence without a turn: %v", got)
	}
}
