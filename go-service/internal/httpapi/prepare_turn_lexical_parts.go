package httpapi

import (
	"iter"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
	"unsafe"
)

// Readings are their part values joined by "\n", and many readings share the
// same long parts. No word crosses that separator, so a reading's words are
// its parts' words, and its needle (the letters and digits a query is searched
// in) is its parts' needles one after the other. Each part is analyzed once
// per request and a reading only lists its parts; scoring a reading equals
// scoring prepareTurnPriorityAnalyzeText of its joined text.

// prepareTurnLexicalPart is the analysis of one part value, or of a whole run
// of linked state parts.
type prepareTurnLexicalPart struct {
	id int32
	// termIDs are the distinct recall terms, in first-seen order.
	termIDs []int32
	needle  string
	// Outer spaces beyond ASCII would stay in the needle where trimming the
	// joined text removes them; blank parts have both.
	blank, oddLead, oddTrail bool
}

// prepareTurnLexicon holds the request's recall terms by id.
type prepareTurnLexicon struct {
	ids   map[string]int32
	terms []prepareTurnPriorityLexicalTerm
}

func (l *prepareTurnLexicon) id(value string) int32 {
	id, ok := l.ids[value]
	if !ok {
		id = int32(len(l.terms))
		l.ids[value] = id
		l.terms = append(l.terms, prepareTurnPriorityLexicalTermOf(value))
	}
	return id
}

// prepareTurnLexicalParts are the parts a request has analyzed. Parts are
// mostly shared strings, found by storage without hashing their contents.
type prepareTurnLexicalParts struct {
	lexicon   prepareTurnLexicon
	byText    map[string]*prepareTurnLexicalPart
	byStorage map[prepareTurnTextStorage]*prepareTurnLexicalPart
	byRun     map[*prepareTurnLinkedRun]*prepareTurnLexicalPart
	count     int32
}

func newPrepareTurnLexicalParts() *prepareTurnLexicalParts {
	return &prepareTurnLexicalParts{
		lexicon:   prepareTurnLexicon{ids: map[string]int32{}},
		byText:    map[string]*prepareTurnLexicalPart{},
		byStorage: map[prepareTurnTextStorage]*prepareTurnLexicalPart{},
		byRun:     map[*prepareTurnLinkedRun]*prepareTurnLexicalPart{},
	}
}

func (l *prepareTurnLexicalParts) nextID() int32 {
	l.count++
	return l.count - 1
}

// prepareTurnReadPart is a part's analysis before its terms have ids.
type prepareTurnReadPart struct {
	part  prepareTurnLexicalPart
	terms []string
}

func prepareTurnReadLexicalPart(text string) prepareTurnReadPart {
	trimmed := strings.TrimSpace(text)
	read := prepareTurnReadPart{terms: prepareTurnRecallTerms(text)}
	read.part.needle = prepareTurnEntityNeedleChars(text)
	if trimmed == "" {
		odd := read.part.needle != ""
		read.part.blank, read.part.oddLead, read.part.oddTrail = true, odd, odd
		return read
	}
	start := strings.Index(text, trimmed)
	read.part.oddLead = !prepareTurnASCII(text[:start])
	read.part.oddTrail = !prepareTurnASCII(text[start+len(trimmed):])
	return read
}

func prepareTurnASCII(text string) bool {
	for i := 0; i < len(text); i++ {
		if text[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// unknown lists the texts of n groups that are not analyzed yet, once per
// storage and in order. Readings repeat the same parts many times over, so
// blocks of groups are looked through on several CPUs first.
func (l *prepareTurnLexicalParts) unknown(n int, group func(int) iter.Seq[string]) []string {
	const block = 256
	found := make([][]string, (n+block-1)/block)
	prepareTurnParallelFor(len(found), func(b int) {
		seen := map[prepareTurnTextStorage]bool{}
		for i := b * block; i < min((b+1)*block, n); i++ {
			for text := range group(i) {
				storage := prepareTurnStorageOf(text)
				if _, known := l.byStorage[storage]; !known && !seen[storage] {
					seen[storage] = true
					found[b] = append(found[b], text)
				}
			}
		}
	})
	if len(found) == 1 {
		return found[0]
	}
	seen, texts := map[prepareTurnTextStorage]bool{}, []string{}
	for _, text := range slices.Concat(found...) {
		if storage := prepareTurnStorageOf(text); !seen[storage] {
			seen[storage] = true
			texts = append(texts, text)
		}
	}
	return texts
}

// prime analyzes the texts that are new, on several CPUs, and gives them ids
// in the order given.
func (l *prepareTurnLexicalParts) prime(texts []string) {
	missing := []string{}
	queued := map[string]bool{}
	for _, text := range texts {
		storage := prepareTurnStorageOf(text)
		if _, ok := l.byStorage[storage]; ok {
			continue
		}
		if part, ok := l.byText[text]; ok {
			l.byStorage[storage] = part
			continue
		}
		if !queued[text] {
			queued[text] = true
			missing = append(missing, text)
		}
	}
	read := make([]prepareTurnReadPart, len(missing))
	prepareTurnParallelFor(len(missing), func(i int) { read[i] = prepareTurnReadLexicalPart(missing[i]) })
	for i, text := range missing {
		part := &read[i].part
		part.id = l.nextID()
		part.termIDs = make([]int32, len(read[i].terms))
		for k, term := range read[i].terms {
			part.termIDs[k] = l.lexicon.id(term)
		}
		l.byText[text] = part
		l.byStorage[prepareTurnStorageOf(text)] = part
	}
}

// part is a primed text's analysis.
func (l *prepareTurnLexicalParts) part(text string) *prepareTurnLexicalPart {
	if part, ok := l.byStorage[prepareTurnStorageOf(text)]; ok {
		return part
	}
	return l.byText[text]
}

// primeRuns analyzes the linked runs that are new, whose values are primed, on
// several CPUs. Only their ids depend on the order given.
func (l *prepareTurnLexicalParts) primeRuns(runs []*prepareTurnLinkedRun) {
	missing := []*prepareTurnLinkedRun{}
	parts := []*prepareTurnLexicalPart{}
	for _, run := range runs {
		if l.byRun[run] == nil {
			part := &prepareTurnLexicalPart{id: l.nextID()}
			l.byRun[run] = part
			missing, parts = append(missing, run), append(parts, part)
		}
	}
	// Terms are marked, by id, with the run they were last seen in.
	marks := sync.Pool{New: func() any {
		seenIn := make([]int32, len(l.lexicon.terms))
		return &seenIn
	}}
	prepareTurnParallelFor(len(missing), func(i int) {
		seenIn := marks.Get().(*[]int32)
		defer marks.Put(seenIn)
		values, size := make([]*prepareTurnLexicalPart, len(missing[i].parts)), 0
		for k, value := range missing[i].parts {
			values[k] = l.part(value.Value)
			size += len(values[k].needle)
		}
		var needle strings.Builder
		needle.Grow(size)
		for _, one := range values {
			needle.WriteString(one.needle)
			for _, id := range one.termIDs {
				if (*seenIn)[id] != int32(i+1) {
					(*seenIn)[id] = int32(i + 1)
					parts[i].termIDs = append(parts[i].termIDs, id)
				}
			}
		}
		parts[i].needle = needle.String()
	})
}

// reading is the analysis of values joined by "\n"; their parts and run are
// primed, so it only reads and may run concurrently.
func (l *prepareTurnLexicalParts) reading(values prepareTurnReadingValues) prepareTurnPriorityLexicalText {
	parts := make([]*prepareTurnLexicalPart, 0, len(values.own)+1)
	for i := 0; i <= len(values.own); i++ {
		if i == values.at && values.linked != nil {
			parts = append(parts, l.byRun[values.linked])
		}
		if i < len(values.own) {
			parts = append(parts, l.part(values.own[i]))
		}
	}
	if prepareTurnOddEdges(parts) {
		return prepareTurnPriorityAnalyzeText(values.text())
	}
	return prepareTurnPriorityLexicalText{parts: parts, lexicon: &l.lexicon}
}

// prepareTurnOddEdges reports whether trimming the joined text removes
// something the parts' needles keep.
func prepareTurnOddEdges(parts []*prepareTurnLexicalPart) bool {
	for _, part := range parts {
		if part.oddLead {
			return true
		}
		if !part.blank {
			break
		}
	}
	for i := len(parts) - 1; i >= 0; i-- {
		if parts[i].oddTrail {
			return true
		}
		if !parts[i].blank {
			break
		}
	}
	return false
}

// prepareTurnJoinedLexicalText is a reading's meaning and the values it joins.
type prepareTurnJoinedLexicalText struct {
	joined string
	values prepareTurnReadingValues
}

// primeJoinedLexicalTexts analyzes the readings' meanings; one that is already
// analyzed, or repeats an earlier item, keeps its first analysis.
func (p *prepareTurnRequestPreparation) primeJoinedLexicalTexts(items []prepareTurnJoinedLexicalText) {
	if p == nil {
		return
	}
	pending := make([]prepareTurnJoinedLexicalText, 0, len(items))
	queued := map[string]bool{}
	for _, item := range items {
		if _, ok := p.lexicalTexts[item.joined]; !ok && !queued[item.joined] {
			queued[item.joined] = true
			pending = append(pending, item)
		}
	}
	if len(pending) == 0 {
		return
	}
	started := time.Now()
	if p.lexParts == nil {
		p.lexParts = newPrepareTurnLexicalParts()
	}
	runs := []*prepareTurnLinkedRun{}
	for _, item := range pending {
		if run := item.values.linked; run != nil && p.lexParts.byRun[run] == nil && (len(runs) == 0 || runs[len(runs)-1] != run) {
			runs = append(runs, run)
		}
	}
	p.lexParts.prime(p.lexParts.unknown(len(pending), func(i int) iter.Seq[string] { return slices.Values(pending[i].values.own) }))
	p.lexParts.prime(p.lexParts.unknown(len(runs), func(i int) iter.Seq[string] {
		return func(yield func(string) bool) {
			for _, part := range runs[i].parts {
				if !yield(part.Value) {
					return
				}
			}
		}
	}))
	p.lexParts.primeRuns(runs)
	analyzed := make([]prepareTurnPriorityLexicalText, len(pending))
	prepareTurnParallelFor(len(pending), func(i int) { analyzed[i] = p.lexParts.reading(pending[i].values) })
	for i, item := range pending {
		p.lexicalTexts[item.joined] = analyzed[i]
	}
	// One tokenize call per analyzed meaning, as when each was primed alone.
	p.measurement().record("assembly.tokenize", len(pending), time.Since(started))
}

func prepareTurnStorageOf(text string) prepareTurnTextStorage {
	if text == "" {
		return prepareTurnTextStorage{}
	}
	return prepareTurnTextStorage{unsafe.StringData(text), len(text)}
}

// prepareTurnSparseMemo remembers a value for each id asked about, where most
// ids have the value none: those take one byte.
type prepareTurnSparseMemo[T any] struct {
	none   T
	state  []prepareTurnMemoState // by id
	values map[int32]T
}

type prepareTurnMemoState uint8

const (
	prepareTurnMemoUnknown prepareTurnMemoState = iota
	prepareTurnMemoNone
	prepareTurnMemoValue
)

func (m *prepareTurnSparseMemo[T]) get(id int32) (value T, known bool) {
	if int(id) >= len(m.state) {
		return m.none, false
	}
	switch m.state[id] {
	case prepareTurnMemoNone:
		return m.none, true
	case prepareTurnMemoValue:
		return m.values[id], true
	}
	return m.none, false
}

// set remembers value for id; some is false when it is none.
func (m *prepareTurnSparseMemo[T]) set(id int32, value T, some bool) {
	if grow := int(id) + 1 - len(m.state); grow > 0 {
		m.state = append(m.state, make([]prepareTurnMemoState, grow)...)
	}
	if !some {
		m.state[id] = prepareTurnMemoNone
		return
	}
	m.state[id] = prepareTurnMemoValue
	if m.values == nil {
		m.values = map[int32]T{}
	}
	m.values[id] = value
}
