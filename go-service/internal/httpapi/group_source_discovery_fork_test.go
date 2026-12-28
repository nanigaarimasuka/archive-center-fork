package httpapi

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// The upstream way: encode the whole prompt again for every added section.
func sourceBatchesByWholePrompt(input store.SourceDiscoveryInput, sections []any, limit int) [][]any {
	batches := [][]any{}
	current := []any{}
	for _, section := range sections {
		trial := append(append([]any{}, current...), section)
		encoded, _ := json.Marshal(map[string]any{
			"work_query": input.WorkQuery, "work_title": input.WorkTitle, "work_type": input.WorkType, "original_title": input.OriginalTitle,
			"edition_hint": input.EditionHint, "language": input.Language, "sections": trial,
		})
		if len(current) > 0 && len([]rune(string(encoded))) > limit {
			batches = append(batches, current)
			current = []any{section}
			continue
		}
		current = trial
	}
	if len(current) > 0 {
		batches = append(batches, current)
	}
	return batches
}

func sourceBatchTestSections(random *rand.Rand, count int) []any {
	words := []string{"word", "한글 문장", "<b>&\"q\"", "\u2028", "\\", "😀", "\n\t", "bad\xffbyte"}
	sections := make([]any, count)
	for i := range sections {
		var text strings.Builder
		for range random.Intn(60) {
			text.WriteString(words[random.Intn(len(words))])
		}
		sections[i] = map[string]any{"excerpt": text.String(), "locator": map[string]any{"type": "p", "index": i}}
	}
	return sections
}

func TestSourceBatchesMatchWholePromptMeasure(t *testing.T) {
	random := rand.New(rand.NewSource(1))
	for round := range 200 {
		input := store.SourceDiscoveryInput{WorkQuery: fmt.Sprintf("작품 <%d>", round), Language: "ko"}
		sections := sourceBatchTestSections(random, random.Intn(40))
		limit := 1 + random.Intn(3000)
		want := sourceBatchesByWholePrompt(input, sections, limit)
		if got := sourceCandidateExtractionBatches(input, sections, limit); !reflect.DeepEqual(got, want) {
			t.Fatalf("round %d: batches differ", round)
		}
	}
}

func BenchmarkSourceBatches(b *testing.B) {
	sections := sourceBatchTestSections(rand.New(rand.NewSource(2)), 3000)
	for name, split := range map[string]func(store.SourceDiscoveryInput, []any, int) [][]any{"whole": sourceBatchesByWholePrompt, "sum": sourceCandidateExtractionBatches} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				split(store.SourceDiscoveryInput{WorkQuery: "q"}, sections, 24000)
			}
		})
	}
}
