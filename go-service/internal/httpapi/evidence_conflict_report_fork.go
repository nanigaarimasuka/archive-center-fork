package httpapi

import (
	"context"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

type evidenceConflictReportContextKey struct{}

// withEvidenceConflictReport asks the turn save under ctx to report how each
// new evidence excerpt compares with every stored one. The report has one
// entry per excerpt and stored evidence row (over 100,000 in a long session)
// and nothing stored depends on it, so it is made only for a caller that will
// show it: a replay or a background retry would throw it away.
func withEvidenceConflictReport(ctx context.Context) context.Context {
	return context.WithValue(ctx, evidenceConflictReportContextKey{}, true)
}

// addConflictReport adds the comparison of one excerpt when ctx asks for it.
func (r *artifactSaveResult) addConflictReport(ctx context.Context, incoming store.DirectEvidence, existing []store.DirectEvidence) {
	if wanted, _ := ctx.Value(evidenceConflictReportContextKey{}).(bool); wanted {
		r.ConflictResolutions = append(r.ConflictResolutions, resolveCanonicalConflict(incoming, existing)...)
	}
}
