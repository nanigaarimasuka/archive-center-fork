package httpapi

import (
	"context"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

type characterNamesTestStore struct {
	store.Store
	names []string
	reads int
}

func (s *characterNamesTestStore) ListCharacterNames(context.Context, string) ([]string, error) {
	s.reads++
	return s.names, nil
}

func TestCharacterNamesAreReadOnceUntilOneMayBeAdded(t *testing.T) {
	st := &characterNamesTestStore{Store: store.NewNoopStore(), names: []string{"Mina Park"}}
	srv := &Server{Store: st}
	ctx := withCharacterNames(context.Background(), "s1")
	for _, name := range []string{"mina park", "Mina Park", "Rowan"} {
		want := name
		if name != "Rowan" {
			want = "Mina Park"
		}
		if got := srv.canonicalCharacterName(ctx, "s1", name); got != want {
			t.Fatalf("%q became %q, want %q", name, got, want)
		}
	}
	if st.reads != 1 {
		t.Fatalf("%d reads, want 1", st.reads)
	}
	st.names = append(st.names, "Rowan Vale")
	forgetCharacterNames(ctx)
	if got := srv.canonicalCharacterName(ctx, "s1", "rowan vale"); got != "Rowan Vale" || st.reads != 2 {
		t.Fatalf("after a save: %q with %d reads", got, st.reads)
	}
	srv.canonicalCharacterName(ctx, "s2", "Rowan")
	srv.canonicalCharacterName(context.Background(), "s1", "Rowan")
	if st.reads != 4 {
		t.Fatalf("another session or an unprepared context shared the list: %d reads", st.reads)
	}
}
