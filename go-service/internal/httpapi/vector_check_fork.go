package httpapi

import (
	"context"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// memoryTextSource is all that decides a memory's search text.
type memoryTextSource struct{ summary, evidence string }

// memoryHasDocumentText reports whether a memory has text to embed. The
// passes of one vector check ask it for the same rows, so under
// withVectorListing the text is built only once for each row.
func memoryHasDocumentText(ctx context.Context, mem store.Memory) bool {
	shared, _ := ctx.Value(vectorListingContextKey{}).(*vectorListing)
	key := memoryTextSource{mem.SummaryJSON, mem.Evidence}
	if shared != nil {
		if has, known := shared.hasText[key]; known {
			return has
		}
	}
	has := strings.TrimSpace(reindexMemoryDocumentText(mem)) != ""
	if shared != nil {
		if shared.hasText == nil {
			shared.hasText = map[memoryTextSource]bool{}
		}
		shared.hasText[key] = has
	}
	return has
}

// hasEmbeddingValues is len(parseFloat32JSONList(raw)) > 0 without turning
// thousands of numbers into floats. Anything but a plain list of ordinary
// numbers is left to the parser.
func hasEmbeddingValues(raw string) bool {
	count, ok := countPlainNumbers(strings.TrimSpace(raw))
	if !ok {
		return len(parseFloat32JSONList(raw)) > 0
	}
	return count > 0
}

// countPlainNumbers counts the numbers of a JSON list in one pass, without
// making them. ok is false for whatever the parser should judge instead:
// broken text, other values, and numbers that could be out of range.
func countPlainNumbers(list string) (count int, ok bool) {
	if len(list) < 2 || list[0] != '[' || list[len(list)-1] != ']' {
		return 0, false
	}
	list = list[1 : len(list)-1]
	i := 0
	// digits skips a run of digits and returns its length.
	digits := func() int {
		start := i
		for i < len(list) && list[i] >= '0' && list[i] <= '9' {
			i++
		}
		return i - start
	}
	spaces := func() {
		for i < len(list) && list[i] == ' ' {
			i++
		}
	}
	for {
		spaces()
		if i < len(list) && list[i] == '-' {
			i++
		}
		first := i
		whole := digits()
		if whole == 0 || whole > 200 || (whole > 1 && list[first] == '0') {
			return 0, false
		}
		if i < len(list) && list[i] == '.' {
			i++
			if digits() == 0 {
				return 0, false
			}
		}
		if i < len(list) && (list[i] == 'e' || list[i] == 'E') {
			i++
			if i < len(list) && (list[i] == '-' || list[i] == '+') {
				i++
			}
			if n := digits(); n == 0 || n > 2 {
				return 0, false
			}
		}
		count++
		spaces()
		if i == len(list) {
			return count, true
		}
		if list[i] != ',' {
			return 0, false
		}
		i++
	}
}
