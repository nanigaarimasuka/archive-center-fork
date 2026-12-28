package httpapi

import (
	"slices"
	"sort"
	"strings"
	"sync"
)

// renderedText is RenderedText, rendering a lazy one.
func (c *prepareTurnPriorityMemoryCandidate) renderedText() string {
	if c.renderedLazy {
		return c.renderedPrefix + c.Minimum.text()
	}
	return c.RenderedText
}

// prepareTurnLazyRenderedText is a plan item's rendered text, rendered when
// the item is encoded; normal responses drop the field.
type prepareTurnLazyRenderedText struct {
	prefix string
	form   *prepareTurnMemoryForm
}

func prepareTurnPriorityLexicalTermOf(term string) prepareTurnPriorityLexicalTerm {
	run := []rune(term)
	v := prepareTurnPriorityLexicalTerm{value: term, nonASCII: len(run) >= 2 && prepareTurnContainsNonASCII(run)}
	if len(run) >= 3 && prepareTurnContainsNonASCII(run[:len(run)-1]) {
		v.shorter = string(run[:len(run)-1])
	}
	return v
}

// prepareTurnPrioritySurfaceMatcher is prepareTurnPrioritySurfaceMatches
// for one query, normalizing and tokenizing the query once. It may be
// called from several goroutines.
func prepareTurnPrioritySurfaceMatcher(query string) func(surface string) bool {
	query = strings.TrimSpace(query)
	var queryNeedle string
	var queryTerms prepareTurnInflectedTerms
	var prepare sync.Once
	return func(surface string) bool {
		surface = strings.TrimSpace(surface)
		if query == "" || surface == "" {
			return false
		}
		prepare.Do(func() {
			queryNeedle, queryTerms = normalizePrepareTurnEntityNeedle(query), newPrepareTurnInflectedTerms(prepareTurnRecallTerms(query))
		})
		surfaceNeedle := normalizePrepareTurnEntityNeedle(surface)
		if strings.Contains(queryNeedle, surfaceNeedle) || strings.Contains(surfaceNeedle, queryNeedle) {
			return true
		}
		terms := prepareTurnDistinctiveRecallTerms(surface)
		if len(terms) == 0 {
			terms = prepareTurnRecallTerms(surface)
		}
		return slices.ContainsFunc(terms, queryTerms.match)
	}
}

// prepareTurnInflectedTerms answers whether a term equals one of a set, or
// matches one by prepareTurnPriorityInflectedNonASCIIMatch, without comparing
// it with each.
type prepareTurnInflectedTerms struct {
	terms map[string]bool
	// inflected are the non-ASCII terms that can match a longer term, stems
	// those terms without their last letter, which a shorter term can match.
	inflected, stems map[string]bool
}

func newPrepareTurnInflectedTerms(terms []string) prepareTurnInflectedTerms {
	out := prepareTurnInflectedTerms{map[string]bool{}, map[string]bool{}, map[string]bool{}}
	for _, term := range terms {
		out.terms[term] = true
		if run := []rune(strings.TrimSpace(term)); len(run) >= 2 && prepareTurnContainsNonASCII(run) {
			out.inflected[string(run)] = true
			out.stems[string(run[:len(run)-1])] = true
		}
	}
	return out
}

func (t prepareTurnInflectedTerms) match(term string) bool {
	if t.terms[term] {
		return true
	}
	run := []rune(strings.TrimSpace(term))
	if len(run) < 2 || !prepareTurnContainsNonASCII(run) {
		return false
	}
	return t.stems[string(run)] || t.inflected[string(run[:len(run)-1])]
}

// prepareTurnPrimeSurfaceMatches matches concurrently, into matches, the
// surfaces that the structured bias of these seeds asks for.
func prepareTurnPrimeSurfaceMatches(seeds []prepareTurnPriorityFactSeed, matches map[string]bool, match func(string) bool) {
	surfaces := []string{}
	add := func(surface string) {
		if _, ok := matches[surface]; !ok {
			matches[surface] = false
			surfaces = append(surfaces, surface)
		}
	}
	for i := range seeds {
		fact := &seeds[i].Fact
		add(strings.TrimSpace(extractionFirstNonEmpty(fact.SpeakerSurface, fact.EntitySurface)))
		add(fact.LocationSurface)
		add(fact.StorylineSurface)
	}
	matched := make([]bool, len(surfaces))
	prepareTurnParallelFor(len(surfaces), func(i int) { matched[i] = match(surfaces[i]) })
	for i, surface := range surfaces {
		matches[surface] = matched[i]
	}
}

// prepareTurnEntityAliasIndex answers prepareTurnPriorityEntityKey and
// prepareTurnPriorityCanonicalEntityIdentity for one alias map without
// normalizing every alias again for each fact.
type prepareTurnEntityAliasIndex struct {
	canonicals map[string]string
}

func newPrepareTurnEntityAliasIndex(aliases map[string]any) prepareTurnEntityAliasIndex {
	names := make([]string, 0, len(aliases))
	for alias := range aliases {
		names = append(names, alias)
	}
	sort.Strings(names)
	canonicals := make(map[string]string, len(aliases))
	for _, alias := range names {
		key := comparableEntityKey(alias)
		if canonicals[key] == "" {
			canonicals[key] = strings.TrimSpace(extractionStringFromAny(aliases[alias]))
		}
	}
	return prepareTurnEntityAliasIndex{canonicals}
}

func (x prepareTurnEntityAliasIndex) entityKey(surface string) string {
	key := comparableEntityKey(surface)
	if key != "" {
		if canonical := x.canonicals[key]; canonical != "" {
			return comparableEntityKey(canonical)
		}
	}
	return key
}

func (x prepareTurnEntityAliasIndex) canonicalIdentity(fact prepareTurnPriorityMemoryFact) (string, bool) {
	surface := strings.TrimSpace(fact.EntitySurface)
	if surface == "" {
		return fact.FamilyKey, false
	}
	canonical := x.canonicals[comparableEntityKey(surface)]
	if canonical == "" {
		return fact.FamilyKey, false
	}
	return prepareTurnPriorityCanonicalEntityIdentity(fact, map[string]any{surface: canonical})
}
