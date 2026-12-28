package httpapi

import (
	"context"
	"errors"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

type effectiveInputFake struct {
	store.Store
	lookups int
}

func (f *effectiveInputFake) GetEffectiveInput(context.Context, string, int) (*store.EffectiveInput, error) {
	f.lookups++
	return nil, store.ErrNotFound
}

type effectiveInputListFake struct {
	effectiveInputFake
	err error
}

func (f *effectiveInputListFake) ListEffectiveInputs(context.Context, string, int, int) ([]store.EffectiveInput, error) {
	return []store.EffectiveInput{{ID: 1, TurnIndex: 2}, {ID: 5, TurnIndex: 2}, {ID: 3, TurnIndex: 4}}, f.err
}

func TestEffectiveInputReaderAnswersEveryTurnFromOneListing(t *testing.T) {
	fake := &effectiveInputListFake{}
	read := (&Server{Store: fake}).effectiveInputReader(context.Background(), "s")
	for turn, id := range map[int]int64{2: 5, 4: 3} {
		if input, err := read(turn); err != nil || input == nil || input.ID != id {
			t.Errorf("turn %d: %v %v, want row %d", turn, input, err, id)
		}
	}
	if _, err := read(3); !errors.Is(err, store.ErrNotFound) || fake.lookups != 0 {
		t.Fatalf("err = %v after %d lookups", err, fake.lookups)
	}
	// Without a usable listing every turn is asked for.
	failing := &effectiveInputListFake{err: errors.New("down")}
	plain := &effectiveInputFake{}
	_, _ = (&Server{Store: failing}).effectiveInputReader(context.Background(), "s")(1)
	_, _ = (&Server{Store: plain}).effectiveInputReader(context.Background(), "s")(1)
	if failing.lookups != 1 || plain.lookups != 1 {
		t.Fatalf("lookups = %d and %d, want 1 each", failing.lookups, plain.lookups)
	}
}
