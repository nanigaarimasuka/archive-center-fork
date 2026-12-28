package vector

import (
	"context"
	"io"
	"net/http"
)

// searchQuery runs a Search query. Searches sharing embeddings query without
// them, together with other waiting searches of the same documents, and fetch
// each stored embedding once; Chroma returns the same values either way.
// Anything missing falls back to the full query.
func (s *chromaStore) searchQuery(ctx context.Context, ref string, body map[string]any) (chromaQueryResponse, error) {
	var out chromaQueryResponse
	decode := func(data []byte) error { return decodeChromaQueryResponse(data, &out) }
	path := s.collectionOperationPath(ref, "query")
	if shared, generation, ok := sharedEmbeddingsFrom(ctx); ok {
		light := make(map[string]any, len(body))
		for key, value := range body {
			light[key] = value
		}
		light["include"] = []string{"metadatas", "documents", "distances"}
		// The light query is reported only if its result is used, so a
		// fallback still reports one query response.
		observed, observedBytes, observedStatus := false, 0, 0
		lightCtx := WithQueryResponseObserver(ctx, func(bytes, status int) {
			observed, observedBytes, observedStatus = true, bytes, status
		})
		report := func() {
			if observed {
				observeQueryResponse(ctx, path, observedBytes, observedStatus)
			}
		}
		if !s.batchedSearchQuery(lightCtx, shared, ref, path, light, &out) {
			observed = false
			if _, err := s.doJSONDecode(lightCtx, http.MethodPost, path, light, decode, http.StatusOK); err != nil {
				report()
				return chromaQueryResponse{}, err
			}
		}
		if len(out.IDs) != 1 {
			report()
			return out, nil
		}
		if embeddings, ok := s.sharedSearchEmbeddings(ctx, ref, shared, generation, out.IDs[0]); ok {
			report()
			out.Embeddings = [][][]float32{embeddings}
			return out, nil
		}
		out = chromaQueryResponse{}
	}
	if _, err := s.doJSONDecode(ctx, http.MethodPost, path, body, decode, http.StatusOK); err != nil {
		return chromaQueryResponse{}, err
	}
	return out, nil
}

// batchedSearchQuery answers a one-vector query from a request shared with
// other searches. A response is observed by the search that sent it.
func (s *chromaStore) batchedSearchQuery(ctx context.Context, shared *SharedEmbeddings, ref, path string, body map[string]any, out *chromaQueryResponse) bool {
	vectors, _ := body["query_embeddings"].([][]float32)
	lane, ok := queryLaneKey(path, body)
	if len(vectors) != 1 || !ok {
		return false
	}
	answer, ok := shared.batchedQuery(ctx, lane, vectors[0], func(vectors [][]float32) (chromaQueryResponse, error) {
		batch := make(map[string]any, len(body))
		for key, value := range body {
			batch[key] = value
		}
		batch["query_embeddings"] = vectors
		var response chromaQueryResponse
		decode := func(data []byte) error { return decodeChromaQueryResponse(data, &response) }
		stored := storedEmbeddingsFrom(ctx)
		if stored != nil {
			batch["include"] = []string{"distances"}
		}
		if _, err := s.doJSONDecode(ctx, http.MethodPost, path, batch, decode, http.StatusOK); err != nil || stored == nil {
			return response, err
		}
		return response, s.addStoredContents(ctx, ref, stored, &response)
	})
	if ok {
		*out = answer
	}
	return ok
}

// readChromaBody is io.ReadAll(resp.Body) into a buffer of the announced
// size. Embeddings make responses tens of megabytes, and a buffer that grows
// while reading allocates several times as much.
func readChromaBody(resp *http.Response) ([]byte, error) {
	if resp.ContentLength <= 0 {
		return io.ReadAll(resp.Body)
	}
	data := make([]byte, resp.ContentLength)
	n, err := io.ReadFull(resp.Body, data)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return data[:n], err
}
