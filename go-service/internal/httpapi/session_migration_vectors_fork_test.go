package httpapi

import (
	"context"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/vector"
)

type embeddedReaderStub struct {
	vector.VectorStore
	docs []vector.VectorDocument
}

func (s embeddedReaderStub) GetEmbeddedDocuments(context.Context, []string) ([]vector.VectorDocument, error) {
	return s.docs, nil
}

func TestCopiedDocumentsTakeMatchingVectors(t *testing.T) {
	model := map[string]any{"embedding_model": "maker/model"}
	s := &Server{Vector: embeddedReaderStub{docs: []vector.VectorDocument{
		{ID: "evidence:old:1", DocumentText: "same", Embedding: []float32{1}, Metadata: model},
		{ID: "evidence:old:2", DocumentText: "changed since", Embedding: []float32{2}, Metadata: model},
		{ID: "evidence:old:3", DocumentText: "same", Embedding: []float32{3}, Metadata: map[string]any{"embedding_model": "other"}},
	}}}
	docs := []vector.VectorDocument{}
	keys := map[string]string{}
	for _, key := range []string{"1", "2", "3", "4"} {
		docs = append(docs, vector.VectorDocument{ID: "evidence:new:9" + key, Tier: "evidence", MigratedFromSessionID: "old", DocumentText: "same"})
		keys["evidence:new:9"+key] = key
	}
	s.takeSourceSessionVectors(context.Background(), completeTurnEmbeddingConfig{Model: "maker/model"}, docs, keys)
	if len(docs[0].Embedding) != 1 || docs[0].Embedding[0] != 1 {
		t.Errorf("matching vector not taken: %v", docs[0].Embedding)
	}
	for _, doc := range docs[1:] {
		if len(doc.Embedding) != 0 {
			t.Errorf("%s took a vector of another text or model", doc.ID)
		}
	}
}
