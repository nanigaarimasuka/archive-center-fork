package httpapi

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// prepareTurnCurrentStatePlan is what attaching current states needs from the
// states alone: the public current views with their subject keys and names,
// and the parts each attaches (built when first attached). It depends only on
// the values, the entity aliases and the clock, so a request that attaches
// the same states to many seed sets builds it once.
type prepareTurnCurrentStatePlan struct {
	aliases map[string]any
	clock   map[string]any
	states  []prepareTurnPlannedState
	// A request attaches the plan to the first candidates and again to each
	// supplemental search's, which are mostly the same facts. What attaching
	// derives from a fact's own text and entity surface is kept here for
	// the plan's request, so each search does not derive it again.
	// attachMu is held while the plan is attached to one set of candidates.
	attachMu   sync.Mutex
	sources    map[string]*prepareTurnStateSource
	entityKeys map[string]string
	// runs shares the parts of facts attached to the same states.
	runs prepareTurnLinkedRuns
}

// prepareTurnStateSource is a fact source text's recall terms and its
// lowercased words joined by single spaces, padded with one on each side.
type prepareTurnStateSource struct {
	terms  []string
	phrase string
}

type prepareTurnPlannedState struct {
	view          narrativeCurrentStateView
	subjectKey    string
	subjectWords  []string
	subjectPhrase string
	subjectKeys   prepareTurnSubjectKeys
	sourceFields  []string
	parts         []*prepareTurnMemoryPart
	partsBuilt    bool
	// referenceParts are parts with ReferenceOnly set, built on first use.
	referenceParts []*prepareTurnMemoryPart
}

func newPrepareTurnCurrentStatePlan(values []store.StatusCurrentValue, aliases, clock map[string]any) *prepareTurnCurrentStatePlan {
	plan := &prepareTurnCurrentStatePlan{aliases: aliases, clock: clock}
	for _, view := range narrativeCurrentStateViews(values) {
		switch view.Scope {
		case "belief", "rumor", "secret":
			continue // Same public-current projection boundary as lifecycle readings.
		}
		if view.Slot == "goal_status" {
			continue // Commitments retain their explicit lifecycle-key owner.
		}
		subjectWords := prepareTurnStateWords(view.Subject)
		plan.states = append(plan.states, prepareTurnPlannedState{
			view:          view,
			subjectKey:    prepareTurnPriorityEntityKey(view.Subject, aliases),
			subjectWords:  subjectWords,
			subjectPhrase: prepareTurnStatePhrase(subjectWords),
			subjectKeys:   newPrepareTurnSubjectKeys(view.Subject),
			sourceFields:  stringsFromAny(view.Payload["source_fields"]),
		})
	}
	return plan
}

// statePartsOf builds a planned state's attached parts on first use.
func (plan *prepareTurnCurrentStatePlan) statePartsOf(state *prepareTurnPlannedState) []*prepareTurnMemoryPart {
	if state.partsBuilt {
		return state.parts
	}
	view, clock := state.view, plan.clock
	origin, evidence := prepareTurnCurrentStateReadingOrigin(view.Value)
	prefix := fmt.Sprintf("@current/%s/%s/%s", view.Value.OwnerScope, view.Value.OwnerID, view.Slot)
	observation := "source turn unknown"
	if origin.SourceTurn > 0 {
		observation = fmt.Sprintf("source turn %d", origin.SourceTurn)
	}
	parts := []*prepareTurnMemoryPart{{Key: prefix, Label: fmt.Sprintf("linked stored state [%s; status_current_values:%d]", observation, view.Value.ID), DeliveryLabel: fmt.Sprintf("linked stored state [%s]", observation), Value: view.Subject + " · " + view.Slot + ": " + view.Current}}
	if excerpt := stringFromMap(evidence, "evidence_excerpt"); excerpt != "" {
		parts = append(parts, &prepareTurnMemoryPart{Key: prefix + "/evidence", Label: "state evidence", Value: excerpt})
	}
	for _, field := range []string{"observed_at", "occurrence_time", "effective_time", "validity"} {
		if value, exists := view.Payload[field]; exists {
			evidence[field] = value
		}
	}
	for _, field := range []string{"source_revision", "direct_evidence_ids", "observed_at", "occurrence_time", "effective_time", "validity", "repair_source_revision", "repair_recorded_turn"} {
		if value := evidence[field]; value != nil {
			parts = append(parts, &prepareTurnMemoryPart{Key: prefix + "/" + field, Label: "state " + field, Value: prepareTurnPriorityScalarText(value)})
		}
	}
	if temporal := prepareTurnSourceTemporalContext(evidence, view.Payload); len(temporal) > 0 {
		parts = append(parts, &prepareTurnMemoryPart{Key: prefix + "/time", Label: "state time (read only)", Value: mustCompactJSON(buildStoryTimeReading(temporal, clock))})
	}
	state.parts, state.partsBuilt = parts, true
	return parts
}

// statePartsAs is the state's parts as attached to a fact: those of a state
// that is not linked to the fact are for reference only. Parts are shared by
// every fact they are attached to, so each way is built once.
func (plan *prepareTurnCurrentStatePlan) statePartsAs(state *prepareTurnPlannedState, linked bool) []*prepareTurnMemoryPart {
	parts := plan.statePartsOf(state)
	if linked {
		return parts
	}
	if state.referenceParts == nil {
		state.referenceParts = make([]*prepareTurnMemoryPart, len(parts))
		for i, part := range parts {
			copied := *part
			copied.ReferenceOnly = true
			state.referenceParts[i] = &copied
		}
	}
	return state.referenceParts
}

// prepareTurnAttachCurrentStatePlan attaches to every fact the current states
// of the subjects it mentions, in the plan's order. Only the facts' original
// text is searched: attached readings cannot introduce another subject.
func prepareTurnAttachCurrentStatePlan(out *prepareTurnInjectionAssembly, plan *prepareTurnCurrentStatePlan) {
	plan.attachMu.Lock()
	defer plan.attachMu.Unlock()
	seeds := out.PriorityFactSeeds
	mentions := plan.factMentions(seeds, out.PriorityEntityAliases)
	facts := make([][]int32, len(plan.states))
	prepareTurnParallelFor(len(plan.states), func(i int) {
		if facts[i] = mentions.of(&plan.states[i]); len(facts[i]) > 0 {
			plan.statePartsOf(&plan.states[i])
		}
	})
	slots := map[string]string{} // normalized state slots of the facts
	attached := make([][]int32, len(seeds))
	for i := range plan.states {
		state := &plan.states[i]
		variants := [2]int32{-1, -1} // the state's linked and reference-only parts, once needed
		for _, f := range facts[i] {
			way := 0
			if !state.linkedTo(&seeds[f].Fact, slots) {
				way = 1
			}
			if variants[way] < 0 {
				variants[way] = plan.runs.variantID(plan.statePartsAs(state, way == 0))
			}
			attached[f] = append(attached[f], variants[way])
		}
	}
	runs := make([]*prepareTurnLinkedRun, len(seeds))
	for f, variants := range attached {
		if len(variants) > 0 {
			runs[f] = plan.runs.run(variants)
		}
	}
	prepareTurnParallelFor(len(seeds), func(f int) {
		if run := runs[f]; run != nil {
			reading := seeds[f].Fact.attachReadingParts(run.parts...)
			reading.linked, reading.linkedAt = run, len(reading.Parts)-len(run.parts)
		}
	})
}

// linkedTo reports whether a state of a fact's subject belongs to what the
// fact says. A matching name remains discovery and scoring context: it does
// not make every stored slot part of an explicitly typed assertion. A fact
// without a slot keeps the established reading, including indirect clues.
func (state *prepareTurnPlannedState) linkedTo(fact *prepareTurnPriorityMemoryFact, slots map[string]string) bool {
	if fact.StateSlot == "" {
		return true
	}
	slot, known := slots[fact.StateSlot]
	if !known {
		slot = normalizeNarrativeStateSlot(fact.StateSlot)
		slots[fact.StateSlot] = slot
	}
	if slot == state.view.Slot {
		return true
	}
	if fact.SourceFieldPath == "" {
		return false
	}
	return slices.ContainsFunc(state.sourceFields, func(field string) bool {
		return fact.SourceFieldPath == field || strings.HasPrefix(fact.SourceFieldPath, strings.TrimRight(field, "/")+"/")
	})
}

// prepareTurnFactMentions finds the facts that mention a subject. Facts often
// share their source text, so the texts are searched, not the facts.
type prepareTurnFactMentions struct {
	bySource    [][]int32 // the facts of each source text
	byEntityKey map[string][]int32
	index       *prepareTurnStateMentionIndex
	phrases     []string
	// byWord are the sources whose phrase has a word, for names of several
	// words: a phrase with " a b " has the whole word a.
	byWord map[string][]int32
}

func (plan *prepareTurnCurrentStatePlan) factMentions(seeds []prepareTurnPriorityFactSeed, aliases map[string]any) *prepareTurnFactMentions {
	if plan.sources == nil {
		plan.sources, plan.entityKeys = map[string]*prepareTurnStateSource{}, map[string]string{}
	}
	mentions := &prepareTurnFactMentions{byEntityKey: map[string][]int32{}, byWord: map[string][]int32{}}
	sources, newTexts := []*prepareTurnStateSource{}, []string{}
	ids := map[string]int{}
	for f := range seeds {
		if seeds[f].SourceTable == "character_states" {
			continue // Field-linked current readings already own these projections.
		}
		text := prepareTurnFactSourceText(&seeds[f].Fact)
		id, ok := ids[text]
		if !ok {
			id = len(sources)
			ids[text] = id
			if plan.sources[text] == nil {
				plan.sources[text] = &prepareTurnStateSource{}
				newTexts = append(newTexts, text)
			}
			sources = append(sources, plan.sources[text])
			mentions.bySource = append(mentions.bySource, nil)
		}
		mentions.bySource[id] = append(mentions.bySource[id], int32(f))
	}
	prepareTurnParallelFor(len(newTexts), func(i int) {
		text := newTexts[i]
		*plan.sources[text] = prepareTurnStateSource{
			terms:  prepareTurnRecallTerms(text),
			phrase: prepareTurnStatePhrase(prepareTurnStateWords(text)),
		}
	})
	terms := make([][]string, len(sources))
	mentions.phrases = make([]string, len(sources))
	for id, source := range sources {
		terms[id], mentions.phrases[id] = source.terms, source.phrase
	}
	var parts sync.WaitGroup
	parts.Add(2)
	go func() {
		defer parts.Done()
		mentions.index = newPrepareTurnStateMentionIndex(prepareTurnTokensLikeSubjects(terms, plan.states))
	}()
	go func() {
		defer parts.Done()
		mentions.indexWords(plan.states)
	}()
	plan.indexEntityKeys(mentions, seeds, aliases)
	parts.Wait()
	return mentions
}

// indexWords fills byWord for the words the plan's names of several words
// start with.
func (m *prepareTurnFactMentions) indexWords(states []prepareTurnPlannedState) {
	first := map[string]bool{}
	for i := range states {
		if words := states[i].subjectWords; len(words) > 1 {
			first[words[0]] = true
		}
	}
	if len(first) == 0 {
		return
	}
	for id, phrase := range m.phrases {
		for word := range strings.FieldsSeq(phrase) {
			if !first[word] {
				continue
			}
			if known := m.byWord[word]; len(known) == 0 || known[len(known)-1] != int32(id) {
				m.byWord[word] = append(known, int32(id))
			}
		}
	}
}

func (plan *prepareTurnCurrentStatePlan) indexEntityKeys(m *prepareTurnFactMentions, seeds []prepareTurnPriorityFactSeed, aliases map[string]any) {
	surfaces := []string{}
	for f := range seeds {
		surface := seeds[f].Fact.EntitySurface
		if _, known := plan.entityKeys[surface]; !known {
			plan.entityKeys[surface] = ""
			surfaces = append(surfaces, surface)
		}
	}
	if len(surfaces) > 0 {
		index := newPrepareTurnEntityAliasIndex(aliases)
		for _, surface := range surfaces {
			plan.entityKeys[surface] = index.entityKey(surface)
		}
	}
	for f := range seeds {
		if seeds[f].SourceTable != "character_states" {
			key := plan.entityKeys[seeds[f].Fact.EntitySurface]
			m.byEntityKey[key] = append(m.byEntityKey[key], int32(f))
		}
	}
}

// of returns, in order, the facts that mention the state's subject: by the
// same entity key, by a whole word naming it (Latin name boundaries and Korean
// inflection as elsewhere), or by a name of several words.
func (m *prepareTurnFactMentions) of(state *prepareTurnPlannedState) []int32 {
	var facts []int32
	if state.subjectKey != "" {
		facts = append(facts, m.byEntityKey[state.subjectKey]...)
	}
	addSource := func(id int32) { facts = append(facts, m.bySource[id]...) }
	for _, token := range m.index.matchingTokensFor(state.view.Subject, state.subjectKeys) {
		for _, id := range m.index.sourcesByToken[token] {
			addSource(int32(id))
		}
	}
	if len(state.subjectWords) > 1 {
		for _, id := range m.byWord[state.subjectWords[0]] {
			if strings.Contains(m.phrases[id], state.subjectPhrase) {
				addSource(id)
			}
		}
	}
	slices.Sort(facts)
	return slices.Compact(facts)
}

// prepareTurnFactSourceText is the text a fact's subjects are looked for in:
// its own and that of its reading, without parts attached later.
func prepareTurnFactSourceText(fact *prepareTurnPriorityMemoryFact) string {
	if fact.Reading == nil {
		return fact.Text
	}
	var text strings.Builder
	text.WriteString(fact.Text)
	for _, part := range fact.Reading.Parts {
		if !strings.HasPrefix(part.Key, "@") {
			text.WriteByte('\n')
			text.WriteString(part.Value)
		}
	}
	return text.String()
}

func prepareTurnStateWords(text string) []string {
	return strings.FieldsFunc(lowerText(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && r != '_' && r != '-'
	})
}

// prepareTurnStatePhrase joins words so that a name of several words is found
// as a whole: single spaces between them and one on each side.
func prepareTurnStatePhrase(words []string) string {
	return " " + strings.Join(words, " ") + " "
}

// prepareTurnStateMentionIndex finds the source tokens that name a subject the
// way the per-token check did: strings.EqualFold, or a non-ASCII inflection
// one rune longer or shorter (prepareTurnPriorityInflectedNonASCIIMatch).
type prepareTurnStateMentionIndex struct {
	tokens         []string
	sourcesByToken [][]int          // ascending source indexes per token id
	byFold         map[string][]int // case-fold key -> token ids
	byTrimmed      map[string][]int // trimmed token -> token ids
	byDropLast     map[string][]int // trimmed token minus its last rune -> token ids
}

func newPrepareTurnStateMentionIndex(sourceTerms [][]string) *prepareTurnStateMentionIndex {
	index := &prepareTurnStateMentionIndex{byFold: map[string][]int{}, byTrimmed: map[string][]int{}, byDropLast: map[string][]int{}}
	ids := map[string]int{}
	for source, terms := range sourceTerms {
		for _, token := range terms {
			id, ok := ids[token]
			if !ok {
				id = len(index.tokens)
				ids[token] = id
				index.tokens = append(index.tokens, token)
				index.sourcesByToken = append(index.sourcesByToken, nil)
				index.byFold[prepareTurnCaseFoldKey(token)] = append(index.byFold[prepareTurnCaseFoldKey(token)], id)
				trimmed := prepareTurnRuneKey(strings.TrimSpace(token))
				index.byTrimmed[trimmed] = append(index.byTrimmed[trimmed], id)
				if dropped, ok := prepareTurnDropLastRune(trimmed); ok {
					index.byDropLast[dropped] = append(index.byDropLast[dropped], id)
				}
			}
			if postings := index.sourcesByToken[id]; len(postings) == 0 || postings[len(postings)-1] != source {
				index.sourcesByToken[id] = append(postings, source)
			}
		}
	}
	return index
}

// prepareTurnTokensLikeSubjects is each source's tokens that share an index
// key with a state's subject. Only those can name a subject, and they are few
// among all words of the sources.
func prepareTurnTokensLikeSubjects(sourceTerms [][]string, states []prepareTurnPlannedState) [][]string {
	folds, trims, drops := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i := range states {
		keys := states[i].subjectKeys
		folds[keys.fold], trims[keys.trimmed] = true, true
		if keys.hasDropped {
			drops[keys.dropped] = true
		}
	}
	kept := make([][]string, len(sourceTerms))
	prepareTurnParallelFor(len(sourceTerms), func(source int) {
		var fold []byte
		for _, token := range sourceTerms[source] {
			trimmed := prepareTurnRuneKey(strings.TrimSpace(token))
			like := drops[trimmed]
			if dropped, ok := prepareTurnDropLastRune(trimmed); ok && !like {
				like = trims[dropped]
			}
			if !like {
				fold = appendPrepareTurnCaseFold(fold[:0], token)
				like = folds[string(fold)]
			}
			if like {
				kept[source] = append(kept[source], token)
			}
		}
	})
	return kept
}

// matchingTokens returns the ids of tokens that name subject. Candidates come
// from the indexes; each is confirmed with the original predicate.
func (index *prepareTurnStateMentionIndex) matchingTokens(subject string) []int {
	return index.matchingTokensFor(subject, newPrepareTurnSubjectKeys(subject))
}

// prepareTurnSubjectKeys are the index keys matchingTokens derives from a
// subject; a subject matched against many indexes derives them once.
type prepareTurnSubjectKeys struct {
	fold, trimmed, dropped string
	hasDropped             bool
}

func newPrepareTurnSubjectKeys(subject string) prepareTurnSubjectKeys {
	keys := prepareTurnSubjectKeys{fold: prepareTurnCaseFoldKey(subject), trimmed: prepareTurnRuneKey(strings.TrimSpace(subject))}
	keys.dropped, keys.hasDropped = prepareTurnDropLastRune(keys.trimmed)
	return keys
}

func (index *prepareTurnStateMentionIndex) matchingTokensFor(subject string, keys prepareTurnSubjectKeys) []int {
	candidates := append([]int(nil), index.byFold[keys.fold]...)
	candidates = append(candidates, index.byDropLast[keys.trimmed]...)
	if keys.hasDropped {
		candidates = append(candidates, index.byTrimmed[keys.dropped]...)
	}
	if len(candidates) == 0 {
		return nil
	}
	var matched []int
	seen := map[int]bool{}
	for _, id := range candidates {
		if seen[id] {
			continue
		}
		seen[id] = true
		token := index.tokens[id]
		if strings.EqualFold(token, subject) || prepareTurnPriorityInflectedNonASCIIMatch(token, subject) {
			matched = append(matched, id)
		}
	}
	return matched
}

// prepareTurnCaseFoldKey maps each rune to the smallest rune of its simple
// case-folding orbit, so strings.EqualFold(a, b) holds exactly when the keys
// are equal (invalid UTF-8 reads as U+FFFD in both).
func prepareTurnCaseFoldKey(s string) string {
	return string(appendPrepareTurnCaseFold(make([]byte, 0, len(s)), s))
}

func appendPrepareTurnCaseFold(key []byte, s string) []byte {
	for i := 0; i < len(s); {
		if hangulSyllableAt(s, i) { // has no other case
			key = append(key, s[i:i+3]...)
			i += 3
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		smallest := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f < smallest {
				smallest = f
			}
		}
		key = utf8.AppendRune(key, smallest)
	}
	return key
}

// prepareTurnRuneKey is string([]rune(s)): the inflection check compares
// rune slices, which read each invalid UTF-8 byte as U+FFFD.
func prepareTurnRuneKey(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return string([]rune(s))
}

func prepareTurnDropLastRune(s string) (string, bool) {
	if s == "" {
		return "", false
	}
	_, size := utf8.DecodeLastRuneInString(s)
	return s[:len(s)-size], true
}
