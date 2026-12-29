package httpapi

import (
	"fmt"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/dto"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

const (
	sourceToPayloadLineageContract          = "source_to_payload_lineage.v1"
	payloadApplicationObservationContract   = "payload_application_observation.v1"
	sourceToFinalLineageObservationContract = "source_to_final_lineage_observation.v1"
	sourceToFinalLineageContract            = "source_to_final_lineage.v1"
)

func prepareTurnMemoryLineageSourceRef(sessionID string, rowID any) string {
	sid := strings.TrimSpace(sessionID)
	row := strings.TrimSpace(fmt.Sprint(rowID))
	if sid == "" || row == "" || row == "<nil>" || row == "0" {
		return ""
	}
	return "memory:" + sid + ":" + row
}

func boundedPrepareTurnMemoryDeliveryLineage(sessionID string, raw map[string]any, chatLogs []store.ChatLog) map[string]any {
	assistantByTurn := map[int][]store.ChatLog{}
	for _, item := range chatLogs {
		role := strings.ToLower(strings.TrimSpace(item.Role))
		if item.ChatSessionID != sessionID || (role != "assistant" && role != "char") {
			continue
		}
		assistantByTurn[item.TurnIndex] = append(assistantByTurn[item.TurnIndex], item)
	}

	items := make([]any, 0)
	for _, rawItem := range outputFidelityLineageSlice(raw["items"]) {
		item := mapFromAny(rawItem)
		if !boolFromAny(item["delivered"]) {
			continue
		}
		ref := prepareTurnMemoryLineageSourceRef(sessionID, item["source_row_id"])
		if ref == "" {
			continue
		}
		turnIndex := intFromAny(item["turn_index"], 0)
		sourceSpan := map[string]any{
			"status":           "unobserved",
			"reason_code":      "source_span_not_observed",
			"source_kind":      "unobserved",
			"source_lifecycle": "unobserved",
			"semantic_outcome": "unobserved",
			"link_precision":   "turn_only",
			"turn_index":       turnIndex,
		}
		bounded := make(map[string]any, len(item)+6)
		for key, value := range item {
			if key == "final_text" {
				continue
			}
			bounded[key] = value
		}
		bounded["source_ref"] = ref
		bounded["source_table"] = "memories"
		bounded["source_row_id"] = item["source_row_id"]
		bounded["source_turn_index"] = turnIndex
		bounded["selection_lane"] = extractionStringFromAny(item["selection_lane"])
		bounded["delivery_status"] = extractionStringFromAny(item["delivery_status"])
		bounded["delivered"] = true
		bounded["protected_guard"] = boolFromAny(item["protected_guard"])
		bounded["precision"] = "turn_only"
		bounded["link_precision"] = "turn_only"
		bounded["source_span"] = sourceSpan
		if rows := assistantByTurn[turnIndex]; len(rows) == 1 {
			sourceSpan["status"] = "partially_observed"
			sourceSpan["reason_code"] = "turn_only_source_span_observed"
			sourceSpan["source_kind"] = "assistant_output"
			sourceSpan["content_hash"] = prepareTurnTextHash(rows[0].Content)
			sourceSpan["hash_algorithm"] = "sha256"
		} else if len(rows) > 1 {
			sourceSpan["status"] = "ambiguous"
			sourceSpan["reason_code"] = "multiple_assistant_spans_at_turn"
			sourceSpan["source_kind"] = "assistant_output"
		}
		items = append(items, bounded)
	}

	out := make(map[string]any, len(raw)+4)
	for key, value := range raw {
		if key == "items" {
			continue
		}
		out[key] = value
	}
	out["contract_version"] = "memory_delivery_lineage.v1"
	out["status"] = extractionStringFromAny(raw["status"])
	out["precision"] = "turn_only"
	out["source_text_exposed"] = false
	out["final_delivered_count"] = len(items)
	out["items"] = items
	return out
}

func outputFidelityLineageSlice(value any) []any {
	if items, ok := value.([]any); ok {
		return items
	}
	if items, ok := value.([]map[string]any); ok {
		out := make([]any, 0, len(items))
		for _, item := range items {
			out = append(out, item)
		}
		return out
	}
	return []any{}
}

func memoryInjectionBaselineSurface(
	name string,
	candidateCount, selectedCount, renderedCount, payloadChars int,
	provenance []string,
	orderingPositions []int,
) map[string]any {
	if selectedCount < 0 {
		selectedCount = 0
	}
	if renderedCount < 0 {
		renderedCount = 0
	}
	if payloadChars < 0 {
		payloadChars = 0
	}
	excluded := candidateCount - selectedCount
	if excluded < 0 {
		excluded = 0
	}
	renderExcluded := selectedCount - renderedCount
	if renderExcluded < 0 {
		renderExcluded = 0
	}
	candidateReason := "none"
	switch {
	case candidateCount == 0:
		candidateReason = "no_candidates"
	case selectedCount == 0:
		candidateReason = "not_selected_by_current_policy"
	case excluded > 0:
		candidateReason = "current_retrieval_or_surface_policy_exclusion"
	}
	renderReason := "none"
	switch {
	case selectedCount == 0:
		renderReason = "no_selected_items"
	case renderedCount == 0:
		renderReason = "not_rendered_by_current_delivery_policy"
	case renderExcluded > 0:
		renderReason = "current_delivery_budget_or_exact_line_dedupe"
	}
	return map[string]any{
		"surface":                       name,
		"candidate_count":               candidateCount,
		"selected_count":                selectedCount,
		"rendered_count":                renderedCount,
		"payload_character_count":       payloadChars,
		"payload_character_count_state": "matched_rendered_source_item_chars_non_additive_across_surfaces",
		"token_estimate":                (payloadChars + 3) / 4,
		"token_count_state":             "estimated_chars_div_4",
		"excluded_count":                excluded,
		"exclusion_reason":              candidateReason,
		"render_excluded_count":         renderExcluded,
		"render_exclusion_reason":       renderReason,
		"count_units": map[string]any{
			"candidate": "store_or_prepare_record",
			"selected":  "surface_source_item",
			"rendered":  "matched_final_lane_item",
		},
		"provenance":         provenance,
		"ordering_positions": orderingPositions,
		"stages": map[string]any{
			"candidate":        map[string]any{"status": "observed", "count": candidateCount},
			"selected":         map[string]any{"status": "observed", "count": selectedCount},
			"rendered":         map[string]any{"status": "observed", "count": renderedCount, "chars": payloadChars},
			"payload_applied":  map[string]any{"status": "planned_unobserved"},
			"displayed_effect": map[string]any{"status": "unobserved"},
		},
	}
}

type memoryInjectionBaselineRenderMatch struct {
	SelectedCount int
	RenderedCount int
	PayloadChars  int
	Positions     []int
}

func memoryInjectionBaselineFinalLaneItems(deliveryPlan map[string]any) []string {
	items := []string{}
	for _, raw := range outputFidelityLineageSlice(deliveryPlan["classes"]) {
		items = append(items, prepareTurnDeliveryItems(extractionStringFromAny(mapFromAny(raw)["text"]))...)
	}
	return items
}

func memoryInjectionBaselineMatch(finalItems []string, sourceTexts ...string) memoryInjectionBaselineRenderMatch {
	sourceItems := prepareTurnDeliveryItems(sourceTexts...)
	positions := map[string][]int{}
	for index, item := range finalItems {
		positions[item] = append(positions[item], index)
	}
	used := map[string]int{}
	match := memoryInjectionBaselineRenderMatch{SelectedCount: len(sourceItems), Positions: []int{}}
	for _, item := range sourceItems {
		itemPositions := positions[item]
		usedIndex := used[item]
		if usedIndex >= len(itemPositions) {
			continue
		}
		used[item] = usedIndex + 1
		match.RenderedCount++
		match.PayloadChars += len([]rune(item))
		match.Positions = append(match.Positions, itemPositions[usedIndex])
	}
	return match
}

func deliveredPrepareTurnMemorySourceRefs(sessionID string, lineage map[string]any) []string {
	refs := make([]string, 0)
	for _, raw := range outputFidelityLineageSlice(lineage["items"]) {
		item := mapFromAny(raw)
		if !boolFromAny(item["delivered"]) {
			continue
		}
		ref := strings.TrimSpace(extractionStringFromAny(item["source_ref"]))
		if ref == "" {
			ref = prepareTurnMemoryLineageSourceRef(sessionID, item["source_row_id"])
		}
		if ref != "" {
			refs = appendUniqueMemorySearchText(refs, ref)
		}
	}
	return refs
}

func boundedLineageStringSlice(value any, limit int) []string {
	out := make([]string, 0)
	for _, item := range stringSliceFromAny(value) {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		out = appendUniqueMemorySearchText(out, item)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func boundedMemoryInjectionSurfacePayloadApplication(value any) []any {
	allowed := map[string]bool{
		"memory": true, "direct_evidence": true, "kg": true, "state": true,
		"persona": true, "relationship": true, "storyline": true,
		"pending_thread": true, "hierarchy_summary": true,
	}
	out := make([]any, 0, 9)
	seen := map[string]bool{}
	for _, raw := range outputFidelityLineageSlice(value) {
		item := mapFromAny(raw)
		surface := strings.TrimSpace(extractionStringFromAny(item["surface"]))
		status := strings.TrimSpace(extractionStringFromAny(item["status"]))
		if !allowed[surface] || seen[surface] || (status != "applied" && status != "empty" && status != "missing" && status != "ambiguous") {
			continue
		}
		seen[surface] = true
		out = append(out, map[string]any{
			"surface":                 surface,
			"status":                  status,
			"rendered_count":          maxInt(0, intFromAny(item["rendered_count"], 0)),
			"payload_character_count": maxInt(0, intFromAny(item["payload_character_count"], 0)),
			"displayed_effect":        "unobserved",
		})
	}
	return out
}

func buildSourceToFinalLineage(req dto.M4CompleteTurnRequest, decision completeTurnSourceAcceptanceDecision) map[string]any {
	rawObservation := mapFromAny(req.ClientMeta["source_to_final_lineage_observation"])
	refs := boundedLineageStringSlice(rawObservation["source_refs"], 128)
	surfacePayloadApplication := boundedMemoryInjectionSurfacePayloadApplication(rawObservation["surface_payload_application"])
	itemResults := make([]any, 0, len(refs))
	for _, ref := range refs {
		itemResults = append(itemResults, map[string]any{
			"source_ref":       ref,
			"semantic_outcome": "unobserved",
		})
	}

	status := "unattached"
	reason := "source_to_final_correlation_missing"
	switch {
	case extractionStringFromAny(rawObservation["contract_version"]) != sourceToFinalLineageObservationContract:
		reason = "source_to_final_correlation_missing"
	case strings.TrimSpace(extractionStringFromAny(rawObservation["archive_center_request_correlation_id"])) == "" ||
		strings.TrimSpace(extractionStringFromAny(rawObservation["prepare_lineage_id"])) == "" ||
		strings.TrimSpace(extractionStringFromAny(rawObservation["payload_plan_id"])) == "":
		reason = "source_to_final_correlation_missing"
	case extractionStringFromAny(rawObservation["status"]) != "ready":
		reason = firstNonEmpty(extractionStringFromAny(rawObservation["reason_code"]), "source_to_final_observation_not_ready")
	case extractionStringFromAny(rawObservation["payload_application_status"]) != "applied" &&
		extractionStringFromAny(rawObservation["payload_application_status"]) != "empty":
		reason = "source_to_final_payload_application_unobserved"
	case extractionStringFromAny(rawObservation["payload_observation_stage"]) != "archive_center_before_request_return":
		reason = "source_to_final_payload_stage_unobserved"
	case extractionStringFromAny(rawObservation["final_provider_payload_state"]) != "not_exposed":
		reason = "source_to_final_provider_payload_boundary_invalid"
	case len(refs) == 0:
		reason = "source_to_final_source_refs_missing"
	case !decision.Enabled || !decision.Accepted:
		reason = firstNonEmpty(decision.Reason, "active_final_not_accepted")
	case decision.Observation.GenerationIDState != "observed" ||
		strings.TrimSpace(decision.Observation.GenerationID) == "":
		reason = "source_to_final_generation_unobserved"
	case extractionFirstNonEmpty(
		extractionStringFromAny(rawObservation["generation_id"]),
		extractionStringFromAny(rawObservation["final_generation_id"]),
	) != decision.Observation.GenerationID:
		reason = "source_to_final_generation_mismatch"
	default:
		status = "attached"
		reason = "source_to_final_active_final_attached"
	}
	attached := status == "attached"

	return map[string]any{
		"contract_version":                      sourceToFinalLineageContract,
		"status":                                status,
		"attached":                              attached,
		"reason_code":                           reason,
		"archive_center_request_correlation_id": nilIfEmpty(extractionStringFromAny(rawObservation["archive_center_request_correlation_id"])),
		"request_id_state": extractionFirstNonEmpty(
			extractionStringFromAny(rawObservation["request_id_state"]),
			"official_risu_request_id_not_exposed",
		),
		"official_risu_request_id_state": "official_risu_request_id_not_exposed",
		"prepare_lineage_id":             nilIfEmpty(extractionFirstNonEmpty(extractionStringFromAny(rawObservation["prepare_lineage_id"]), extractionStringFromAny(rawObservation["lineage_id"]))),
		"payload_plan_id":                nilIfEmpty(extractionFirstNonEmpty(extractionStringFromAny(rawObservation["payload_plan_id"]), extractionStringFromAny(rawObservation["plan_id"]))),
		"plan_id":                        nilIfEmpty(extractionFirstNonEmpty(extractionStringFromAny(rawObservation["payload_plan_id"]), extractionStringFromAny(rawObservation["plan_id"]))),
		"payload_application_status":     nilIfEmpty(extractionStringFromAny(rawObservation["payload_application_status"])),
		"payload_observation_stage":      nilIfEmpty(extractionStringFromAny(rawObservation["payload_observation_stage"])),
		"final_provider_payload_state":   nilIfEmpty(extractionStringFromAny(rawObservation["final_provider_payload_state"])),
		"payload_guidance_hash":          nilIfEmpty(extractionStringFromAny(rawObservation["payload_guidance_hash"])),
		"memory_injection_baseline_id":   nilIfEmpty(extractionStringFromAny(rawObservation["memory_injection_baseline_id"])),
		"surface_payload_application":    surfacePayloadApplication,
		"generation_id":                  nilIfEmpty(decision.Observation.GenerationID),
		"generation_id_state":            decision.Observation.GenerationIDState,
		"source_refs":                    refs,
		"final_output": map[string]any{
			"status":           map[bool]string{true: "observed", false: "unattached"}[attached],
			"lifecycle":        map[bool]string{true: "active_final", false: "unobserved"}[attached],
			"generation_id":    nilIfEmpty(decision.Observation.GenerationID),
			"content_hash":     nilIfEmpty(decision.Observation.ObservedContentHash),
			"hash_algorithm":   nilIfEmpty(decision.Observation.HashAlgorithm),
			"semantic_outcome": "unobserved",
		},
		"item_results":     itemResults,
		"displayed_effect": map[string]any{"status": "unobserved", "automatic_text_judgement": false},
		"semantic_outcome": "unobserved",
		"guide_efficacy_evaluation": map[string]any{
			"contract_version":                     "guide_efficacy_evaluation.v1",
			"status":                               map[bool]string{true: "awaiting_explicit_live_review", false: "unobserved"}[attached],
			"official_risu_request_id_state":       "official_risu_request_id_not_exposed",
			"active_final_message_observed":        attached,
			"active_final_display_observed":        "unobserved",
			"first_output_display_observed":        "unobserved",
			"first_output_disposition":             "unobserved",
			"reroll_reason":                        "unobserved",
			"guide_item_results_state":             "unobserved_not_transmitted",
			"item_results":                         []any{},
			"guide_mode":                           "unobserved",
			"guide_strength":                       "unobserved",
			"eligibility":                          "unobserved",
			"provider":                             "unobserved",
			"model":                                "unobserved",
			"seed_or_cohort_id":                    "unobserved",
			"automatic_text_judgement":             false,
			"body_difference_is_efficacy_evidence": false,
			"aggregate_score_allowed":              false,
			"semantic_outcome":                     "unobserved",
		},
	}
}
