package vector

import (
	"cmp"
	"context"
	"encoding/json"
	"math"
	"slices"
	"sync"

	"github.com/risulongmemory/archive-center-go/internal/parallel"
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
	listing.once.Do(func() { s.fillExhaustiveListing(ctx, ref, shared, generation, string(key), where, listing) })
	if !listing.ok {
		return nil, false
	}
	queryLen := dotProduct(query, query)
	if queryLen == 0 {
		return nil, false
	}
	// Only the scores are sorted; documents are large to move around.
	type scored struct {
		at              int
		dot, similarity float64
	}
	queryNorm := math.Sqrt(queryLen)
	ranked := make([]scored, len(listing.docs))
	for i := range listing.docs {
		embedding := listing.docs[i].Embedding
		if len(embedding) != len(query) {
			return nil, false
		}
		dot := dotProduct(query, embedding)
		similarity := math.Max(-1, math.Min(1, dot/(queryNorm*math.Sqrt(listing.squaredLen[i]))))
		ranked[i] = scored{i, dot, similarity}
	}
	slices.SortFunc(ranked, func(a, b scored) int {
		return cmp.Or(cmp.Compare(b.similarity, a.similarity), cmp.Compare(a.at, b.at))
	})
	docs := make([]VectorDocument, min(limit, len(ranked)))
	for i := range docs {
		found := ranked[i]
		doc := listing.docs[found.at]
		doc.Distance = math.Max(0, queryLen+listing.squaredLen[found.at]-2*found.dot)
		doc.Similarity = found.similarity
		doc.SimilarityAvailable = true
		doc.SimilaritySource = "cosine_from_query_and_stored_embedding"
		docs[i] = doc
	}
	return docs, true
}

func (s *chromaStore) fillExhaustiveListing(ctx context.Context, ref string, shared *SharedEmbeddings, generation uint64, key string, where map[string]any, listing *exhaustiveListing) {
	docs, ok := s.listedDocuments(ctx, ref, key, where)
	if !ok || len(docs) == 0 {
		return
	}
	ids := make([]string, len(docs))
	for i := range docs {
		ids[i] = docs[i].ID
	}
	// Embeddings are the bulk of the data, so those not kept from earlier
	// requests are read in bounded responses.
	var wg parallel.Group
	var mu sync.Mutex
	complete := true
	slots := make(chan struct{}, exhaustiveEmbeddingGets)
	for start := 0; start < len(ids); start += exhaustiveEmbeddingsPerGet {
		end := min(start+exhaustiveEmbeddingsPerGet, len(ids))
		slots <- struct{}{}
		wg.Go(func() {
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
		})
	}
	wg.Wait()
	if !complete {
		return
	}
	squaredLen := make([]float64, len(docs))
	for i := range docs {
		squaredLen[i] = dotProduct(docs[i].Embedding, docs[i].Embedding)
		if squaredLen[i] == 0 {
			return
		}
	}
	listing.docs, listing.squaredLen, listing.ok = docs, squaredLen, true
}

// dotProduct adds up four values at a time, so the processor need not wait
// for each sum before starting the next.
func dotProduct(a, b []float32) float64 {
	var s0, s1, s2, s3 float64
	b = b[:len(a)]
	i := 0
	for ; i+4 <= len(a); i += 4 {
		x, y := a[i:i+4:i+4], b[i:i+4:i+4]
		s0 += float64(x[0]) * float64(y[0])
		s1 += float64(x[1]) * float64(y[1])
		s2 += float64(x[2]) * float64(y[2])
		s3 += float64(x[3]) * float64(y[3])
	}
	for ; i < len(a); i++ {
		s0 += float64(a[i]) * float64(b[i])
	}
	return s0 + s1 + s2 + s3
}
