package httpapi

import (
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/parallel"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

// memoryVectorDrain works off the vector queue once. A group is one turn's
// documents, mostly one embedding request, so there are as many lanes as the
// shared limit allows requests in flight. Claiming is safe to share: the
// store leases under a lock and holds back a document whose earlier operation
// is still open. Only the first lane takes deletes, which already go in large
// batches.
//
// Finding that nothing of a kind is waiting costs a look at the whole queue.
// One lane finds out for all, and a lane starts only when the one before it
// got something to do.
type memoryVectorDrain struct {
	s                        *Server
	owner                    string
	leaseDuration            time.Duration
	lanes                    int
	running                  parallel.Group
	upsertsDone, deletesDone atomic.Bool
	workLeft, worked, failed atomic.Bool
}

// processMemoryVectorLanes drains the vector queue and reports whether a lane
// stopped at its share with work possibly left.
func (s *Server) processMemoryVectorLanes(ctx context.Context, owner string, leaseDuration time.Duration) bool {
	lanes := 1
	if _, ok := s.Store.(store.MemoryVectorOutboxLaneStore); ok {
		lanes = embeddingRequests.maxInFlight()
	}
	for {
		drain := &memoryVectorDrain{s: s, owner: owner, leaseDuration: leaseDuration, lanes: lanes}
		drain.running.Go(func() { drain.lane(ctx, 0) })
		drain.running.Wait()
		if drain.workLeft.Load() {
			return true
		}
		// What was done may have been in the way of later work on the same
		// documents, so the queue counts as empty once a look finds nothing.
		if !drain.worked.Load() || drain.failed.Load() {
			return false
		}
	}
}

func (d *memoryVectorDrain) lane(ctx context.Context, index int) {
	leaseOwner := d.owner + ":vector"
	if index > 0 {
		leaseOwner = fmt.Sprintf("%s:%d", leaseOwner, index)
	}
	for groups := 0; ctx.Err() == nil; {
		if groups == memoryVectorGroupsPerWake {
			d.workLeft.Store(true)
			return
		}
		operation := d.nextOperation(index, groups)
		if operation == "" {
			return
		}
		items, err := d.s.claimMemoryVectorGroup(ctx, leaseOwner, d.leaseDuration, operation)
		if err == nil && len(items) == 0 {
			d.done(operation)
			continue
		}
		if err == nil {
			if groups == 0 && index+1 < d.lanes {
				d.running.Go(func() { d.lane(ctx, index+1) })
			}
			_, err = d.s.processClaimedMemoryVectorGroup(ctx, items, leaseOwner, d.leaseDuration)
		}
		if err != nil {
			slog.ErrorContext(ctx, "memory worker operation failed", "worker", leaseOwner, "operation", "vector_outbox",
				"errors", d.s.completeTurnPersistenceDiagnostics([]string{"processMemoryVectorOutboxGroup: " + err.Error()}))
			d.failed.Store(true)
			return
		}
		d.worked.Store(true)
		groups++
	}
}

// nextOperation is the kind of work that a lane should look for, or none. The
// first lane takes a group of deletes every so often, and nothing but deletes
// once the upserts are done.
func (d *memoryVectorDrain) nextOperation(index, groups int) string {
	upserts, deletes := !d.upsertsDone.Load(), index == 0 && !d.deletesDone.Load()
	switch {
	case deletes && (!upserts || groups%memoryVectorDeleteEvery == 0):
		return "delete"
	case upserts:
		return "upsert"
	}
	return ""
}

func (d *memoryVectorDrain) done(operation string) {
	if operation == "delete" {
		d.deletesDone.Store(true)
	} else {
		d.upsertsDone.Store(true)
	}
}
