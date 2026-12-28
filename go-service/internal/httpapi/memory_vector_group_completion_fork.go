package httpapi

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// completeMemoryVectorGroup stores the outcome of the operations that were
// carried out. A document whose turn was replaced meanwhile is taken out again.
// It returns the first error that is not about a replaced turn.
func (s *Server) completeMemoryVectorGroup(ctx, vectorCtx context.Context, outbox store.MemoryVectorOutboxStore, results []memoryVectorProcessResult, leaseOwner string) error {
	done, positions := []store.MemoryVectorCompletion{}, []int{}
	for i := range results {
		if results[i].done != nil {
			done, positions = append(done, *results[i].done), append(positions, i)
		}
	}
	if len(done) == 0 {
		return nil
	}
	outcomes, err := storeMemoryVectorCompletions(ctx, outbox, leaseOwner, done)
	if err != nil {
		return err
	}
	var firstErr error
	outdated := []string{}
	for i, outcome := range outcomes {
		result := &results[positions[i]]
		switch {
		case outcome == nil:
			result.CanonicalState = "completed"
		case errors.Is(outcome, store.ErrSourceRevisionStale) && result.Operation == "upsert":
			result.CanonicalState = "stale_rejected"
			outdated = append(outdated, result.DocumentID)
		case firstErr == nil:
			firstErr = outcome
		}
	}
	if deleter, ok := s.Vector.(vector.DocumentDeleter); ok && len(outdated) > 0 {
		_ = deleter.DeleteDocuments(vectorCtx, outdated)
	}
	return firstErr
}

func storeMemoryVectorCompletions(ctx context.Context, outbox store.MemoryVectorOutboxStore, leaseOwner string, done []store.MemoryVectorCompletion) ([]error, error) {
	if group, ok := outbox.(store.MemoryVectorGroupCompletionStore); ok {
		return group.CompleteMemoryVectorOperations(ctx, leaseOwner, time.Now().UTC(), done)
	}
	outcomes := make([]error, len(done))
	for i, item := range done {
		if item.Materialization == nil {
			outcomes[i] = outbox.CompleteMemoryVectorOperation(ctx, item.OutboxID, leaseOwner, time.Now().UTC())
		} else if single, ok := outbox.(store.MemoryVectorMaterializedCompletionStore); ok {
			outcomes[i] = single.CompleteMemoryVectorMaterializedOperation(ctx, item.OutboxID, leaseOwner, time.Now().UTC(), *item.Materialization)
		} else {
			outcomes[i] = fmt.Errorf("memory vector materialized completion is not supported")
		}
	}
	return outcomes, nil
}
