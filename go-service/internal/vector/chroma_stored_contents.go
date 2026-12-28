package vector

import (
	"context"
	"errors"

	"github.com/maypok86/otter/v2"
)

// storedContent is the text and metadata of a stored document. Requests keep
// finding the same documents, and reading their contents again was half of
// Chroma's work for a query. They are kept and forgotten like the embeddings
// (see storedEmbeddings); nobody may change the metadata.
type storedContent struct {
	text string
	meta map[string]any
}

const (
	storedContentsMaxBytes = 32 << 20
	// A document's metadata is about a dozen short values.
	storedContentMetaBytes = 1500
)

func newStoredContents() *otter.Cache[string, storedContent] {
	return otter.Must(&otter.Options[string, storedContent]{
		MaximumWeight: storedContentsMaxBytes,
		Weigher: func(id string, content storedContent) uint32 {
			return uint32(len(id) + len(content.text) + storedContentMetaBytes)
		},
	})
}

var errStoredContentsIncomplete = errors.New("chroma returned no contents for a found document")

// addStoredContents fills in the documents and metadata of a query response
// that was asked for ids and distances only.
func (s *chromaStore) addStoredContents(ctx context.Context, ref string, stored *storedEmbeddings, response *chromaQueryResponse) error {
	contents := map[string]storedContent{}
	missing, queued := []string{}, map[string]bool{}
	for _, ids := range response.IDs {
		for _, id := range ids {
			if _, known := contents[id]; known || queued[id] {
				continue
			}
			if content, ok := stored.contents.GetIfPresent(id); ok {
				contents[id] = content
			} else {
				queued[id] = true
				missing = append(missing, id)
			}
		}
	}
	if len(missing) > 0 {
		docs, ok := s.readListed(ctx, ref, nil, map[string]any{"ids": missing})
		if !ok {
			return errStoredContentsIncomplete
		}
		for _, doc := range docs {
			contents[doc.ID] = storedContent{doc.DocumentText, doc.Metadata}
			stored.contents.Set(doc.ID, contents[doc.ID])
		}
	}
	response.Documents = make([][]string, len(response.IDs))
	response.Metadatas = make([][]map[string]any, len(response.IDs))
	for i, ids := range response.IDs {
		response.Documents[i] = make([]string, len(ids))
		response.Metadatas[i] = make([]map[string]any, len(ids))
		for j, id := range ids {
			content, ok := contents[id]
			if !ok {
				return errStoredContentsIncomplete
			}
			response.Documents[i][j], response.Metadatas[i][j] = content.text, content.meta
		}
	}
	return nil
}
