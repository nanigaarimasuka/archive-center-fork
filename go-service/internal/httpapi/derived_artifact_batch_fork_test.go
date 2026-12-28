package httpapi

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// pickyVectorStore refuses any request that holds the document refused.
type pickyVectorStore struct {
	turnRecordingVectorStore
	refused string
}

func (f *pickyVectorStore) Upsert(ctx context.Context, sid string, docs []vector.VectorDocument) error {
	for _, doc := range docs {
		if doc.ID == f.refused {
			f.upsertCalls++
			return errors.New("refused")
		}
	}
	return f.turnRecordingVectorStore.Upsert(ctx, sid, docs)
}

// World rules are embedded and stored several at a time; when that fails, only
// the row at fault is left out.
func TestDerivedArtifactsAreReindexedTogether(t *testing.T) {
	for _, tc := range []struct {
		refused                 string
		upserted, failed, calls int
	}{
		{"", 5, 0, 1},
		{"world_rule:s:3", 4, 1, 6},
	} {
		embedder, _ := embeddingServer(t)
		cfg := config.Default()
		cfg.ChromaEndpoint = "http://127.0.0.1:8000"
		srv := NewServer(cfg)
		vectors := &pickyVectorStore{refused: tc.refused}
		srv.Vector = vectors
		rules := []store.WorldRule{}
		for id := 1; id <= 5; id++ {
			rules = append(rules, store.WorldRule{ID: int64(id), ChatSessionID: "s", Key: fmt.Sprintf("rule %d", id), SourceTurn: id})
		}
		lastProcessed := 0
		result := srv.adminReindexDerivedArtifacts(context.Background(), "s", completeTurnExtractionConfig{Embedder: embedder}, false, 0, nil, rules, nil, nil,
			adminReindexDerivedArtifactProgress{Total: 5, Progress: func(item map[string]any) { lastProcessed, _ = item["tier_processed"].(int) }})
		if result.Processed != 5 || result.Upserted != tc.upserted || result.Skipped != tc.failed ||
			len(result.FailedIDsByTier["world_rule"]) != tc.failed || lastProcessed != 5 {
			t.Fatalf("refused %q: result=%+v last=%d", tc.refused, result, lastProcessed)
		}
		if len(vectors.docs) != tc.upserted || vectors.upsertCalls != tc.calls {
			t.Fatalf("refused %q: docs=%d calls=%d", tc.refused, len(vectors.docs), vectors.upsertCalls)
		}
		for _, doc := range vectors.docs {
			if doc.ID != "world_rule:s:"+doc.SourceRowID || doc.DocumentText != "rule "+doc.SourceRowID || len(doc.Embedding) == 0 {
				t.Fatalf("wrong document: %+v", doc)
			}
		}
	}
}
