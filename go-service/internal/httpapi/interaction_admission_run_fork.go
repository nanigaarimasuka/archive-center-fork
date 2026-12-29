package httpapi

import (
	"crypto/sha256"
	"fmt"
	"strings"
)

// admitCriticInteractionLanesWithTrustedIdentities checks what the Critic
// found about how characters deal with each other against the text of the
// turn. What lacks a direction is dropped; what the text does not show is kept
// for review. It returns the extraction with the checked lists, and a trace.
func admitCriticInteractionLanesWithTrustedIdentities(raw map[string]any, userInput, assistantContent string, stableCharacterIdentities map[string]*interactionStableCharacterIdentity) (map[string]any, map[string]any) {
	if raw == nil {
		return raw, nil
	}
	source := strings.TrimSpace(userInput + "\n" + assistantContent)
	a := &interactionAdmission{
		raw: raw, source: source, sourceHash: fmt.Sprintf("%x", sha256.Sum256([]byte(source))),
		entities: interactionAdmissionEntitySurfaces(raw), rejected: map[string]int{},
	}
	out := make(map[string]any, len(raw)+8)
	for key, value := range raw {
		out[key] = value
	}
	out["interaction_events"] = a.admitEach("interaction_events", a.interactionEvent)
	// Preserve the broad relationship memory record. When it also has enough
	// directional structure, expose the same candidate to the typed lane; later
	// projection and prepare-turn selection remain the precision boundary.
	relationship := func(item map[string]any) (map[string]any, string) {
		return normalizeRelationshipObservation(item, raw, source, a.sourceHash, a.entities)
	}
	relationships := a.admitEach("relationship_observations", relationship)
	legacy := mapFromAny(raw["relationship_memory"])
	if len(legacy) > 0 {
		relationships = a.admit(relationships, legacy, relationship, "legacy_relationship_")
	}
	out["relationship_observations"] = relationships
	out["relationship_memory"] = legacy
	out["habit_observations"] = a.admitEach("habit_observations", func(item map[string]any) (map[string]any, string) {
		return normalizeHabitObservation(item, source, a.sourceHash, a.entities)
	})
	out["character_profile_observations"] = a.admitEach("character_profile_observations", func(item map[string]any) (map[string]any, string) {
		return normalizeCharacterProfileObservation(item, source, a.sourceHash, a.entities)
	})
	out["voice_observations"] = a.admitEach("voice_observations", func(item map[string]any) (map[string]any, string) {
		return normalizeVoiceObservation(item, raw, source, a.sourceHash, a.entities)
	})
	out["interaction_boundaries"] = a.admitEach("interaction_boundaries", a.boundary)

	userProfiles := normalizeUserInteractionProfiles(raw["user_interaction_profile"], source, a.sourceHash, a.reject, &a.seen, &a.kept)
	out["user_interaction_profile"] = userProfiles
	out["rp_character_profile"] = normalizeRPCharacterProfiles(raw["rp_character_profile"], source, a.sourceHash, a.entities, stableCharacterIdentities, a.reject, &a.seen, &a.kept)
	quarantined := quarantineUserProfileEvidenceFromInWorldLanes(out, userProfiles)
	a.countQuarantined(quarantined)
	out["kg_triples"] = sliceFromAny(out["kg_triples"])

	reasons := map[string]any{}
	for reason, count := range a.rejected {
		reasons[reason] = count
	}
	return out, map[string]any{
		"contract_version":              "interaction_admission.v1",
		"candidate_count":               a.seen,
		"kept_count":                    max(a.kept, 0),
		"user_profile_review_proposals": userProfiles,
		"user_profile_quarantine":       quarantined,
		"rp_profile_review_proposals":   uncommittedProfiles(out["rp_character_profile"]),
		"reasons":                       reasons,
	}
}

type interactionAdmission struct {
	raw                map[string]any // the Critic's extraction
	source, sourceHash string         // the text of the turn
	entities           map[string]map[string]bool
	seen, kept         int
	rejected           map[string]int // by reason
}

func (a *interactionAdmission) reject(reason string) { a.rejected[reason]++ }

// admitEach checks the items of a list. check returns the item to save, or the
// reason to drop it.
func (a *interactionAdmission) admitEach(list string, check func(map[string]any) (map[string]any, string)) []any {
	admitted := []any{}
	for _, item := range sliceFromAny(a.raw[list]) {
		admitted = a.admit(admitted, mapFromAny(item), check, "")
	}
	return admitted
}

func (a *interactionAdmission) admit(admitted []any, item map[string]any, check func(map[string]any) (map[string]any, string), reasonPrefix string) []any {
	a.seen++
	checked, reason := check(item)
	if reason != "" {
		a.reject(reasonPrefix + reason)
		return admitted
	}
	a.kept++
	return append(admitted, checked)
}

// reviewStates tells whether the evidence is in the text of the turn.
func (a *interactionAdmission) reviewStates(evidence string) (admission, review string) {
	if criticEvidenceOccursInSource(evidence, a.source) {
		return "committed", "source_observed"
	}
	return "review_required", "needs_review"
}

// firstField returns the first of the fields that is not blank.
func firstField(item map[string]any, names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(stringFromMap(item, name)); value != "" {
			return value
		}
	}
	return ""
}

func (a *interactionAdmission) interactionEvent(item map[string]any) (map[string]any, string) {
	actor := firstField(item, "actor", "source_entity")
	counterpart := firstField(item, "counterpart", "target_entity", "target")
	action := firstField(item, "action", "interaction", "summary")
	if actor == "" || counterpart == "" || action == "" {
		return nil, "interaction_direction_or_action_missing"
	}
	kind := firstField(item, "interaction_kind", "event_type")
	if kind == "" {
		kind = "interaction"
	}
	evidence := interactionAdmissionEvidence(item)
	admission, review := a.reviewStates(evidence)
	return map[string]any{
		"contract_version":       interactionEventContract,
		"actor":                  actor,
		"actor_expression":       firstField(item, "actor_expression"),
		"counterpart":            counterpart,
		"counterpart_expression": firstField(item, "counterpart_expression"),
		"action":                 action,
		"action_expression":      firstField(item, "action_expression"),
		"interaction_kind":       kind,
		"admission_state":        admission,
		"review_state":           review,
		"visibility":             normalizeInteractionVisibilityWithDefault(stringFromMap(item, "visibility"), "public"),
		"evidence_excerpt":       evidence,
		"source_hash":            a.sourceHash,
	}, ""
}

// boundary checks what someone does or does not allow another to do.
func (a *interactionAdmission) boundary(item map[string]any) (map[string]any, string) {
	actor := firstField(item, "actor")
	counterpart := firstField(item, "counterpart", "target_entity")
	actionScope := firstField(item, "action_scope", "scope")
	if actor == "" || counterpart == "" || actionScope == "" {
		return nil, "boundary_direction_or_scope_missing"
	}
	effectiveScope := strings.ToLower(firstField(item, "effective_scope"))
	if effectiveScope == "" {
		effectiveScope = "event"
	}
	evidence := interactionAdmissionEvidence(item)
	admission, review := a.reviewStates(evidence)
	visibility, support, disposition := interactionSourceBoundVisibility(item, evidence, "owner_private")
	boundary := map[string]any{
		"contract_version":           interactionBoundaryContract,
		"actor":                      actor,
		"actor_expression":           firstField(item, "actor_expression"),
		"counterpart":                counterpart,
		"counterpart_expression":     firstField(item, "counterpart_expression"),
		"action_scope":               actionScope,
		"action_scope_expression":    firstField(item, "action_scope_expression"),
		"decision":                   strings.ToLower(firstField(item, "decision", "boundary_state")),
		"decision_expression":        firstField(item, "decision_expression", "boundary_expression"),
		"support_kind":               strings.ToLower(firstField(item, "support_kind")),
		"admission_state":            admission,
		"review_state":               review,
		"effective_scope":            effectiveScope,
		"effective_scope_expression": firstField(item, "effective_scope_expression"),
		"effective_time":             normalizePreciseMemoryValue(item["effective_time"]),
		"effective_time_expression":  firstField(item, "effective_time_expression"),
		"visibility":                 visibility,
		"visibility_disposition":     disposition,
		"evidence_excerpt":           evidence,
		"source_hash":                a.sourceHash,
	}
	if len(support) > 0 {
		boundary["public_visibility_support"] = support
	}
	return boundary, ""
}

// countQuarantined takes back the items that turned out to be about the user
// and not about a character.
func (a *interactionAdmission) countQuarantined(byList map[string]int) {
	for list, count := range byList {
		a.rejected["user_profile_shared_evidence_quarantined:"+list] += count
		switch list {
		case "interaction_events", "relationship_observations", "interaction_boundaries", "habit_observations", "character_profile_observations", "voice_observations", "rp_character_profile":
			a.kept -= count
		}
	}
}

func uncommittedProfiles(profiles any) []any {
	waiting := []any{}
	for _, raw := range sliceFromAny(profiles) {
		if profile := mapFromAny(raw); stringFromMap(profile, "admission_state") != "committed" {
			waiting = append(waiting, profile)
		}
	}
	return waiting
}
