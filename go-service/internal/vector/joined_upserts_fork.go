package vector

import (
	"context"
	"strings"
	"sync"
)

// joinedUpsertDocuments is the most documents that waiting upserts are joined
// to. The server stores a document in a request of this size for about two
// thirds of what it costs in a request of 32; larger ones gain little more and
// keep searches waiting.
const joinedUpsertDocuments = 128

// waitingUpsert is one caller's documents that wait for the fence.
type waitingUpsert struct {
	sessionID string
	docs      []VectorDocument
	// stored is set by the caller that wrote these documents with its own; it
	// is read and written inside the fence.
	stored bool
}

type upsertQueue struct {
	mu      sync.Mutex
	waiting []*waitingUpsert
}

// Upsert stores the documents. Whoever passes the fence also stores what others
// are waiting to store, since one larger request is cheaper than several.
func (s *mutationFencedStore) Upsert(ctx context.Context, sessionID string, docs []VectorDocument) error {
	own := &waitingUpsert{sessionID: sessionID, docs: docs}
	s.upserts.add(own)
	s.mu.Lock()
	defer s.mu.Unlock()
	if own.stored {
		return nil
	}
	joined := s.upserts.take(own)
	if len(joined) > 1 {
		var all []VectorDocument
		for _, upsert := range joined {
			all = append(all, upsert.docs...)
		}
		s.changing(all)
		if s.delegate.Upsert(ctx, sessionID, all) == nil {
			for _, upsert := range joined {
				upsert.stored = true
			}
			return nil
		}
		// Each caller tries again with its own documents, for its own error.
	}
	s.changing(docs)
	return s.delegate.Upsert(ctx, sessionID, docs)
}

func (q *upsertQueue) add(upsert *waitingUpsert) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.waiting = append(q.waiting, upsert)
}

// take removes own from the queue, and with it the upserts that can go in the
// same request: of the same session, and naming no document twice, which the
// server refuses.
func (q *upsertQueue) take(own *waitingUpsert) []*waitingUpsert {
	q.mu.Lock()
	defer q.mu.Unlock()
	named := make(map[string]bool, joinedUpsertDocuments)
	joined, left := []*waitingUpsert{own}, []*waitingUpsert{}
	count := len(own.docs)
	canJoin := nameDocuments(named, own.docs)
	for _, upsert := range q.waiting {
		switch {
		case upsert == own:
		case canJoin && upsert.sessionID == own.sessionID && count+len(upsert.docs) <= joinedUpsertDocuments &&
			nameDocuments(named, upsert.docs):
			count += len(upsert.docs)
			joined = append(joined, upsert)
		default:
			left = append(left, upsert)
		}
	}
	q.waiting = left
	return joined
}

// nameDocuments adds the documents' names, unless one is missing or known.
func nameDocuments(named map[string]bool, docs []VectorDocument) bool {
	own := make(map[string]bool, len(docs))
	for _, doc := range docs {
		id := strings.TrimSpace(doc.ID)
		if id == "" || named[id] || own[id] {
			return false
		}
		own[id] = true
	}
	for id := range own {
		named[id] = true
	}
	return true
}
