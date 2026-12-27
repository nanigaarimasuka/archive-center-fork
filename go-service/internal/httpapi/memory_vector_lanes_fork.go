package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// processMemoryVectorLanes drains the vector queue and reports whether a lane
// stopped at its share with work possibly left. A group is one turn's
// documents, mostly one embedding request, so there are as many lanes as the
// shared limit allows requests in flight. Claiming is safe to share: the
// store leases under a lock and holds back a document whose earlier operation
// is still open. Only the first lane takes deletes, which already go in large
// batches.
func (s *Server) processMemoryVectorLanes(ctx context.Context, owner string, leaseDuration time.Duration) bool {
	lanes := 1
	if _, ok := s.Store.(store.MemoryVectorOutboxLaneStore); ok {
		lanes = embeddingRequests.maxInFlight()
	}
	processed := make([]int, lanes)
	var wg sync.WaitGroup
	for lane := 1; lane < lanes; lane++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			processed[lane] = s.processMemoryVectorLane(ctx, fmt.Sprintf("%s:vector:%d", owner, lane), leaseDuration, false)
		}()
	}
	processed[0] = s.processMemoryVectorLane(ctx, owner+":vector", leaseDuration, true)
	wg.Wait()
	for _, groups := range processed {
		if groups == memoryVectorGroupsPerWake {
			return true
		}
	}
	return false
}

func (s *Server) processMemoryVectorLane(ctx context.Context, leaseOwner string, leaseDuration time.Duration, deletes bool) int {
	groups := 0
	for ctx.Err() == nil && groups < memoryVectorGroupsPerWake {
		preferredOperation := "upsert"
		if deletes && groups%memoryVectorDeleteEvery == 0 {
			preferredOperation = "delete"
		}
		results, err := s.processMemoryVectorOutboxGroupPreferred(ctx, leaseOwner, time.Now().UTC(), leaseDuration, preferredOperation)
		if deletes && (err == nil || errors.Is(err, store.ErrNotFound)) && len(results) == 0 {
			results, err = s.processMemoryVectorOutboxGroupPreferred(ctx, leaseOwner, time.Now().UTC(), leaseDuration, "")
		}
		if err != nil {
			slog.ErrorContext(ctx, "memory worker operation failed", "worker", leaseOwner, "operation", "vector_outbox",
				"errors", s.completeTurnPersistenceDiagnostics([]string{"processMemoryVectorOutboxGroupPreferred: " + err.Error()}))
		}
		if err != nil || len(results) == 0 {
			break
		}
		groups++
	}
	return groups
}
