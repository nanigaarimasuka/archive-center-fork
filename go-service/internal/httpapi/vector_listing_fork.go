package httpapi

import (
	"context"

	"github.com/risulongmemory/archive-center-go/internal/vector"
)

type vectorListingContextKey struct{}

type vectorListing struct {
	sid  string
	done bool
	docs []vector.VectorDocument
	err  error
	// hasText is what memoryHasDocumentText found.
	hasText map[memoryTextSource]bool
}

// withVectorListing lets the checks of one step share one listing of the
// session's vectors, and which memories have text. It is for one goroutine, before anything is changed.
func withVectorListing(ctx context.Context, sid string) context.Context {
	return context.WithValue(ctx, vectorListingContextKey{}, &vectorListing{sid: sid})
}

func listSessionVectors(ctx context.Context, lister vector.DocumentLister, sid string) ([]vector.VectorDocument, error) {
	shared, _ := ctx.Value(vectorListingContextKey{}).(*vectorListing)
	if shared == nil || shared.sid != sid {
		return lister.ListDocuments(ctx, sid)
	}
	if !shared.done {
		shared.docs, shared.err = lister.ListDocuments(ctx, sid)
		shared.done = true
	}
	return shared.docs, shared.err
}
