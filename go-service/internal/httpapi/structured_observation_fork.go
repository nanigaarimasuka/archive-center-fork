package httpapi

import "strings"

// structuredObservation is one observation the critic recorded with named
// fields: who, about whom, where, and what.
type structuredObservation struct {
	item            map[string]any
	sourceKey       string // the list of the summary it is from
	subject, target string
	fieldKey        string // the trait, state or thread it is about
	detail          string // the observation in words
}

// prepareTurnPriorityStructuredMemoryItemFacts turns an observation into the
// facts a recall chooses from, one for each sentence.
func prepareTurnPriorityStructuredMemoryItemFacts(sourceKey string, raw any) []prepareTurnPriorityMemoryFact {
	item := mapFromAny(raw)
	if len(item) == 0 {
		return prepareTurnPriorityNaturalFacts("", strings.TrimSpace(extractionStringFromAny(raw)))
	}
	observation := structuredObservation{
		item: item, sourceKey: sourceKey,
		subject:  firstField(item, "subject_entity", "subject", "actor", "character_name", "character", "entity", "name", "subject_name", "source_entity", "owner_entity_name", "owner_entity_key"),
		target:   firstField(item, "target_entity", "target", "counterpart"),
		fieldKey: firstField(item, "state_slot", "trait_key", "principle_key", "behavior_key", "profile_key", "thread_key", "key"),
	}
	if observation.detail = observation.words(); observation.detail == "" {
		return nil
	}
	facts := observation.facts()
	observation.attachReading(facts)
	return facts
}

// words finds what the observation says: its text, else its field and value,
// else the quote it rests on.
func (o *structuredObservation) words() string {
	if text := firstField(o.item, "summary", "description", "change", "observation", "event", "action", "supported_expression", "utterance_expression",
		"state_expression", "condition", "condition_label", "title", "value_expression", "memory_text", "text"); text != "" {
		return text
	}
	if o.sourceKey == "interaction_boundaries" {
		scope, decision := stringFromMap(o.item, "action_scope"), stringFromMap(o.item, "decision")
		if scope != "" || decision != "" {
			return strings.TrimSpace(scope + ": " + decision)
		}
	}
	value := ""
	for _, field := range []string{"value", "status", "state"} {
		if value = strings.TrimSpace(prepareTurnPriorityScalarText(o.item[field])); value != "" {
			break
		}
	}
	switch {
	case o.fieldKey != "" && value != "":
		return o.fieldKey + ": " + value
	case o.fieldKey != "" || value != "":
		return o.fieldKey + value
	default:
		return stringFromMap(o.item, "evidence_excerpt")
	}
}

func (o *structuredObservation) facts() []prepareTurnPriorityMemoryFact {
	item := o.item
	who := o.subject
	if who != "" && o.target != "" {
		who += " → "
	}
	who += o.target
	allowedViewers := stringsFromAny(item["allowed_viewers"])
	if len(allowedViewers) == 0 {
		allowedViewers = stringsFromAny(mapFromAny(item["knowledge_scope"])["known_by"])
	}
	identity := o.fieldKey
	if identity == "" {
		identity = firstField(item, "event_id", "occurrence_id", "state_claim_id", "source_occurrence_id", "id")
	}
	shared := prepareTurnPriorityMemoryFact{
		KnowledgeBoundaries: prepareTurnOwnKnowledgeBoundary(item),
		LifecycleKey:        normalizeNarrativeLifecycleKey(stringFromMap(item, "lifecycle_key")),
		LifecycleTransition: normalizeNarrativeTransition(stringFromMap(item, "transition")),
		StateSlot:           stringFromMap(item, "state_slot"),
		EntitySurface:       o.subject,
		Structured:          true,
		SpeakerSurface:      extractionFirstNonEmpty(firstField(item, "speaker_name", "speaker", "actor_name", "actor"), o.subject),
		LocationSurface:     firstField(item, "location", "location_name", "place", "scene_location", "current_location"),
		StorylineSurface:    firstField(item, "storyline", "storyline_name", "arc", "arc_name", "plotline", "objective", "goal"),
		Visibility:          stringFromMap(item, "visibility"),
		PerspectiveOwner:    firstField(item, "perspective_owner", "owner_entity_name", "owner_entity_key", "owner"),
	}
	parts := prepareTurnPriorityNaturalSentenceParts(o.detail)
	facts := make([]prepareTurnPriorityMemoryFact, 0, len(parts))
	for _, part := range parts {
		fact := shared
		fact.ExplicitRefs = prepareTurnKnowledgeRefs(item)
		fact.AllowedViewers = append([]string(nil), allowedViewers...)
		fact.Text = strings.TrimSpace(part)
		if o.subject != "" && !prepareTurnRecallContainsAnchor(fact.Text, o.subject) {
			fact.Text = who + ": " + fact.Text
		}
		fact.ValueKey = collapseTextKey(part)
		partIdentity := identity
		if identity == "" || len(parts) > 1 {
			partIdentity = strings.TrimSpace(identity + "\x1f" + fact.ValueKey)
		}
		fact.FamilyKey = collapseTextKey(strings.Join([]string{o.sourceKey, o.subject, o.target, partIdentity}, "\x1f"))
		if fact.FamilyKey == "" {
			fact.FamilyKey = collapseTextKey(fact.Text)
		}
		facts = append(facts, fact)
	}
	return facts
}

// attachReading keeps the original expression and its explicit qualifiers
// together when there is more to read than one fact. The producer defines one
// observation here; no relation to others of the turn is inferred.
func (o *structuredObservation) attachReading(facts []prepareTurnPriorityMemoryFact) {
	parts := []*prepareTurnMemoryPart{}
	add := func(key, text string) {
		if text != "" && !strings.Contains(o.detail, text) {
			parts = append(parts, &prepareTurnMemoryPart{Key: key, Label: key, Value: text})
		}
	}
	add("subject", o.subject)
	add("target", o.target)
	factTexts := make([]string, 0, len(facts))
	for _, fact := range facts {
		factTexts = append(factTexts, fact.Text)
	}
	parts = append(parts, &prepareTurnMemoryPart{Key: "expression", Label: o.sourceKey, Value: o.detail, FactTexts: factTexts})
	for _, field := range []string{"scope", "scope_name", "condition", "conditions", "exception", "exceptions", "restriction", "restrictions", "when", "unless", "knowledge_scope", "context_expression", "counterpart_expression", "location", "scene_location"} {
		add(field, prepareTurnPriorityScalarText(o.item[field]))
	}
	if len(facts) < 2 && len(parts) < 2 {
		return
	}
	reading := &prepareTurnMemoryContext{Path: "/" + o.sourceKey, Parts: parts}
	for i := range facts {
		facts[i].Reading = reading
		facts[i].SourcePath = "/" + o.sourceKey + "/expression"
	}
}
