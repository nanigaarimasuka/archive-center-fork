package httpapi

import (
	"cmp"
	"encoding/csv"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Supply exact stored identities for explicitly mentioned subjects, without
// binding nearby property words to a person. Meaning belongs to the Critic.
// This is latest observed public support, not canonical current-state truth.
func buildCompleteTurnCriticIdentityIndex(latest map[string]map[string]any, referenceTurns map[string]map[int]bool, covered map[string]bool, currentQuery, query string, ledger map[string]any, budget int) (map[string]any, map[string]any) {
	x := &criticIdentityIndex{refs: criticIndexReferences(latest), keyOnly: map[string]bool{}}
	identities := x.mentioned(covered, currentQuery, query)
	trace := map[string]any{"candidate_rows": len(identities), "selected_rows": 0, "omitted_values": 0}
	if len(identities) == 0 {
		return nil, trace
	}
	x.measureEnvelope(ledger)
	x.traceFieldSizes(identities, trace)

	size := x.size(identities)
	trace["compact_chars"] = size
	if size > budget {
		for _, identity := range identities {
			// Single observations still supply the exact identity and source.
			// Keep context for keys demonstrably reused on distinct source turns.
			// This compression does not change the strict recent-source ordering.
			if len(referenceTurns[identity]) == 1 && x.text(identity, "lifecycle_key") != "" {
				x.keyOnly[identity] = true
			}
		}
	}
	trace["optional_context_chars"] = x.size(identities)
	for _, identity := range identities {
		if !x.keyOnly[identity] && x.text(identity, "lifecycle_key") != "" && x.size([]string{identity}) > budget {
			x.keyOnly[identity] = true
		}
	}
	trace["oversize_context_chars"] = x.size(identities)

	fits, omitted := 0, 0
	for fits < len(identities) && x.size(identities[:fits+1]) <= budget {
		if x.keyOnly[identities[fits]] {
			omitted++
		}
		fits++
	}
	trace["selected_rows"], trace["omitted_values"] = fits, omitted
	return x.render(identities[:fits]), trace
}

// criticIdentityIndex writes the index of identities the Critic may reuse.
type criticIdentityIndex struct {
	refs map[string]map[string]any
	// keyOnly are the identities listed without their slot and value.
	keyOnly map[string]bool
	// envelopeChars is what the index adds to the ledger besides itself.
	envelopeChars int
}

// criticIndexReferences are the references as the index labels them. Pending
// threads may identify their stored topic by title alone: that literal title
// is their label, without changing the reference cards.
func criticIndexReferences(latest map[string]map[string]any) map[string]map[string]any {
	out := make(map[string]map[string]any, len(latest))
	for identity, ref := range latest {
		if stringFromMap(ref, "subject") == "" && stringFromMap(ref, "title") != "" {
			ref = cloneMapAny(ref)
			ref["subject"] = ref["title"]
		}
		out[identity] = ref
	}
	return out
}

func (x *criticIdentityIndex) text(identity, field string) string {
	return stringFromMap(x.refs[identity], field)
}

// mentioned are the identities whose subject the query mentions: those of the
// current input first, then by the subject's and their own latest turn.
func (x *criticIdentityIndex) mentioned(covered map[string]bool, currentQuery, query string) []string {
	queryMentions, currentMentions := newSubjectMentions(query), newSubjectMentions(currentQuery)
	type mention struct {
		identity, subject string
		current           bool
		turn              int
	}
	mentions := []mention{}
	latestTurn := map[string]int{} // of each subject
	for identity, ref := range x.refs {
		subject := x.text(identity, "subject")
		if covered[identity] || !queryMentions.has(subject) {
			continue
		}
		turn := intFromAny(ref["source_turn"], 0)
		mentions = append(mentions, mention{identity, subject, currentMentions.has(subject), turn})
		latestTurn[subject] = max(latestTurn[subject], turn)
	}
	slices.SortFunc(mentions, func(a, b mention) int {
		if a.current != b.current {
			if a.current {
				return -1
			}
			return 1
		}
		return cmp.Or(
			cmp.Compare(latestTurn[b.subject], latestTurn[a.subject]), cmp.Compare(a.subject, b.subject),
			cmp.Compare(b.turn, a.turn), cmp.Compare(a.identity, b.identity),
		)
	})
	identities := make([]string, len(mentions))
	for i, mention := range mentions {
		identities[i] = mention.identity
	}
	return identities
}

func (x *criticIdentityIndex) measureEnvelope(ledger map[string]any) {
	withIndex := cloneMapAny(ledger)
	if withIndex == nil {
		withIndex = map[string]any{}
	}
	withIndex["existing_identity_index"] = nil
	x.envelopeChars = jsonChars(withIndex) - jsonChars(ledger) - jsonChars(nil)
}

func jsonChars(value any) int { return utf8.RuneCountInString(mustCompactJSON(value)) }

// traceFieldSizes notes how large plain rows would be: with all fields, without
// the memory ids, and without the fields that only have their default.
func (x *criticIdentityIndex) traceFieldSizes(identities []string, trace map[string]any) {
	anyHas := func(field string, is func(value string) bool) bool {
		return slices.ContainsFunc(identities, func(identity string) bool { return is(x.text(identity, field)) })
	}
	size := func(fields []string) int {
		rows := make([][]any, len(identities))
		for i, identity := range identities {
			for _, field := range fields {
				rows[i] = append(rows[i], x.refs[identity][field])
			}
		}
		return jsonChars(map[string]any{"fields": fields, "rows": rows}) + x.envelopeChars
	}
	fields := []string{"subject", "state_slot", "lifecycle_key", "value", "memory_id", "source_turn"}
	for _, field := range []string{"claim_scope", "perspective_owner"} {
		if anyHas(field, func(value string) bool { return value != "" }) {
			fields = append(fields, field)
		}
	}
	trace["original_chars"] = size(fields)
	fields = slices.DeleteFunc(fields, func(field string) bool { return field == "memory_id" })
	trace["without_memory_id_chars"] = size(fields)
	fields = slices.DeleteFunc(fields, func(field string) bool {
		return field == "claim_scope" && !anyHas(field, func(value string) bool { return value != "" && value != "objective" })
	})
	trace["without_defaults_chars"] = size(fields)
}

// size is what the index of these identities adds to the ledger.
func (x *criticIdentityIndex) size(identities []string) int {
	if len(identities) == 0 {
		return 0
	}
	return jsonChars(x.render(identities)) + x.envelopeChars
}

// render shares subjects, scopes and lossless key prefixes. Reused identities
// retain literal full keys and exact context; key-only rows share a prefix
// instead. CSV quoting preserves delimiters, newlines and quotes inside stored
// text.
func (x *criticIdentityIndex) render(identities []string) map[string]any {
	if len(identities) == 0 {
		return nil
	}
	groups := []any{}
	for start := 0; start < len(identities); {
		end := start + 1
		for end < len(identities) && x.sameGroup(identities[start], identities[end]) {
			end++
		}
		groups = append(groups, x.renderGroup(identities[start:end]))
		start = end
	}
	return map[string]any{"fields": []string{"key", "turn", "slot", "value"}, "groups": groups}
}

func (x *criticIdentityIndex) sameGroup(a, b string) bool {
	for _, field := range []string{"subject", "claim_scope", "perspective_owner"} {
		if x.text(a, field) != x.text(b, field) {
			return false
		}
	}
	return true
}

var criticIndexCellEscape = strings.NewReplacer("\\", "\\\\", "\r", "\\r", "\n", "\\n")

func (x *criticIdentityIndex) renderGroup(identities []string) map[string]any {
	first := identities[0]
	group := map[string]any{"subject": x.text(first, "subject")}
	if scope := x.text(first, "claim_scope"); scope != "" && scope != "objective" {
		group["claim_scope"] = scope
	}
	if owner := x.text(first, "perspective_owner"); owner != "" {
		group["perspective_owner"] = owner
	}
	prefix := x.sharedKeyPrefix(identities)
	if prefix != "" {
		group["key_prefix"] = prefix
	}
	var table strings.Builder
	writer := csv.NewWriter(&table)
	writer.Comma = '|'
	for _, identity := range identities {
		ref, key := x.refs[identity], x.text(identity, "lifecycle_key")
		row := []string{key, fmt.Sprint(ref["source_turn"])}
		if x.keyOnly[identity] {
			row[0] = strings.TrimPrefix(key, prefix)
		} else {
			// Non-string values use complete JSON text; stored strings
			// remain readable without JSON quotes.
			value, ok := ref["value"].(string)
			if !ok {
				value = mustCompactJSON(ref["value"])
			}
			row = append(row, x.text(identity, "state_slot"), value)
		}
		for i, cell := range row {
			row[i] = criticIndexCellEscape.Replace(cell)
		}
		_ = writer.Write(row)
	}
	writer.Flush()
	group["rows"] = strings.TrimSuffix(table.String(), "\n")
	return group
}

// sharedKeyPrefix is what the keys of the key-only rows start with, or nothing
// if naming it would take more space than it saves.
func (x *criticIdentityIndex) sharedKeyPrefix(identities []string) string {
	prefix, rows := "", 0
	for _, identity := range identities {
		if !x.keyOnly[identity] {
			continue
		}
		key := x.text(identity, "lifecycle_key")
		if rows == 0 {
			prefix = key
		}
		for !strings.HasPrefix(key, prefix) {
			runes := []rune(prefix)
			prefix = string(runes[:len(runes)-1])
		}
		rows++
	}
	if utf8.RuneCountInString(prefix)*rows <= jsonChars(map[string]any{"key_prefix": prefix}) {
		return ""
	}
	return prefix
}
