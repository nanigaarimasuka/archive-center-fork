package httpapi

import (
	"encoding/json"
	"unicode/utf8"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// forkSourceDiscoveryPromptRunes measures how long the extraction prompt gets
// as sections are added. The prompt is one JSON object with a section list, so
// its length is the empty object plus each section plus the commas between
// them, and no section has to be encoded again for every later one.
type forkSourceDiscoveryPromptRunes struct {
	empty int
}

func newForkSourceDiscoveryPromptRunes(input store.SourceDiscoveryInput) forkSourceDiscoveryPromptRunes {
	return forkSourceDiscoveryPromptRunes{empty: forkJSONRunes(map[string]any{
		"work_query": input.WorkQuery, "work_title": input.WorkTitle, "work_type": input.WorkType, "original_title": input.OriginalTitle,
		"edition_hint": input.EditionHint, "language": input.Language, "sections": []any{},
	})}
}

// with returns the prompt length for count sections of sectionRunes in total.
func (p forkSourceDiscoveryPromptRunes) with(count, sectionRunes int) int {
	commas := max(count-1, 0)
	return p.empty + sectionRunes + commas
}

func forkJSONRunes(value any) int {
	encoded, _ := json.Marshal(value)
	return utf8.RuneCount(encoded)
}
