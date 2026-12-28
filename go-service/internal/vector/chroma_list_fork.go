package vector

import (
	"context"
	"net/http"
	"strings"
)

// DocumentIDLister lists the ids of a session's documents. Chroma answers it
// several times faster than ListDocuments, which also reads every text.
type DocumentIDLister interface {
	ListDocumentIDs(ctx context.Context, sessionID string) ([]string, error)
}

type chromaListPage struct {
	IDs       []string         `json:"ids"`
	Documents []string         `json:"documents"`
	Metadatas []map[string]any `json:"metadatas"`
}

// listPages calls each for every document of a session (of every session
// without an id) once, with the given parts of it.
//
// Chroma binds one SQL variable per listed document and SQLite allows 32766
// of them, so a long session has to be read in pages.
func (s *chromaStore) listPages(ctx context.Context, sessionID string, include []string, each func(page chromaListPage, i int)) error {
	ref, err := s.ensureCollection(ctx)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for offset := 0; ; offset += chromaListPageSize {
		body := map[string]any{"include": include, "limit": chromaListPageSize, "offset": offset}
		if sessionID = strings.TrimSpace(sessionID); sessionID != "" {
			body["where"] = map[string]any{"chat_session_id": sessionID}
		}
		var page chromaListPage
		if _, err := s.doJSON(ctx, http.MethodPost, s.collectionOperationPath(ref, "get"), body, &page, http.StatusOK); err != nil {
			return err
		}
		for i, id := range page.IDs {
			if !seen[id] {
				seen[id] = true
				each(page, i)
			}
		}
		if len(page.IDs) < chromaListPageSize {
			return nil
		}
	}
}

func (s *chromaStore) ListDocumentIDs(ctx context.Context, sessionID string) ([]string, error) {
	ids := []string{}
	err := s.listPages(ctx, sessionID, []string{}, func(page chromaListPage, i int) {
		ids = append(ids, page.IDs[i])
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

func (s *mutationFencedStore) ListDocumentIDs(ctx context.Context, sessionID string) ([]string, error) {
	if lister, ok := s.delegate.(DocumentIDLister); ok {
		s.mu.RLock()
		defer s.mu.RUnlock()
		return lister.ListDocumentIDs(ctx, sessionID)
	}
	docs, err := s.ListDocuments(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(docs))
	for i, doc := range docs {
		ids[i] = doc.ID
	}
	return ids, nil
}

// EmbeddedDocumentReader reads documents together with their stored vectors,
// which the other readers leave out.
type EmbeddedDocumentReader interface {
	GetEmbeddedDocuments(ctx context.Context, ids []string) ([]VectorDocument, error)
}

func (s *chromaStore) GetEmbeddedDocuments(ctx context.Context, ids []string) ([]VectorDocument, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	ref, err := s.ensureCollection(ctx)
	if err != nil {
		return nil, err
	}
	var page struct {
		chromaListPage
		Embeddings [][]float32 `json:"embeddings"`
	}
	body := map[string]any{"ids": ids, "include": []string{"metadatas", "documents", "embeddings"}}
	if _, err := s.doJSON(ctx, http.MethodPost, s.collectionOperationPath(ref, "get"), body, &page, http.StatusOK); err != nil {
		return nil, err
	}
	docs := make([]VectorDocument, 0, len(page.IDs))
	for i, id := range page.IDs {
		if i >= len(page.Documents) || i >= len(page.Metadatas) || i >= len(page.Embeddings) {
			break
		}
		doc := vectorDocumentFromChroma(id, page.Documents[i], page.Metadatas[i])
		doc.Embedding = page.Embeddings[i]
		docs = append(docs, doc)
	}
	return docs, nil
}

func (s *mutationFencedStore) GetEmbeddedDocuments(ctx context.Context, ids []string) ([]VectorDocument, error) {
	reader, ok := s.delegate.(EmbeddedDocumentReader)
	if !ok {
		return nil, ErrNotEnabled
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return reader.GetEmbeddedDocuments(ctx, ids)
}
