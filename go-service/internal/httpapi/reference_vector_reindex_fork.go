package httpapi

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// referenceVectorReindex brings the vectors of one continuity of a reference
// work in line with its approved material.
type referenceVectorReindex struct {
	ctx                  context.Context
	workID, continuityID string
	embedder             completeTurnEmbeddingConfig
	progress             adminJobProgressFunc
	materials            []referenceVectorMaterial
}

func (s *Server) runReferenceVectorReindex(ctx context.Context, ref store.ReferenceLibraryStore, workID, continuityID string, embedder completeTurnEmbeddingConfig, progress adminJobProgressFunc) (map[string]any, error) {
	vectorStore := s.ReferenceVector
	if vectorStore == nil {
		return nil, vector.ErrNotEnabled
	}
	progress(map[string]any{"stage": "load_approved_material", "processed": 0, "candidate_count": 0, "progress_percent": 0, "work_id": workID, "continuity_id": continuityID})
	materials, err := loadReferenceVectorMaterials(ctx, ref, workID, continuityID)
	if err != nil {
		return nil, err
	}
	reindex := &referenceVectorReindex{ctx: ctx, workID: workID, continuityID: continuityID, embedder: embedder, progress: progress, materials: materials}
	docs, err := reindex.embed()
	if err != nil {
		return nil, err
	}
	progress(map[string]any{"stage": "upsert_reference_collection", "processed": len(docs), "candidate_count": len(docs), "progress_percent": 90, "collection": s.Cfg.ReferenceChromaCollection})
	if len(docs) > 0 {
		if err := vectorStore.Upsert(ctx, workID, docs); err != nil {
			return nil, err
		}
	}
	staleDeleted, err := reindex.settle(vectorStore, docs)
	if err != nil {
		return nil, err
	}
	progress(map[string]any{"stage": "verified", "processed": len(docs), "candidate_count": len(docs), "progress_percent": 100, "stale_deleted": staleDeleted})
	return map[string]any{
		"status":          "ok",
		"work_id":         workID,
		"continuity_id":   continuityID,
		"collection":      s.Cfg.ReferenceChromaCollection,
		"indexed":         len(docs),
		"stale_deleted":   staleDeleted,
		"embedding_model": embedder.Model,
		"schema_version":  referenceVectorSchemaVersion,
		"score_contract":  referenceVectorScoreContract(),
	}, nil
}

// requests splits the material into what one embedding request takes. A
// contextualized model reads the pieces of a source document together, and
// must not see those of another beside them.
func (r *referenceVectorReindex) requests() [][]int {
	requests := [][]int{}
	if usesVoyageContextualizedEmbedding(r.embedder) {
		byDocument := map[string]int{}
		for index, material := range r.materials {
			key := referenceContextualizedDocumentKey(material)
			request, found := byDocument[key]
			if !found {
				request = len(requests)
				byDocument[key] = request
				requests = append(requests, nil)
			}
			requests[request] = append(requests[request], index)
		}
		return requests
	}
	size := max(embeddingRequests.batchSize(), 1)
	for index := range r.materials {
		if index%size == 0 {
			requests = append(requests, nil)
		}
		last := &requests[len(requests)-1]
		*last = append(*last, index)
	}
	return requests
}

// embed makes a vector document of every material, several requests at a time.
// The first failure ends the rest.
func (r *referenceVectorReindex) embed() ([]vector.VectorDocument, error) {
	ctx, stop := context.WithCancelCause(r.ctx)
	defer stop(nil)
	docs := make([]vector.VectorDocument, len(r.materials))
	requests := r.requests()
	order := make([]int, len(requests))
	for i := range order {
		order[i] = i
	}
	var mu sync.Mutex
	processed := 0
	lookupConcurrently(order, embeddingRequests.maxInFlight(), func(i int) struct{} {
		if ctx.Err() != nil {
			return struct{}{}
		}
		if err := r.embedTogether(ctx, requests[i], docs); err != nil {
			stop(err)
			return struct{}{}
		}
		mu.Lock()
		defer mu.Unlock()
		processed += len(requests[i])
		r.progress(map[string]any{"stage": "embed_approved_material", "processed": processed, "candidate_count": len(docs), "progress_percent": adminJobProgressPercent(processed, len(docs))})
		return struct{}{}
	})
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	return docs, nil
}

func (r *referenceVectorReindex) embedTogether(ctx context.Context, indexes []int, docs []vector.VectorDocument) error {
	texts := make([]string, len(indexes))
	for i, index := range indexes {
		texts[i] = r.materials[index].Text
	}
	first := r.materials[indexes[0]]
	embeddings, model, err := callDocumentEmbeddings(ctx, r.embedder, texts)
	if err == nil && len(embeddings) != len(texts) {
		err = errors.New("embedding_data_count_mismatch")
	}
	if err != nil {
		return fmt.Errorf("reference embedding failed for %d materials from %s %s: %w", len(texts), first.Kind, first.ID, err)
	}
	for i, index := range indexes {
		material := r.materials[index]
		embedding := parseFloat32JSONList(embeddings[i])
		if len(embedding) == 0 {
			return fmt.Errorf("reference embedding empty for %s %s", material.Kind, material.ID)
		}
		docs[index] = r.document(material, embedding, model)
	}
	return nil
}

func (r *referenceVectorReindex) document(material referenceVectorMaterial, embedding []float32, model string) vector.VectorDocument {
	metadata := make(map[string]any, len(material.Metadata)+7)
	maps.Copy(metadata, material.Metadata)
	maps.Copy(metadata, map[string]any{
		"work_id": r.workID, "continuity_id": r.continuityID, "reference_kind": material.Kind, "source_id": material.ID,
		"review_status": "approved", "embedding_provider": strings.ToLower(strings.TrimSpace(r.embedder.Provider)), "embedding_model": model,
	})
	return vector.VectorDocument{
		ID:               referenceVectorDocumentID(material.Kind, material.ID),
		Embedding:        embedding,
		Tier:             "reference_" + material.Kind,
		ChatSessionID:    r.workID,
		SourceTable:      referenceVectorSourceTable(material.Kind),
		SourceRowID:      material.ID,
		SchemaVersion:    referenceVectorSchemaVersion,
		DocumentText:     material.Text,
		SearchTextPolicy: "approved_reference_material",
		Metadata:         metadata,
	}
}

// settle deletes the vectors of the continuity that have no material any more,
// and checks that all the others arrived.
func (r *referenceVectorReindex) settle(vectorStore any, docs []vector.VectorDocument) (staleDeleted int, err error) {
	lister, listOK := vectorStore.(vector.DocumentLister)
	deleter, deleteOK := vectorStore.(vector.DocumentDeleter)
	if !listOK || !deleteOK {
		return 0, errors.New("reference vector store must support document listing and deletion")
	}
	stored := func() ([]string, error) {
		listed, err := lister.ListDocuments(r.ctx, r.workID)
		ids := []string{}
		for _, doc := range listed {
			if strings.TrimSpace(fmt.Sprint(doc.Metadata["work_id"])) == r.workID && strings.TrimSpace(fmt.Sprint(doc.Metadata["continuity_id"])) == r.continuityID {
				ids = append(ids, doc.ID)
			}
		}
		return ids, err
	}
	missing := map[string]bool{}
	for _, doc := range docs {
		missing[doc.ID] = true
	}
	ids, err := stored()
	if err != nil {
		return 0, err
	}
	stale := slices.DeleteFunc(ids, func(id string) bool { return missing[id] })
	if len(stale) > 0 {
		r.progress(map[string]any{"stage": "delete_stale_reference_vectors", "processed": len(stale), "candidate_count": len(stale), "progress_percent": 95})
		if err := deleter.DeleteDocuments(r.ctx, stale); err != nil {
			return 0, err
		}
	}
	if ids, err = stored(); err != nil {
		return 0, err
	}
	for _, id := range ids {
		delete(missing, id)
	}
	if len(missing) > 0 {
		return 0, fmt.Errorf("reference vector verification failed: %d expected documents missing", len(missing))
	}
	return len(stale), nil
}
