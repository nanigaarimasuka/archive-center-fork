package httpapi

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

// A form built with shared runs of state parts equals the form built from the
// same parts one by one: text, length, delivery, meaning and scores.
func TestFormsWithLinkedRunsEqualFormsWithout(t *testing.T) {
	r := rand.New(rand.NewSource(31))
	words := []string{"미라", "미라는", "서울에서", "door", "열쇠를", "a", " ", "\n", "　", "비밀", "locked", "·", ""}
	text := func(n int) string {
		var b strings.Builder
		for ; n > 0; n-- {
			b.WriteString(words[r.Intn(len(words))])
			if r.Intn(3) > 0 {
				b.WriteByte(' ')
			}
		}
		return b.String()
	}
	for c := 0; c < 400; c++ {
		states := make([][]*prepareTurnMemoryPart, 1+r.Intn(4))
		for i := range states {
			for j := 0; j < 1+r.Intn(4); j++ {
				value := text(1 + r.Intn(5))
				if r.Intn(8) > 0 {
					value = "상태 " + strings.TrimSpace(value) + " x"
				}
				states[i] = append(states[i], &prepareTurnMemoryPart{
					// A few keys repeat, so some runs hold equal parts.
					Key: fmt.Sprintf("@current/npc/%d/%d", r.Intn(6), j), Label: []string{"state evidence", "state observed_at", "linked stored state [x]"}[r.Intn(3)],
					Value: value, ReferenceOnly: r.Intn(4) == 0,
				})
			}
		}
		var runs prepareTurnLinkedRuns
		shared := make([]prepareTurnPriorityMemoryCandidate, 12)
		for i := range shared {
			fact := prepareTurnPriorityMemoryFact{SourcePath: "/fact", Text: text(1 + r.Intn(6))}
			if r.Intn(3) == 0 {
				fact.attachReadingParts(&prepareTurnMemoryPart{Key: "@lifecycle/before", Label: "note", Value: text(2)})
			}
			ids := []int32{}
			for _, state := range states {
				if r.Intn(2) == 0 {
					ids = append(ids, runs.variantID(state))
				}
			}
			if len(ids) > 0 {
				run := runs.run(ids)
				reading := fact.attachReadingParts(run.parts...)
				reading.linked, reading.linkedAt = run, len(reading.Parts)-len(run.parts)
			}
			if r.Intn(2) == 0 {
				fact.attachReadingParts(&prepareTurnMemoryPart{Key: "@temporal/after", Value: text(1)})
			}
			shared[i] = prepareTurnPriorityMemoryCandidate{SourceRef: fmt.Sprint("ref", i%5), CompleteText: fact.Text, CanonicalFactID: fmt.Sprint("fact", i), Reading: fact.Reading}
		}
		plain := append([]prepareTurnPriorityMemoryCandidate(nil), shared...)
		for i := range plain {
			if plain[i].Reading != nil {
				reading := *plain[i].Reading
				reading.linked, reading.fingerprint = nil, [32]byte{}
				plain[i].Reading = &reading
			}
		}
		query := strings.TrimSpace(text(1 + r.Intn(6)))
		build := func(candidates []prepareTurnPriorityMemoryCandidate) *prepareTurnRequestPreparation {
			p := newPrepareTurnRequestPreparation(&prepareTurnAssemblyCommon{})
			prepareTurnBuildReadingForms(candidates, p.relevanceScorer([]string{query}, query), p, func(texts []string) { p.primeRelevanceScores([]string{query}, query, texts) })
			return p
		}
		build(shared)
		build(plain)
		direct := prepareTurnPriorityRelevanceScorer([]string{query}, query)
		delivered := map[*prepareTurnMemoryFormPart]*prepareTurnMemoryFormPart{}
		for i := range shared {
			got, want := shared[i].Minimum, plain[i].Minimum
			if (got == nil) != (want == nil) {
				t.Fatalf("case %d: form %v, want %v", c, got, want)
			}
			if got == nil {
				continue
			}
			meaning := prepareTurnMeaningText(want.Meaning)
			if got.text() != want.text() || got.Chars != want.Chars || got.Group != want.Group || !reflect.DeepEqual(got.Parts, want.Parts) || !reflect.DeepEqual(got.Refs, want.Refs) || prepareTurnMeaningText(got.Meaning) != meaning {
				t.Fatalf("case %d form %d:\n got %q %d\nwant %q %d", c, i, got.text(), got.Chars, want.text(), want.Chars)
			}
			if shared[i].ContextRelevance != plain[i].ContextRelevance || shared[i].ContextRelevance != direct(meaning) {
				t.Fatalf("case %d form %d query %q: relevance %v, one by one %v, whole text %v", c, i, query, shared[i].ContextRelevance, plain[i].ContextRelevance, direct(meaning))
			}
			parts, distinct := got.delivery(delivered)
			wantParts := prepareTurnMemoryDeliveryParts(want.Parts)
			if !reflect.DeepEqual(parts, wantParts) || distinct() != prepareTurnMemoryPartsDistinct(wantParts) {
				t.Fatalf("case %d form %d: delivery %v %v, want %v %v", c, i, parts, distinct(), wantParts, prepareTurnMemoryPartsDistinct(wantParts))
			}
		}
	}
}

// A copy of a reading with other parts must not be read through the old run.
func TestLinkedRunIsIgnoredForReplacedParts(t *testing.T) {
	var runs prepareTurnLinkedRuns
	state := []*prepareTurnMemoryPart{{Key: "@current/a", Value: "one"}, {Key: "@current/b", Value: "two"}}
	run := runs.run([]int32{runs.variantID(state)})
	fact := prepareTurnPriorityMemoryFact{SourcePath: "/f", Text: "fact"}
	reading := fact.attachReadingParts(run.parts...)
	reading.linked, reading.linkedAt = run, 1
	if got, at := reading.linkedRun(); got != run || at != 1 {
		t.Fatal("run not found")
	}
	copied := *reading
	copied.Parts = append([]*prepareTurnMemoryPart(nil), reading.Parts...)
	part := *copied.Parts[1]
	copied.Parts[1] = &part
	if got, _ := copied.linkedRun(); got != nil {
		t.Fatal("run used for replaced parts")
	}
	copied.Parts = reading.Parts[:2]
	if got, _ := copied.linkedRun(); got != nil {
		t.Fatal("run used for missing parts")
	}
}
