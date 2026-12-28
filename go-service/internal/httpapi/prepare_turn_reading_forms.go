package httpapi

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
)

type prepareTurnMemoryReadingSource struct {
	Ref, Occurrence, Parent, Lane, Visibility, Owner, Viewers string
	Turn                                                      int
}

func prepareTurnMemorySourceKey(c *prepareTurnPriorityMemoryCandidate) prepareTurnMemoryReadingSource {
	// Same source in another lane/holder remains a separate reading occurrence.
	return prepareTurnMemoryReadingSource{c.SourceRef, c.SourceOccurrence, c.ParentLineText, c.Lane, c.Visibility, c.PerspectiveOwner, strings.Join(c.AllowedViewers, "\x1f"), c.SourceTurn}
}

type prepareTurnMemoryGroupKey struct {
	Source prepareTurnMemoryReadingSource
	Path   string
}
type prepareTurnMemoryFormKey struct {
	Group      string
	Content    [32]byte
	References string
}

// prepareTurnReadingSourceRefs is one source of the candidates: the fact each
// of its texts belongs to, and the prefix its own parts' shared keys get.
type prepareTurnReadingSourceRefs struct {
	key       prepareTurnMemoryReadingSource
	hasForm   bool
	factIDs   map[string]string
	keyPrefix string
}

// prepareTurnReadingSources returns the candidates' sources and each
// candidate's index among them, or nil when no candidate has a reading.
func prepareTurnReadingSources(candidates []prepareTurnPriorityMemoryCandidate) ([]*prepareTurnReadingSourceRefs, []int32) {
	sources, sourceOf := []*prepareTurnReadingSourceRefs{}, make([]int32, len(candidates))
	ids := map[prepareTurnMemoryReadingSource]int32{}
	found := false
	last := prepareTurnMemoryReadingSource{}
	for i := range candidates {
		key := prepareTurnMemorySourceKey(&candidates[i])
		if i > 0 && key == last { // facts of one source mostly follow each other
			sourceOf[i] = sourceOf[i-1]
		} else {
			id, ok := ids[key]
			if !ok {
				id = int32(len(sources))
				ids[key] = id
				sources = append(sources, &prepareTurnReadingSourceRefs{key: key, factIDs: map[string]string{}})
			}
			sourceOf[i], last = id, key
		}
		if candidates[i].Reading != nil {
			sources[sourceOf[i]].hasForm, found = true, true
		}
	}
	if !found {
		return nil, nil
	}
	for i := range candidates {
		if source := sources[sourceOf[i]]; source.hasForm {
			source.factIDs[candidates[i].CompleteText] = candidates[i].CanonicalFactID
		}
	}
	prepareTurnParallelFor(len(sources), func(i int) {
		if sources[i].hasForm {
			shared := sources[i].key
			shared.Lane = ""
			encoded, _ := json.Marshal(shared)
			sources[i].keyPrefix = fmt.Sprintf("@source/%x/", sha256.Sum256(encoded))
		}
	})
	return sources, sourceOf
}

// prepareTurnReadingPartText is a part as Go and AI selection read it.
func prepareTurnReadingPartText(p *prepareTurnMemoryPart) string {
	switch p.Label {
	case "":
		return p.Value
	case "source-relative time (last confirmed clock; read only)", "state time (read only)":
		return storyTimePromptReading(parseJSONMapShared(p.Value)) // read only
	case "schedule reading (read only)":
		return storyTimePromptSchedule(parseJSONMapShared(p.Value))
	}
	return p.Label + ": " + p.Value
}

// prepareTurnReadingPartDelivery is the text the final prompt shows for a
// part, or nil when it shows the reading text.
func prepareTurnReadingPartDelivery(p *prepareTurnMemoryPart) *string {
	delivery, display := prepareTurnMemoryPartDisplay(*p)
	if !display {
		return &delivery
	}
	if delivery == p.Value && p.DeliveryLabel == "" {
		return nil
	}
	label := p.Label
	if p.DeliveryLabel != "" {
		label = p.DeliveryLabel
	}
	if label != "" {
		delivery = label + ": " + delivery
	}
	return &delivery
}

// prepareTurnFormPartMemo keeps the form parts that depend only on their
// reading part: every form that has the part shares them.
type prepareTurnFormPartMemo map[*prepareTurnMemoryPart]*prepareTurnMemoryFormPart

// prepareTurnBuildReadingForm builds the form of a candidate's reading, and
// the values its meaning joins.
func prepareTurnBuildReadingForm(reading *prepareTurnMemoryContext, group string, source *prepareTurnReadingSourceRefs, memo prepareTurnFormPartMemo) (*prepareTurnMemoryForm, prepareTurnReadingValues) {
	form := &prepareTurnMemoryForm{Group: group, partsText: true}
	path := reading.Path
	if reading.DisplayPath != "" {
		path = reading.DisplayPath
	}
	form.Heading = strings.TrimSpace(reading.Label)
	if path != "" && path != "/" {
		form.Heading = strings.TrimSpace(form.Heading + " [" + path + "]")
	}
	run, runAt := reading.linkedRun()
	if run != nil && !run.separable {
		run = nil
	}
	own := len(reading.Parts)
	if run != nil {
		own -= len(run.parts)
	}
	values := prepareTurnReadingValues{own: make([]string, 0, own)}
	form.Parts = make([]*prepareTurnMemoryFormPart, 0, len(reading.Parts))
	seenRefs := map[string]bool{}
	for i := 0; i < len(reading.Parts); i++ {
		if run != nil && i == runAt {
			form.linked, form.linkedAt = run, len(form.Parts)
			form.Parts = append(form.Parts, run.forms().form...)
			values.linked, values.at = run, len(values.own)
			i += len(run.parts) - 1
			continue
		}
		p := reading.Parts[i]
		// Preprocessing reads and budgets the original candidate form.
		// Final-prompt cleanup must not expand its candidate packet.
		values.own = append(values.own, p.Value)
		if p.Label == "source_session_id" {
			continue
		}
		if same := memo[p]; same != nil {
			form.Parts = append(form.Parts, same)
			continue
		}
		part := &prepareTurnMemoryFormPart{Key: p.Key, Text: prepareTurnReadingPartText(p), DeliveryText: prepareTurnReadingPartDelivery(p)}
		if prepareTurnMemoryPartKeyIsIdentity(p.Key) {
			if len(p.FactTexts) == 0 {
				memo[p] = part
			}
		} else {
			// Linked state parts are identified by their key; only the others
			// need the source-scoped key.
			part.SharedKey = source.keyPrefix + p.Key
		}
		for _, factText := range p.FactTexts {
			if ref := source.factIDs[factText]; ref != "" {
				part.Refs = append(part.Refs, ref)
				if !seenRefs[ref] {
					seenRefs[ref] = true
					form.Refs = append(form.Refs, ref)
				}
			}
		}
		form.Parts = append(form.Parts, part)
	}
	if len(form.Parts) == 0 {
		form.Parts = nil // as when parts were only appended
	}
	form.meaning = newPrepareTurnReadingMeaning(values)
	form.Meaning = form.meaning.token
	form.Chars = prepareTurnMemoryFormChars(form)
	return form, values
}

// primeScores, when given, fills relevance's memo for the reading meanings
// ahead of the serial scoring loop.
func prepareTurnBuildReadingForms(candidates []prepareTurnPriorityMemoryCandidate, relevance func(string) float64, preparation *prepareTurnRequestPreparation, primeScores ...func([]string)) {
	defer preparation.measurement().start("assembly.reading_forms").end()
	sources, sourceOf := prepareTurnReadingSources(candidates)
	if sources == nil {
		return
	}
	groups := map[prepareTurnMemoryGroupKey]string{}
	forms := map[prepareTurnMemoryFormKey]*prepareTurnMemoryForm{}
	if preparation != nil {
		groups, forms = preparation.readingGroups, preparation.readingForms
	}
	prepareTurnAddReadingGroups(candidates, sources, sourceOf, groups)
	// Keys are resolved in candidate order. A form the request does not have
	// yet is built once, from its first candidate; builds are independent of
	// each other and run concurrently.
	type newForm struct {
		key    prepareTurnMemoryFormKey
		source int
		form   *prepareTurnMemoryForm
		values prepareTurnReadingValues
	}
	var created []newForm
	createdIndex := map[prepareTurnMemoryFormKey]int{}
	formOf := make([]int, len(candidates)) // -1: no reading, >= 0: created index
	knownForm := make([]*prepareTurnMemoryForm, len(candidates))
	for i := range candidates {
		formOf[i] = -1
		c := &candidates[i]
		if c.Reading == nil {
			continue
		}
		source := sources[sourceOf[i]]
		group := prepareTurnMemoryGroupKey{source.key, c.Reading.Path}
		groupID := groups[group]
		formKey := prepareTurnMemoryFormKey{groupID, preparation.readingFingerprint(c.Reading), c.Reading.references(source.factIDs)}
		if form := forms[formKey]; form != nil {
			knownForm[i] = form
			continue
		}
		index, ok := createdIndex[formKey]
		if !ok {
			index = len(created)
			createdIndex[formKey] = index
			created = append(created, newForm{key: formKey, source: i})
		}
		formOf[i] = index
	}
	memos := sync.Pool{New: func() any { return prepareTurnFormPartMemo{} }}
	prepareTurnParallelFor(len(created), func(index int) {
		memo := memos.Get().(prepareTurnFormPartMemo)
		defer memos.Put(memo)
		n := &created[index]
		n.form, n.values = prepareTurnBuildReadingForm(candidates[n.source].Reading, n.key.Group, sources[sourceOf[n.source]], memo)
	})
	meanings := make([]prepareTurnJoinedLexicalText, len(created))
	for index, item := range created {
		forms[item.key] = item.form
		meanings[index] = prepareTurnJoinedLexicalText{joined: item.form.Meaning, values: item.values}
	}
	preparation.primeJoinedLexicalTexts(meanings)
	for i := range candidates {
		if formOf[i] >= 0 {
			knownForm[i] = created[formOf[i]].form
		}
	}
	if len(primeScores) > 0 {
		texts := make([]string, 0, len(candidates))
		for _, form := range knownForm {
			if form != nil {
				texts = append(texts, form.Meaning)
			}
		}
		primeScores[0](texts)
	}
	for i := range candidates {
		form := knownForm[i]
		if form == nil {
			continue
		}
		c := &candidates[i]
		c.Minimum = form
		c.ContextRelevance = relevance(form.Meaning)
		c.Relevance = math.Max(c.OriginalRelevance, c.ContextRelevance)
		c.FinalScore = c.weightedScore()
	}
	prepareTurnScoreReadingGroups(candidates)
}

// prepareTurnAddReadingGroups gives the readings' new groups their ids.
func prepareTurnAddReadingGroups(candidates []prepareTurnPriorityMemoryCandidate, sources []*prepareTurnReadingSourceRefs, sourceOf []int32, groups map[prepareTurnMemoryGroupKey]string) {
	added := []prepareTurnMemoryGroupKey{}
	for i := range candidates {
		if candidates[i].Reading == nil {
			continue
		}
		group := prepareTurnMemoryGroupKey{sources[sourceOf[i]].key, candidates[i].Reading.Path}
		if _, known := groups[group]; !known {
			groups[group] = ""
			added = append(added, group)
		}
	}
	ids := make([]string, len(added))
	prepareTurnParallelFor(len(added), func(i int) {
		encoded, _ := json.Marshal(added[i])
		ids[i] = fmt.Sprintf("%x", sha256.Sum256(encoded))
	})
	for i, group := range added {
		groups[group] = ids[i]
	}
}

// references is the reading's part of its form's key that its contents do not
// give: a discovery may add a reference that was missing, so the key has the
// ordered facts its parts are bound to. A separable run binds none.
func (c *prepareTurnMemoryContext) references(factIDs map[string]string) string {
	run, runAt := c.linkedRun()
	var bindings strings.Builder
	for i := 0; i < len(c.Parts); i++ {
		if run != nil && run.separable && i == runAt {
			i += len(run.parts) - 1
			continue
		}
		for _, text := range c.Parts[i].FactTexts {
			bindings.WriteString(factIDs[text])
			bindings.WriteByte('\x1f')
		}
	}
	return bindings.String()
}
