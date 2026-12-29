package httpapi

import (
	"slices"
)

// interactionPreciseSource tells how the items of one list of an extraction
// become precise memory candidates.
type interactionPreciseSource struct {
	list, kind, subtype string
	// An item needs all of these fields, and one of needsAny if there are any.
	needs, needsAny []string
	// roles are the fields naming the people of the memory; a role without a
	// name is left out, the others are required.
	roles map[string]string
	// payload are the fields kept, besides those every payload has.
	payload                                   []string
	truthScope, epistemicMode, authorityClass string
	// The states of an item that has none; onlyDefaults ignores the item's own.
	admission, review, visibility string
	onlyDefaults                  bool
	// finish, if set, fills in what only this list has.
	finish func(candidate *preciseMemoryCandidate, item map[string]any)
}

var interactionCommonPayload = []string{"contract_version", "admission_state", "review_state", "visibility", "source_hash"}

var interactionPreciseSources = []interactionPreciseSource{
	{
		list: "interaction_events", kind: "event", subtype: "atomic_interaction",
		needs:      []string{"actor", "counterpart", "action"},
		roles:      map[string]string{"actor": "actor", "affected": "counterpart"},
		payload:    []string{"actor", "actor_expression", "counterpart", "counterpart_expression", "action", "action_expression", "interaction_kind"},
		truthScope: "source_occurrence", epistemicMode: "direct", authorityClass: "objective_world_state",
		admission: "review_required", review: "needs_review",
	},
	{
		list: "relationship_observations", kind: "observation", subtype: "relationship_observation",
		needs: []string{"source_entity", "target_entity", "observation"},
		roles: map[string]string{"actor": "source_entity", "affected": "target_entity"},
		payload: []string{
			"source_entity", "source_entity_expression", "target_entity", "target_entity_expression", "domain", "domain_expression",
			"observation", "support_kind", "magnitude", "magnitude_expression", "duration", "duration_expression",
			"public_visibility_support", "visibility_disposition",
		},
		truthScope: "source_scoped", epistemicMode: "direct", authorityClass: "subjective_episodic",
		admission: "committed", review: "source_observed", finish: finishRelationshipObservation,
	},
	{
		list: "habit_observations", kind: "observation", subtype: "habit_observation",
		needs: []string{"subject_entity", "behavior_key"},
		roles: map[string]string{"subject": "subject_entity", "affected": "counterpart"},
		payload: []string{
			"subject_entity", "subject_entity_expression", "behavior_key", "behavior_expression", "observation_kind",
			"context_key", "context_expression", "counterpart", "counterpart_expression",
			"public_visibility_support", "visibility_disposition",
		},
		truthScope: "support_only", epistemicMode: "direct", authorityClass: "support_hypothesis",
		admission: "committed", review: "source_observed",
	},
	{
		list: "character_profile_observations", kind: "observation", subtype: "character_profile",
		needs: []string{"subject_entity", "trait_key"},
		roles: map[string]string{"subject": "subject_entity", "affected": "counterpart"},
		payload: []string{
			"subject_entity", "subject_entity_expression", "profile_section", "trait_domain", "trait_key", "supported_expression",
			"observation_kind", "context_key", "context_expression", "counterpart", "counterpart_expression",
			"public_visibility_support", "visibility_disposition",
		},
		truthScope: "support_only", epistemicMode: "direct", authorityClass: "support_hypothesis",
		admission: "committed", review: "source_observed",
	},
	{
		list: "voice_observations", kind: "observation", subtype: "voice_behavior",
		needs: []string{"subject_entity", "principle_key"},
		roles: map[string]string{"subject": "subject_entity", "affected": "counterpart"},
		payload: []string{
			"subject_entity", "subject_entity_expression", "trait_domain", "principle_key", "observation_kind", "utterance_expression",
			"context_key", "context_expression", "counterpart", "counterpart_expression",
			"state_modulation_key", "state_modulation_expression", "public_visibility_support", "visibility_disposition",
		},
		truthScope: "support_only", epistemicMode: "direct", authorityClass: "support_hypothesis",
		admission: "committed", review: "source_observed",
	},
	{
		list: "interaction_boundaries", kind: "boundary", // the decision is the subtype
		needs: []string{"actor", "counterpart", "action_scope"},
		roles: map[string]string{"actor": "actor", "affected": "counterpart"},
		payload: []string{
			"actor", "actor_expression", "counterpart", "counterpart_expression", "action_scope", "action_scope_expression",
			"decision", "decision_expression", "support_kind", "effective_scope", "effective_scope_expression",
			"effective_time", "effective_time_expression", "public_visibility_support", "visibility_disposition",
		},
		truthScope: "actor_scoped", epistemicMode: "explicit_boundary", authorityClass: "subjective_episodic",
		admission: "committed", review: "source_observed", finish: finishInteractionBoundary,
	},
	{
		list: "user_interaction_profile", kind: "profile", subtype: "user_interaction",
		needs:      []string{"profile_key", "value"},
		payload:    []string{"namespace", "profile_key", "profile_key_expression", "value", "value_expression"},
		truthScope: "user_ooc", epistemicMode: "explicit_ooc_setting", authorityClass: "ooc_meta",
		admission: "review_required", review: "needs_review", visibility: "user_private", onlyDefaults: true,
	},
	{
		list: "rp_character_profile", kind: "profile", subtype: "rp_character",
		needs: []string{"character"}, needsAny: []string{"profile_key", "value"},
		roles:      map[string]string{"subject": "character"},
		payload:    []string{"namespace", "character", "character_expression", "profile_key", "value", "value_expression", "identity_proof"},
		truthScope: "character_scoped", epistemicMode: "direct", authorityClass: "subjective_episodic",
		admission: "committed", review: "source_observed",
	},
}

func finishRelationshipObservation(candidate *preciseMemoryCandidate, item map[string]any) {
	domain := stringFromMap(item, "domain")
	if domain != "" {
		candidate.subtype = "relationship_" + domain
	}
	candidate.relationshipKey = comparableEntityKey(stringFromMap(item, "source_entity")) + "->" +
		comparableEntityKey(stringFromMap(item, "target_entity")) + "/" + domain
	// A blank expression says nothing without its value.
	for _, field := range []string{"magnitude", "duration"} {
		if _, exists := item[field]; !exists && stringFromMap(item, field+"_expression") == "" {
			delete(candidate.payload, field+"_expression")
		}
	}
}

func finishInteractionBoundary(candidate *preciseMemoryCandidate, item map[string]any) {
	candidate.subtype = stringFromMap(item, "decision")
	candidate.relationshipKey = interactionBoundaryKey(item)
}

// interactionAdmissionPreciseMemoryCandidates reads the precise memories of
// the admitted interactions, observations, boundaries and profiles.
func interactionAdmissionPreciseMemoryCandidates(extraction map[string]any) []preciseMemoryCandidate {
	out := []preciseMemoryCandidate{}
	for i := range interactionPreciseSources {
		source := &interactionPreciseSources[i]
		for _, raw := range sliceFromAny(extraction[source.list]) {
			if item := mapFromAny(raw); source.complete(item) {
				out = append(out, source.candidate(item))
			}
		}
	}
	return out
}

func (source *interactionPreciseSource) complete(item map[string]any) bool {
	blank := func(field string) bool { return stringFromMap(item, field) == "" }
	if slices.ContainsFunc(source.needs, blank) {
		return false
	}
	return len(source.needsAny) == 0 || slices.ContainsFunc(source.needsAny, func(field string) bool { return !blank(field) })
}

func (source *interactionPreciseSource) candidate(item map[string]any) preciseMemoryCandidate {
	candidate := preciseMemoryCandidate{
		kind: source.kind, subtype: source.subtype, excerpt: interactionAdmissionEvidence(item),
		payload:    preciseMemorySemanticPayload(item, slices.Concat(interactionCommonPayload, source.payload)),
		confidence: 1, truthScope: source.truthScope, epistemicMode: source.epistemicMode, authorityClass: source.authorityClass,
		admissionState: source.admission, reviewState: source.review, visibility: source.visibility,
		surfaces: map[string]string{}, requiredRoles: map[string]bool{},
	}
	if !source.onlyDefaults {
		candidate.admissionState = extractionFirstNonEmpty(stringFromMap(item, "admission_state"), source.admission)
		candidate.reviewState = extractionFirstNonEmpty(stringFromMap(item, "review_state"), source.review)
		candidate.visibility = normalizeInteractionVisibility(stringFromMap(item, "visibility"))
	}
	for role, field := range source.roles {
		if name := stringFromMap(item, field); name != "" {
			candidate.surfaces[role], candidate.requiredRoles[role] = name, true
		}
	}
	if source.finish != nil {
		source.finish(&candidate, item)
	}
	return candidate
}
