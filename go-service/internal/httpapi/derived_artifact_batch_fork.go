package httpapi

import (
	"context"
	"fmt"
	"strconv"

	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// derivedArtifact is an evidence or world rule row to be found by its text.
type derivedArtifact struct {
	tier, sourceTable, schemaVersion string
	rowID                            int64
	turnIndex                        int
	text                             string
}

func (a derivedArtifact) vectorDocument(sid string, embedding []float32, model string) vector.VectorDocument {
	rowID := strconv.FormatInt(a.rowID, 10)
	return vector.VectorDocument{
		ID:               fmt.Sprintf("%s:%s:%s", a.tier, sid, rowID),
		Embedding:        embedding,
		Tier:             a.tier,
		ChatSessionID:    sid,
		SourceTable:      a.sourceTable,
		SourceRowID:      rowID,
		SchemaVersion:    a.schemaVersion,
		DocumentText:     a.text,
		SearchTextPolicy: "derived_artifact_search_text.v1",
		// Later copies of the session reuse a vector only when its model is known.
		Metadata: map[string]any{"embedding_model": model},
	}
}

// reindexDerivedTier makes the vectors of one tier again. contextEmbeddings
// has them ready by "tier:row" for a contextualized model and is nil
// otherwise. It returns false when the reindex cannot go on.
func (s *Server) reindexDerivedTier(ctx context.Context, sid string, cfg completeTurnEmbeddingConfig, tier string, items []derivedArtifact, contextEmbeddings map[string]string, result *adminReindexDerivedArtifactResult, progress adminReindexDerivedArtifactProgress) bool {
	progress.emit(tier, "tier_start", *result, 0)
	size := max(embeddingRequests.batchSize(), 1)
	together := false
	for i, item := range items {
		if ctx.Err() != nil {
			result.Errors = append(result.Errors, tier+" reindex canceled: "+ctx.Err().Error())
			progress.emit(tier, "canceled", *result, item.rowID)
			return false
		}
		if i%size == 0 {
			together = contextEmbeddings == nil && s.upsertDerivedArtifactsTogether(ctx, sid, cfg, items[i:min(i+size, len(items))])
		}
		result.Processed++
		result.ProcessedByTier[tier]++
		saved := artifactSaveResult{VectorStatus: "not_requested"}
		switch {
		case together:
			saved.VectorsUpserted = 1
		case contextEmbeddings != nil:
			embedding := parseFloat32JSONList(contextEmbeddings[tier+":"+strconv.FormatInt(item.rowID, 10)])
			s.upsertDerivedArtifactVectorEmbedding(ctx, sid, item.turnIndex, tier, item.sourceTable, item.rowID, item.schemaVersion, item.text, embedding, cfg.Model, &saved)
		default:
			s.upsertDerivedArtifactVector(ctx, sid, item.turnIndex, tier, item.sourceTable, item.rowID, item.schemaVersion, item.text, cfg, &saved)
		}
		if saved.VectorsUpserted > 0 {
			result.Upserted++
			result.UpsertedByTier[tier]++
			progress.emit(tier, "item_done", *result, item.rowID)
			continue
		}
		result.Skipped++
		result.SkippedByTier[tier]++
		if saved.VectorStatus != "" && saved.VectorStatus != "not_requested" && saved.VectorStatus != "ok" {
			result.Errors = append(result.Errors, fmt.Sprintf("%s:%d vector: %s", tier, item.rowID, saved.VectorStatus))
			result.FailedIDsByTier[tier] = append(result.FailedIDsByTier[tier], item.rowID)
			if isChromaDimensionMismatchStatus(saved.VectorStatus) {
				result.BlockedReason = "chroma_collection_dimension_mismatch"
				result.BlockedTier = tier
				result.BlockedRowID = item.rowID
				progress.emit(tier, "collection_recreate_required", *result, item.rowID)
				return false
			}
		} else {
			result.SkippedIDsByTier[tier] = append(result.SkippedIDsByTier[tier], item.rowID)
		}
		progress.emit(tier, "item_done", *result, item.rowID)
	}
	progress.emit(tier, "tier_done", *result, 0)
	return true
}

// upsertDerivedArtifactsTogether embeds and stores the items with one request
// each. When that fails it reports false, and the caller tries them one by
// one to learn which of them is at fault.
func (s *Server) upsertDerivedArtifactsTogether(ctx context.Context, sid string, cfg completeTurnEmbeddingConfig, items []derivedArtifact) bool {
	if len(items) < 2 || !cfg.hasConfig() || s.Vector == nil || s.Cfg.ChromaEndpoint == "" {
		return false
	}
	texts := make([]string, len(items))
	for i, item := range items {
		texts[i] = item.text
	}
	embeddings, model, err := callDocumentEmbeddings(ctx, cfg, texts)
	if err != nil || len(embeddings) != len(items) {
		return false
	}
	docs := make([]vector.VectorDocument, len(items))
	for i, item := range items {
		embedding := parseFloat32JSONList(embeddings[i])
		if len(embedding) == 0 {
			return false
		}
		docs[i] = item.vectorDocument(sid, embedding, firstNonEmpty(model, cfg.Model))
	}
	return s.Vector.Upsert(ctx, sid, docs) == nil
}
