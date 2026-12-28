package vector

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"math"
	"net/http"
)

// chromaCompactEmbeddingsFrom is how many documents one write must have before
// it is worth asking whether the server reads compact embeddings.
const chromaCompactEmbeddingsFrom = 16

// chromaUpsertEmbeddings returns the documents' embeddings as Chroma reads them
// from an upsert: lists of numbers or, for large writes to a server that can
// read it, the bytes of the same float32 values in base64. That is half the
// size and spares the server from parsing thousands of numbers per document.
func (s *chromaStore) chromaUpsertEmbeddings(ctx context.Context, docs []VectorDocument) any {
	numbers := make([][]float32, len(docs))
	complete := true
	for i, doc := range docs {
		numbers[i] = doc.Embedding
		complete = complete && len(doc.Embedding) > 0
	}
	if len(docs) < chromaCompactEmbeddingsFrom || !complete || !s.readsCompactEmbeddings(ctx) {
		return numbers
	}
	compact := make([]string, len(docs))
	var raw []byte
	for i, embedding := range numbers {
		raw = raw[:0]
		for _, value := range embedding {
			raw = binary.LittleEndian.AppendUint32(raw, math.Float32bits(value))
		}
		compact[i] = base64.StdEncoding.EncodeToString(raw)
	}
	return compact
}

// readsCompactEmbeddings asks the server once. A failed request counts as no
// for this write only.
func (s *chromaStore) readsCompactEmbeddings(ctx context.Context) bool {
	if !s.usesV2API() {
		return false
	}
	s.mu.Lock()
	known := s.compactEmbeddings
	s.mu.Unlock()
	if known == nil {
		var checks struct {
			Supported bool `json:"supports_base64_encoding"`
		}
		if _, err := s.doJSON(ctx, http.MethodGet, "/pre-flight-checks", nil, &checks, http.StatusOK); err != nil {
			return false
		}
		known = &checks.Supported
		s.mu.Lock()
		s.compactEmbeddings = known
		s.mu.Unlock()
	}
	return *known
}
