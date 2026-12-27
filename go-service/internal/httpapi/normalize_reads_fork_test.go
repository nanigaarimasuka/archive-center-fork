package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

func TestTimelineDerivedTurnsCountsEachTurnOnce(t *testing.T) {
	sid := "sess-derived"
	srv := NewServer(config.Default())
	srv.Store = &memoryFakeStore{
		memories:      []store.Memory{{ID: 1, ChatSessionID: sid, TurnIndex: 1}, {ID: 2, ChatSessionID: sid, TurnIndex: 5}, {ID: 3, ChatSessionID: "other", TurnIndex: 4}},
		evidenceItems: []store.DirectEvidence{{ID: 1, ChatSessionID: sid, TurnAnchor: 5}, {ID: 2, ChatSessionID: sid, TurnAnchor: 5}},
		kgTriples:     []store.KGTriple{{ID: 1, ChatSessionID: sid, SourceTurn: 1}},
		episodes:      []store.EpisodeSummary{{ID: 1, ChatSessionID: sid, FromTurn: 1, ToTurn: 5}},
	}
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/timeline/derived-turns?sessionId="+sid, nil))
	var got struct {
		Status string                `json:"status"`
		Total  int                   `json:"total"`
		Items  []timelineDerivedItem `json:"items"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	want := []timelineDerivedItem{
		{Type: "episode", TurnIndex: 5, Count: 1, FromTurn: 1, ToTurn: 5},
		{Type: "evidence", TurnIndex: 5, Count: 2},
		{Type: "memory", TurnIndex: 5, Count: 1},
		{Type: "kg_triple", TurnIndex: 1, Count: 1},
		{Type: "memory", TurnIndex: 1, Count: 1},
	}
	if got.Status != "ok" || got.Total != 6 || !reflect.DeepEqual(got.Items, want) {
		t.Fatalf("got %+v", got)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/timeline/derived-turns", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("no session: %d", rec.Code)
	}
}

type countingVectorLister struct {
	vector.VectorStore
	calls int
	err   error
}

func (c *countingVectorLister) ListDocuments(ctx context.Context, sid string) ([]vector.VectorDocument, error) {
	c.calls++
	if c.err != nil {
		return nil, c.err
	}
	return c.VectorStore.(vector.DocumentLister).ListDocuments(ctx, sid)
}

// The vector check lists the vectors once, and says so when it cannot.
func TestVectorCheckSharesOneListingAndReportsItsFailure(t *testing.T) {
	sid := "sess-listing"
	for _, listErr := range []error{nil, errors.New("too many SQL variables")} {
		vectors := &countingVectorLister{VectorStore: vector.NewFakeVectorStore(), err: listErr}
		cfg := config.Default()
		cfg.ChromaEndpoint = "http://chroma.invalid"
		srv := &Server{Cfg: cfg, Vector: vectors, Store: &turnRecordingStore{returnMemories: []store.Memory{
			{ID: 1, ChatSessionID: sid, TurnIndex: 1, SummaryJSON: `{"turn_summary":"one"}`, Embedding: `[0.1]`},
		}}}
		result, err := srv.runAdminReindexJob(context.Background(), sid, map[string]any{"dry_run": true}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if vectors.calls != 1 {
			t.Fatalf("listed the vectors %d times (listing error %v)", vectors.calls, listErr)
		}
		gaps := mapFromAny(result["vector_gaps"])
		if listErr == nil && (result["vector_gaps_error"] != "" || intFromAny(gaps["missing_count"], -1) != 1) {
			t.Fatalf("result: %v / %v", result["vector_gaps_error"], gaps)
		}
		if listErr != nil && result["vector_gaps_error"] != listErr.Error() {
			t.Fatalf("a failed listing was not reported: %v", result["vector_gaps_error"])
		}
	}
}
