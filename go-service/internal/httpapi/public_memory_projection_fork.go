package httpapi

import (
	"slices"
	"strings"
)

var (
	// publicItemKeys hold lists of items that are each public or private.
	publicItemKeys = []string{
		// how characters treat each other
		"interaction_events", "relationship_observations", "interaction_boundaries", "habit_observations",
		"character_profile_observations", "voice_observations", "rp_character_profile",
		// what is the case
		"character_deltas", "pending_threads", "world_rules", "reversible_states",
		"physical_conditions", "entity_conditions", "narrative_events", "state_claims",
	}
	// privateItemKeys hold what only some know. Beside any of it a free-form
	// summary of the turn may tell it.
	privateItemKeys = []string{
		"belief_updates", "protected_secrets", "character_identity_accuracy",
		"subjective_entity_memories", "user_interaction_profile", "body_events",
	}
	// notProjectedAsIs is what buildPublicMemoryProjection leaves out or
	// projects in its own way. The import provenance stays canonical; its
	// turn_summary gets the same handling as that of every other memory.
	notProjectedAsIs = setOf(append(append([]string{
		"hypamemory_import", "turn_summary", "summary", "scene_summary",
		"core_meaning", "emotional_shift", "evidence_excerpts",
	}, publicItemKeys...), privateItemKeys...))
	// publicMemorySettings describe a memory and are not a memory themselves.
	publicMemorySettings = setOf([]string{
		"importance_score", "emotional_intensity", "narrative_significance", "language_context",
		"memory_write_contract", "archive_hint", "temporal_context",
	})
)

func setOf(keys []string) map[string]bool {
	set := make(map[string]bool, len(keys))
	for _, key := range keys {
		set[key] = true
	}
	return set
}

// buildPublicMemoryProjection is shared by fresh admission, legacy reindex,
// /search, and prepare-turn general recall. storedEvidence is the canonical
// Memory.Evidence JSON when rebuilding an existing row; fresh admission may
// pass an empty string because grounded evidence_excerpts are already present
// in extraction.
func buildPublicMemoryProjection(extraction map[string]any, storedEvidence string, content ...string) publicMemoryProjection {
	projected := map[string]any{}
	if len(extraction) == 0 {
		return publicMemoryProjection{Extraction: projected}
	}
	privateEvidence := memoryPerspectiveEvidenceScopeFromStored(extraction, storedEvidence)
	if len(content) > 0 {
		privateEvidence, _ = memoryAdmissionPerspectiveEvidenceScope(extraction, content...)
	}

	found := projectPublicItems(projected, extraction, privateEvidence)
	for key, value := range extraction {
		if notProjectedAsIs[key] {
			continue
		}
		if clean, ok := publicMemoryProjectionValue(value, privateEvidence); ok {
			projected[key] = clean
			found = found || !publicMemorySettings[key]
		}
	}
	// A mixed turn's free-form summary can blend public and private facts, so
	// it is rebuilt from the public items.
	summary := ""
	if !mayTellPrivateFacts(extraction) {
		summary = memorySummaryFromParsed(extraction)
	}
	if summary == "" {
		summary = publicMemoryProjectionNarrativeSummary(projected)
	}
	if summary != "" {
		projected["turn_summary"] = summary
		found = true
	}

	evidence := publicEvidenceExcerpts(extraction, storedEvidence, privateEvidence)
	if len(evidence) > 0 {
		projected["evidence_excerpts"] = slices.Clone(evidence)
		// These excerpts already passed the existing item-level public projection.
		// An absent mixed free-form summary must not hide their aggregate memory.
		if memorySummaryFromParsed(projected) == "" {
			projected["turn_summary"] = strings.Join(evidence, " ")
		}
	}
	summary = memorySummaryFromParsed(projected)
	searchText := buildMemorySearchText(summary, evidence, memorySearchAliasesFromExtraction(projected), completeTurnLanguageContextFromExtraction(projected))
	return publicMemoryProjection{
		Extraction: projected,
		SearchText: searchText,
		Eligible:   strings.TrimSpace(searchText.Text) != "" && (found || summary != "" || len(evidence) > 0),
	}
}

// projectPublicItems copies the public items of each list, each without what
// is private in it, and tells whether there are any.
func projectPublicItems(projected, extraction map[string]any, privateEvidence memoryPerspectiveEvidenceScope) (found bool) {
	for _, key := range publicItemKeys {
		items := []any{}
		for _, raw := range sliceFromAny(extraction[key]) {
			item := publicMemoryProjectionCitationItem(mapFromAny(raw), extraction, privateEvidence)
			if clean, ok := publicMemoryProjectionValue(item, privateEvidence); ok {
				items = append(items, clean)
			}
		}
		if len(items) > 0 {
			projected[key] = items
			found = true
		}
	}
	return found
}

func mayTellPrivateFacts(extraction map[string]any) bool {
	for _, key := range privateItemKeys {
		if len(sliceFromAny(extraction[key])) > 0 {
			return true
		}
	}
	for _, key := range publicItemKeys {
		for _, raw := range sliceFromAny(extraction[key]) {
			if publicMemoryProjectionHasScopedMaterial(mapFromAny(raw)) {
				return true
			}
		}
	}
	return false
}

func publicEvidenceExcerpts(extraction map[string]any, storedEvidence string, privateEvidence memoryPerspectiveEvidenceScope) []string {
	public := []string{}
	for _, excerpts := range []any{extraction["evidence_excerpts"], parseJSONMapShared(storedEvidence)["evidence_excerpts"]} {
		for _, excerpt := range memorySearchStringValues(excerpts) {
			if !memoryAdmissionPerspectiveEvidenceContains(privateEvidence, excerpt) {
				public = appendUniqueMemorySearchText(public, excerpt)
			}
		}
	}
	return public
}
