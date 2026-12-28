package httpapi

import (
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

// prepareTurnSupportQuery is the query side of prepareTurnSupportRecallEligible:
// its phrase pairs and its distinctive terms without the anchors. Both are
// read only once built.
type prepareTurnSupportQuery struct {
	pairs map[string]bool
	terms []string
}

type prepareTurnSupportQueryKey struct {
	query, anchors string
}

// One request checks many texts against the same few queries; the most
// recently prepared queries are kept, bounded in number.
var prepareTurnSupportQueries = struct {
	sync.Mutex
	entries map[prepareTurnSupportQueryKey]*prepareTurnSupportQuery
	order   []prepareTurnSupportQueryKey
	// The queries analyzed last. Rules and ledger lanes bring their own anchors
	// for the same two or three queries, and only the terms depend on them.
	analyzed []*prepareTurnAnalyzedSupportQuery
}{entries: map[prepareTurnSupportQueryKey]*prepareTurnSupportQuery{}}

const (
	prepareTurnSupportQueryCacheSize  = 32
	prepareTurnAnalyzedQueryCacheSize = 8
)

type prepareTurnAnalyzedSupportQuery struct {
	query       string
	pairs       map[string]bool
	distinctive *prepareTurnDistinctiveQuery
}

func prepareTurnSupportQueryFor(query string, anchors []string) *prepareTurnSupportQuery {
	key := prepareTurnSupportQueryKey{query: query}
	if len(anchors) > 0 {
		// Length-prefixed, so different anchor lists never share a key.
		var b strings.Builder
		for _, anchor := range anchors {
			b.WriteString(strconv.Itoa(len(anchor)))
			b.WriteByte(':')
			b.WriteString(anchor)
		}
		key.anchors = b.String()
	}
	cache := &prepareTurnSupportQueries
	cache.Lock()
	prepared := cache.entries[key]
	var analyzed *prepareTurnAnalyzedSupportQuery
	for _, known := range cache.analyzed {
		if known.query == query {
			analyzed = known
		}
	}
	cache.Unlock()
	if prepared != nil {
		return prepared
	}
	isNew := analyzed == nil
	if isNew {
		analyzed = &prepareTurnAnalyzedSupportQuery{query: query, pairs: prepareTurnRecallPhrasePairs(query), distinctive: newPrepareTurnDistinctiveQuery(query)}
	}
	prepared = &prepareTurnSupportQuery{pairs: analyzed.pairs, terms: analyzed.distinctive.terms(anchors...)}
	cache.Lock()
	defer cache.Unlock()
	if isNew {
		if len(cache.analyzed) >= prepareTurnAnalyzedQueryCacheSize {
			cache.analyzed = slices.Clone(cache.analyzed[1:])
		}
		cache.analyzed = append(cache.analyzed, analyzed)
	}
	if existing := cache.entries[key]; existing != nil {
		return existing
	}
	if len(cache.order) >= prepareTurnSupportQueryCacheSize {
		delete(cache.entries, cache.order[0])
		cache.order = cache.order[1:]
	}
	cache.entries[key] = prepared
	cache.order = append(cache.order, key)
	return prepared
}

// prepareTurnDistinctiveQuery is the anchor-independent part of
// prepareTurnDistinctiveRecallTerms for one text, so the terms for many
// anchor lists come from one analysis. Anchors only exclude terms and forms:
// a term passes the frequency rules whatever the anchors, and each term
// value is excluded or not wherever it occurs.
type prepareTurnDistinctiveQuery struct {
	candidates []string // first occurrences passing the frequency rules
	forms      []string // the candidates' distinct term forms
	fallback   []string // prepareTurnRecallTerms(text)
	// formsOf lists each candidate's forms by their index in forms; the index
	// maps give a term's place in candidates and in forms.
	formsOf                   [][]int
	candidateIndex, formIndex map[string]int
}

func newPrepareTurnDistinctiveQuery(text string) *prepareTurnDistinctiveQuery {
	all := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !(r == '_' || r == '-' || unicode.IsLetter(r) || unicode.IsNumber(r))
	})
	counts := map[string]int{}
	lengths := []int{}
	for _, term := range all {
		term = strings.TrimSpace(term)
		if term != "" {
			counts[term]++
			lengths = append(lengths, len([]rune(term)))
		}
	}
	sort.Ints(lengths)
	medianLength := 0
	minimumLength := 0
	if len(lengths) > 0 {
		medianLength = lengths[len(lengths)/2]
		minimumLength = lengths[0]
	}
	query := &prepareTurnDistinctiveQuery{fallback: prepareTurnRecallTerms(text), candidateIndex: map[string]int{}, formIndex: map[string]int{}}
	for _, term := range all {
		term = strings.TrimSpace(term)
		termLength := len([]rune(term))
		lowInformationRepeat := counts[term] > 1 && termLength < medianLength
		shortestTier := len(lengths) > 1 && termLength == minimumLength
		if _, seen := query.candidateIndex[term]; term == "" || seen || lowInformationRepeat || shortestTier {
			continue
		}
		query.candidateIndex[term] = len(query.candidates)
		query.candidates = append(query.candidates, term)
		formsOf := []int{}
		for _, form := range prepareTurnRecallTermForms(term) {
			id, ok := query.formIndex[form]
			if !ok {
				id = len(query.forms)
				query.formIndex[form] = id
				query.forms = append(query.forms, form)
			}
			formsOf = append(formsOf, id)
		}
		query.formsOf = append(query.formsOf, formsOf)
	}
	return query
}

// terms is prepareTurnDistinctiveRecallTerms(text, anchors...).
func (query *prepareTurnDistinctiveQuery) terms(anchors ...string) []string {
	excluded := map[string]bool{}
	for _, anchor := range anchors {
		for _, term := range prepareTurnRecallTerms(anchor) {
			excluded[term] = true
		}
	}
	// Few anchor terms occur in the query, so the exclusions are marked by
	// index and no term of the query is looked up.
	dropped, taken := make([]bool, len(query.candidates)), make([]bool, len(query.forms))
	left := len(query.candidates)
	for term := range excluded {
		if i, ok := query.candidateIndex[term]; ok {
			dropped[i] = true
			left--
		}
		if i, ok := query.formIndex[term]; ok {
			taken[i] = true
		}
	}
	if left > 0 {
		forms := make([]string, 0, len(query.forms))
		for i, formsOf := range query.formsOf {
			if dropped[i] {
				continue
			}
			for _, id := range formsOf {
				if !taken[id] {
					taken[id] = true
					forms = append(forms, query.forms[id])
				}
			}
		}
		return forms
	}
	out := []string{}
	for _, term := range query.fallback {
		if !excluded[term] {
			out = append(out, term)
		}
	}
	return out
}

func prepareTurnRecallTermBreak(r rune) bool {
	return !(r == '_' || r == '-' || unicode.IsLetter(r) || unicode.IsNumber(r))
}

// prepareTurnSameFloat32s reports whether two vectors hold the same values bit
// for bit.
func prepareTurnSameFloat32s(a, b []float32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if math.Float32bits(a[i]) != math.Float32bits(b[i]) {
			return false
		}
	}
	return true
}

// prepareTurnSupportText is the other side: one text checked against one or
// more queries. It is analyzed once, when the first check needs it.
type prepareTurnSupportText struct {
	text        string
	analyzed    bool
	distinctive []string
	pairs       map[string]bool
	terms       map[string]bool // set when no phrase pair matched
}

func newPrepareTurnSupportText(text string) *prepareTurnSupportText {
	return &prepareTurnSupportText{text: strings.TrimSpace(text)}
}

// eligible reports whether the text shares a phrase with the query or enough
// of its distinctive terms.
func (t *prepareTurnSupportText) eligible(query string, anchors ...string) bool {
	query = strings.TrimSpace(query)
	if query == "" || t.text == "" {
		return query == "" && t.text != ""
	}
	if !t.analyzed {
		t.analyzed = true
		t.distinctive = prepareTurnDistinctiveRecallTerms(t.text)
		t.pairs = prepareTurnRecallPhrasePairsWith(t.text, t.distinctive)
	}
	prepared := prepareTurnSupportQueryFor(query, anchors)
	for pair := range t.pairs {
		if prepared.pairs[pair] {
			return true
		}
	}
	if t.terms == nil {
		t.terms = map[string]bool{}
		for _, term := range prepareTurnRecallTerms(t.text) {
			t.terms[term] = true
		}
	}
	overlap := 0
	for _, term := range prepared.terms {
		if t.terms[term] {
			overlap++
		}
	}
	return overlap >= prepareTurnRecallRequiredOverlapWith(prepared.terms, t.distinctive)
}

// memoryPerspectiveScopesContain reports whether a scope of the turns start to
// end covers the excerpt. Evidence usually spans a turn or two while a long
// session has a scope for most of its turns, so the shorter list is walked.
func memoryPerspectiveScopesContain(scopes map[int]memoryPerspectiveEvidenceScope, start, end int, excerpt string) bool {
	if end-start < len(scopes) {
		for turn := start; turn <= end; turn++ {
			if memoryAdmissionPerspectiveEvidenceContains(scopes[turn], excerpt) {
				return true
			}
		}
		return false
	}
	for turn, scope := range scopes {
		if turn >= start && turn <= end && memoryAdmissionPerspectiveEvidenceContains(scope, excerpt) {
			return true
		}
	}
	return false
}
