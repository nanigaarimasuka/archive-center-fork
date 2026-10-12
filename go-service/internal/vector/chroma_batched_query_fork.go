package vector

import (
	"context"
	"encoding/json"
)

// One request asks many questions of the same documents: the same filter and
// result count with another query vector each. Chroma resolves the filter
// again for every query request, which is most of its work, but accepts
// several query vectors in one and answers each as if it were asked alone.
//
// So searches that differ only in the vector take turns: while one query is
// running, those that arrive wait and are then sent together. Nothing waits
// for a timer; a search with no other one running is sent at once.

const (
	// The most query vectors in one request, which bounds its response.
	maxBatchedQueries = 16
	// Query requests in flight for one set of shared embeddings. This is a
	// transport bound, not a recall limit.
	maxConcurrentQueries = 4
)

// queryLane is the searches that differ only in their query vector.
type queryLane struct {
	turn chan struct{} // held by the batch being sent
	next *queryBatch   // still accepting searches; guarded by SharedEmbeddings.mu
}

type queryBatch struct {
	vectors [][]float32
	done    chan struct{}
	out     chromaQueryResponse
	err     error
}

type querySend func(vectors [][]float32) (chromaQueryResponse, error)

// batchedQuery sends vector along with other waiting searches of its lane and
// returns its own part of the response. Without ok the search must be sent on
// its own.
func (s *SharedEmbeddings) batchedQuery(ctx context.Context, lane string, vector []float32, send querySend) (chromaQueryResponse, bool) {
	s.mu.Lock()
	if s.lanes == nil {
		s.lanes = map[string]*queryLane{}
		s.querySlots = make(chan struct{}, maxConcurrentQueries)
	}
	l := s.lanes[lane]
	if l == nil {
		l = &queryLane{turn: make(chan struct{}, 1)}
		s.lanes[lane] = l
	}
	batch := l.next
	first := batch == nil || len(batch.vectors) >= maxBatchedQueries
	if first {
		batch = &queryBatch{done: make(chan struct{})}
		l.next = batch
	}
	index := len(batch.vectors)
	batch.vectors = append(batch.vectors, vector)
	s.mu.Unlock()

	if first {
		// The first search of a batch sends it when the lane is free.
		s.sendBatch(ctx, l, batch, send)
	} else {
		select {
		case <-batch.done:
		case <-ctx.Done():
			return chromaQueryResponse{}, false
		}
	}
	if batch.err != nil {
		return chromaQueryResponse{}, false
	}
	return batch.out.only(index, len(batch.vectors))
}

func (s *SharedEmbeddings) sendBatch(ctx context.Context, l *queryLane, batch *queryBatch, send querySend) {
	defer close(batch.done)
	acquired := false
	select {
	case l.turn <- struct{}{}:
		acquired = true
		defer func() { <-l.turn }()
	case <-ctx.Done():
	}
	if acquired {
		select {
		case s.querySlots <- struct{}{}:
			defer func() { <-s.querySlots }()
		case <-ctx.Done():
			acquired = false
		}
	}
	// From here on no search joins the batch.
	s.mu.Lock()
	if l.next == batch {
		l.next = nil
	}
	s.mu.Unlock()
	if !acquired {
		batch.err = ctx.Err()
		return
	}
	batch.out, batch.err = send(batch.vectors)
}

// only returns the answer to one of count query vectors, in the shape of a
// response to that query alone.
func (r chromaQueryResponse) only(index, count int) (chromaQueryResponse, bool) {
	if len(r.IDs) != count || len(r.Documents) != count || len(r.Metadatas) != count || len(r.Distances) != count {
		return chromaQueryResponse{}, false
	}
	return chromaQueryResponse{
		IDs:       r.IDs[index : index+1],
		Documents: r.Documents[index : index+1],
		Metadatas: r.Metadatas[index : index+1],
		Distances: r.Distances[index : index+1],
	}, true
}

// queryLaneKey names the lane of a query body: everything but its vectors.
func queryLaneKey(path string, body map[string]any) (string, bool) {
	rest := make(map[string]any, len(body))
	for key, value := range body {
		if key != "query_embeddings" {
			rest[key] = value
		}
	}
	encoded, err := json.Marshal(rest)
	return path + "\n" + string(encoded), err == nil
}
