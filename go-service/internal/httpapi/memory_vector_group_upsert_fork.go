package httpapi

import (
	"context"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// upsertMemoryVectorGroup stores the embedded documents of one claimed group
// with one write and reads them back with one read; one document costs the
// vector store about as much as a whole turn's. It returns what was read back,
// for each operation to be checked against. When anything fails it returns
// nothing and every document is stored on its own.
func (s *Server) upsertMemoryVectorGroup(ctx context.Context, items []*store.MemoryVectorOutboxItem, prepared map[int64]vector.VectorDocument, cfg completeTurnEmbeddingConfig) []vector.VectorDocument {
	reader, ok := s.Vector.(vector.ExactDocumentReader)
	if !ok || len(prepared) < 2 {
		return nil
	}
	documents, ids, seen := []vector.VectorDocument{}, []string{}, map[string]bool{}
	for _, item := range items {
		document, ready := prepared[item.ID]
		if !ready || item.Operation != "upsert" || len(document.Embedding) == 0 {
			continue
		}
		if item.ChatSessionID != items[0].ChatSessionID || seen[item.DocumentID] {
			return nil
		}
		seen[item.DocumentID] = true
		model := strings.TrimSpace(extractionStringFromAny(document.Metadata["embedding_model"]))
		if model == "" {
			model = strings.TrimSpace(cfg.Model)
		}
		finishMemoryVectorDocument(&document, item, model)
		documents, ids = append(documents, document), append(ids, item.DocumentID)
	}
	if len(documents) < 2 || s.Vector.Upsert(ctx, items[0].ChatSessionID, documents) != nil {
		return nil
	}
	stored, err := reader.GetDocuments(ctx, ids)
	if err != nil {
		return nil
	}
	return stored
}

// finishMemoryVectorDocument fills in what the queued document leaves open
// and drops the inputs that were only there to make its embedding.
func finishMemoryVectorDocument(document *vector.VectorDocument, item *store.MemoryVectorOutboxItem, model string) {
	if strings.TrimSpace(document.ID) == "" {
		document.ID = item.DocumentID
	}
	if strings.TrimSpace(document.ChatSessionID) == "" {
		document.ChatSessionID = item.ChatSessionID
	}
	if model != "" {
		if document.Metadata == nil {
			document.Metadata = map[string]any{}
		}
		document.Metadata["embedding_model"] = model
	}
	delete(document.Metadata, "contextualized_embedding_inputs")
	delete(document.Metadata, "contextualized_embedding_index")
}

func holdsVectorDocument(documents []vector.VectorDocument, id string) bool {
	for _, document := range documents {
		if strings.TrimSpace(document.ID) == strings.TrimSpace(id) {
			return true
		}
	}
	return false
}
