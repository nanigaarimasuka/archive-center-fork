package httpapi

import (
	"context"
	"encoding/json"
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
	list := strings.TrimSpace(raw)
	if len(list) < 2 || list[0] != '[' || list[len(list)-1] != ']' {
		return len(parseFloat32JSONList(raw)) > 0
	}
	digits := 0
	for i := 1; i < len(list)-1; i++ {
		switch c := list[i]; {
		case c >= '0' && c <= '9':
			digits++
		case c == '-' || c == '+' || c == '.' || c == ',' || c == ' ':
		case (c == 'e' || c == 'E') && !longExponent(list[i+1:]):
		default:
			return len(parseFloat32JSONList(raw)) > 0
		}
		// A number this long could be out of range; so could a long exponent.
		if list[i] == ',' {
			digits = 0
		} else if digits > 200 {
			return len(parseFloat32JSONList(raw)) > 0
		}
	}
	return strings.TrimSpace(list[1:len(list)-1]) != "" && json.Valid([]byte(list))
}

func longExponent(rest string) bool {
	digits := 0
	for i := 0; i < len(rest); i++ {
		if c := rest[i]; c >= '0' && c <= '9' {
			digits++
		} else if i > 0 || (c != '-' && c != '+') {
			break
		}
	}
	return digits > 2
}
