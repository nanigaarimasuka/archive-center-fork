package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// The critic's support is chosen by trying thousands of candidates against a
// character budget. Building and serializing the whole input for each of them
// took most of a turn save in a long session, so the length of that JSON is
// kept up to date piece by piece instead. JSON lengths add up: a list or an
// object is as long as its members plus its brackets, commas and names.

var criticReferenceLanes = [...]string{"recorded_state_claims", "recorded_pending_threads"}

// The fields of a reference card in the order of its table.
var criticReferenceCardFields = [...]string{"lifecycle_key", "subject", "state_slot", "value", "transition", "title", "status", "description", "remaining_obligations", "claim_scope", "perspective_owner", "memory_id", "source_turn"}

func jsonCharCount(value any) int {
	encoded, _ := json.Marshal(value)
	return utf8.RuneCount(encoded)
}

// jsonListChars is the length of a list or object whose members, count of
// them, take chars characters together.
func jsonListChars(count, chars int) int {
	return 2 + chars + max(count-1, 0)
}

// jsonPairChars is the length of one member of an object.
func jsonPairChars(name string, valueChars int) int {
	return jsonCharCount(name) + 1 + valueChars
}

// jsonListLength is the length of a list that grows and shrinks at its end.
type jsonListLength struct{ count, chars int }

func (l *jsonListLength) add(count, chars int) { l.count, l.chars = l.count+count, l.chars+chars }
func (l jsonListLength) total() int            { return jsonListChars(l.count, l.chars) }

// criticReferenceCard is the card delivered for one identity: its latest
// recorded wording without a title or description that only repeats.
func criticReferenceCard(latest map[string]any) map[string]any {
	card := cloneMapAny(latest)
	if stringFromMap(card, "title") == stringFromMap(card, "subject") {
		delete(card, "title")
	}
	if stringFromMap(card, "description") == stringFromMap(card, "value") {
		delete(card, "description")
	}
	return card
}

// criticSelectedMemory is one selected memory with what it adds to the input.
type criticSelectedMemory struct {
	value        map[string]any
	summaryChars int // 0 when it has no summary to deliver
	identities   [len(criticReferenceLanes)][]string
}

// criticMemorySelection holds the selected memories and the length of the
// summaries and reference cards they deliver.
type criticMemorySelection struct {
	identityOf func(map[string]any) string
	latest     map[string]map[string]any // identity -> its latest reference

	memories  []criticSelectedMemory
	positions map[string]int // memory id and turn -> index in memories

	summaries  jsonListLength
	uses       map[string]int                                 // identity -> selected memories naming it
	cardChars  map[string][len(criticReferenceCardFields)]int // per field, -1 when the card lacks it
	cards      int                                            // identities in use
	fieldCount [len(criticReferenceCardFields)]int            // cards having the field
	fieldChars [len(criticReferenceCardFields)]int            // their values together
}

func newCriticMemorySelection(identityOf func(map[string]any) string, latest map[string]map[string]any) *criticMemorySelection {
	return &criticMemorySelection{
		identityOf: identityOf, latest: latest, positions: map[string]int{},
		uses: map[string]int{}, cardChars: map[string][len(criticReferenceCardFields)]int{},
	}
}

func (s *criticMemorySelection) describe(value map[string]any) criticSelectedMemory {
	memory := criticSelectedMemory{value: value}
	for lane, name := range criticReferenceLanes {
		for _, raw := range sliceFromAny(value[name]) {
			memory.identities[lane] = append(memory.identities[lane], s.identityOf(mapFromAny(raw)))
		}
	}
	if stringFromMap(value, "summary") != "" {
		summary := cloneMapAny(value)
		for _, name := range criticReferenceLanes {
			delete(summary, name)
		}
		memory.summaryChars = jsonCharCount(summary)
	}
	return memory
}

// count adds (by 1) or removes (by -1) what a memory delivers.
func (s *criticMemorySelection) count(memory criticSelectedMemory, by int) {
	if memory.summaryChars > 0 {
		s.summaries.add(by, by*memory.summaryChars)
	}
	for _, identities := range memory.identities {
		for _, identity := range identities {
			before := s.uses[identity]
			s.uses[identity] = before + by
			if before > 0 && before+by > 0 {
				continue // the card stays, one per identity
			}
			chars, known := s.cardChars[identity]
			if !known {
				card := criticReferenceCard(s.latest[identity])
				for i, field := range criticReferenceCardFields {
					chars[i] = -1
					if value, exists := card[field]; exists {
						chars[i] = jsonCharCount(value)
					}
				}
				s.cardChars[identity] = chars
			}
			s.cards += by
			for i, n := range chars {
				if n >= 0 {
					s.fieldCount[i] += by
					s.fieldChars[i] += by * n
				}
			}
		}
	}
}

// add selects a candidate and returns how to take it back. References of a
// memory selected before join it; the memory itself replaces them.
func (s *criticMemorySelection) add(candidate completeTurnCriticAuxiliaryCandidate) (undo func()) {
	added := s.describe(candidate.Value)
	key := fmt.Sprint(candidate.Value["id"]) + "\x00" + fmt.Sprint(candidate.TurnIndex)
	i, exists := s.positions[key]
	if !exists {
		i = len(s.memories)
		s.positions[key] = i
		s.memories = append(s.memories, added)
		s.count(added, 1)
		return func() {
			s.count(added, -1)
			s.memories = s.memories[:i]
			delete(s.positions, key)
		}
	}
	previous := s.memories[i]
	if candidate.Kind != "relevant_memory" {
		added = s.merge(previous, added)
	}
	replace := func(old, new criticSelectedMemory) {
		s.count(new, 1)
		s.count(old, -1)
		s.memories[i] = new
	}
	replace(previous, added)
	return func() { replace(added, previous) }
}

func (s *criticMemorySelection) merge(existing, incoming criticSelectedMemory) criticSelectedMemory {
	merged := existing
	merged.value = cloneMapAny(existing.value)
	for lane, name := range criticReferenceLanes {
		refs := append([]any(nil), sliceFromAny(existing.value[name])...)
		identities := slices.Clone(existing.identities[lane])
		for i, raw := range sliceFromAny(incoming.value[name]) {
			if identity := incoming.identities[lane][i]; !slices.Contains(identities, identity) {
				refs, identities = append(refs, raw), append(identities, identity)
			}
		}
		if len(refs) > 0 {
			merged.value[name] = refs
		}
		merged.identities[lane] = identities
	}
	return merged
}

func (s *criticMemorySelection) values() []map[string]any {
	values := make([]map[string]any, len(s.memories))
	for i, memory := range s.memories {
		values[i] = memory.value
	}
	return values
}

// cardTableChars is the length of {"fields":[…],"rows":[[…],…]}. A card
// without one of the fields has null in that column.
func (s *criticMemorySelection) cardTableChars() int {
	fields, cells := jsonListLength{}, 0
	for i, field := range criticReferenceCardFields {
		if s.fieldCount[i] > 0 {
			fields.add(1, jsonCharCount(field))
			cells += s.fieldChars[i] + len("null")*(s.cards-s.fieldCount[i])
		}
	}
	rows := jsonListChars(s.cards, cells+s.cards*jsonListChars(fields.count, 0))
	return jsonListChars(2, jsonPairChars("fields", fields.total())+jsonPairChars("rows", rows))
}

// criticAuxiliaryLength is the length of the selected support as delivered:
// the context messages and the archive ledger, beyond an empty input.
type criticAuxiliaryLength struct {
	base           jsonListLength // members the ledger has whatever is selected
	baseCards      int            // a reference_cards member among them, replaced by the selected cards
	keepsLedger    bool           // the ledger is delivered with nothing selected
	characterNames int            // 0 for none
	ledgerItems    jsonListLength
	worldRules     jsonListLength
	context        jsonListLength
	memories       *criticMemorySelection
}

func newCriticAuxiliaryLength(ledgerBase map[string]any, memories *criticMemorySelection) *criticAuxiliaryLength {
	length := &criticAuxiliaryLength{memories: memories, keepsLedger: len(mapFromAny(ledgerBase["body_tracking"])) > 0}
	for name, value := range ledgerBase {
		chars := jsonPairChars(name, jsonCharCount(value))
		if name == "reference_cards" {
			length.baseCards = chars
			continue
		}
		length.base.add(1, chars)
	}
	return length
}

func (l *criticAuxiliaryLength) total() int {
	return l.ledgerChars() - len("null") + l.context.total() - len("[]")
}

func (l *criticAuxiliaryLength) ledgerChars() int {
	if !l.keepsLedger && l.characterNames == 0 && l.ledgerItems.count == 0 && l.worldRules.count == 0 && len(l.memories.memories) == 0 {
		return len("null")
	}
	ledger := l.base
	member := func(name string, chars int) { ledger.add(1, jsonPairChars(name, chars)) }
	if l.ledgerItems.count > 0 {
		member("items", l.ledgerItems.total())
	} else {
		member("items", len("null"))
	}
	if l.characterNames > 0 {
		member("character_names", l.characterNames)
	}
	if l.memories.summaries.count > 0 {
		member("relevant_turn_memories", l.memories.summaries.total())
	}
	if l.memories.cards > 0 {
		member("reference_cards", l.memories.cardTableChars())
	} else if l.baseCards > 0 {
		ledger.add(1, l.baseCards)
	}
	if l.worldRules.count > 0 {
		member("active_world_rules", l.worldRules.total())
	}
	return ledger.total()
}

// tokenSimilarityTo is simpleTokenSimilarity(query, …) for many texts against
// one query, whose words are counted once.
func tokenSimilarityTo(query string) func(string) float64 {
	count := func(text string) map[string]int {
		tokens := map[string]int{}
		for _, token := range strings.Fields(strings.ToLower(text)) {
			tokens[token]++
		}
		return tokens
	}
	queryTokens := count(query)
	return func(text string) float64 {
		tokens := count(text)
		if len(queryTokens) == 0 && len(tokens) == 0 {
			return 1
		}
		shared := 0
		for token, n := range tokens {
			shared += min(n, queryTokens[token])
		}
		union := len(queryTokens) + len(tokens) - shared
		if union == 0 {
			return 0
		}
		return float64(shared) / float64(union)
	}
}

// subjectMentions finds the subjects a text names. Its words are indexed by
// every form they can take, so a subject is only compared where it can start.
type subjectMentions struct {
	forms  [][]string
	starts map[string][]int
	known  map[string]bool
}

func subjectWords(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), prepareTurnRecallTermBreak)
}

func newSubjectMentions(text string) *subjectMentions {
	words := subjectWords(text)
	mentions := &subjectMentions{forms: make([][]string, len(words)), starts: map[string][]int{}, known: map[string]bool{}}
	for i, word := range words {
		mentions.forms[i] = prepareTurnRecallTermForms(word)
		for _, form := range mentions.forms[i] {
			mentions.starts[form] = append(mentions.starts[form], i)
		}
	}
	return mentions
}

func (m *subjectMentions) has(subject string) bool {
	if found, known := m.known[subject]; known {
		return found
	}
	found := false
	if parts := subjectWords(subject); len(parts) > 0 {
		for _, start := range m.starts[parts[0]] {
			if start+len(parts) > len(m.forms) {
				break
			}
			found = true
			for offset, part := range parts[1:] {
				if !slices.Contains(m.forms[start+1+offset], part) {
					found = false
					break
				}
			}
			if found {
				break
			}
		}
	}
	m.known[subject] = found
	return found
}

// criticMemorySelectionPreparation analyzes the memories on several CPUs
// before the selection reads them one by one.
func criticMemorySelectionPreparation(memories []store.Memory) *prepareTurnRequestPreparation {
	analyzed := make([]prepareTurnRecallMemory, len(memories))
	prepareTurnParallelFor(len(memories), func(i int) { analyzed[i] = prepareTurnPrepareRecallMemory(memories[i]) })
	recall := make(map[prepareTurnMemoryKey]prepareTurnRecallMemory, len(memories))
	for i, memory := range memories {
		recall[prepareTurnMemoryKeyOf(memory)] = analyzed[i]
	}
	return newPrepareTurnRequestPreparation(&prepareTurnAssemblyCommon{RecallMemories: recall})
}

// From this many source turns on, one range read replaces a query per turn.
const criticSourceTurnRangeRead = 32

// criticSourceTurnReader reads the chat logs of single turns below limitTurn.
// When many are wanted they come from one read of the range.
func (s *Server) criticSourceTurnReader(ctx context.Context, sid string, limitTurn int) (read func(turn int) ([]store.ChatLog, error), expect func(turns map[int]bool)) {
	var listed map[int][]store.ChatLog
	expect = func(turns map[int]bool) {
		if len(turns) < criticSourceTurnRangeRead || limitTurn <= 1 {
			return
		}
		rows, err := s.Store.ListChatLogs(ctx, sid, 1, limitTurn-1)
		if err != nil {
			return // each turn is read, and reports its error, by itself
		}
		listed = make(map[int][]store.ChatLog, len(turns))
		for _, row := range rows {
			if turns[row.TurnIndex] {
				listed[row.TurnIndex] = append(listed[row.TurnIndex], row)
			}
		}
	}
	read = func(turn int) ([]store.ChatLog, error) {
		if listed != nil && turn > 0 && turn < limitTurn {
			return listed[turn], nil
		}
		return s.Store.ListChatLogs(ctx, sid, turn, turn)
	}
	return read, expect
}

// requestRelevanceOfTexts is prepareTurnRequestFirstRelevant for many texts,
// analyzed on several CPUs.
func requestRelevanceOfTexts(query string, texts []string) map[string]bool {
	relevant := make(map[string]bool, len(texts))
	unique := make([]string, 0, len(texts))
	for _, text := range texts {
		if _, seen := relevant[text]; !seen {
			relevant[text] = false
			unique = append(unique, text)
		}
	}
	results := make([]bool, len(unique))
	prepareTurnParallelFor(len(unique), func(i int) {
		results[i] = prepareTurnRequestFirstRelevant(query, query, unique[i])
	})
	for i, text := range unique {
		relevant[text] = results[i]
	}
	return relevant
}

// criticNameQuery checks many names against one text, whose words are
// prepared once.
type criticNameQuery struct {
	needle      string
	termNeedles []string
	terms       map[string]bool
	stems       map[string]bool // non-ASCII terms without their last letter
}

func newCriticNameQuery(text string) *criticNameQuery {
	query := &criticNameQuery{terms: map[string]bool{}, stems: map[string]bool{}}
	if text = strings.TrimSpace(text); text == "" {
		return query
	}
	query.needle = normalizePrepareTurnEntityNeedle(text)
	for _, term := range prepareTurnRecallTerms(text) {
		query.termNeedles = append(query.termNeedles, normalizePrepareTurnEntityNeedle(term))
		query.terms[term] = true
		if stem, ok := inflectionStem(term); ok {
			query.stems[stem] = true
		}
	}
	return query
}

// inflectionStem is the form that prepareTurnPriorityInflectedNonASCIIMatch
// takes for the same word: one letter shorter, but at least two letters.
func inflectionStem(term string) (string, bool) {
	runes := []rune(term)
	if len(runes) < 3 || !prepareTurnContainsNonASCII(runes) || !prepareTurnContainsNonASCII(runes[:len(runes)-1]) {
		return "", false
	}
	return string(runes[:len(runes)-1]), true
}

// names is prepareTurnPrioritySurfaceMatches(text, surface).
func (q *criticNameQuery) names(surface string) bool {
	surface = strings.TrimSpace(surface)
	if len(q.terms) == 0 && q.needle == "" || surface == "" {
		return false
	}
	needle := normalizePrepareTurnEntityNeedle(surface)
	if strings.Contains(q.needle, needle) || strings.Contains(needle, q.needle) {
		return true
	}
	terms := prepareTurnDistinctiveRecallTerms(surface)
	if len(terms) == 0 {
		terms = prepareTurnRecallTerms(surface)
	}
	for _, term := range terms {
		if q.terms[term] || q.stems[term] {
			return true
		}
		if stem, ok := inflectionStem(term); ok && q.terms[stem] {
			return true
		}
	}
	return false
}

// hasTermWithin reports whether the name contains a word of the text.
func (q *criticNameQuery) hasTermWithin(surface string) bool {
	needle := normalizePrepareTurnEntityNeedle(surface)
	for _, term := range q.termNeedles {
		if strings.Contains(needle, term) {
			return true
		}
	}
	return false
}

// similarityTo keeps one scorer for each query.
func (p *prepareTurnRequestPreparation) similarityTo(query string) func(string) float64 {
	scorer := p.similarityScorers[query]
	if scorer == nil {
		if p.similarityScorers == nil {
			p.similarityScorers = map[string]func(string) float64{}
		}
		scorer = tokenSimilarityTo(query)
		p.similarityScorers[query] = scorer
	}
	return scorer
}

var completeTurnTaggedBlockPatterns sync.Map // tag -> *regexp.Regexp

// completeTurnTaggedBlockPattern matches <tag …>content</tag>. The few tags
// are looked for in every reply, so their patterns are kept.
func completeTurnTaggedBlockPattern(tag string) *regexp.Regexp {
	if pattern, ok := completeTurnTaggedBlockPatterns.Load(tag); ok {
		return pattern.(*regexp.Regexp)
	}
	pattern := regexp.MustCompile(`(?is)<\s*` + regexp.QuoteMeta(tag) + `\b[^>]*>(.*?)<\s*/\s*` + regexp.QuoteMeta(tag) + `\s*>`)
	completeTurnTaggedBlockPatterns.Store(tag, pattern)
	return pattern
}

// completeTurnLogsWithUserInput lists the turns that have this user input, all
// that a repeated turn can be found in. The replies, most of a long session's
// text, are read only for those.
func (s *Server) completeTurnLogsWithUserInput(ctx context.Context, sid, userText string) ([]store.ChatLog, error) {
	inputs, err := s.Store.ListChatLogs(store.WithoutAssistantReplies(ctx), sid, 0, 0)
	if err != nil {
		return nil, err
	}
	wanted := completeTurnComparableContentForRole("user", userText)
	found := []store.ChatLog{}
	seen := map[int]bool{}
	for _, input := range inputs {
		if input.ChatSessionID != sid || input.TurnIndex <= 0 || seen[input.TurnIndex] ||
			!strings.EqualFold(strings.TrimSpace(input.Role), "user") ||
			completeTurnComparableContentForRole("user", input.Content) != wanted {
			continue
		}
		seen[input.TurnIndex] = true
		turn, err := s.Store.ListChatLogs(ctx, sid, input.TurnIndex, input.TurnIndex)
		if err != nil {
			return nil, err
		}
		found = append(found, turn...)
	}
	return found, nil
}
