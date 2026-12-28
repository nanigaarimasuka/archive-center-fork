package httpapi

import (
	"context"
	"errors"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// vectorCheckRows are the rows of a session that a stored vector may belong
// to. A kind of row the store does not have stays empty.
type vectorCheckRows struct {
	memories     []store.Memory
	evidence     []store.DirectEvidence
	preciseUnits []store.PreciseMemoryUnit
	worldRules   []store.WorldRule
}

// withVectorCheckRows lets the checks under a vector listing use the rows
// their caller has already read. The precise units are read when first needed.
func withVectorCheckRows(ctx context.Context, sid string, memories []store.Memory, evidence []store.DirectEvidence, worldRules []store.WorldRule) context.Context {
	if shared, _ := ctx.Value(vectorListingContextKey{}).(*vectorListing); shared != nil && shared.sid == sid {
		shared.rows = &vectorCheckRows{memories: memories, evidence: evidence, worldRules: worldRules}
	}
	return ctx
}

// withCurrentVectorCheckRows makes the checks under ctx read the rows again.
// What is known about texts stays shared.
func withCurrentVectorCheckRows(ctx context.Context) context.Context {
	current := &vectorListing{}
	if shared, _ := ctx.Value(vectorListingContextKey{}).(*vectorListing); shared != nil {
		current.sid, current.hasText = shared.sid, shared.hasText
	}
	return context.WithValue(ctx, vectorListingContextKey{}, current)
}

// sharedVectorCheckRows returns the rows given to withVectorCheckRows, or nil
// when there are none and the caller must read them.
func (s *Server) sharedVectorCheckRows(ctx context.Context, sid string) (*vectorCheckRows, error) {
	shared, _ := ctx.Value(vectorListingContextKey{}).(*vectorListing)
	if shared == nil || shared.sid != sid || shared.rows == nil {
		return nil, nil
	}
	if !shared.unitsRead {
		units, err := s.listVectorPreciseUnits(ctx, sid)
		if err != nil {
			return nil, err
		}
		shared.rows.preciseUnits, shared.unitsRead = units, true
	}
	return shared.rows, nil
}

// readVectorCheckRows reads the rows from the store. memoryCtx may leave out
// columns of the memories.
func (s *Server) readVectorCheckRows(ctx, memoryCtx context.Context, sid string) (*vectorCheckRows, error) {
	rows := &vectorCheckRows{}
	var err error
	if rows.memories, err = s.Store.ListMemories(memoryCtx, sid, 0, 0); err != nil && !errors.Is(err, store.ErrNotEnabled) {
		return nil, err
	}
	if rows.evidence, err = s.Store.ListEvidence(ctx, sid); err != nil && !errors.Is(err, store.ErrNotEnabled) {
		return nil, err
	}
	if rows.preciseUnits, err = s.listVectorPreciseUnits(ctx, sid); err != nil {
		return nil, err
	}
	if rows.worldRules, err = s.Store.ListWorldRules(ctx, sid); err != nil && !errors.Is(err, store.ErrNotEnabled) {
		return nil, err
	}
	return rows, nil
}

func (s *Server) listVectorPreciseUnits(ctx context.Context, sid string) ([]store.PreciseMemoryUnit, error) {
	reader, ok := s.Store.(store.GeneralVectorPreciseMemoryReader)
	if !ok {
		return nil, nil
	}
	units, err := reader.ListGeneralVectorPreciseMemoryUnits(ctx, sid)
	if err != nil && !errors.Is(err, store.ErrNotEnabled) {
		return nil, err
	}
	return units, nil
}
