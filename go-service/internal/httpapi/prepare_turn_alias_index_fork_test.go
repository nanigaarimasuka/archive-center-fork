package httpapi

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func TestPrepareTurnEntityAliasIndexMatchesScan(t *testing.T) {
	aliases := map[string]any{"  Ann  Lee": "Anna Lee", "BOB": " Robert ", "empty": "", "숫자": 3, "": "nobody"}
	index := newPrepareTurnEntityAliasIndex(aliases)
	for _, surface := range []string{"", " ", "ann lee", "Ann  LEE ", "bob", "empty", "숫자", "Carol", "Anna Lee"} {
		if got, want := index.entityKey(surface), prepareTurnPriorityEntityKey(surface, aliases); got != want {
			t.Errorf("entityKey(%q) = %q, want %q", surface, got, want)
		}
		for _, family := range []string{"", surface + " mood", "mood", collapseTextKey(surface) + " mood"} {
			fact := prepareTurnPriorityMemoryFact{EntitySurface: surface, FamilyKey: family}
			got, gotOK := index.canonicalIdentity(fact)
			want, wantOK := prepareTurnPriorityCanonicalEntityIdentity(fact, aliases)
			if got != want || gotOK != wantOK {
				t.Errorf("canonicalIdentity(%q, %q) = %q %v, want %q %v", surface, family, got, gotOK, want, wantOK)
			}
		}
	}
}

func TestPrepareTurnPrimeSurfaceMatchesMatchesOneByOne(t *testing.T) {
	query := "Ann meets Bob at the old harbor"
	seeds := []prepareTurnPriorityFactSeed{}
	for _, name := range []string{"Ann", "Carol", "", "harbor", "Ann"} {
		seeds = append(seeds, prepareTurnPriorityFactSeed{Fact: prepareTurnPriorityMemoryFact{EntitySurface: name, LocationSurface: name + " pier", StorylineSurface: "old " + name}})
	}
	matches := map[string]bool{}
	prepareTurnPrimeSurfaceMatches(seeds, matches, prepareTurnPrioritySurfaceMatcher(query))
	if len(matches) != 12 {
		t.Fatalf("surfaces = %d, want 12", len(matches))
	}
	for surface, got := range matches {
		if want := prepareTurnPrioritySurfaceMatcher(query)(surface); got != want {
			t.Errorf("match(%q) = %v, want %v", surface, got, want)
		}
	}
}

type countingSurfaceResolver struct {
	mu    sync.Mutex
	calls map[string]int
}

func (r *countingSurfaceResolver) ResolveUniqueActiveEntityIdentityBySurface(_ context.Context, _, surface string) (store.ResolvedEntityIdentity, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls[surface]++
	switch {
	case surface == "missing":
		return store.ResolvedEntityIdentity{}, store.ErrNotFound
	case surface == "flaky" && r.calls[surface] == 1:
		return store.ResolvedEntityIdentity{}, errors.New("temporary")
	}
	return store.ResolvedEntityIdentity{StableEntityID: "id-" + surface}, nil
}

func TestPrepareTurnSurfaceIdentitiesResolvesEachOnce(t *testing.T) {
	r := &countingSurfaceResolver{calls: map[string]int{}}
	resolve := prepareTurnSurfaceIdentities(context.Background(), r, "s", []string{"ann", "missing", "ann", "bob", "flaky"})
	for i := 0; i < 3; i++ {
		if got, err := resolve("ann"); err != nil || got.StableEntityID != "id-ann" {
			t.Fatalf("ann = %v %v", got, err)
		}
		if _, err := resolve("missing"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("missing err = %v", err)
		}
	}
	if r.calls["ann"] != 1 || r.calls["missing"] != 1 || r.calls["bob"] != 1 {
		t.Fatalf("calls = %v", r.calls)
	}
	// A failed read is tried again, as a lookup per side did.
	if got, err := resolve("flaky"); err != nil || got.StableEntityID != "id-flaky" {
		t.Fatalf("flaky = %v %v", got, err)
	}
}

func TestPrepareTurnPrimeRecallEvidenceMatchesOneByOne(t *testing.T) {
	memories := []store.Memory{}
	for i, text := range []string{"Ann hides the silver key", "Bob repairs the old boat", "a quiet evening", "Ann and Bob argue at the harbor", ""} {
		memories = append(memories, store.Memory{ID: int64(i + 1), TurnIndex: i + 1, SummaryJSON: mustCompactJSON(map[string]any{"turn_summary": text, "characters": []any{"Ann"}})})
	}
	common := &prepareTurnAssemblyCommon{RecallMemories: map[prepareTurnMemoryKey]prepareTurnRecallMemory{}}
	for _, memory := range memories {
		common.RecallMemories[prepareTurnMemoryKeyOf(memory)] = prepareTurnPrepareRecallMemory(memory)
	}
	p := newPrepareTurnRequestPreparation(common)
	for _, query := range []string{"", "where is the silver key Ann hides", "the old boat"} {
		got := p.primeRecallEvidence(query)
		if len(got) != len(memories) {
			t.Fatalf("values = %d, want %d", len(got), len(memories))
		}
		for _, memory := range memories {
			if want := prepareTurnMemoryRecallEvidence(query, memory); mustCompactJSON(got[prepareTurnMemoryKeyOf(memory)]) != mustCompactJSON(want) {
				t.Errorf("%q: evidence = %+v, want %+v", query, got[prepareTurnMemoryKeyOf(memory)], want)
			}
		}
	}
}

func TestInflectedTermsMatchLikeComparingEach(t *testing.T) {
	letters := []string{"가", "나", "a", " ", "b"}
	words := []string{""}
	for from, length := 0, 0; length < 4; length++ {
		to := len(words)
		for _, word := range words[from:to] {
			for _, letter := range letters {
				words = append(words, word+letter)
			}
		}
		from = to
	}
	for _, own := range words[:160] {
		terms := newPrepareTurnInflectedTerms([]string{own})
		for _, term := range words {
			if want := term == own || prepareTurnPriorityInflectedNonASCIIMatch(term, own); terms.match(term) != want {
				t.Fatalf("%q with %q: want %v", term, own, want)
			}
		}
	}
}
