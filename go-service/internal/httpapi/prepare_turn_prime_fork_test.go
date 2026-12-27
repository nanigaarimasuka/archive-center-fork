package httpapi

import (
	"crypto/sha256"
	"fmt"
	"math/rand"
	"reflect"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func primeTestSeeds() []prepareTurnPriorityFactSeed {
	seeds := []prepareTurnPriorityFactSeed{}
	for i := 0; i < 60; i++ {
		// Every reading has its own part, a part shared by content and storage,
		// and one equal in content but stored elsewhere.
		shared := &prepareTurnMemoryPart{Key: "@current/a", Label: "state", Value: "the gate is open", FactTexts: []string{"gate"}}
		copied := &prepareTurnMemoryPart{Key: "@current/b", Value: fmt.Sprintf("the %s is lit", "lamp"), FactTexts: []string{}}
		own := &prepareTurnMemoryPart{Key: "/plan", Value: fmt.Sprintf("plan %d", i%7), ReferenceOnly: i%2 == 0}
		seeds = append(seeds, prepareTurnPriorityFactSeed{
			SourceTable: "memories", SourceTurn: i,
			Fact: prepareTurnPriorityMemoryFact{Text: fmt.Sprintf("fact %d of the lamp", i%9),
				Reading: &prepareTurnMemoryContext{Path: "/plan", Parts: []*prepareTurnMemoryPart{own, shared, copied}}},
		})
	}
	return append(seeds, prepareTurnPriorityFactSeed{SourceTable: "memories"})
}

func TestPrimeFactSeedsMatchesTheSerialKeysAndScores(t *testing.T) {
	queries := []string{"where is the lamp", "gate"}
	primed, serial := newPrepareTurnRequestPreparation(&prepareTurnAssemblyCommon{}), newPrepareTurnRequestPreparation(&prepareTurnAssemblyCommon{})
	primedSeeds, serialSeeds := primeTestSeeds(), primeTestSeeds()
	keys := primed.primeFactSeeds(primedSeeds, queries, "lamp")
	primedScore, serialScore := primed.relevanceScorer(queries, "lamp"), serial.relevanceScorer(queries, "lamp")
	for i := range serialSeeds {
		if want := serial.sourceSeedKey(serialSeeds[i], "lamp"); keys[i] != want {
			t.Fatalf("seed %d: key differs", i)
		}
		text := serialSeeds[i].Fact.Text
		if got, want := primedScore(text), serialScore(text); got != want {
			t.Fatalf("seed %d: score %v, want %v", i, got, want)
		}
	}
	if keys[0] == keys[1] {
		t.Fatal("different seeds share a key")
	}
	if (*prepareTurnRequestPreparation)(nil).primeFactSeeds(primedSeeds, queries, "lamp") != nil {
		t.Fatal("a missing preparation should give no keys")
	}
}

func TestPrepareTurnCandidateLineHashesHashTheRenderedLine(t *testing.T) {
	keys := []prepareTurnCandidateLineKey{}
	for i := 0; i < 20; i++ {
		form := &prepareTurnMemoryForm{Heading: fmt.Sprintf("h%d", i), partsText: true, Parts: []*prepareTurnMemoryFormPart{{Key: "/a", Text: "the gate is open"}}}
		key := prepareTurnCandidateLineKey{"[M1] ", "[source turn 3] ", form}
		keys = append(keys, key, key, prepareTurnCandidateLineKey{"", "", form})
	}
	// Texts that trimming changes, and one stored whole.
	for _, form := range []*prepareTurnMemoryForm{
		{Heading: " \n", partsText: true, Parts: []*prepareTurnMemoryFormPart{{Text: "a \u3000"}, {Text: " b"}, {Text: "\t"}}},
		{Heading: "", partsText: true},
		{Heading: "unused", Text: " kept as it is "},
	} {
		keys = append(keys, prepareTurnCandidateLineKey{"", "", form})
	}
	got := prepareTurnCandidateLineHashes(keys)
	if len(got) != 43 {
		t.Fatalf("distinct lines = %d", len(got))
	}
	for key, sum := range got {
		if sum != sha256.Sum256([]byte("- "+key.ref+key.turn+key.form.text())) {
			t.Fatal("hash differs from the rendered line's")
		}
	}
}

func TestPrimedPublicMemorySeedsMatchUnprimed(t *testing.T) {
	items := []store.Memory{}
	for i := 0; i < 40; i++ {
		summary := fmt.Sprintf(`{"turn_summary":"Turn %d ended at the gate.","narrative_events":[{"text":"The gate opened %d times."}],"pending_threads":[{"text":"Return the key %d."}]}`, i, i, i)
		if i%7 == 0 {
			summary = "not json"
		}
		items = append(items, store.Memory{ID: int64(i + 1), ChatSessionID: "s", TurnIndex: i, SummaryJSON: summary, Importance: float64(i % 3)})
	}
	items = append(items, items[3]) // one memory may be in several lanes
	plain := newPrepareTurnRequestPreparation(&prepareTurnAssemblyCommon{})
	primed := newPrepareTurnRequestPreparation(&prepareTurnAssemblyCommon{})
	primed.primePublicMemorySeeds(items)
	seeds := 0
	for _, item := range items {
		got, want := primed.publicMemorySeeds(item), plain.publicMemorySeeds(item)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("memory %d:\n got %#v\nwant %#v", item.ID, got, want)
		}
		seeds += len(want)
	}
	if seeds == 0 {
		t.Fatal("no seeds to compare")
	}
}

func TestMemoryPerspectiveScopesContainMatchesFullWalk(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	words := []string{"the key", "a letter", "the gate", "nothing"}
	for round := 0; round < 3000; round++ {
		scopes := map[int]memoryPerspectiveEvidenceScope{}
		for i := r.Intn(12); i > 0; i-- {
			scopes[1+r.Intn(20)] = memoryPerspectiveEvidenceScope{protected: map[string]bool{normalizeArtifactDedupeText(words[r.Intn(3)]): true}}
		}
		start := 1 + r.Intn(20)
		end, excerpt := start+r.Intn(20), words[r.Intn(len(words))]
		want := false
		for turn, scope := range scopes {
			want = want || turn >= start && turn <= end && memoryAdmissionPerspectiveEvidenceContains(scope, excerpt)
		}
		if got := memoryPerspectiveScopesContain(scopes, start, end, excerpt); got != want {
			t.Fatalf("turns %d-%d of %d scopes: %v, want %v", start, end, len(scopes), got, want)
		}
	}
}
