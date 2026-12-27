package httpapi

import (
	"context"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func TestHasEmbeddingValuesAgreesWithTheParser(t *testing.T) {
	long := strings.Repeat("9", 400)
	for _, raw := range []string{
		"", " ", "[]", "[ ]", "null", "{}", "7", `"x"`, "[", "]", "[1", "1]", "[[1]]", `["1"]`, "[null]", "[true]", "[1,null]",
		"[0.1]", " [0.1, -2,3e-5] ", "[1,\n2]", "[1E+10]", "[1,]", "[,1]", "[1 2]", "[01]", "[.5]", "[1.]", "[-]", "[+1]", "[1e]", "[1e+]",
		"[1e99]", "[1e308]", "[1e309]", "[1e-400]", "[1e0000001]", "[" + long + "]", "[0." + long + "]", "[1," + long + "]", "[1][2]", "[1] x", "[1-2]", "[1e5e5]",
	} {
		if got, want := hasEmbeddingValues(raw), len(parseFloat32JSONList(raw)) > 0; got != want {
			t.Errorf("hasEmbeddingValues(%.40q) = %v, the parser says %v", raw, got, want)
		}
	}
}

func TestMemoryHasDocumentTextRemembersOnlyTheSameContent(t *testing.T) {
	ctx := withVectorListing(context.Background(), "s")
	full := store.Memory{ID: 1, SummaryJSON: `{"turn_summary":"one"}`}
	empty := store.Memory{ID: 1, SummaryJSON: `{}`}
	for i := 0; i < 2; i++ {
		for _, c := range []context.Context{ctx, context.Background()} {
			if !memoryHasDocumentText(c, full) || memoryHasDocumentText(c, empty) {
				t.Fatal("a row edited between two passes must be read again")
			}
		}
	}
	if n := len(ctx.Value(vectorListingContextKey{}).(*vectorListing).hasText); n != 2 {
		t.Fatalf("remembered %d rows, want 2", n)
	}
}
