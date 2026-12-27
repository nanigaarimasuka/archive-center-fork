package httpapi

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

// laneQueueStore hands out one item per claim. Without a vector store every
// claimed item ends in FailMemoryVectorOperation, which waits for company.
type laneQueueStore struct {
	store.Store
	mu       sync.Mutex
	upserts  int
	deletes  int
	nextID   int64
	open     map[int64]string
	owners   map[string]bool
	inFlight int
	peak     int
	want     int
	together chan struct{}
	deleters map[string]bool
}

func (f *laneQueueStore) EnqueueMemoryVectorOperation(context.Context, *store.MemoryVectorOutboxItem) (bool, error) {
	return false, nil
}

func (f *laneQueueStore) ClaimMemoryVectorOperations(ctx context.Context, owner string, now time.Time, lease time.Duration) ([]*store.MemoryVectorOutboxItem, error) {
	items, err := f.ClaimMemoryVectorOperationsByOperation(ctx, owner, now, lease, "upsert")
	if err != nil {
		return f.ClaimMemoryVectorOperationsByOperation(ctx, owner, now, lease, "delete")
	}
	return items, nil
}

func (f *laneQueueStore) ClaimMemoryVectorOperationsByOperation(_ context.Context, owner string, _ time.Time, _ time.Duration, operation string) ([]*store.MemoryVectorOutboxItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	left := &f.upserts
	if operation == "delete" {
		left = &f.deletes
		f.deleters[owner] = true
	}
	if *left == 0 {
		return nil, store.ErrNotFound
	}
	*left--
	f.nextID++
	f.open[f.nextID] = owner
	f.owners[owner] = true
	return []*store.MemoryVectorOutboxItem{{ID: f.nextID, Operation: operation, LeaseOwner: owner, Attempts: 1}}, nil
}

func (f *laneQueueStore) CompleteMemoryVectorOperation(context.Context, int64, string, time.Time) error {
	return nil
}

func (f *laneQueueStore) FailMemoryVectorOperation(_ context.Context, id int64, owner string, _, _ time.Time, _ bool, _ string) error {
	f.mu.Lock()
	if f.open[id] != owner {
		f.mu.Unlock()
		return store.ErrNotFound
	}
	delete(f.open, id)
	f.inFlight++
	if f.inFlight > f.peak {
		f.peak = f.inFlight
		if f.peak == f.want {
			close(f.together)
		}
	}
	f.mu.Unlock()
	select {
	case <-f.together:
	case <-time.After(5 * time.Second):
	}
	f.mu.Lock()
	f.inFlight--
	f.mu.Unlock()
	return nil
}

func TestVectorQueueLanesFollowTheEmbeddingLimit(t *testing.T) {
	withEmbeddingLimits(t, 3, 16)
	// Fewer than one lane's share, so no lane can stop with work left.
	fake := &laneQueueStore{Store: store.NewNoopStore(), upserts: memoryVectorGroupsPerWake - 2, deletes: 1, want: 3, together: make(chan struct{}),
		open: map[int64]string{}, owners: map[string]bool{}, deleters: map[string]bool{}}
	srv := NewServer(config.Default())
	srv.Store, srv.Vector = fake, nil
	srv.RuntimeConfig.Synced = true

	if srv.processMemoryVectorLanes(context.Background(), "w", time.Minute) {
		t.Fatal("a drained queue asks for another wake")
	}
	if fake.upserts != 0 || fake.deletes != 0 || len(fake.open) != 0 || fake.nextID != memoryVectorGroupsPerWake-1 {
		t.Fatalf("left %d upserts, %d deletes, %d open after %d claims", fake.upserts, fake.deletes, len(fake.open), fake.nextID)
	}
	if fake.peak != 3 || len(fake.owners) != 3 {
		t.Fatalf("peak = %d with owners %v, want 3 lanes at once", fake.peak, fake.owners)
	}
	if len(fake.deleters) != 1 || !fake.deleters["w:vector"] {
		t.Fatalf("deletes were claimed by %v, want the first lane only", fake.deleters)
	}

	fake.upserts = 100
	if !srv.processMemoryVectorLanes(context.Background(), "w", time.Minute) || fake.upserts != 100-3*memoryVectorGroupsPerWake {
		t.Fatalf("left %d after one wake, want each lane to stop at its share and ask for another", fake.upserts)
	}
	for owner := range fake.owners {
		if !strings.HasPrefix(owner, "w:vector") {
			t.Fatalf("owner = %q", owner)
		}
	}
}
