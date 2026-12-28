package httpapi

import (
	"context"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// vectorOutlineFake counts what is read of its documents.
type vectorOutlineFake struct {
	docs       []vector.VectorDocument
	full, read int
}

func (f *vectorOutlineFake) ListDocuments(context.Context, string) ([]vector.VectorDocument, error) {
	f.full++
	return f.docs, nil
}

func (f *vectorOutlineFake) ListDocumentIDs(context.Context, string) ([]string, error) {
	ids := []string{}
	for _, doc := range f.docs {
		ids = append(ids, doc.ID)
	}
	return ids, nil
}

func (f *vectorOutlineFake) GetDocuments(_ context.Context, ids []string) ([]vector.VectorDocument, error) {
	out := []vector.VectorDocument{}
	for _, id := range ids {
		for _, doc := range f.docs {
			if doc.ID == id {
				f.read++
				out = append(out, doc)
			}
		}
	}
	return out, nil
}

func TestVectorOutlineTellsManagedVectorsLikeTheFullListing(t *testing.T) {
	fake := &vectorOutlineFake{docs: []vector.VectorDocument{
		{ID: "memory:s:1", Tier: "memory"}, {ID: "Evidence:s:2"}, {ID: "world_rule:s:3"}, {ID: "precise_memory:s:4"},
		{ID: "old-1", Tier: "memory"}, {ID: "old-2", SourceTable: "world_rules"}, {ID: "other", Tier: "lorebook"},
	}}
	managed := func(docs []vector.VectorDocument) map[string]bool {
		out := map[string]bool{}
		for _, doc := range docs {
			out[doc.ID] = adminManagedVectorTier(doc) != ""
		}
		return out
	}
	ctx := withVectorListing(context.Background(), "s")
	for range 2 {
		docs, err := listSessionVectorOutline(ctx, fake, "s")
		if err != nil {
			t.Fatal(err)
		}
		got, want := managed(docs), managed(fake.docs)
		if len(docs) != len(fake.docs) || len(got) != len(want) {
			t.Fatalf("listed %d documents, want %d", len(docs), len(fake.docs))
		}
		for id := range want {
			if got[id] != want[id] {
				t.Errorf("%s managed = %v, want %v", id, got[id], want[id])
			}
		}
	}
	if fake.full != 0 || fake.read != 3 {
		t.Fatalf("read %d full listings and %d documents, want 0 and 3", fake.full, fake.read)
	}
}
