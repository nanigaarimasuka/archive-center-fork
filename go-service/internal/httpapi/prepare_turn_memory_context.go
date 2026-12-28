package httpapi

import (
	"crypto/sha256"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// Immutable, request-owned reading material. Facts, their IDs and stored rows
// remain independent. A minimum form is built before either Go or AI selection.
type prepareTurnMemoryPart struct {
	Key, Label, Value string
	DeliveryLabel     string `json:",omitempty"`
	// Other slots matched by name remain scoring/preprocessing context for an
	// explicitly typed assertion. Untyped facts keep their established reading.
	ReferenceOnly bool `json:",omitempty"`
	FactTexts     []string
}
type prepareTurnMemoryContext struct {
	Path, Label string
	DisplayPath string `json:",omitempty"`
	Parts       []*prepareTurnMemoryPart
	fingerprint [32]byte
	// linked, when set, is the shared run of parts that starts at linkedAt.
	linked   *prepareTurnLinkedRun
	linkedAt int
}

// Source preparation is serialized by the existing request owner. Cache only
// this immutable value's fingerprint, never any question or selection result.
func (c *prepareTurnMemoryContext) sourceFingerprint() [32]byte {
	return c.fingerprintWith(func(part *prepareTurnMemoryPart) [32]byte { return prepareTurnMemoryPartDigest(*part) })
}

func (c *prepareTurnMemoryContext) fingerprintWith(partDigest func(*prepareTurnMemoryPart) [32]byte) [32]byte {
	if c == nil {
		return [32]byte{}
	}
	if c.fingerprint == ([32]byte{}) {
		c.fingerprint = c.encodedFingerprint(partDigest)
	}
	return c.fingerprint
}

type prepareTurnMemoryFormPart struct {
	Key, Text string
	SharedKey string
	Refs      []string
	// Nil uses the reading text; an empty override omits only typed bookkeeping.
	DeliveryText *string
}
type prepareTurnMemoryForm struct {
	// Meaning is the token of meaning (prepareTurnMeaning); text readers
	// resolve it to the part values joined by "\n".
	Group, Heading, Text, Meaning string
	meaning                       *prepareTurnMeaning
	Parts                         []*prepareTurnMemoryFormPart
	Refs                          []string
	Chars                         int
	// partsText marks a form whose text is its heading and parts, rendered by
	// text() when read. Readings repeat linked state across thousands of
	// forms, so keeping each rendered text took gigabytes; Text is then empty.
	partsText bool
	// linked, when set, is the shared run whose parts start at linkedAt.
	linked   *prepareTurnLinkedRun
	linkedAt int
}

func prepareTurnMemoryPath(path []string) string {
	parts := make([]string, len(path))
	for i, part := range path {
		parts[i] = strings.ReplaceAll(strings.ReplaceAll(part, "~", "~0"), "/", "~1")
	}
	return "/" + strings.Join(parts, "/")
}

// These labels retain explicit structural roles; they never infer a character,
// event or relationship from model prose. Unknown fields keep their own value.
func prepareTurnMemoryAnchor(field string) bool {
	switch strings.ToLower(field) {
	case "name", "character_name", "display_name", "canonical_name", "subject", "subject_entity", "actor", "actor_name", "item", "scope", "scope_name":
		return true
	}
	return false
}
func prepareTurnMemoryCondition(field string) bool {
	switch strings.ToLower(field) {
	case "condition", "conditions", "exception", "exceptions", "restriction", "restrictions", "when", "unless":
		return true
	}
	return false
}

func prepareTurnAttachStructuredContexts(prefix string, value any, path []string, facts []prepareTurnPriorityMemoryFact) {
	byPath := make(map[string]int, len(facts))
	for i := range facts {
		byPath[facts[i].SourcePath] = i
	}
	var visit func(any, []string, []*prepareTurnMemoryPart)
	visit = func(value any, path []string, inherited []*prepareTurnMemoryPart) {
		switch node := value.(type) {
		case []any:
			for i, child := range node {
				visit(child, append(append([]string{}, path...), strconv.Itoa(i)), inherited)
			}
		case map[string]any:
			keys := make([]string, 0, len(node))
			for key := range node {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			parts := map[string]*prepareTurnMemoryPart{}
			qualifiers := []*prepareTurnMemoryPart{}
			anchors := append([]*prepareTurnMemoryPart(nil), inherited...)
			for _, key := range keys {
				p := prepareTurnMemoryPath(append(append([]string{}, path...), key))
				if i, ok := byPath[p]; ok {
					part := &prepareTurnMemoryPart{Key: p, Label: key, Value: prepareTurnPriorityScalarText(node[key]), FactTexts: []string{facts[i].Text}}
					parts[key] = part
					if prepareTurnMemoryAnchor(key) {
						anchors = append(anchors, part)
					}
					if prepareTurnMemoryCondition(key) {
						qualifiers = append(qualifiers, part)
					}
				} else if prepareTurnMemoryCondition(key) {
					// An explicit condition can itself be an array or object. Keep
					// that value intact rather than dropping its nested qualifiers.
					part := &prepareTurnMemoryPart{Key: p, Label: key, Value: mustCompactJSON(node[key])}
					for _, fact := range facts {
						if strings.HasPrefix(fact.SourcePath, p+"/") {
							part.FactTexts = append(part.FactTexts, fact.Text)
						}
					}
					qualifiers = append(qualifiers, part)
				}
			}
			for _, key := range keys {
				part, scalar := parts[key]
				if !scalar {
					if proposition, ok := parts["rule"]; ok && (prepareTurnMemoryCondition(key) || key == "evidence_excerpt") {
						// A nested qualifier is still part of this rule, not a new
						// independent record. Keep its complete explicit value.
						minimum := append([]*prepareTurnMemoryPart(nil), anchors...)
						minimum = append(minimum, proposition)
						minimum = append(minimum, qualifiers...)
						p := prepareTurnMemoryPath(append(append([]string{}, path...), key))
						if key == "evidence_excerpt" {
							minimum = append(minimum, &prepareTurnMemoryPart{Key: p, Label: key, Value: mustCompactJSON(node[key])})
						}
						reading := &prepareTurnMemoryContext{Path: prepareTurnMemoryPath(path), Label: prefix, Parts: minimum}
						for i := range facts {
							if strings.HasPrefix(facts[i].SourcePath, p+"/") {
								facts[i].Reading = reading
							}
						}
						continue
					}
					visit(node[key], append(append([]string{}, path...), key), anchors)
					continue
				}
				minimum := append([]*prepareTurnMemoryPart(nil), anchors...)
				seen := map[string]bool{}
				for _, p := range minimum {
					seen[p.Key] = true
				}
				add := func(p *prepareTurnMemoryPart) {
					if p != nil && p.Key != "" && !seen[p.Key] {
						minimum = append(minimum, p)
						seen[p.Key] = true
					}
				}
				add(part)
				// A rule's scope, exception and quotation qualify this proposition;
				// none is a free-standing rule when selected on its own.
				if proposition, ok := parts["rule"]; ok {
					add(proposition)
					for _, qualifier := range qualifiers {
						add(qualifier)
					}
				}
				// A transfer's direction is explicit in its two named fields.
				if key == "giver" || key == "recipient" {
					add(parts["giver"])
					add(parts["recipient"])
				}
				if !prepareTurnMemoryAnchor(key) && key != "evidence_excerpt" && key != "description" {
					for _, qualifier := range qualifiers {
						add(qualifier)
					}
				}
				// Even a lone JSON field has an observed path/value. Retaining
				// those directly avoids repeating its display prefix inside a
				// source header when typed row scope is attached later.
				facts[byPath[part.Key]].Reading = &prepareTurnMemoryContext{Path: prepareTurnMemoryPath(path), Label: prefix, Parts: minimum}
			}
		}
	}
	visit(value, path, nil)
}

// Render only typed backend additions here. Original facts/quotations and the
// source reading (including IDs used by selection and diagnostics) stay intact.
func prepareTurnMemoryPartDisplay(p prepareTurnMemoryPart) (string, bool) {
	if p.ReferenceOnly {
		return "", false
	}
	if !strings.HasPrefix(p.Key, "@lifecycle/") && !strings.HasPrefix(p.Key, "@current/") && !strings.HasPrefix(p.Key, "@field_current/") && !strings.HasPrefix(p.Key, "@field/") {
		return p.Value, true
	}
	field := p.Label
	field = strings.TrimPrefix(strings.TrimPrefix(field, "state "), "current ")
	field = strings.TrimPrefix(field, "restoration audit ")
	switch field {
	case "source_revision", "direct_evidence_ids", "evidence_refs", "repair_source_revision", "progression source":
		return "", false
	case "observed_at":
		if value := parseJSONMap(p.Value); len(value) > 0 {
			return storyTimePromptCoordinate(value), true
		}
	case "progression details", "occurrence_time", "effective_time", "validity", "learned_time":
		if value := parseJSONMap(p.Value); len(value) > 0 {
			return prepareTurnMemoryDisplayFields(value), true
		}
	}
	return p.Value, true
}

// Keep every supplied story field, including unfamiliar nested conditions.
// Strings are never parsed or rewritten, even when they contain literal JSON.
func prepareTurnMemoryDisplayFields(value any) string {
	switch v := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			text := prepareTurnMemoryDisplayFields(v[key])
			if _, nested := v[key].(map[string]any); nested {
				text = "(" + text + ")"
			}
			parts = append(parts, key+": "+text)
		}
		return strings.Join(parts, "; ")
	case []any:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			parts = append(parts, prepareTurnMemoryDisplayFields(item))
		}
		return "[" + strings.Join(parts, " | ") + "]"
	case []string:
		return "[" + strings.Join(v, " | ") + "]"
	case string:
		return v
	case nil:
		return "null"
	default:
		return prepareTurnPriorityScalarText(v)
	}
}

func prepareTurnMemoryReadingText(c prepareTurnPriorityMemoryCandidate) string {
	if c.Minimum != nil {
		return c.Minimum.text()
	}
	return c.CompleteText
}

// A manual restoration has its own recorded revision but retains the restored
// state's original observation and proof, including an explicitly unknown turn.
func prepareTurnCurrentStateReadingOrigin(current store.StatusCurrentValue) (store.StatusCurrentValue, map[string]any) {
	evidence := parseJSONMap(current.EvidenceJSON)
	if turn, restored := evidence["restored_source_turn"]; restored {
		current.SourceTurn = intFromAny(turn, 0)
		original := map[string]any{}
		for key, value := range mapFromAny(evidence["restored_evidence"]) {
			original[key] = value
		}
		original["repair_source_revision"] = evidence["source_revision"]
		original["repair_recorded_turn"] = evidence["repair_recorded_turn"]
		evidence = original
	}
	return current, evidence
}

// A recalled historical promise keeps its own identity and source time. Its
// current lifecycle is source-linked reading material, independent of whether
// the completion Memory also won an ordinary vector recall slot.
func prepareTurnLifecycleReadings(values []store.StatusCurrentValue, clocks ...map[string]any) map[string][]*prepareTurnMemoryPart {
	out := map[string][]*prepareTurnMemoryPart{}
	var clock map[string]any
	if len(clocks) > 0 {
		clock = clocks[0]
	}
	for _, view := range narrativeCurrentStateViews(values) {
		// Preserve the existing narrative current-state public projection boundary.
		switch view.Scope {
		case "belief", "rumor", "secret":
			continue
		}
		key := normalizeNarrativeLifecycleKey(stringFromMap(view.Payload, "lifecycle_key"))
		if key == "" {
			continue
		}
		prefix := fmt.Sprintf("@lifecycle/%s/%s/%s", key, view.Value.OwnerScope, view.Value.OwnerID)
		origin, evidence := prepareTurnCurrentStateReadingOrigin(view.Value)
		observation := "source turn unknown"
		if origin.SourceTurn > 0 {
			observation = fmt.Sprintf("source turn %d", origin.SourceTurn)
		}
		label := fmt.Sprintf("current progression [lifecycle %s; %s; status_current_values:%d]", key, observation, view.Value.ID)
		deliveryLabel := fmt.Sprintf("current progression [lifecycle %s; %s]", key, observation)
		text := view.Current
		if view.Subject != "" {
			text = view.Subject + ": " + text
		}
		if transition := stringFromMap(view.Payload, "transition"); transition != "" {
			text += " (" + transition + ")"
		}
		parts := []*prepareTurnMemoryPart{{Key: prefix, Label: label, DeliveryLabel: deliveryLabel, Value: text}}
		if details := mapFromAny(view.Payload["lifecycle_details"]); len(details) > 0 {
			parts = append(parts, &prepareTurnMemoryPart{Key: prefix + "/details", Label: "progression details", Value: prepareTurnPriorityScalarText(details)})
			scheduleSource := make(map[string]any, len(details)+1)
			for key, value := range details {
				scheduleSource[key] = value
			}
			scheduleSource["lifecycle_transition"] = stringFromMap(view.Payload, "transition")
			if schedule := buildCommitmentScheduleReading(scheduleSource, clock); len(schedule) > 0 {
				parts = append(parts, &prepareTurnMemoryPart{Key: prefix + "/schedule", Label: "schedule reading (read only)", Value: mustCompactJSON(schedule)})
			}
		}
		if excerpt := stringFromMap(evidence, "evidence_excerpt"); excerpt != "" {
			parts = append(parts, &prepareTurnMemoryPart{Key: prefix + "/evidence", Label: "current progression evidence", Value: excerpt})
		}
		refs := []string{}
		if source := stringFromMap(evidence, "source"); source != "" {
			refs = append(refs, source)
		}
		if revision := stringFromMap(evidence, "source_revision"); revision != "" {
			refs = append(refs, "source revision "+revision)
		}
		if ids := sliceFromAny(evidence["direct_evidence_ids"]); len(ids) > 0 {
			refs = append(refs, "direct evidence "+mustCompactJSON(ids))
		}
		if len(refs) > 0 {
			parts = append(parts, &prepareTurnMemoryPart{Key: prefix + "/source", Label: "progression source", Value: strings.Join(refs, "; ")})
		}
		for _, name := range []string{"repair_source_revision", "repair_recorded_turn"} {
			if raw := evidence[name]; raw != nil {
				parts = append(parts, &prepareTurnMemoryPart{Key: prefix + "/" + name, Label: "restoration audit " + name, Value: prepareTurnPriorityScalarText(raw)})
			}
		}
		out[key] = append(out[key], parts...)
	}
	return out
}

func prepareTurnAttachLifecycleContext(out *prepareTurnInjectionAssembly, values []store.StatusCurrentValue, clocks ...map[string]any) {
	prepareTurnAttachLifecycleReadings(out, prepareTurnLifecycleReadings(values, clocks...))
}

// prepareTurnAttachLifecycleReadings attaches readings built by
// prepareTurnLifecycleReadings, which it only reads.
func prepareTurnAttachLifecycleReadings(out *prepareTurnInjectionAssembly, readings map[string][]*prepareTurnMemoryPart) {
	for i := range out.PriorityFactSeeds {
		fact := &out.PriorityFactSeeds[i].Fact
		parts := readings[normalizeNarrativeLifecycleKey(fact.LifecycleKey)]
		if len(parts) == 0 {
			continue
		}
		fact.attachReadingParts(parts...)
	}
}

// Recalled descriptions keep the stored state of the named subject beside them,
// even when the input describes the subject indirectly. This is reading context:
// source identity, observation time and the canonical state owner stay unchanged.
func prepareTurnAttachCurrentStateContext(out *prepareTurnInjectionAssembly, values []store.StatusCurrentValue, clock map[string]any) {
	prepareTurnAttachCurrentStatePlan(out, newPrepareTurnCurrentStatePlan(values, out.PriorityEntityAliases, clock))
}

func prepareTurnAttachCurrentStatePlan(out *prepareTurnInjectionAssembly, plan *prepareTurnCurrentStatePlan) {
	// Compile only original source text once. Attached readings cannot recursively
	// introduce another subject, and large state registries do not re-tokenize it.
	plan.sourceMu.Lock()
	defer plan.sourceMu.Unlock()
	if plan.sources == nil {
		plan.sources, plan.entityKeys = map[string]prepareTurnStateSource{}, map[string]string{}
	}
	sourceTerms := make([][]string, len(out.PriorityFactSeeds))
	sourcePhrases := make([]string, len(out.PriorityFactSeeds))
	texts, missing := make([]string, len(out.PriorityFactSeeds)), []string{}
	wordBreak := func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) && r != '_' && r != '-' }
	for i, seed := range out.PriorityFactSeeds {
		text := seed.Fact.Text
		if seed.Fact.Reading != nil {
			for _, part := range seed.Fact.Reading.Parts {
				if !strings.HasPrefix(part.Key, "@") {
					text += "\n" + part.Value
				}
			}
		}
		texts[i] = text
		if _, known := plan.sources[text]; !known {
			plan.sources[text] = prepareTurnStateSource{}
			missing = append(missing, text)
		}
	}
	sources := make([]prepareTurnStateSource, len(missing))
	prepareTurnParallelFor(len(missing), func(i int) {
		sources[i] = prepareTurnStateSource{
			terms:  prepareTurnRecallTerms(missing[i]),
			phrase: " " + strings.Join(strings.FieldsFunc(strings.ToLower(missing[i]), wordBreak), " ") + " ",
		}
	})
	for i, text := range missing {
		plan.sources[text] = sources[i]
	}
	for i, text := range texts {
		sourceTerms[i], sourcePhrases[i] = plan.sources[text].terms, plan.sources[text].phrase
	}
	// Index the sources once: which facts contain each distinct token, and
	// which tokens could match a subject name. Each state then finds the
	// facts that mention it directly instead of scanning every fact's tokens.
	index := newPrepareTurnStateMentionIndex(sourceTerms)
	// The states each fact is attached to, in order.
	attached := make([][]int32, len(out.PriorityFactSeeds))
	// Facts whose source phrase has a word, for multi-word subject names: a
	// phrase containing " a b " has the whole word a.
	var factsByWord map[string][]int
	// A fact's entity key does not depend on the state; group facts by it once.
	var factsByEntityKey map[string][]int
	factStamp := make([]int, len(out.PriorityFactSeeds))
	// A fact's normalized state slot, computed when the fact is first matched.
	factSlots := make([]string, len(out.PriorityFactSeeds))
	factSlotKnown := make([]bool, len(out.PriorityFactSeeds))
	viewIndex := 0
	for stateIndex := range plan.states {
		state := &plan.states[stateIndex]
		view, subjectKey, subjectWords, subjectPhrase := state.view, state.subjectKey, state.subjectWords, state.subjectPhrase
		viewIndex++
		// Facts that mention the subject, in fact order: the same entity key,
		// a whole source token naming it (Latin name boundaries and Korean
		// inflection as before), or a multi-word name phrase.
		if subjectKey != "" && factsByEntityKey == nil {
			factsByEntityKey = map[string][]int{}
			for i := range out.PriorityFactSeeds {
				if out.PriorityFactSeeds[i].SourceTable == "character_states" {
					continue
				}
				surface := out.PriorityFactSeeds[i].Fact.EntitySurface
				key, known := plan.entityKeys[surface]
				if !known {
					key = prepareTurnPriorityEntityKey(surface, out.PriorityEntityAliases)
					plan.entityKeys[surface] = key
				}
				factsByEntityKey[key] = append(factsByEntityKey[key], i)
			}
		}
		var mentioning []int
		mark := func(i int) {
			if factStamp[i] != viewIndex {
				factStamp[i] = viewIndex
				mentioning = append(mentioning, i)
			}
		}
		if subjectKey != "" {
			for _, i := range factsByEntityKey[subjectKey] {
				mark(i)
			}
		}
		for _, id := range index.matchingTokensFor(view.Subject, state.subjectKeys) {
			for _, i := range index.factsByToken[id] {
				mark(i)
			}
		}
		if len(subjectWords) > 1 {
			if factsByWord == nil {
				factsByWord = map[string][]int{}
				for i, phrase := range sourcePhrases {
					for _, word := range strings.Fields(phrase) {
						if facts := factsByWord[word]; len(facts) == 0 || facts[len(facts)-1] != i {
							factsByWord[word] = append(facts, i)
						}
					}
				}
			}
			for _, i := range factsByWord[subjectWords[0]] {
				if strings.Contains(sourcePhrases[i], subjectPhrase) {
					mark(i)
				}
			}
		}
		if len(mentioning) == 0 {
			continue
		}
		sort.Ints(mentioning)
		// Ids of the state's linked and reference-only parts, once needed.
		variants := [2]int32{-1, -1}
		for _, i := range mentioning {
			if out.PriorityFactSeeds[i].SourceTable == "character_states" {
				continue // Field-linked current readings already own these projections.
			}
			fact := &out.PriorityFactSeeds[i].Fact
			// A matching name remains discovery/scoring context. It does not make
			// every stored slot part of an explicitly typed assertion. Unknown
			// bindings retain the established reading (including indirect clues);
			// missing optional metadata never removes useful current context.
			if !factSlotKnown[i] && fact.StateSlot != "" {
				factSlots[i], factSlotKnown[i] = normalizeNarrativeStateSlot(fact.StateSlot), true
			}
			linked := fact.StateSlot == "" || factSlots[i] == view.Slot
			for _, field := range state.sourceFields {
				if fact.SourceFieldPath != "" && (fact.SourceFieldPath == field || strings.HasPrefix(fact.SourceFieldPath, strings.TrimRight(field, "/")+"/")) {
					linked = true
				}
			}
			way := 0
			if !linked {
				way = 1
			}
			if variants[way] < 0 {
				variants[way] = plan.runs.variantID(plan.statePartsAs(state, linked))
			}
			attached[i] = append(attached[i], variants[way])
		}
	}
	for i, variants := range attached {
		if len(variants) == 0 {
			continue
		}
		run := plan.runs.run(variants)
		reading := out.PriorityFactSeeds[i].Fact.attachReadingParts(run.parts...)
		reading.linked, reading.linkedAt = run, len(reading.Parts)-len(run.parts)
	}
}

func prepareTurnSourceTemporalContext(base, item map[string]any) map[string]any {
	var out map[string]any
	for _, source := range []map[string]any{base, mapFromAny(item["temporal_context"]), item} {
		for _, key := range []string{"observed_at", "occurrence_time", "relative_expression", "relative"} {
			if value, exists := source[key]; exists {
				if out == nil {
					out = map[string]any{}
				}
				out[key] = value
			}
		}
	}
	return out
}

// Read only the supplied commitment's roles and qualifications. This does not
// resolve names into identities or turn a passed deadline into completion.
// The existing form allocator charges these parts in either selection mode.
func prepareTurnAttachCommitmentRelation(fact *prepareTurnPriorityMemoryFact, record memoryRelationRecord, clock map[string]any) {
	frame := record.Frames[0]
	thread := record.SourceRow.(store.PendingThread)
	prefix := fmt.Sprintf("@commitment/%d/%s", record.Ref.RowID, thread.ThreadKey)
	parts := []*prepareTurnMemoryPart{}
	for _, link := range frame.Links {
		parts = append(parts, &prepareTurnMemoryPart{Key: prefix + "/" + link.Role, Label: "commitment " + link.Role, Value: link.From.Text})
	}
	// Preserve the stored conditions alongside roles: a date or target alone
	// must not strip the qualification from the obligation.
	for _, key := range []string{"condition", "conditions", "exception", "exceptions", "restriction", "restrictions", "when", "unless", "outcome", "evidence_excerpt"} {
		if value, exists := frame.Fields[key]; exists {
			parts = append(parts, &prepareTurnMemoryPart{Key: prefix + "/" + key, Label: "commitment " + key, Value: prepareTurnPriorityScalarText(value)})
		}
	}
	scheduleSource := frame.Fields
	if details := mapFromAny(frame.Fields["lifecycle_details"]); len(details) > 0 {
		scheduleSource = details
	}
	// Copy before adding the current row's lifecycle, so a retained old schedule
	// cannot report an already resolved thread as having an unknown outcome.
	scheduleCopy := make(map[string]any, len(scheduleSource)+1)
	for key, value := range scheduleSource {
		scheduleCopy[key] = value
	}
	scheduleSource = scheduleCopy
	if strings.EqualFold(thread.Status, "resolved") {
		scheduleSource["lifecycle_transition"] = "resolve"
	}
	if schedule := buildCommitmentScheduleReading(scheduleSource, clock); len(schedule) > 0 {
		parts = append(parts, &prepareTurnMemoryPart{Key: prefix + "/schedule", Label: "schedule reading (read only)", Value: mustCompactJSON(schedule)})
	}
	if thread.ResolutionNote != "" {
		parts = append(parts, &prepareTurnMemoryPart{Key: prefix + "/resolution", Label: "recorded resolution", Value: thread.ResolutionNote})
	}
	if len(parts) == 0 {
		return
	}
	fact.attachReadingParts(parts...)
}

// Interpret only source-linked metadata already admitted to this request. The
// helper neither reads additional records nor rewrites the historical text.
func prepareTurnAttachTemporalContext(out *prepareTurnInjectionAssembly, clock map[string]any) {
	prepareTurnAttachTemporalContextWith(out, clock, nil)
}

func prepareTurnAttachTemporalContextWith(out *prepareTurnInjectionAssembly, clock map[string]any, kept *prepareTurnTemporalParts) {
	temporalPart := func(context map[string]any) *prepareTurnMemoryPart {
		build := func() *prepareTurnMemoryPart {
			value := mustCompactJSON(buildStoryTimeReading(context, clock))
			return &prepareTurnMemoryPart{Key: fmt.Sprintf("@temporal/%x", sha256.Sum256([]byte(value))), Label: "source-relative time (last confirmed clock; read only)", Value: value}
		}
		if kept == nil {
			return build()
		}
		var key strings.Builder
		prepareTurnWriteTypedKey(&key, context)
		kept.mu.Lock()
		part, ok := kept.parts[key.String()]
		kept.mu.Unlock()
		if !ok {
			part = build()
			kept.mu.Lock()
			if kept.parts == nil {
				kept.parts = map[string]*prepareTurnMemoryPart{}
			}
			kept.parts[key.String()] = part
			kept.mu.Unlock()
		}
		return part
	}
	for i := range out.PriorityFactSeeds {
		fact := &out.PriorityFactSeeds[i].Fact
		if len(fact.TemporalContext) == 0 {
			continue
		}
		fact.attachReadingParts(temporalPart(fact.TemporalContext))
	}
}

func prepareTurnAttachLastConfirmedClock(out *prepareTurnInjectionAssembly, clock map[string]any) {
	note := storyTimePromptNote(clock)
	if note == "" {
		return
	}
	out.ContinuityCorrectionText = strings.TrimSpace(out.ContinuityCorrectionText + "\n- " + note)
}

func prepareTurnCharacterFieldPath(path string) string {
	if path == "/state" || strings.HasPrefix(path, "/state/") {
		return "/status" + strings.TrimPrefix(path, "/state")
	}
	return path
}

// Explicit Critic source_fields connect an older field observation to current
// evidence. No relationship between two prose strings is inferred here.
func prepareTurnCharacterFieldCurrentReadings(narrative, reversible []store.StatusCurrentValue, storyClock map[string]any) map[string][]*prepareTurnMemoryPart {
	out := map[string][]*prepareTurnMemoryPart{}
	appendReading := func(subject string, fields []string, value, transition string, current store.StatusCurrentValue, evidence map[string]any) {
		for _, field := range fields {
			field = prepareTurnCharacterFieldPath(field)
			key := normalizePrepareTurnEntityNeedle(subject) + "\x1f" + field
			prefix := fmt.Sprintf("@field_current/%s/%d", field, current.ID)
			observation := "source turn unknown"
			if current.SourceTurn > 0 {
				observation = fmt.Sprintf("source turn %d", current.SourceTurn)
			}
			parts := []*prepareTurnMemoryPart{{Key: prefix, Label: fmt.Sprintf("linked current state [%s; status_current_values:%d]", observation, current.ID), DeliveryLabel: fmt.Sprintf("linked current state [%s]", observation), Value: value}}
			if transition != "" {
				parts = append(parts, &prepareTurnMemoryPart{Key: prefix + "/transition", Label: "current transition", Value: transition})
			}
			if excerpt := stringFromMap(evidence, "evidence_excerpt"); excerpt != "" {
				parts = append(parts, &prepareTurnMemoryPart{Key: prefix + "/evidence", Label: "current state evidence", Value: excerpt})
			}
			for _, name := range []string{"source_revision", "direct_evidence_ids", "observed_at", "occurrence_time", "effective_time", "validity", "repair_source_revision", "repair_recorded_turn"} {
				if raw, exists := evidence[name]; exists && raw != nil {
					parts = append(parts, &prepareTurnMemoryPart{Key: prefix + "/" + name, Label: "current " + name, Value: prepareTurnPriorityScalarText(raw)})
				}
			}
			out[key] = append(out[key], parts...)
		}
	}
	for _, view := range narrativeCurrentStateViews(narrative) {
		switch view.Scope {
		case "belief", "rumor", "secret":
			continue
		}
		origin, evidence := prepareTurnCurrentStateReadingOrigin(view.Value)
		for _, key := range []string{"observed_at", "occurrence_time", "effective_time", "validity"} {
			if value, exists := view.Payload[key]; exists {
				evidence[key] = value
			}
		}
		appendReading(view.Subject, stringsFromAny(view.Payload["source_fields"]), view.Current, stringFromMap(view.Payload, "transition"), origin, evidence)
	}
	subjectSlotCounts := reversibleSubjectSlotCounts(reversible)
	for _, current := range reversible {
		projection := parseJSONMap(current.ValueJSON)
		if stringFromMap(projection, "version") != reversibleStateContractVersion {
			continue
		}
		subject := stringFromMap(projection, "subject_label")
		current, evidence := prepareTurnCurrentStateReadingOrigin(current)
		appendSlot := func(slot map[string]any, transition string, source map[string]any) {
			// Reuse the existing public reversible-state delivery boundary.
			if reversiblePublicDeliveryExclusion(slot, storyClock) != "" {
				return
			}
			text := stringFromMap(mapFromAny(slot["value"]), "text")
			if transition == "clear" || transition == "recover" {
				text = "The referenced former condition is no longer current (" + transition + ")."
			}
			observation := current
			observation.SourceTurn = intFromAny(source["source_turn"], 0)
			appendReading(subject, stringsFromAny(slot["source_fields"]), text, transition, observation, source)
		}
		slots := mapFromAny(projection["slots"])
		keys := make([]string, 0, len(slots))
		for key := range slots {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			subjectSlotKey := strings.Join([]string{stringFromMap(projection, "domain"), normalizePrepareTurnEntityNeedle(subject), key}, "\x1f")
			if subjectSlotCounts[subjectSlotKey] > 1 {
				continue
			}
			slot := mapFromAny(slots[key])
			source := mapFromAny(slot["source"])
			appendSlot(slot, "", source)
		}
		history := mapFromAny(evidence["history_observation"])
		transition := stringFromMap(history, "transition")
		if transition == "clear" || transition == "recover" {
			appendSlot(history, transition, evidence)
		}
	}
	return out
}

func prepareTurnAttachCharacterFieldContext(out *prepareTurnInjectionAssembly, start int, state store.CharacterState, current map[string][]*prepareTurnMemoryPart) {
	fields := store.DecodeCharacterFieldProvenance(state.FieldProvenanceJSON)
	for i := start; i < len(out.PriorityFactSeeds); i++ {
		seed := &out.PriorityFactSeeds[i]
		path := prepareTurnCharacterFieldPath(seed.Fact.SourceFieldPath)
		if path == "" {
			path = prepareTurnCharacterFieldPath(seed.Fact.SourcePath)
		}
		provenance := store.CharacterFieldProvenanceForPath(fields, path)
		seed.Fact.ExplicitRefs = appendUniqueStringValues(seed.Fact.ExplicitRefs, prepareTurnKnowledgeRefs(provenance)...)
		// Split readings use /state while the stored field owner uses /status.
		// Read metadata only from this exact containing field, never a sibling.
		var containing any = map[string]any{"status": parseJSONMap(state.StatusJSON), "personality": parseJSONMap(state.PersonalityJSON), "appearance": parseJSONMap(state.AppearanceJSON), "relationships": parseJSONMap(state.RelationshipsJSON)}
		pieces := strings.Split(strings.TrimPrefix(path, "/"), "/")
		for _, piece := range pieces[:maxInt(len(pieces)-1, 0)] {
			piece = strings.ReplaceAll(strings.ReplaceAll(piece, "~1", "/"), "~0", "~")
			switch value := containing.(type) {
			case map[string]any:
				containing = value[piece]
			case []any:
				index := intFromAny(piece, -1)
				if index >= 0 && index < len(value) {
					containing = value[index]
				} else {
					containing = nil
				}
			default:
				containing = nil
			}
		}
		seed.Fact.ExplicitRefs = appendUniqueStringValues(seed.Fact.ExplicitRefs, prepareTurnKnowledgeRefs(mapFromAny(containing))...)
		seed.Fact.TemporalContext = prepareTurnSourceTemporalContext(nil, provenance)
		seed.FieldObservationTurn = intFromAny(provenance["source_turn"], 0)
		seed.ProjectionSource += ":field_provenance"
		reading := seed.Fact.attachReadingParts()
		observation := "unknown"
		if seed.FieldObservationTurn > 0 {
			observation = fmt.Sprintf("source turn %d", seed.FieldObservationTurn)
		}
		reading.Parts = append(reading.Parts, &prepareTurnMemoryPart{Key: "@field_observation/" + path, Label: "field observation " + path, Value: observation}, &prepareTurnMemoryPart{Key: "@field_snapshot/" + path, Label: "containing snapshot", Value: fmt.Sprintf("turn %d (does not date this field)", state.TurnIndex)})
		for _, name := range []string{"source_session_id", "source_revision", "recorded_turn", "evidence_excerpt", "evidence_refs", "direct_evidence_ids", "occurrence_time", "learned_time"} {
			if value, exists := provenance[name]; exists && value != nil {
				reading.Parts = append(reading.Parts, &prepareTurnMemoryPart{Key: "@field/" + path + "/" + name, Label: name, Value: prepareTurnPriorityScalarText(value)})
			}
		}
		effective := "unknown"
		if value, exists := provenance["effective_time"]; exists && value != nil {
			effective = prepareTurnPriorityScalarText(value)
		}
		reading.Parts = append(reading.Parts, &prepareTurnMemoryPart{Key: "@field/" + path + "/effective", Label: "effective time", Value: effective})
		for linkedPath := path; linkedPath != ""; {
			if parts := current[normalizePrepareTurnEntityNeedle(state.CharacterName)+"\x1f"+linkedPath]; len(parts) > 0 {
				reading.Parts = append(reading.Parts, &prepareTurnMemoryPart{Key: "@field/" + path + "/historical", Label: "field use", Value: "Historical observation; use the linked current state and evidence for present continuity."})
				reading.Parts = append(reading.Parts, parts...)
				break
			}
			at := strings.LastIndex(linkedPath, "/")
			if at <= 0 {
				break
			}
			linkedPath = linkedPath[:at]
		}
	}
}

// Keep retrieval fragments and IDs, but read a typed relation (including an
// abbreviation such as "No. 42") or a full-summary projection as one assertion.
func prepareTurnAttachWholeSourceContext(facts []prepareTurnPriorityMemoryFact, path, text string) []prepareTurnPriorityMemoryFact {
	copyFacts := append([]prepareTurnPriorityMemoryFact(nil), facts...)
	part := &prepareTurnMemoryPart{Key: path, Value: text}
	for _, f := range facts {
		part.FactTexts = append(part.FactTexts, f.Text)
	}
	reading := &prepareTurnMemoryContext{Path: path, Parts: []*prepareTurnMemoryPart{part}}
	for i := range copyFacts {
		copyFacts[i].Reading = reading
	}
	return copyFacts
}

func prepareTurnAttachRecollectionContext(out *prepareTurnInjectionAssembly, start int, text, evidence string) {
	if start >= len(out.PriorityFactSeeds) {
		return
	}
	seeds := out.PriorityFactSeeds[start:]
	memberTexts := make([]string, 0, len(seeds))
	for _, seed := range seeds {
		memberTexts = append(memberTexts, seed.Fact.Text)
	}
	part := &prepareTurnMemoryPart{Key: "/memory_text", Label: "recollection", Value: text, FactTexts: memberTexts}
	reading := &prepareTurnMemoryContext{Path: "/", Label: "Personal recollection", Parts: []*prepareTurnMemoryPart{part}}
	for i := range seeds {
		seeds[i].Fact.Reading = reading
		seeds[i].Fact.SourcePath = "/memory_text"
	}
	if evidence = strings.TrimSpace(evidence); evidence != "" {
		seed := seeds[0]
		value := "evidence_excerpt: " + evidence
		seed.Fact = prepareTurnPriorityMemoryFact{Text: value, FamilyKey: collapseTextKey(value), ValueKey: collapseTextKey(evidence), SourcePath: "/evidence_excerpt",
			Reading: &prepareTurnMemoryContext{Path: reading.Path, Label: reading.Label, Parts: []*prepareTurnMemoryPart{part, {Key: "/evidence_excerpt", Label: "evidence_excerpt", Value: evidence, FactTexts: []string{value}}}}}
		out.PriorityFactSeeds = append(out.PriorityFactSeeds, seed)
	}
	for i := start; i < len(out.PriorityFactSeeds); i++ {
		out.PriorityFactSeeds[i].SourceFactCount = len(out.PriorityFactSeeds) - start
	}
}

func prepareTurnAttachWorldScope(out *prepareTurnInjectionAssembly, start int, label, scope, name string) {
	for i := start; i < len(out.PriorityFactSeeds); i++ {
		fact := &out.PriorityFactSeeds[i].Fact
		reading := fact.Reading
		if reading == nil {
			reading = &prepareTurnMemoryContext{Path: fact.SourcePath, Label: label, Parts: []*prepareTurnMemoryPart{{Key: fact.SourcePath, Value: fact.Text, FactTexts: []string{fact.Text}}}}
			// A lone, opaque fact keeps its original text. Scope is additive metadata.
		}
		copyReading := *reading
		copyReading.fingerprint = [32]byte{}
		copyReading.Parts = append([]*prepareTurnMemoryPart(nil), reading.Parts...)
		for _, p := range []*prepareTurnMemoryPart{{Key: "@source_scope", Label: "scope", Value: scope}, {Key: "@source_scope_name", Label: "scope_name", Value: name}} {
			if p.Value == "" {
				continue
			}
			same := false
			for _, old := range copyReading.Parts {
				if old.Value == p.Value {
					same = true
					break
				}
			}
			if !same {
				copyReading.Parts = append(copyReading.Parts, p)
			}
		}
		if len(copyReading.Parts) > 1 {
			fact.Reading = &copyReading
		}
	}
}

func prepareTurnMemoryModelCandidate(c prepareTurnPriorityMemoryCandidate, refs map[string]string) map[string]any {
	item := map[string]any{"ref": refs[c.CanonicalFactID], "id": c.CanonicalFactID, "source_ref": c.SourceRef, "source_table": c.SourceTable, "text": prepareTurnMemoryReadingText(c), "source_turn": c.SourceTurn, "visibility": c.Visibility, "perspective_owner": c.PerspectiveOwner, "allowed_viewers": c.AllowedViewers}
	if len(c.KnowledgeBoundaries) > 0 {
		item["knowledge_boundaries"] = c.KnowledgeBoundaries
	}
	if c.Minimum != nil {
		// Keep diagnostics intact; the model packet can share typed linked state
		// without parsing arbitrary story text or merging candidate identities.
		linked := []map[string]any{}
		original := []string{c.Minimum.Heading}
		for _, part := range c.Minimum.Parts {
			if strings.HasPrefix(part.Key, "@current/") {
				linked = append(linked, map[string]any{"key": part.Key, "text": part.Text})
			} else {
				original = append(original, "  "+part.Text)
			}
		}
		if len(linked) > 0 {
			item["original_reading"] = strings.TrimSpace(strings.Join(original, "\n"))
			item["linked_state"] = linked
		}
		contextRefs := []string{}
		for _, id := range c.Minimum.Refs {
			if ref := refs[id]; ref != "" {
				contextRefs = append(contextRefs, ref)
			}
		}
		item["context_refs"] = contextRefs
		item["minimum_chars"] = utf8.RuneCountInString("- " + prepareTurnMemorySourceHeading(c, false) + " " + c.Minimum.text())
	}
	return item
}

func prepareTurnMemorySourceHeading(c prepareTurnPriorityMemoryCandidate, delivery bool) string {
	parts := []string{}
	if c.SourceTable == "character_states" && strings.HasSuffix(c.ProjectionSource, ":field_provenance") && c.SourceTurn > 0 {
		parts = append(parts, fmt.Sprintf("field observation turn %d", c.SourceTurn))
	} else if c.SourceTable == "character_states" && c.SourceTurn > 0 {
		parts = append(parts, fmt.Sprintf("state snapshot turn %d; fields may be older", c.SourceTurn))
	} else if c.SourceTurn > 0 {
		parts = append(parts, fmt.Sprintf("source turn %d", c.SourceTurn))
	}
	if !delivery {
		parts = append(parts, c.SourceRef)
	} else if len(parts) == 0 {
		parts = append(parts, "source turn unknown")
	}
	if c.PerspectiveOwner != "" {
		parts = append(parts, "owner "+c.PerspectiveOwner)
	}
	if c.Visibility != "" && c.Visibility != "general" && c.Visibility != "public_projection" {
		parts = append(parts, "visibility "+c.Visibility)
	}
	if len(c.AllowedViewers) > 0 && !(len(c.AllowedViewers) == 1 && c.AllowedViewers[0] == c.PerspectiveOwner) {
		parts = append(parts, "viewers "+strings.Join(c.AllowedViewers, ", "))
	}
	return "[" + strings.Join(parts, "; ") + "]"
}

type prepareTurnMemoryReadingRow struct {
	FactID                              string
	Order                               int
	Group, Header, Ref, Plain, rendered string
	Parts                               []*prepareTurnMemoryFormPart
	partRefs                            map[prepareTurnMemoryPartIdentity]string
	renderPending                       bool // rendered is built on apply
	// Kept for the next preview of the group: its parts' texts by key, built
	// on first use for a row with many parts, and the rune fold of its
	// rendered text through its last part.
	partIndex map[string][]string
	cost      prepareTurnRowCost
	// distinctParts, when it is the very slice in Parts, is known to hold no
	// two parts with the same key and text.
	distinctParts []*prepareTurnMemoryFormPart
}

type prepareTurnMemoryPartIdentity struct {
	Key, Text string
}

func prepareTurnMemorySharedPartIdentity(part *prepareTurnMemoryFormPart) prepareTurnMemoryPartIdentity {
	key := part.SharedKey
	if prepareTurnMemoryPartKeyIsIdentity(part.Key) {
		key = part.Key
	}
	return prepareTurnMemoryPartIdentity{key, part.Text}
}

type prepareTurnMemoryReadingLayout struct {
	rows         []*prepareTurnMemoryReadingRow
	groups       map[string]*prepareTurnMemoryReadingRow
	currentParts map[prepareTurnMemoryPartIdentity]bool
	// currentLookup, when set (shared by the layouts that share
	// currentParts), answers currentParts lookups by the part strings'
	// storage. currentParts only gains entries, so a found part stays found
	// and a missing one is rechecked after any part is added.
	currentLookup *prepareTurnCurrentPartLookup
	// Rune measurements of part texts, keyed by the text's storage; parts
	// shared by many rows are measured once.
	textRunes map[prepareTurnTextStorage]prepareTurnTextRunes
}

// Runes of a valid UTF-8 text, and how many of its last runes are spaces
// (all of them when the text is only spaces).
type prepareTurnTextRunes struct {
	runes, trailingSpaces int
	valid                 bool
}

type prepareTurnMemoryReadingEdit struct {
	delta    int
	row      prepareTurnMemoryReadingRow
	previous *prepareTurnMemoryReadingRow
	// The previous row's part count when previewed.
	previousParts int
}

// Reuse source-scoped constituents in the group's first visible reading. A later
// selection adds only its new fields there, even across intervening memories.
// Preview is side-effect free: rejected budget reservations cannot consume text.
func (l *prepareTurnMemoryReadingLayout) preview(row prepareTurnMemoryReadingRow) prepareTurnMemoryReadingEdit {
	previous := l.groups[row.Group]
	if row.Group == "" {
		previous = nil
		row.rendered = strings.TrimSpace(row.Plain)
	} else {
		incoming, ref := row.Parts, row.Ref
		incomingDistinct := len(incoming) > 0 && len(row.distinctParts) == len(incoming) && &row.distinctParts[0] == &incoming[0]
		row.distinctParts = nil
		row.Parts = nil
		row.partIndex = nil
		// A row's refs are never changed once set: a preview shares the previous
		// row's and copies them only to add its own.
		row.partRefs = nil
		partCapacity := len(incoming)
		previousParts := 0
		if previous != nil {
			partCapacity += len(previous.Parts)
			previousParts = len(previous.Parts)
		}
		appendPart := func(part *prepareTurnMemoryFormPart) {
			if row.Parts == nil {
				row.Parts = make([]*prepareTurnMemoryFormPart, 0, partCapacity)
			}
			row.Parts = append(row.Parts, part)
		}
		// A part is already in the row when the previous row has it (read
		// through that row's cached index), or it was added in this preview.
		// Added parts are the tail of row.Parts after the previous row's.
		var addedIndex map[string][]string
		isSeen := func(part *prepareTurnMemoryFormPart) bool {
			if previous != nil && previous.hasPart(part) {
				return true
			}
			if previous == nil && incomingDistinct {
				return false // added parts come from incoming, which has no repeats
			}
			var added []*prepareTurnMemoryFormPart
			if len(row.Parts) > previousParts {
				added = row.Parts[previousParts:]
			}
			return prepareTurnPartsHave(added, &addedIndex, part)
		}
		if previous != nil {
			row.Order = minInt(row.Order, previous.Order)
			row.Header = previous.Header
			for _, part := range previous.Parts {
				appendPart(part)
			}
			row.partRefs = previous.partRefs
		}
		for _, part := range incoming {
			shared := prepareTurnMemorySharedPartIdentity(part)
			if shared.Key != "" && l.isCurrentPart(shared) {
				continue // Same source constituent already present in this input.
			}
			if !isSeen(part) {
				appendPart(part)
				if addedIndex != nil {
					addedIndex[part.Key] = append(addedIndex[part.Key], part.Text)
				}
				if ref != "" {
					refs := make(map[prepareTurnMemoryPartIdentity]string, len(row.partRefs)+1)
					for key, value := range row.partRefs {
						refs[key] = value
					}
					refs[prepareTurnMemoryPartIdentity{part.Key, part.Text}], ref = ref, ""
					row.partRefs = refs
				}
			}
		}
		// The previous row's parts keep their refs, so its fold carries over.
		if previous != nil && previous.cost.valid {
			row.cost = l.foldRowCost(row, previous.cost, previousParts)
		} else {
			row.cost = l.foldRowCost(row, prepareTurnRowCost{}, 0)
		}
	}
	cost := func(text string) int {
		if text == "" {
			return 0
		}
		return 1 + utf8.RuneCountInString(text)
	}
	var delta int
	if row.Group == "" {
		delta = cost(row.rendered)
	} else if measured, ok := row.cost.renderedCost(len(row.Parts)); ok {
		// Most previewed rows are rejected by the budget; render on apply.
		delta, row.rendered, row.renderPending = measured, "", true
	} else {
		row.rendered = renderPrepareTurnMemoryRow(row)
		delta = cost(row.rendered)
	}
	if previous != nil {
		delta -= cost(previous.rendered)
	}
	edit := prepareTurnMemoryReadingEdit{delta: delta, row: row, previous: previous}
	if previous != nil {
		edit.previousParts = len(previous.Parts)
	}
	return edit
}
func (l *prepareTurnMemoryReadingLayout) apply(edit prepareTurnMemoryReadingEdit) string {
	edit.row.rendered, edit.row.renderPending = edit.row.text(), false
	row := &edit.row
	if edit.previous != nil {
		oldOrder := edit.previous.Order
		// The new row is the previous row's parts followed by the added ones;
		// the previous row is overwritten, so its part index carries over.
		if index := edit.previous.partIndex; index != nil && edit.previousParts == len(edit.previous.Parts) {
			for _, part := range edit.row.Parts[len(edit.previous.Parts):] {
				index[part.Key] = append(index[part.Key], part.Text)
			}
			edit.row.partIndex = index
		}
		*edit.previous = edit.row
		row = edit.previous
		if row.Order != oldOrder {
			// Only an earlier borrowed selection changes group placement.
			sort.SliceStable(l.rows, func(i, j int) bool { return l.rows[i].Order < l.rows[j].Order })
		}
	} else {
		pos := sort.Search(len(l.rows), func(i int) bool { return l.rows[i].Order > row.Order })
		l.rows = append(l.rows, nil)
		copy(l.rows[pos+1:], l.rows[pos:])
		l.rows[pos] = row
	}
	if row.Group != "" {
		if l.groups == nil {
			l.groups = map[string]*prepareTurnMemoryReadingRow{}
		}
		l.groups[row.Group] = row
	}
	for _, part := range row.Parts {
		shared := prepareTurnMemorySharedPartIdentity(part)
		if shared.Key != "" && l.currentParts != nil && !l.currentParts[shared] {
			l.currentParts[shared] = true
			if l.currentLookup != nil {
				l.currentLookup.version++
			}
		}
	}
	return row.rendered
}

func (l *prepareTurnMemoryReadingLayout) texts() []string {
	lines := make([]string, 0, len(l.rows))
	for _, row := range l.rows {
		if row.rendered != "" {
			lines = append(lines, row.rendered)
		}
	}
	return lines
}
func prepareTurnMemoryCandidateRow(c prepareTurnPriorityMemoryCandidate, order int, ref string) prepareTurnMemoryReadingRow {
	return prepareTurnMemoryCandidateRowWithPlain(c, order, ref, "- "+c.RenderedText)
}

func prepareTurnMemoryCandidateRowWithParts(c prepareTurnPriorityMemoryCandidate, order int, ref, plain string, parts []*prepareTurnMemoryFormPart) prepareTurnMemoryReadingRow {
	row := prepareTurnMemoryReadingRow{Order: order, FactID: c.CanonicalFactID, Plain: plain}
	if c.Minimum != nil {
		row.Group, row.Header, row.Parts, row.Ref = c.Minimum.Group, strings.TrimSpace(prepareTurnMemorySourceHeading(c, true)+" "+c.Minimum.Heading), parts, ref
	}
	return row
}

// Project only at final assembly, before layout merging and char accounting.
// Summary forms copy these same parts, preserving their delivery overrides.
func prepareTurnMemoryDeliveryParts(parts []*prepareTurnMemoryFormPart) []*prepareTurnMemoryFormPart {
	return prepareTurnMemoryDeliveryPartsWith(parts, nil)
}

// prepareTurnMemoryDeliveryPartsWith is prepareTurnMemoryDeliveryParts.
// Parts are shared and never changed, so a part delivered with other text
// is a copy; delivered, when set, gives each part one copy for all forms.
func prepareTurnMemoryDeliveryPartsWith(parts []*prepareTurnMemoryFormPart, delivered map[*prepareTurnMemoryFormPart]*prepareTurnMemoryFormPart) []*prepareTurnMemoryFormPart {
	out := make([]*prepareTurnMemoryFormPart, 0, len(parts))
	for _, part := range parts {
		if part.DeliveryText != nil {
			text := *part.DeliveryText
			if text == "" {
				continue
			}
			if text != part.Text {
				copied := delivered[part]
				if copied == nil {
					value := *part
					value.Text = text
					copied = &value
					if delivered != nil {
						delivered[part] = copied
					}
				}
				part = copied
			}
		}
		out = append(out, part)
	}
	return out
}
