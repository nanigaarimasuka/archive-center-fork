package httpapi

import (
	"cmp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// selectPrepareTurnPersonaRecollections chooses the persona's memories that
// share words with the current request or the confirmed scene, best first.
func selectPrepareTurnPersonaRecollections(scene prepareTurnRecollectionContext, entries []store.PersonaMemoryEntry) []store.PersonaMemoryEntry {
	if len(entries) == 0 {
		return entries
	}
	query := scene.relevanceText()
	distinctive, inflected := prepareTurnDistinctiveRecallTerms(query), prepareTurnInflectableTerms(prepareTurnRecallTerms(query))
	type scoredEntry struct {
		entry store.PersonaMemoryEntry
		score int
	}
	eligible := []scoredEntry{}
	for _, entry := range entries {
		tags := personaMemoryEntryTags(entry)
		text := strings.Join(nonEmptyStrings([]string{entry.MemoryText, entry.EvidenceExcerpt, personaRelevanceTags(tags)}), "\n")
		score := max(
			prepareTurnDistinctiveRecallOverlapCount(distinctive, text),
			prepareTurnInflectionOverlap(inflected, prepareTurnInflectableTerms(prepareTurnRecallTerms(text))),
		)
		if score == 0 {
			continue
		}
		owner := extractionFirstNonEmpty(personaMemoryEntryTagValue(tags, "owner_entity_name"), personaMemoryEntryTagValue(tags, "owner_entity_key"))
		if owner != "" && prepareTurnAnyOwnerTokenMatches(prepareTurnOwnerTokens(owner, owner), query) {
			score += 2
		}
		eligible = append(eligible, scoredEntry{entry, score})
	}
	slices.SortStableFunc(eligible, func(a, b scoredEntry) int {
		return cmp.Or(
			cmp.Compare(b.score, a.score), cmp.Compare(b.entry.Importance10, a.entry.Importance10),
			cmp.Compare(b.entry.SourceTurn, a.entry.SourceTurn), cmp.Compare(b.entry.ID, a.entry.ID),
		)
	})
	selected := make([]store.PersonaMemoryEntry, len(eligible))
	for i, candidate := range eligible {
		selected[i] = candidate.entry
	}
	return selected
}

// personaRelevanceTags are the tags about the memory's content, without those
// that only say whose it is and how it is kept.
func personaRelevanceTags(tags []string) string {
	kept := []string{}
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		lower := strings.ToLower(tag)
		switch lower {
		case "subjective_entity_memory", "secret_guard", "protected_secret", "npc_private", "owner_private":
			continue
		}
		if !slices.ContainsFunc([]string{"owner_", "raw_owner_", "source_chat_session_id:", "target_reveal_policy:", "protected_secret_", "entity_alias_"},
			func(prefix string) bool { return strings.HasPrefix(lower, prefix) }) {
			kept = append(kept, tag)
		}
	}
	return strings.Join(kept, " ")
}

// prepareTurnInflectableTerms are the terms that can carry an ending or a
// particle: those not written in ASCII, of at least two characters.
func prepareTurnInflectableTerms(terms []string) []string {
	out := []string{}
	for _, term := range terms {
		if utf8.RuneCountInString(term) >= 2 && prepareTurnContainsNonASCII([]rune(term)) {
			out = append(out, term)
		}
	}
	return out
}

// prepareTurnInflectionOverlap counts the query's terms that a term of the text
// continues, or that continue one. A pair counts once.
func prepareTurnInflectionOverlap(query, text []string) int {
	seen := map[[2]string]bool{}
	for _, queryTerm := range query {
		for _, textTerm := range text {
			pair := [2]string{queryTerm, textTerm}
			if len(queryTerm) > len(textTerm) {
				pair = [2]string{textTerm, queryTerm}
			}
			if strings.HasPrefix(pair[1], pair[0]) && !seen[pair] {
				seen[pair] = true
				break
			}
		}
	}
	return len(seen)
}
