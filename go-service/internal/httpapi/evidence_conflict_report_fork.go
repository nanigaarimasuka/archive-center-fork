package httpapi

import (
	"context"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

type turnSaveReportContextKey struct{}

// withTurnSaveReport asks the turn save under ctx to report how each new
// evidence excerpt compares with every stored one, and how each new state
// compares with the one before it. The first has one entry per excerpt and
// stored evidence row (over 100,000 in a long session), both need lists of the
// whole session and nothing stored depends on them, so they are made only for
// a caller that will show them: a replay or a background retry would throw
// them away.
func withTurnSaveReport(ctx context.Context) context.Context {
	return context.WithValue(ctx, turnSaveReportContextKey{}, true)
}

func turnSaveReportWanted(ctx context.Context) bool {
	wanted, _ := ctx.Value(turnSaveReportContextKey{}).(bool)
	return wanted
}

// evidenceForTurnSave lists the stored evidence that saving a turn compares it
// with. Every rule but the conflict report looks at the turn's own rows only.
func (s *Server) evidenceForTurnSave(ctx context.Context, sid string, turnIndex int) ([]store.DirectEvidence, error) {
	if s.Store == nil {
		return nil, nil
	}
	if lister, ok := s.Store.(store.TurnRowsLister); ok && turnIndex > 0 && !turnSaveReportWanted(ctx) {
		return lister.ListEvidenceAbout(ctx, sid, turnIndex)
	}
	return s.Store.ListEvidence(ctx, sid)
}

// triplesOfTurn lists the relations that were already stored for a turn.
func (s *Server) triplesOfTurn(ctx context.Context, sid string, turnIndex int) []store.KGTriple {
	if s.Store == nil {
		return nil
	}
	if lister, ok := s.Store.(store.TurnRowsLister); ok {
		triples, _ := lister.ListTurnKGTriples(ctx, sid, turnIndex)
		return triples
	}
	triples, _ := s.Store.ListKGTriples(ctx, sid)
	return triples
}

// addConflictReport adds the comparison of one excerpt when ctx asks for it.
func (r *artifactSaveResult) addConflictReport(ctx context.Context, incoming store.DirectEvidence, existing []store.DirectEvidence) {
	if turnSaveReportWanted(ctx) {
		r.ConflictResolutions = append(r.ConflictResolutions, resolveCanonicalConflict(incoming, existing)...)
	}
}
