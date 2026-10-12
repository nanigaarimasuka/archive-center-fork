package vector

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// Searches that arrive while one is running are sent in one request, and each
// gets what its own request returns; if that request fails they are sent one
// by one.
func TestWaitingSearchesAreSentTogether(t *testing.T) {
	for name, failBatches := range map[string]bool{"together": false, "one by one after a failure": true} {
		t.Run(name, func(t *testing.T) {
			r := rand.New(rand.NewSource(7))
			const dim, searches = 6, 10
			chroma := newSharedEmbeddingChroma(r, 60, dim)
			var mu sync.Mutex
			var sizes []int
			firstArrived, release := make(chan struct{}), make(chan struct{})
			hold := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if strings.HasSuffix(req.URL.Path, "/query") {
					data, _ := io.ReadAll(req.Body)
					req.Body = io.NopCloser(bytes.NewReader(data))
					var body struct {
						Vectors [][]float64 `json:"query_embeddings"`
					}
					_ = json.Unmarshal(data, &body)
					mu.Lock()
					sizes = append(sizes, len(body.Vectors))
					wait := hold && len(sizes) == 1
					mu.Unlock()
					if wait {
						close(firstArrived)
						<-release
					}
					if failBatches && len(body.Vectors) > 1 {
						http.Error(w, "too many", http.StatusInternalServerError)
						return
					}
				}
				chroma.serve(w, req)
			}))
			defer server.Close()
			raw, err := NewChromaStore(server.URL, "archive_center_vectors", "/api/v2")
			if err != nil {
				t.Fatal(err)
			}
			store := NewMutationFencedStore(raw)
			vectors := make([][]float32, searches)
			want := make([][]VectorDocument, searches)
			for i := range vectors {
				for j := 0; j < dim; j++ {
					vectors[i] = append(vectors[i], float32(r.Float64()-0.5))
				}
				if want[i], err = store.Search(context.Background(), "s0", vectors[i], 5, ""); err != nil {
					t.Fatal(err)
				}
			}
			mu.Lock()
			sizes, hold = nil, true
			mu.Unlock()

			ctx := WithSharedEmbeddings(context.Background())
			shared := ctx.Value(sharedEmbeddingsKey{}).(*SharedEmbeddings)
			got, errs := make([][]VectorDocument, searches), make([]error, searches)
			var wg sync.WaitGroup
			search := func(i int) {
				wg.Add(1)
				go func() {
					defer wg.Done()
					got[i], errs[i] = store.Search(ctx, "s0", vectors[i], 5, "")
				}()
			}
			search(0)
			<-firstArrived
			for i := 1; i < searches; i++ {
				search(i)
			}
			waiting := func() int {
				shared.mu.Lock()
				defer shared.mu.Unlock()
				for _, lane := range shared.lanes {
					if lane.next != nil {
						return len(lane.next.vectors)
					}
				}
				return 0
			}
			for deadline := time.Now().Add(10 * time.Second); waiting() != searches-1; time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("%d searches wait, want %d", waiting(), searches-1)
				}
			}
			close(release)
			wg.Wait()
			for i := range vectors {
				if errs[i] != nil || !sameVectorDocuments(got[i], want[i]) {
					t.Fatalf("search %d: %v\n got %#v\nwant %#v", i, errs[i], got[i], want[i])
				}
			}
			wantRequests := 2
			if failBatches {
				wantRequests += searches - 1
			}
			if len(sizes) != wantRequests || sizes[0] != 1 || sizes[1] != searches-1 {
				t.Fatalf("query vectors per request = %v", sizes)
			}
		})
	}
}

// A search whose context ends while it waits does not keep the others from
// being sent.
func TestCancelledSearchLeavesItsLane(t *testing.T) {
	shared := &SharedEmbeddings{}
	answer := func(vectors [][]float32) (chromaQueryResponse, error) {
		n := len(vectors)
		return chromaQueryResponse{IDs: make([][]string, n), Documents: make([][]string, n), Metadatas: make([][]map[string]any, n), Distances: make([][]float64, n)}, nil
	}
	running, release := make(chan struct{}), make(chan struct{})
	done := make(chan bool)
	go func() {
		_, ok := shared.batchedQuery(context.Background(), "lane", nil, func(v [][]float32) (chromaQueryResponse, error) {
			close(running)
			<-release
			return answer(v)
		})
		done <- ok
	}()
	<-running
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := shared.batchedQuery(ctx, "lane", nil, answer); ok {
		t.Fatal("a cancelled search was answered")
	}
	close(release)
	if !<-done {
		t.Fatal("the running search was not answered")
	}
	if _, ok := shared.batchedQuery(context.Background(), "lane", nil, answer); !ok {
		t.Fatal("the lane is stuck")
	}
}

func TestReadChromaBodyReadsSizedChunkedAndCutBodies(t *testing.T) {
	text := strings.Repeat("0.125,", 4000)
	for name, tc := range map[string]struct {
		length int64
		body   string
		fails  bool
	}{"sized": {int64(len(text)), text, false}, "chunked": {-1, text, false}, "empty": {0, "", false}, "cut": {int64(len(text)) + 1, text, true}} {
		data, err := readChromaBody(&http.Response{ContentLength: tc.length, Body: io.NopCloser(strings.NewReader(tc.body))})
		if string(data) != tc.body || (err != nil) != tc.fails {
			t.Fatalf("%s: %d bytes, %v", name, len(data), err)
		}
	}
}
