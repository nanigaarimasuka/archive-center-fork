package httpapi

import (
	"context"
	"errors"
	"slices"

	"github.com/risulongmemory/archive-center-go/internal/vector"
)

type vectorListingContextKey struct{}

type vectorListing struct {
	sid  string
	done bool
	docs []vector.VectorDocument
	err  error
	// outline is what listSessionVectorOutline found.
	outline []vector.VectorDocument
	// hasText is what memoryHasDocumentText found.
	hasText map[memoryTextSource]bool
	// rows are the rows given to withVectorCheckRows; unitsRead tells whether
	// their precise units were read.
	rows      *vectorCheckRows
	unitsRead bool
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

// listSessionVectorOutline lists the session's vectors for a check that only
// asks which ones exist and whether Archive Center manages them, that is,
// adminManagedVectorTier is not empty. The id alone tells that for nearly all;
// only the others are read, and the rest of each document is left empty.
func listSessionVectorOutline(ctx context.Context, lister vector.DocumentLister, sid string) ([]vector.VectorDocument, error) {
	idLister, listsIDs := lister.(vector.DocumentIDLister)
	reader, reads := lister.(vector.ExactDocumentReader)
	shared, _ := ctx.Value(vectorListingContextKey{}).(*vectorListing)
	if !listsIDs || !reads || (shared != nil && shared.sid == sid && shared.done) {
		return listSessionVectors(ctx, lister, sid)
	}
	if shared != nil && shared.sid == sid && shared.outline != nil {
		return shared.outline, nil
	}
	ids, err := idLister.ListDocumentIDs(ctx, sid)
	if err != nil {
		return nil, err
	}
	docs := make([]vector.VectorDocument, 0, len(ids))
	unclear := []string{}
	for _, id := range ids {
		if doc := (vector.VectorDocument{ID: id}); adminManagedVectorTier(doc) != "" {
			docs = append(docs, doc)
		} else {
			unclear = append(unclear, id)
		}
	}
	const readAtOnce = 1000
	for part := range slices.Chunk(unclear, readAtOnce) {
		read, err := reader.GetDocuments(ctx, part)
		if errors.Is(err, vector.ErrNotEnabled) {
			return listSessionVectors(ctx, lister, sid)
		}
		if err != nil {
			return nil, err
		}
		docs = append(docs, read...)
	}
	if shared != nil && shared.sid == sid {
		shared.outline = docs
	}
	return docs, nil
}
