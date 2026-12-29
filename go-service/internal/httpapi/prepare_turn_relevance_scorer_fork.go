package httpapi

import (
	"bytes"
	"strings"
)

// Byte length of the screening prefix for long needles; byte search keeps a
// prefix that splits a rune safe.
const prepareTurnNeedlePrefixBytes = 32

// prepareTurnPriorityRelevanceScorer returns a function that tells how well a
// text fits the best fitting of the queries, from 0 to 1. The function keeps
// what it learned about the texts' shared parts and serves one goroutine.
func prepareTurnPriorityRelevanceScorer(queries []string, fallbackQuery string, textReaders ...func(string) prepareTurnPriorityLexicalText) func(string) float64 {
	scorer := &prepareTurnRelevanceScorer{readText: prepareTurnPriorityAnalyzeText}
	if len(textReaders) > 0 {
		scorer.readText = textReaders[0]
	}
	if len(queries) == 0 {
		queries = []string{fallbackQuery}
	}
	scorer.queries = make([]prepareTurnRelevanceQuery, len(queries))
	for i, query := range queries {
		scorer.queries[i] = newPrepareTurnRelevanceQuery(query)
	}
	return scorer.score
}

type prepareTurnRelevanceScorer struct {
	readText func(string) prepareTurnPriorityLexicalText
	queries  []prepareTurnRelevanceQuery
	// Reused by needleIn.
	carryBuf, probe []byte
}

type prepareTurnRelevanceQuery struct {
	terms  prepareTurnQueryTerms // the distinctive ones, or all if none is
	all    prepareTurnQueryTerms
	needle prepareTurnQueryNeedle
}

func newPrepareTurnRelevanceQuery(query string) prepareTurnRelevanceQuery {
	all := prepareTurnRecallTerms(query)
	terms := prepareTurnDistinctiveRecallTerms(query)
	if len(terms) == 0 {
		terms = all
	}
	needle := normalizePrepareTurnEntityNeedle(query)
	out := prepareTurnRelevanceQuery{
		terms: newPrepareTurnQueryTerms(terms), all: newPrepareTurnQueryTerms(all), needle: newPrepareTurnQueryNeedle(needle),
	}
	if len(needle) > prepareTurnNeedlePrefixBytes {
		prefix := newPrepareTurnQueryNeedle(needle[:prepareTurnNeedlePrefixBytes])
		out.needle.prefix = &prefix
	}
	return out
}

func (s *prepareTurnRelevanceScorer) score(text string) float64 {
	analyzed := s.readText(text)
	best := 0.0
	for i := range s.queries {
		best = max(best, s.scoreQuery(analyzed, &s.queries[i]))
		if best == 1 {
			break // No query scores above 1.
		}
	}
	return best
}

// scoreQuery is the share of the query's terms in the text, where four count
// as all of them. A text that holds the whole query scores 1.
func (s *prepareTurnRelevanceScorer) scoreQuery(analyzed prepareTurnPriorityLexicalText, query *prepareTurnRelevanceQuery) float64 {
	if query.terms.count == 0 {
		return .5
	}
	matched, of := query.terms.overlap(analyzed, true), min(query.terms.count, 4)
	if matched == 0 {
		if inflected := query.all.overlap(analyzed, false); inflected > 0 {
			matched, of = inflected, min(query.all.count, 4)
		}
	}
	if matched >= of || s.needleIn(analyzed, &query.needle) {
		return 1
	}
	return float64(matched) / float64(of)
}

// prepareTurnQueryTerms finds a query's terms in texts. Distinct terms are
// numbered; the overlap counts distinct numbers.
type prepareTurnQueryTerms struct {
	ids    map[string]int
	longer map[string][]int // terms that are the key and one more letter
	count  int
	seen   []uint32 // by number: the last overlap that counted the term
	round  uint32
	// Lookups of a request's term or part are remembered by its id.
	hits  *prepareTurnSparseMemo[prepareTurnTermHit]
	parts *prepareTurnSparseMemo[prepareTurnPartHits]
}

// prepareTurnTermHit is the query terms a term of a text matches: the same
// one, the one without its last letter, and those with one letter more.
type prepareTurnTermHit struct {
	exact, shorter int // -1 for none
	longer         []int
}

// prepareTurnPartHits is what a reading part hits: the query terms it matches
// at all, and those it matches by inflection alone. Most parts match none.
type prepareTurnPartHits struct {
	matched, inflected []int
}

func newPrepareTurnQueryTerms(terms []string) prepareTurnQueryTerms {
	out := prepareTurnQueryTerms{
		ids: map[string]int{}, longer: map[string][]int{}, count: len(terms),
		hits:  &prepareTurnSparseMemo[prepareTurnTermHit]{none: prepareTurnTermHit{exact: -1, shorter: -1}},
		parts: &prepareTurnSparseMemo[prepareTurnPartHits]{},
	}
	for _, term := range terms {
		id, ok := out.ids[term]
		if !ok {
			id = len(out.ids)
			out.ids[term] = id
		}
		run := []rune(term)
		if len(run) >= 3 && prepareTurnContainsNonASCII(run[:len(run)-1]) {
			prefix := string(run[:len(run)-1])
			out.longer[prefix] = append(out.longer[prefix], id)
		}
	}
	out.seen = make([]uint32, len(out.ids))
	return out
}

// overlap counts the query terms the text has, or with exactAllowed false,
// those it has in an inflected form.
func (q *prepareTurnQueryTerms) overlap(analyzed prepareTurnPriorityLexicalText, exactAllowed bool) int {
	q.round++
	n := 0
	mark := func(id int) {
		if id >= 0 && q.seen[id] != q.round {
			q.seen[id] = q.round
			n++
		}
	}
	for _, part := range analyzed.parts {
		hits := q.ofPart(part, analyzed.lexicon)
		ids := hits.inflected
		if exactAllowed {
			ids = hits.matched
		}
		for _, id := range ids {
			mark(id)
		}
	}
	for _, term := range analyzed.terms {
		hit := q.lookup(term)
		if exactAllowed {
			mark(hit.exact)
		}
		mark(hit.shorter)
		for _, id := range hit.longer {
			mark(id)
		}
	}
	return n
}

func (q *prepareTurnQueryTerms) lookup(term prepareTurnPriorityLexicalTerm) prepareTurnTermHit {
	hit := prepareTurnTermHit{exact: -1, shorter: -1}
	if id, ok := q.ids[term.value]; ok {
		hit.exact = id
	}
	if term.nonASCII {
		if term.shorter != "" {
			if id, ok := q.ids[term.shorter]; ok {
				hit.shorter = id
			}
		}
		hit.longer = q.longer[term.value]
	}
	return hit
}

func (q *prepareTurnQueryTerms) ofPart(part *prepareTurnLexicalPart, lexicon *prepareTurnLexicon) prepareTurnPartHits {
	hits, known := q.parts.get(part.id)
	if known {
		return hits
	}
	for _, id := range part.termIDs {
		hit, known := q.hits.get(id)
		if !known {
			hit = q.lookup(lexicon.terms[id])
			q.hits.set(id, hit, hit.exact >= 0 || hit.shorter >= 0 || len(hit.longer) > 0)
		}
		if hit.exact >= 0 {
			hits.matched = append(hits.matched, hit.exact)
		}
		if hit.shorter >= 0 {
			hits.inflected = append(hits.inflected, hit.shorter)
		}
		hits.inflected = append(hits.inflected, hit.longer...)
	}
	hits.matched = append(hits.matched, hits.inflected...)
	q.parts.set(part.id, hits, len(hits.matched) > 0)
	return hits
}

// prepareTurnQueryNeedle is the whole query as one string to look for. What a
// shared part, or two of them in a row, hold is remembered by their ids.
type prepareTurnQueryNeedle struct {
	text    string
	bytes   []byte
	inPart  map[int32]bool
	inPairs map[[2]int32]bool
	// prefix screens a long needle: it can only occur where its first
	// bytes do, and that short check finds more parts it knows.
	prefix *prepareTurnQueryNeedle
}

func newPrepareTurnQueryNeedle(text string) prepareTurnQueryNeedle {
	return prepareTurnQueryNeedle{text: text, bytes: []byte(text), inPart: map[int32]bool{}, inPairs: map[[2]int32]bool{}}
}

// needleIn equals strings.Contains(concatenated parts, needle): each match
// lies inside one part or spans a boundary, where it starts within the last
// len-1 bytes before that boundary. Byte search makes rune splits safe.
// The bytes before a boundary are the tail of the previous part when that
// part is at least len-1 bytes long; the boundary result then depends only
// on the two parts, so it is remembered per pair of shared parts.
func (s *prepareTurnRelevanceScorer) needleIn(analyzed prepareTurnPriorityLexicalText, needle *prepareTurnQueryNeedle) bool {
	if analyzed.parts == nil {
		return strings.Contains(analyzed.needle, needle.text)
	}
	if needle.text == "" {
		return true
	}
	if needle.prefix != nil && !s.needleIn(analyzed, needle.prefix) {
		return false
	}
	keep := len(needle.text) - 1
	// The last keep bytes of the text so far are in carryTail when they are
	// one part's own tail (prevID is that part's id), otherwise in carryBuf
	// (prevID is -1).
	carryTail, inBuf, prevID := "", false, int32(-1)
	s.carryBuf = s.carryBuf[:0]
	for _, part := range analyzed.parts {
		text := part.needle
		if keep > 0 && (len(carryTail) > 0 || (inBuf && len(s.carryBuf) > 0)) {
			pair := [2]int32{prevID, part.id}
			hit, known := false, false
			if prevID >= 0 {
				hit, known = needle.inPairs[pair]
			}
			if !known {
				if inBuf {
					s.probe = append(s.probe[:0], s.carryBuf...)
				} else {
					s.probe = append(s.probe[:0], carryTail...)
				}
				s.probe = append(s.probe, text[:min(len(text), keep)]...)
				hit = bytes.Contains(s.probe, needle.bytes)
				if prevID >= 0 {
					needle.inPairs[pair] = hit
				}
			}
			if hit {
				return true
			}
		}
		hit, known := needle.inPart[part.id]
		if !known {
			hit = strings.Contains(text, needle.text)
			needle.inPart[part.id] = hit
		}
		if hit {
			return true
		}
		if keep == 0 {
			continue
		}
		if len(text) >= keep {
			carryTail, inBuf, prevID = text[len(text)-keep:], false, part.id
			continue
		}
		if !inBuf {
			s.carryBuf = append(s.carryBuf[:0], carryTail...)
			carryTail, inBuf = "", true
		}
		s.carryBuf = append(s.carryBuf, text...)
		if len(s.carryBuf) > keep {
			s.carryBuf = append(s.carryBuf[:0], s.carryBuf[len(s.carryBuf)-keep:]...)
		}
		prevID = -1
	}
	return false
}
