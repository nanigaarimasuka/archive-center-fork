package vector

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"sort"
	"sync"
)

type exhaustiveSearchKey struct{}

// WithExhaustiveSearch marks searches whose limit is meant to cover every
// matching document. Chroma answers each such query by ranking and sending
// all of them again; instead the documents are listed once for all searches
// under ctx and compared here. Unlike Chroma's approximate index this leaves
// no matching document out. Sharing needs WithSharedEmbeddings as well; a
// search that cannot use it queries Chroma as before.
func WithExhaustiveSearch(ctx context.Context) context.Context {
	return context.WithValue(ctx, exhaustiveSearchKey{}, true)
}

// exhaustiveListing is every document matching one filter, listed by the
// first search that needs it.
type exhaustiveListing struct {
	once       sync.Once
	docs       []VectorDocument
	squaredLen []float64
	ok         bool
}

const (
	exhaustiveListPageSize     = 10000
	exhaustiveEmbeddingsPerGet = 1000
	exhaustiveEmbeddingGets    = 3
)

func (s *SharedEmbeddings) listing(generation uint64, key string) *exhaustiveListing {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listings == nil || s.listingGeneration != generation {
		s.listings, s.listingGeneration = map[string]*exhaustiveListing{}, generation
	}
	listing := s.listings[key]
	if listing == nil {
		listing = &exhaustiveListing{}
		s.listings[key] = listing
	}
	return listing
}

// exhaustiveSearch reports false when the search must go to Chroma.
func (s *chromaStore) exhaustiveSearch(ctx context.Context, ref string, query []float32, limit int, where map[string]any) ([]VectorDocument, bool) {
	if ctx.Value(exhaustiveSearchKey{}) == nil {
		return nil, false
	}
	shared, generation, ok := sharedEmbeddingsFrom(ctx)
	if !ok {
		return nil, false
	}
	key, err := json.Marshal(where)
	if err != nil {
		return nil, false
	}
	listing := shared.listing(generation, string(key))
	listing.once.Do(func() { s.fillExhaustiveListing(ctx, ref, shared, generation, where, listing) })
	if !listing.ok {
		return nil, false
	}
	var queryLen float64
	for _, value := range query {
		queryLen += float64(value) * float64(value)
	}
	if queryLen == 0 {
		return nil, false
	}
	docs := make([]VectorDocument, len(listing.docs))
	for i, doc := range listing.docs {
		if len(doc.Embedding) != len(query) {
			return nil, false
		}
		var dot float64
		for j, value := range doc.Embedding {
			dot += float64(query[j]) * float64(value)
		}
		doc.Distance = math.Max(0, queryLen+listing.squaredLen[i]-2*dot)
		doc.Similarity = math.Max(-1, math.Min(1, dot/(math.Sqrt(queryLen)*math.Sqrt(listing.squaredLen[i]))))
		doc.SimilarityAvailable = true
		doc.SimilaritySource = "cosine_from_query_and_stored_embedding"
		docs[i] = doc
	}
	sort.SliceStable(docs, func(i, j int) bool { return docs[i].Similarity > docs[j].Similarity })
	if len(docs) > limit {
		docs = docs[:limit]
	}
	return docs, true
}

func (s *chromaStore) fillExhaustiveListing(ctx context.Context, ref string, shared *SharedEmbeddings, generation uint64, where map[string]any, listing *exhaustiveListing) {
	docs, ids := []VectorDocument{}, []string{}
	seen := map[string]bool{}
	for offset := 0; ; offset += exhaustiveListPageSize {
		body := map[string]any{
			"include": []string{"metadatas", "documents"},
			"limit":   exhaustiveListPageSize,
			"offset":  offset,
		}
		if len(where) > 0 {
			body["where"] = where
		}
		var out struct {
			IDs       []string         `json:"ids"`
			Documents []string         `json:"documents"`
			Metadatas []map[string]any `json:"metadatas"`
		}
		if _, err := s.doJSON(ctx, http.MethodPost, s.collectionOperationPath(ref, "get"), body, &out, http.StatusOK); err != nil {
			return
		}
		for i, id := range out.IDs {
			if seen[id] {
				continue
			}
			seen[id] = true
			meta, text := map[string]any{}, ""
			if i < len(out.Metadatas) && out.Metadatas[i] != nil {
				meta = out.Metadatas[i]
			}
			if i < len(out.Documents) {
				text = out.Documents[i]
			}
			docs, ids = append(docs, vectorDocumentFromChroma(id, text, meta)), append(ids, id)
		}
		if len(out.IDs) < exhaustiveListPageSize {
			break
		}
	}
	if len(docs) == 0 {
		return
	}
	// Embeddings are the bulk of the data, so those not kept from earlier
	// requests are read in bounded responses.
	var wg sync.WaitGroup
	var mu sync.Mutex
	complete := true
	slots := make(chan struct{}, exhaustiveEmbeddingGets)
	for start := 0; start < len(ids); start += exhaustiveEmbeddingsPerGet {
		end := min(start+exhaustiveEmbeddingsPerGet, len(ids))
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			embeddings, ok := s.sharedSearchEmbeddings(ctx, ref, shared, generation, ids[start:end])
			if !ok {
				mu.Lock()
				complete = false
				mu.Unlock()
				return
			}
			for i, embedding := range embeddings {
				docs[start+i].Embedding = embedding
			}
		}()
	}
	wg.Wait()
	if !complete {
		return
	}
	squaredLen := make([]float64, len(docs))
	for i := range docs {
		for _, value := range docs[i].Embedding {
			squaredLen[i] += float64(value) * float64(value)
		}
		if squaredLen[i] == 0 {
			return
		}
	}
	listing.docs, listing.squaredLen, listing.ok = docs, squaredLen, true
}
