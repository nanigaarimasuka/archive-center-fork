package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/risulongmemory/archive-center-go/internal/parallel"
	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// A vector refresh replays each turn's stored result. This file keeps that
// from doing the work of a whole session for every turn: it reads only the
// turn's rows, embeds upcoming turns together, and leaves alone the vectors
// whose text did not change.

// listReplayEvidence lists the stored evidence that saving source's result
// again needs. Refreshing the vectors of a result committed by this version
// touches only the rows that start at the turn; anything else gets every row
// that can belong to it.
func (s *Server) listReplayEvidence(ctx context.Context, source *store.MemorySourceRevision) ([]store.DirectEvidence, error) {
	turnOnly := store.MemoryAdmissionVectorReplayRequested(ctx) &&
		source.DerivedAdmissionState == "committed" &&
		source.DerivedAdmissionVersion == store.MemoryAdmissionContract &&
		source.DerivedExtractorVersion == completeTurnCriticPipelineVersion &&
		source.DerivedIndexVersion == memoryAdmissionIndexVersion
	if lister, ok := s.Store.(store.TurnEvidenceLister); ok && turnOnly {
		return lister.ListTurnEvidence(ctx, source.ChatSessionID, source.TurnIndex)
	}
	return s.evidenceForTurnSave(ctx, source.ChatSessionID, source.TurnIndex)
}

type replayTurnsContextKey struct{}

// withReplayTurns names turns whose stored text changed: a reindex under ctx
// replays them even when none of their vectors is missing.
func withReplayTurns(ctx context.Context, turns []int) context.Context {
	return context.WithValue(ctx, replayTurnsContextKey{}, turns)
}

func replayTurns(ctx context.Context) []int {
	turns, _ := ctx.Value(replayTurnsContextKey{}).([]int)
	return turns
}

// embeddedText is a stored embedding and the model that made it.
type embeddedText struct{ embedding, model string }

func vectorContentFingerprint(text string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(text))))
}

// withStoredVectors makes a replay under ctx keep the vectors that are stored
// with the same text, source and embedding model, and not delete what is not
// stored. docs are the session's stored vectors. It must not be used to
// force a new embedding of everything. Contextualized embeddings depend on
// their neighbours' text too, so they are always made again.
func (s *Server) withStoredVectors(ctx context.Context, sid string, cfg completeTurnEmbeddingConfig, docs []vector.VectorDocument, memories []store.Memory) context.Context {
	lister, ok := s.Store.(store.WaitingVectorDocumentLister)
	if !ok || !cfg.hasConfig() || usesVoyageContextualizedEmbedding(cfg) {
		return ctx
	}
	// A document with an operation still to run may not stay as it is.
	waiting, err := lister.ListWaitingVectorDocuments(ctx, sid)
	if err != nil {
		return ctx
	}
	present := map[string]bool{}
	stored := map[string]map[string]any{}
	for _, doc := range docs {
		present[doc.ID] = true
		if !waiting[doc.ID] && sameEmbeddingModel(stringFromMap(doc.Metadata, "embedding_model"), cfg.Model) {
			stored[doc.ID] = doc.Metadata
		}
	}
	embedder := &replayEmbedder{cfg: cfg, stored: map[string]embeddedText{}}
	for _, mem := range memories {
		metadata, ok := stored[memoryVectorDocumentID(sid, mem)]
		if fingerprint := stringFromMap(metadata, "content_fingerprint"); ok && fingerprint != "" &&
			sameEmbeddingModel(mem.EmbeddingModel, cfg.Model) && hasEmbeddingValues(mem.Embedding) {
			embedder.stored[fingerprint] = embeddedText{mem.Embedding, mem.EmbeddingModel}
		}
	}
	ctx = context.WithValue(ctx, replayEmbedderContextKey{}, embedder)
	return store.WithSettledVectors(ctx, func(item *store.MemoryVectorOutboxItem) bool {
		if item.Operation == "delete" {
			return !present[item.DocumentID] && !waiting[item.DocumentID]
		}
		metadata, ok := stored[item.DocumentID]
		if !ok {
			return false
		}
		var wanted struct{ Metadata map[string]any }
		if json.Unmarshal([]byte(item.DocumentJSON), &wanted) != nil {
			return false
		}
		for _, key := range []string{"content_fingerprint", "source_revision", "source_contract", "index_identity"} {
			if value := stringFromMap(wanted.Metadata, key); value == "" || value != stringFromMap(metadata, key) {
				return false
			}
		}
		return true
	})
}

type replayEmbedderContextKey struct{}

// replayEmbedder supplies the memory embeddings of a replay. The turns are
// saved one after another, in order; their embeddings are requested ahead,
// several texts to a request.
type replayEmbedder struct {
	cfg completeTurnEmbeddingConfig
	// stored holds embeddings that can be used again, by text fingerprint.
	stored map[string]embeddedText
	// ahead has one entry per turn; saving is the turn being saved now.
	ahead  []*aheadEmbedding
	saving atomic.Int64
	moved  chan struct{}
}

type aheadEmbedding struct {
	// ready closes when the rest is filled in.
	ready chan struct{}
	text  string
	embeddedText
	err error
}

// embedMemoryText embeds a turn's memory, from what the replay under ctx has
// at hand or by calling the provider.
func embedMemoryText(ctx context.Context, cfg completeTurnEmbeddingConfig, text string) (string, string, error) {
	embedder, _ := ctx.Value(replayEmbedderContextKey{}).(*replayEmbedder)
	if embedder == nil {
		return callEmbedding(ctx, cfg, text)
	}
	if found, ok := embedder.stored[vectorContentFingerprint(text)]; ok {
		return found.embedding, found.model, nil
	}
	if turn := int(embedder.saving.Load()); turn < len(embedder.ahead) {
		next := embedder.ahead[turn]
		select {
		case <-next.ready:
			// A failed request may be another text's fault: ask for this one alone.
			if next.err == nil && next.text == text {
				return next.embedding, next.model, nil
			}
		case <-ctx.Done():
			return "", "", ctx.Err()
		}
	}
	return callEmbedding(ctx, cfg, text)
}

// save tells the embedder which candidate is saved now.
func (e *replayEmbedder) save(turn int) {
	e.saving.Store(int64(turn))
	if turn > 0 {
		e.ahead[turn-1] = nil
	}
	select {
	case e.moved <- struct{}{}:
	default:
	}
}

// prefetch requests the embeddings the candidates will ask for, until ctx
// ends. A text it works out differently from the save costs one spare
// embedding; the save then asks for its own.
func (e *replayEmbedder) prefetch(ctx context.Context, candidates []adminCanonicalMemoryReplayCandidate) {
	size := embeddingRequests.batchSize()
	lead := size * embeddingRequests.maxInFlight()
	e.moved = make(chan struct{}, 1)
	e.ahead = make([]*aheadEmbedding, len(candidates))
	turns := make([]*aheadEmbedding, len(candidates))
	for i := range turns {
		turns[i] = &aheadEmbedding{ready: make(chan struct{})}
		e.ahead[i] = turns[i]
	}
	go func() {
		group := []*aheadEmbedding{}
		send := func() {
			if len(group) > 0 {
				go e.request(ctx, group)
			}
			group = nil
		}
		for i, candidate := range candidates {
			for i >= int(e.saving.Load())+lead {
				send()
				select {
				case <-e.moved:
				case <-ctx.Done():
					return
				}
			}
			next := turns[i]
			turns[i] = nil
			if candidate.RequiresEmbedding {
				// The save works the text out again, and meets the same panic
				// where the request can report it.
				parallel.Catch(func() { next.text = replayMemoryText(ctx, candidate.Source) })
			}
			if _, known := e.stored[vectorContentFingerprint(next.text)]; next.text == "" || known {
				close(next.ready)
				continue
			}
			if group = append(group, next); len(group) >= size {
				send()
			}
		}
		send()
	}()
}

func (e *replayEmbedder) request(ctx context.Context, group []*aheadEmbedding) {
	texts := make([]string, len(group))
	for i, next := range group {
		texts[i] = next.text
	}
	var embeddings []string
	var model string
	var err error
	if caught := parallel.Catch(func() { embeddings, model, err = callDocumentEmbeddings(ctx, e.cfg, texts) }); caught != nil {
		err = caught
	}
	if err == nil && len(embeddings) != len(texts) {
		err = fmt.Errorf("%d embeddings for %d texts", len(embeddings), len(texts))
	}
	for i, next := range group {
		if next.err = err; err == nil {
			next.embeddedText = embeddedText{embeddings[i], model}
		}
		close(next.ready)
	}
}

// replayMemoryText is the text saveCriticExtractionArtifacts will embed for a
// committed result.
func replayMemoryText(ctx context.Context, source *store.MemorySourceRevision) string {
	extraction, committed, failure := storedMemoryAdmissionExtraction(source)
	if !committed || failure != "" {
		return ""
	}
	content := strings.TrimSpace(strings.Join([]string{source.UserContent, source.AssistantContent}, "\n"))
	normalizeExtractionTurnSummary(extraction, content)
	extraction = applyLanguageMemoryWriteContract(extraction, completeTurnLanguageContextFromExtraction(extraction))
	extraction, _ = applyConfirmedIdentityAliasCanonicalMerge(extraction)
	extraction = appendPreciseMemoryEvidenceExcerpts(contextWithStoredMemorySource(ctx, source), extraction)
	extraction = appendNarrativeStateEvidenceExcerpts(extraction)
	return strings.TrimSpace(buildPublicMemoryProjection(extraction, "", content).SearchText.Text)
}

// saveTurnIdentities runs save, which stores the names of one turn. In a
// replay of many turns the store keeps or drops them together.
func (s *Server) saveTurnIdentities(ctx context.Context, result *artifactSaveResult, save func(ctx context.Context)) {
	replayer, ok := s.Store.(store.EntityIdentityReplayer)
	if !ok {
		save(ctx)
		return
	}
	errorsBefore := result.Errors
	// A failed write is in result already, a failed commit is not.
	if err := replayer.SaveTurnIdentities(ctx, save); err != nil && result.Errors == errorsBefore {
		result.Errors++
		result.ErrorDetails = append(result.ErrorDetails, "SaveTurnIdentities: "+err.Error())
	}
}
