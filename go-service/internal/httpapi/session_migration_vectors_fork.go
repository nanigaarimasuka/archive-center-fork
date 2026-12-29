package httpapi

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/parallel"
	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// sessionMigrationVectorGroup is how many documents of a copy are embedded and
// written at a time. A long session has tens of thousands; their vectors are
// not all held at once.
const sessionMigrationVectorGroup = 512

// listSessionVectorIDs lists which vectors a session has, without their texts
// where the vector store can tell.
func listSessionVectorIDs(ctx context.Context, lister vector.DocumentLister, sid string) ([]string, error) {
	if ids, ok := lister.(vector.DocumentIDLister); ok {
		return ids.ListDocumentIDs(ctx, sid)
	}
	docs, err := lister.ListDocuments(ctx, sid)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(docs))
	for i, doc := range docs {
		ids[i] = doc.ID
	}
	return ids, nil
}

// writeSessionMigrationVectors writes the vectors of a copied session. known
// holds the embeddings made before. It reports a failure in resp and returns
// false.
func (s *Server) writeSessionMigrationVectors(
	ctx context.Context,
	migrationID int64,
	cfg completeTurnEmbeddingConfig,
	candidates []store.SessionMigrationVectorDocument,
	known map[string][]float32,
	status store.SessionMigrationVectorStore,
	resp *sessionMigrationReindexResponse,
) bool {
	contextualized := usesVoyageContextualizedEmbedding(cfg)
	sourceKeys := map[string]string{}
	if lister, ok := s.Store.(store.SessionMigrationSourceKeyLister); ok && !contextualized {
		// Without the keys every document is embedded again.
		if keys, err := lister.ListSessionMigrationSourceKeys(ctx, migrationID); err == nil {
			sourceKeys = keys
		}
	}
	type embeddedGroup struct {
		docs   []vector.VectorDocument
		called bool
		reason string
		err    error
	}
	// The next group is embedded while the vector store takes the last one.
	ctx, stop := context.WithCancel(ctx)
	groups := make(chan embeddedGroup)
	var embedding parallel.Group
	defer func() {
		stop()
		for range groups { // until the goroutine has ended
		}
	}()
	embedding.Go(func() {
		defer close(groups)
		for part := range slices.Chunk(candidates, sessionMigrationVectorGroup) {
			group := embeddedGroup{docs: sessionMigrationVectorDocuments(part, known, contextualized)}
			s.takeSourceSessionVectors(ctx, cfg, group.docs, sourceKeys)
			group.called, group.reason, group.err = embedVectorDocuments(ctx, cfg, group.docs)
			select {
			case groups <- group:
			case <-ctx.Done():
				return
			}
			if group.reason != "" {
				return
			}
		}
	})
	for group := range groups {
		resp.EmbeddingCallAttempted = resp.EmbeddingCallAttempted || group.called
		if group.reason != "" {
			resp.Blocked = true
			resp.BlockedReasons = append(resp.BlockedReasons, group.reason)
			if group.err != nil {
				resp.Errors = append(resp.Errors, group.err.Error())
			}
			resp.VerificationStatus = "embedding_failed"
			return false
		}
		resp.VectorWriteAttempted = true
		if err := s.Vector.Upsert(ctx, group.docs[0].ChatSessionID, group.docs); err != nil {
			resp.Errors = append(resp.Errors, err.Error())
			resp.VerificationStatus = "upsert_failed"
			_ = status.UpdateSessionMigrationVectorStatus(ctx, migrationID, "vector_reindex_failed", 0, mustCompactJSON(resp.Errors))
			return false
		}
		resp.Upserted += len(group.docs)
	}
	embedding.Wait()
	// A canceled request may end the groups early; the caller's next step then
	// fails on the same context.
	return true
}

func sessionMigrationVectorDocuments(candidates []store.SessionMigrationVectorDocument, known map[string][]float32, contextualized bool) []vector.VectorDocument {
	docs := make([]vector.VectorDocument, len(candidates))
	for i, candidate := range candidates {
		embedding := known[candidate.ID]
		if !contextualized {
			embedding = parseFloat32JSONList(candidate.EmbeddingJSON)
		}
		docs[i] = vector.VectorDocument{
			ID:                    candidate.ID,
			Embedding:             embedding,
			Tier:                  candidate.Tier,
			ChatSessionID:         candidate.ChatSessionID,
			SourceTable:           candidate.SourceTable,
			SourceRowID:           candidate.SourceRowID,
			SchemaVersion:         candidate.SchemaVersion,
			DocumentText:          candidate.DocumentText,
			MigrationID:           candidate.MigrationID,
			MigratedFromSessionID: candidate.MigratedFromSessionID,
		}
	}
	return docs
}

// takeSourceSessionVectors gives copied documents the vectors of the documents
// they were copied from, where the text and the embedding model are the same.
// What it cannot find stays without a vector.
func (s *Server) takeSourceSessionVectors(ctx context.Context, cfg completeTurnEmbeddingConfig, docs []vector.VectorDocument, sourceKeys map[string]string) {
	reader, ok := s.Vector.(vector.EmbeddedDocumentReader)
	if !ok {
		return
	}
	waiting := map[string]*vector.VectorDocument{}
	ids := []string{}
	for i := range docs {
		doc := &docs[i]
		if key := sourceKeys[doc.ID]; key != "" && len(doc.Embedding) == 0 {
			id := doc.Tier + ":" + doc.MigratedFromSessionID + ":" + key
			waiting[id] = doc
			ids = append(ids, id)
		}
	}
	stored, err := reader.GetEmbeddedDocuments(ctx, ids)
	if err != nil {
		return
	}
	for _, source := range stored {
		doc := waiting[source.ID]
		if doc != nil && strings.TrimSpace(source.DocumentText) == strings.TrimSpace(doc.DocumentText) &&
			sameEmbeddingModel(stringFromMap(source.Metadata, "embedding_model"), cfg.Model) {
			doc.Embedding = source.Embedding
			doc.Metadata = map[string]any{"embedding_model": source.Metadata["embedding_model"]}
		}
	}
}

// embedVectorDocuments embeds the documents that have no vector yet. A
// non-empty reason tells why it could not.
func embedVectorDocuments(ctx context.Context, cfg completeTurnEmbeddingConfig, docs []vector.VectorDocument) (called bool, reason string, err error) {
	texts, missing := []string{}, []int{}
	for i, doc := range docs {
		if len(doc.Embedding) == 0 {
			texts, missing = append(texts, doc.DocumentText), append(missing, i)
		}
	}
	if len(texts) == 0 {
		return false, "", nil
	}
	embeddings, model, err := callDocumentEmbeddings(ctx, cfg, texts)
	if err == nil && len(embeddings) != len(texts) {
		err = errors.New("embedding_data_count_mismatch")
	}
	if err != nil {
		return true, "embedding_failed", err
	}
	for i, index := range missing {
		if docs[index].Embedding = parseFloat32JSONList(embeddings[i]); len(docs[index].Embedding) == 0 {
			return true, "embedding_result_invalid", nil
		}
		// Without the model's name the next copy could not reuse the vector.
		docs[index].Metadata = map[string]any{"embedding_model": firstNonEmpty(model, cfg.Model)}
	}
	return true, "", nil
}
