package httpapi

import (
	"cmp"
	"maps"
	"slices"
	"strings"
)

// The delivered memory text stands in a prepare-turn answer up to seven times,
// whole or as its sections, too far apart for gzip to notice. A plugin that
// asks for shared texts gets every long text once, in shared_texts, and in the
// places it belongs to an object {"shared_text": index}. An entry of
// shared_texts is a text or the list of pieces, texts and earlier entries, that
// it is joined from.
const (
	sharedTextMinBytes = 1 << 10
	sharedTextsKey     = "shared_texts"
	sharedTextRefKey   = "shared_text"
)

// withSharedTexts returns the answer in that form; answer itself is not modified.
func withSharedTexts(answer map[string]any) map[string]any {
	seen := map[string]int{}
	countLongTexts(answer, seen)
	texts := slices.SortedFunc(maps.Keys(seen), func(a, b string) int {
		return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b))
	})
	shared := &sharedTexts{index: map[string]int{}}
	for _, text := range texts {
		pieces, known := shared.split(text)
		if seen[text] < 2 && !known && !containedInLonger(text, texts) {
			continue
		}
		shared.index[text] = len(shared.entries)
		shared.texts = append(shared.texts, text)
		if known {
			shared.entries = append(shared.entries, pieces)
		} else {
			shared.entries = append(shared.entries, text)
		}
	}
	if len(shared.entries) == 0 {
		return answer
	}
	changed, _ := shared.replace(answer)
	out := changed.(map[string]any)
	out[sharedTextsKey] = shared.entries
	return out
}

type sharedTexts struct {
	index   map[string]int
	texts   []string
	entries []any
}

// split writes a text as pieces with the entries it contains, longest first,
// and tells whether it contains any.
func (shared *sharedTexts) split(text string) ([]any, bool) {
	for i := len(shared.texts) - 1; i >= 0; i-- {
		before, after, found := strings.Cut(text, shared.texts[i])
		if !found {
			continue
		}
		pieces, _ := shared.split(before)
		rest, _ := shared.split(after)
		return append(append(pieces, i), rest...), true
	}
	if text == "" {
		return []any{}, false
	}
	return []any{text}, false
}

func containedInLonger(text string, sorted []string) bool {
	for i := len(sorted) - 1; i >= 0 && len(sorted[i]) > len(text); i-- {
		if strings.Contains(sorted[i], text) {
			return true
		}
	}
	return false
}

func countLongTexts(value any, seen map[string]int) {
	switch typed := value.(type) {
	case string:
		if len(typed) >= sharedTextMinBytes {
			seen[typed]++
		}
	case map[string]any:
		for _, item := range typed {
			countLongTexts(item, seen)
		}
	case []any:
		for _, item := range typed {
			countLongTexts(item, seen)
		}
	case []map[string]any:
		for _, item := range typed {
			countLongTexts(item, seen)
		}
	}
}

// replace tells whether value holds a shared text and returns it with the
// references; only the maps and lists on the way to one are copied.
func (shared *sharedTexts) replace(value any) (any, bool) {
	switch typed := value.(type) {
	case string:
		if i, ok := shared.index[typed]; ok {
			return map[string]any{sharedTextRefKey: i}, true
		}
	case map[string]any:
		var out map[string]any
		for key, item := range typed {
			if changed, ok := shared.replace(item); ok {
				if out == nil {
					out = maps.Clone(typed)
				}
				out[key] = changed
			}
		}
		return out, out != nil
	case []any:
		return replaceInList(shared, typed)
	case []map[string]any:
		return replaceInList(shared, typed)
	}
	return nil, false
}

func replaceInList[T any](shared *sharedTexts, list []T) (any, bool) {
	var out []any
	for i, item := range list {
		changed, ok := shared.replace(item)
		if !ok {
			continue
		}
		if out == nil {
			out = make([]any, len(list))
			for k, same := range list {
				out[k] = same
			}
		}
		out[i] = changed
	}
	return out, out != nil
}
