package vector

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// slowUpsertStore holds the first write until the test lets it go on.
type slowUpsertStore struct {
	VectorStore
	started, goOn chan struct{}
	refuse        string
	requests      [][]string
	stored        map[string]bool
}

func (f *slowUpsertStore) Upsert(_ context.Context, _ string, docs []VectorDocument) error {
	ids := []string{}
	for _, doc := range docs {
		ids = append(ids, doc.ID)
	}
	f.requests = append(f.requests, ids)
	if len(f.requests) == 1 {
		close(f.started)
		<-f.goOn
	}
	for _, id := range ids {
		if id == f.refuse {
			return errors.New("refused")
		}
	}
	for _, id := range ids {
		f.stored[id] = true
	}
	return nil
}

func TestWaitingUpsertsAreStoredInOneRequest(t *testing.T) {
	for _, refuse := range []string{"", "c2"} {
		fake := &slowUpsertStore{VectorStore: NewFakeVectorStore(), started: make(chan struct{}), goOn: make(chan struct{}), refuse: refuse, stored: map[string]bool{}}
		fenced := NewMutationFencedStore(fake).(*mutationFencedStore)
		errs := map[string]error{}
		var mu sync.Mutex
		var wg sync.WaitGroup
		store := func(session string, ids ...string) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				docs := []VectorDocument{}
				for _, id := range ids {
					docs = append(docs, VectorDocument{ID: id, ChatSessionID: session, Embedding: []float32{1}})
				}
				err := fenced.Upsert(context.Background(), session, docs)
				mu.Lock()
				defer mu.Unlock()
				errs[ids[0]] = err
			}()
		}
		store("s", "a1", "a2")
		<-fake.started
		store("s", "b1", "b2")
		store("s", "c1", "c2")
		store("s", "a1x", "d2")
		store("other", "e1")
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
			fenced.upserts.mu.Lock()
			waiting := len(fenced.upserts.waiting)
			fenced.upserts.mu.Unlock()
			if waiting == 4 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%d upserts wait, want 4", waiting)
			}
		}
		close(fake.goOn)
		wg.Wait()
		if refuse == "" && len(fake.requests) != 3 {
			t.Fatalf("requests %v, want the first, the three of the session together and the other session", fake.requests)
		}
		for first, err := range errs {
			if (err != nil) != (refuse != "" && first == "c1") {
				t.Fatalf("refused %q: %s ended with %v", refuse, first, err)
			}
		}
		if want := map[string]int{"": 9, "c2": 7}[refuse]; len(fake.stored) != want {
			t.Fatalf("refused %q: %d documents stored, want %d", refuse, len(fake.stored), want)
		}
	}
}

func TestUpsertsThatNameADocumentTwiceStayApart(t *testing.T) {
	docs := func(ids ...string) (out []VectorDocument) {
		for _, id := range ids {
			out = append(out, VectorDocument{ID: id})
		}
		return out
	}
	big := []string{}
	for i := range joinedUpsertDocuments {
		big = append(big, fmt.Sprint(i))
	}
	own := &waitingUpsert{docs: docs("a")}
	queue := upsertQueue{waiting: []*waitingUpsert{{docs: docs("a", "b")}, {docs: docs("c", "c")}, {docs: docs("")}, {docs: docs(big...)}, own, {docs: docs("b")}}}
	if joined := queue.take(own); len(joined) != 2 || joined[1].docs[0].ID != "b" || len(queue.waiting) != 4 {
		t.Fatalf("joined %d, left %d", len(joined), len(queue.waiting))
	}
}
