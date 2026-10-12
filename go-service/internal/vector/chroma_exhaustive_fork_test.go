package vector

import (
	"context"
	"encoding/json"
	"math"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"testing"
)

// Exhaustive searches return what full queries of the same documents return,
// see writes made between them, and fall back when documents cannot be read.
func TestExhaustiveSearchMatchesFullQueries(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	fake := newSharedEmbeddingChroma(r, 60, 8)
	for _, doc := range fake.docs {
		if len(doc.values) == 0 {
			delete(fake.docs, doc.id)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(fake.serve))
	defer server.Close()
	open := func() VectorStore {
		store, err := NewChromaStore(server.URL, "archive_center_vectors", "/api/v2")
		if err != nil {
			t.Fatal(err)
		}
		return NewMutationFencedStore(store)
	}
	searches := []sharedEmbeddingSearch{}
	for i := 0; i < 12; i++ {
		query := make([]float32, 8)
		for j := range query {
			query[j] = float32(r.Float64() - 0.5)
		}
		searches = append(searches, sharedEmbeddingSearch{[]string{"s0", "s1"}[i%2], query, 100, `source_table == "precise_memory_units"`})
	}
	check := func(name string, store VectorStore, wantQueries bool) {
		t.Helper()
		want, _ := runSharedEmbeddingSearches(context.Background(), open(), searches)
		queries := 0
		ctx := WithQueryResponseObserver(WithSharedEmbeddings(context.Background()), func(int, int) { queries++ })
		if !wantQueries {
			ctx = WithExhaustiveSearch(ctx)
		} else {
			ctx = WithExhaustiveSearch(WithSharedEmbeddings(context.Background()))
		}
		got, errs := runSharedEmbeddingSearches(ctx, store, searches)
		if queries != 0 {
			t.Fatalf("%s: %d queries were sent", name, queries)
		}
		for i := range want {
			if errs[i] != "" || len(got[i]) != len(want[i]) || len(want[i]) == 0 {
				t.Fatalf("%s: search %d: %d documents (%s), want %d", name, i, len(got[i]), errs[i], len(want[i]))
			}
			for j := range want[i] {
				g, w := got[i][j], want[i][j]
				if math.Abs(g.Distance-w.Distance) > 1e-6 {
					t.Fatalf("%s: distance %v, want %v", name, g.Distance, w.Distance)
				}
				g.Distance = w.Distance
				if !reflect.DeepEqual(g, w) {
					t.Fatalf("%s: search %d document %d = %+v, want %+v", name, i, j, g, w)
				}
			}
		}
	}
	store := open()
	check("first", store, false)
	check("kept embeddings", store, false)
	for id, doc := range fake.docs {
		if doc.meta["source_table"] == "precise_memory_units" {
			if err := store.Upsert(context.Background(), doc.meta["chat_session_id"].(string), []VectorDocument{{ID: id, Embedding: []float32{1, 0, 0, 0, 0, 0, 0, 1}}}); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	check("after a write", store, false)
	fake.getStatus = 500
	check("listing fails", store, true)
	fake.getStatus, fake.getDrop = 0, true
	check("embedding missing", open(), true)
}

func TestExhaustiveSearchKeepsLimit(t *testing.T) {
	fake := newSharedEmbeddingChroma(rand.New(rand.NewSource(3)), 40, 4)
	for _, doc := range fake.docs {
		if len(doc.values) == 0 {
			delete(fake.docs, doc.id)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(fake.serve))
	defer server.Close()
	chroma, err := NewChromaStore(server.URL, "archive_center_vectors", "/api/v2")
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithExhaustiveSearch(WithSharedEmbeddings(context.Background()))
	docs, err := NewMutationFencedStore(chroma).Search(ctx, "s0", []float32{1, 0, 0, 0}, 3, "")
	if err != nil || len(docs) != 3 || docs[0].Similarity < docs[2].Similarity {
		t.Fatalf("docs = %d, err = %v", len(docs), err)
	}
}

// list answers a paged /get by filter, in id order.
func (c *sharedEmbeddingChroma) list(w http.ResponseWriter, body map[string]any) {
	ids := []string{}
	for id, doc := range c.docs {
		if body["where"] == nil || c.matches(doc, body["where"]) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	offset, limit := int(body["offset"].(float64)), int(body["limit"].(float64))
	ids = ids[min(offset, len(ids)):min(offset+limit, len(ids))]
	texts, metas := []string{}, []map[string]any{}
	for _, id := range ids {
		texts, metas = append(texts, c.docs[id].text), append(metas, c.docs[id].meta)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ids": ids, "documents": texts, "metadatas": metas})
}
