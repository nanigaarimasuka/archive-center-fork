package httpapi

import (
	"maps"
	"strings"
)

// protectedLane is a list of private things in what the critic found. An entry
// counts only when it names both what is asked for by first and by second.
type protectedLane struct {
	key           string
	first, second []string
	notObject     string
	incomplete    string
}

const subjectiveMemoryLane = "subjective_entity_memories"

var protectedLanes = []protectedLane{
	{
		key:       "protected_secrets",
		first:     []string{"owner", "owner_entity_name", "character_name"},
		second:    []string{"summary", "memory_text", "secret_summary", "text"},
		notObject: "protected_secret_not_object", incomplete: "protected_secret_identity_or_summary_missing",
	},
	{
		key:       subjectiveMemoryLane,
		first:     []string{"owner_entity_name", "owner_entity_key", "entity_name", "name"},
		second:    []string{"memory_text", "subjective_memory", "recollection", "interpretation", "summary"},
		notObject: "subjective_memory_not_object", incomplete: "protected_subjective_identity_or_text_missing",
	},
	{
		key:       "character_identity_accuracy",
		first:     []string{"surface_identity_name", "public_identity_name", "alias_name"},
		second:    []string{"true_identity_name", "canonical_entity_name", "real_identity_name"},
		notObject: "protected_identity_not_object", incomplete: "protected_identity_mapping_incomplete",
	},
}

// keep returns the complete entries, and counts why the others are left out.
func (lane protectedLane) keep(values []any, reasons map[string]any) []any {
	kept := make([]any, 0, len(values))
	for _, value := range values {
		item, _ := value.(map[string]any)
		if item == nil {
			countReason(reasons, lane.notObject, 1)
			continue
		}
		if lane.key == subjectiveMemoryLane {
			normalizeSubjectiveEntityMemoryProtection(item)
		}
		if !namesOneOf(item, lane.first) || !namesOneOf(item, lane.second) {
			countReason(reasons, lane.incomplete, 1)
			continue
		}
		kept = append(kept, item)
	}
	return kept
}

func countReason(reasons map[string]any, reason string, count int) {
	reasons[reason] = intFromAny(reasons[reason], 0) + count
}

func namesOneOf(item map[string]any, keys []string) bool {
	for _, key := range keys {
		if stringFromMap(item, key) != "" {
			return true
		}
	}
	return false
}

// quarantineCriticProtectedCandidates leaves out private entries that do not
// say whose they are or what they are, and takes what only somebody believes
// out of the lists of facts. The trace is nil when there was nothing private.
func quarantineCriticProtectedCandidates(raw map[string]any, userInput, assistantContent string) (map[string]any, map[string]any) {
	if raw == nil {
		return raw, nil
	}
	out := maps.Clone(raw)
	// Collect perspective-scoped claims before structural validation. A private
	// claim must not be projected as an objective event, state, or KG fact.
	perspectiveClaims := criticPerspectiveClaims(raw)
	reasons := map[string]any{}
	total, kept := 0, 0
	var subjectiveCoverage map[string]any
	for _, lane := range protectedLanes {
		values, ok := raw[lane.key].([]any)
		if !ok {
			continue
		}
		items := lane.keep(values, reasons)
		out[lane.key] = items
		total += len(values)
		kept += len(items)
		if lane.key == subjectiveMemoryLane {
			subjectiveCoverage = subjectiveMemoryCoverage(len(values), len(items))
		}
	}
	perspectiveClaims = excludeValidatedPublicCriticPerspectiveClaims(perspectiveClaims, out, strings.TrimSpace(userInput+"\n"+assistantContent))
	fromFacts := quarantineCriticPerspectiveClaimsFromObjectiveLanesUsingClaims(out, perspectiveClaims)
	if fromFacts > 0 {
		countReason(reasons, "perspective_claim_copied_to_objective_lane", fromFacts)
	}
	if total == 0 && fromFacts == 0 && subjectiveCoverage == nil {
		return out, nil
	}
	trace := map[string]any{
		"contract_version":                 "critic_protected_candidate_quarantine.v1",
		"policy":                           "structural_collection_then_prepare_turn_selection",
		"candidate_count":                  total,
		"kept_count":                       kept,
		"quarantined_count":                total - kept,
		"objective_lane_quarantined_count": fromFacts,
		"reasons":                          reasons,
	}
	if subjectiveCoverage != nil {
		trace["subjective_memory_coverage"] = subjectiveCoverage
	}
	return out, trace
}

func subjectiveMemoryCoverage(candidates, kept int) map[string]any {
	status := "candidate_kept"
	switch {
	case candidates == 0:
		status = "zero_unclassified_no_candidate"
	case kept == 0:
		status = "all_candidates_rejected"
	}
	return map[string]any{
		"candidate_count": candidates,
		"kept_count":      kept,
		"status":          status,
		"zero_policy":     "valid_only_when_no_distinct_source_grounded_perspective_evidence",
		"npc_policy":      "evidence_eligible_not_required",
	}
}
