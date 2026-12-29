package httpapi

import (
	"slices"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// prepareTurnPrivateMemoryContext is what the characters' private memories are
// compared with. The words of the scene are split once, and what is left of
// them without a character's own names is kept for that character: a long
// session has hundreds of memories for a few characters.
type prepareTurnPrivateMemoryContext struct {
	prepareTurnRecollectionContext
	terms   []string
	byOwner map[string]*prepareTurnPrivateOwnerQuery
}

func newPrepareTurnPrivateMemoryContext(ctx prepareTurnRecollectionContext) *prepareTurnPrivateMemoryContext {
	return &prepareTurnPrivateMemoryContext{
		prepareTurnRecollectionContext: ctx,
		terms:                          prepareTurnRecallTerms(ctx.relevanceText()),
		byOwner:                        map[string]*prepareTurnPrivateOwnerQuery{},
	}
}

func (ctx *prepareTurnPrivateMemoryContext) ownerQuery(ownerTokens []string) *prepareTurnPrivateOwnerQuery {
	key := strings.Join(ownerTokens, "\x1f")
	query := ctx.byOwner[key]
	if query == nil {
		query = &prepareTurnPrivateOwnerQuery{ownerTerms: map[string]bool{}}
		for _, token := range ownerTokens {
			for _, term := range prepareTurnRecallTerms(token) {
				query.ownerTerms[term] = true
			}
		}
		query.text = query.withoutOwner(ctx.terms)
		query.distinctive = prepareTurnDistinctiveRecallTerms(query.text)
		query.inflected = prepareTurnInflectableTerms(prepareTurnRecallTerms(query.text))
		ctx.byOwner[key] = query
	}
	return query
}

// prepareTurnPrivateOwnerQuery is the scene without the names of one character.
type prepareTurnPrivateOwnerQuery struct {
	ownerTerms  map[string]bool
	text        string // a term on each line
	distinctive []string
	inflected   []string
}

func (q *prepareTurnPrivateOwnerQuery) isOwnerTerm(term string) bool {
	if q.ownerTerms[term] {
		return true
	}
	if !prepareTurnContainsNonASCII([]rune(term)) {
		return false
	}
	for ownerTerm := range q.ownerTerms {
		ownerRunes := []rune(ownerTerm)
		if len(ownerRunes) >= 2 && prepareTurnContainsNonASCII(ownerRunes) && strings.HasPrefix(term, ownerTerm) {
			return true
		}
	}
	return false
}

func (q *prepareTurnPrivateOwnerQuery) withoutOwner(terms []string) string {
	kept := []string{}
	for _, term := range terms {
		if !q.isOwnerTerm(term) {
			kept = append(kept, term)
		}
	}
	return strings.Join(kept, "\n")
}

// matches reports whether the memory shares more than the character's name
// with the scene.
func (q *prepareTurnPrivateOwnerQuery) matches(item *store.ProtagonistEntityMemory) bool {
	if q.text == "" {
		return false
	}
	memoryTerms := prepareTurnRecallTerms(q.withoutOwner(prepareTurnRecallTerms(privateMemoryText(item, "\n"))))
	return slices.ContainsFunc(q.distinctive, func(term string) bool { return slices.Contains(memoryTerms, term) }) ||
		prepareTurnInflectionOverlap(q.inflected, prepareTurnInflectableTerms(memoryTerms)) > 0
}

func privateMemoryText(item *store.ProtagonistEntityMemory, separator string) string {
	return strings.Join(nonEmptyStrings([]string{item.MemoryText, item.EvidenceExcerpt, item.TagsJSON}), separator)
}
