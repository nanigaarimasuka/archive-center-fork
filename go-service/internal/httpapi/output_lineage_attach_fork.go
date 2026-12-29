package httpapi

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// attachPrepareTurnOutputFidelityLineage gives the payload plan, and each item
// of guidance in it, an id made from its content, and returns the way from the
// sources to the payload. What became of it is not known yet at this point.
func attachPrepareTurnOutputFidelityLineage(
	requestCorrelationID string,
	payloadPlan map[string]any,
	responseExecutionContract map[string]any,
	memoryLineage map[string]any,
) map[string]any {
	correlationID := strings.TrimSpace(requestCorrelationID)
	request := nilIfEmpty(correlationID)
	trace := mapFromAny(payloadPlan["guidance_application_trace"])
	traceItems := outputFidelityLineageSlice(trace["items"])
	for index, raw := range traceItems {
		item := mapFromAny(raw)
		item["item_id"] = lineageStepID("gi_", correlationID,
			extractionStringFromAny(item["key"]), extractionStringFromAny(item["content_hash"]), strings.Join(sortedSourceRefs(item), "\x1f"))
		traceItems[index] = item
	}
	planID := lineageStepID("stp_", correlationID,
		extractionStringFromAny(payloadPlan["auxiliary_hash"]), extractionStringFromAny(payloadPlan["input_context_hash"]), fmt.Sprint(traceItems))
	sourceRefs := stringSliceFromAny(mapFromAny(responseExecutionContract["source_refs"])["all"])
	lineageID := lineageStepID("stl_", correlationID, planID, strings.Join(sourceRefs, "\x1f"))

	for _, described := range []map[string]any{payloadPlan, trace} {
		described["plan_id"] = planID
		described["payload_plan_id"] = planID
		described["archive_center_request_correlation_id"] = request
		described["official_risu_request_id_state"] = "official_risu_request_id_not_exposed"
		described["generation_id_state"] = "unobserved"
	}
	payloadPlan["auxiliary_observation_hash"] = prepareOR1CHash(prepareTurnAuxiliaryMessageHeader + "\n\n" + extractionStringFromAny(payloadPlan["auxiliary_text"]))
	payloadPlan["input_context_observation_hash"] = prepareOR1CHash("[Archive Center — Input Context]\n\n" + extractionStringFromAny(payloadPlan["input_context_text"]))
	payloadPlan["observation_hash_algorithm"] = "or1c_utf16_djb2.v1"
	trace["prepare_lineage_id"] = lineageID
	trace["items"] = traceItems
	trace["final_output_status"] = "unobserved"
	trace["semantic_outcome"] = "unobserved"
	payloadPlan["guidance_application_trace"] = trace
	payloadPlan["guide_efficacy_evaluation"] = guideEfficacyEvaluation(request, planID, mapFromAny(payloadPlan["guide_eligibility"]), trace, traceItems)

	return map[string]any{
		"contract_version":                      sourceToPayloadLineageContract,
		"status":                                "observed",
		"archive_center_request_correlation_id": request,
		"official_risu_request_id_state":        "official_risu_request_id_not_exposed",
		"generation_id_state":                   "unobserved",
		"lineage_id":                            lineageID,
		"payload_plan_id":                       planID,
		"plan_id":                               planID,
		"source_refs":                           sourceRefs,
		"sources":                               outputFidelityLineageSlice(memoryLineage["items"]),
		"execution_items":                       plannedExecutionItems(correlationID, responseExecutionContract),
		"guide_efficacy_evaluation":             payloadPlan["guide_efficacy_evaluation"],
		"payload": map[string]any{
			"status":                         "planned",
			"observation_stage":              "archive_center_before_request_plan",
			"final_provider_payload_state":   "not_exposed",
			"auxiliary_hash":                 payloadPlan["auxiliary_hash"],
			"auxiliary_observation_hash":     payloadPlan["auxiliary_observation_hash"],
			"input_context_hash":             payloadPlan["input_context_hash"],
			"input_context_observation_hash": payloadPlan["input_context_observation_hash"],
			"observation_hash_algorithm":     "or1c_utf16_djb2.v1",
		},
		"final_output": map[string]any{
			"status":           "unobserved",
			"semantic_outcome": "unobserved",
		},
	}
}

// lineageStepID makes an id from the parts that define a step.
func lineageStepID(prefix string, parts ...string) string {
	return prefix + strings.TrimPrefix(prepareTurnTextHash(strings.Join(parts, "\x1f")), "sha256:")
}

func sortedSourceRefs(item map[string]any) []string {
	refs := stringSliceFromAny(item["source_refs"])
	sort.Strings(refs)
	return refs
}

// plannedExecutionItems lists what the answer has to keep, answer, account for
// and not claim.
func plannedExecutionItems(correlationID string, contract map[string]any) []any {
	planned := []any{}
	for _, kind := range []string{"must_preserve", "must_respond", "must_account", "must_not_assert"} {
		for index, raw := range outputFidelityLineageSlice(mapFromAny(contract[kind])["items"]) {
			item := mapFromAny(raw)
			refs := sortedSourceRefs(item)
			planned = append(planned, map[string]any{
				"item_id":           lineageStepID("ei_", correlationID, kind, strconv.Itoa(index), strings.Join(refs, "\x1f")),
				"kind":              kind,
				"source_refs":       refs,
				"application_state": "planned",
				"semantic_outcome":  "unobserved",
			})
		}
	}
	return planned
}

// guideEfficacyEvaluation says what guidance the turn got. Whether it helped
// is left open: a person has to judge that.
func guideEfficacyEvaluation(request any, planID string, guide, trace map[string]any, traceItems []any) map[string]any {
	eligibility := extractionStringFromAny(guide["status"])
	results := make([]any, 0, len(traceItems))
	for _, raw := range traceItems {
		item := mapFromAny(raw)
		results = append(results, map[string]any{
			"item_id":           item["item_id"],
			"key":               item["key"],
			"source_refs":       stringSliceFromAny(item["source_refs"]),
			"application_state": extractionStringFromAny(item["status"]),
			"semantic_outcome":  "unobserved",
		})
	}
	return map[string]any{
		"contract_version":                      "guide_efficacy_evaluation.v1",
		"status":                                guideEfficacyStatus(eligibility, intFromAny(trace["applied_count"], 0)),
		"archive_center_request_correlation_id": request,
		"official_risu_request_id_state":        "official_risu_request_id_not_exposed",
		"payload_plan_id":                       planID,
		"guide_mode":                            guide["guide_mode"],
		"guide_strength":                        guide["guide_strength"],
		"eligibility":                           eligibility,
		"eligibility_source_refs":               stringSliceFromAny(guide["source_refs"]),
		"coverage":                              guide["coverage"],
		"effective_budget_chars":                intFromAny(trace["budget_chars"], 0),
		"used_chars":                            intFromAny(trace["used_chars"], 0),
		"output_guidance_hash":                  trace["final_hash"],
		"item_results":                          results,
		"final_output_status":                   "unobserved",
		"first_output_disposition":              "unobserved",
		"reroll_reason":                         "unobserved",
		"provider":                              "unobserved",
		"model":                                 "unobserved",
		"seed_or_cohort_id":                     "unobserved",
		"automatic_text_judgement":              false,
		"body_difference_is_efficacy_evidence":  false,
		"aggregate_score_allowed":               false,
		"semantic_outcome":                      "unobserved",
	}
}

func guideEfficacyStatus(eligibility string, applied int) string {
	switch eligibility {
	case "eligible":
		if applied == 0 {
			return "not_applied_no_guidance_item"
		}
		return "awaiting_final_and_explicit_live_review"
	case "off":
		return "not_applicable_guide_off"
	case "no_support", "injection_disabled", "budget_disabled":
		return "not_applicable_" + eligibility
	default:
		return "unobserved"
	}
}
