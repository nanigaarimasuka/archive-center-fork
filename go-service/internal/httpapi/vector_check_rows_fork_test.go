package httpapi

import (
	"context"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// The rows a check shares may be older than the vectors it lists. The vector
// of a turn saved in between must not count as one without a row, because
// those are deleted.
func TestSharedVectorCheckRowsDoNotOrphanNewerVectors(t *testing.T) {
	sid := "sess-shared-rows"
	memories := []store.Memory{
		{ID: 1, ChatSessionID: sid, TurnIndex: 1, SummaryJSON: `{"turn_summary":"old"}`, Embedding: `[0.1]`},
		{ID: 2, ChatSessionID: sid, TurnIndex: 2, SummaryJSON: `{"turn_summary":"saved meanwhile"}`, Embedding: `[0.2]`},
	}
	vectors := vector.NewFakeVectorStore()
	docs := []vector.VectorDocument{}
	for _, mem := range memories {
		docs = append(docs, vector.VectorDocument{ID: memoryVectorDocumentID(sid, mem), ChatSessionID: sid, Tier: "memory", SourceTable: "memories"})
	}
	if err := vectors.Upsert(context.Background(), sid, docs); err != nil {
		t.Fatal(err)
	}
	srv := &Server{Cfg: config.Default(), Store: &turnRecordingStore{returnMemories: memories}, Vector: vectors}

	older := withVectorCheckRows(withVectorListing(context.Background(), sid), sid, memories[:1], nil, nil)
	gaps, err := srv.adminVectorGaps(older, sid)
	if err != nil || !gaps.empty() {
		t.Fatalf("gaps = %+v, %v; want none", gaps, err)
	}

	// Without leftover vectors the shared rows decide, and are not read again.
	srv.Store = &turnRecordingStore{}
	shared := withVectorCheckRows(withVectorListing(context.Background(), sid), sid, memories, nil, nil)
	if gaps, err = srv.adminVectorGaps(shared, sid); err != nil || !gaps.empty() {
		t.Fatalf("gaps with shared rows = %+v, %v; want none", gaps, err)
	}
}
