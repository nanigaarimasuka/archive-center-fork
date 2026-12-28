package httpapi

import (
	"maps"
	"net/http"
)

// Normal-mode (non-debug) prepare-turn responses omit diagnostic text that the
// plugin never reads. The LLM payload and every selection decision are built
// before these projections, and debug requests keep the full response.

// Item fields of the memory delivery plan that only diagnostics read: each
// candidate's full reading, rendered line and structured boundaries.
var prepareTurnLeanOmittedItemFields = []string{"rendered_text", "minimum_context_text", "knowledge_boundaries"}

// leanPrepareTurnMemoryDeliveryPlan copies the plan for a normal response.
//
// A long session has tens of thousands of candidates, of which a few hundred
// are delivered. Listing every rejected one with its scores took 112 MB of a
// 120 MB response, so only delivered items are listed here. The plan's own
// counters (per class, and per exclusion reason) still cover all candidates,
// and response_detail says how many items were left out.
func leanPrepareTurnMemoryDeliveryPlan(plan map[string]any) map[string]any {
	if plan == nil {
		return nil
	}
	lean := maps.Clone(plan)
	omittedItems := map[string]any{}
	for _, group := range []string{"priority_items", "turn_summary_items"} {
		if _, ok := plan[group]; !ok {
			continue
		}
		items := prepareTurnMemoryLineageSlice(plan[group])
		delivered := []any{}
		for _, raw := range items {
			item, ok := raw.(map[string]any)
			if !ok {
				delivered = append(delivered, raw)
				continue
			}
			if item["selection_status"] != "selected" {
				continue
			}
			trimmed := maps.Clone(item)
			for _, field := range prepareTurnLeanOmittedItemFields {
				delete(trimmed, field)
			}
			delivered = append(delivered, trimmed)
		}
		lean[group] = delivered
		omittedItems[group] = len(items) - len(delivered)
	}
	lean["response_detail"] = map[string]any{
		"mode":                "lean",
		"omitted_item_fields": prepareTurnLeanOmittedItemFields,
		"omitted_items":       omittedItems,
		"full_detail":         "debug mode (" + clientDebugHeader + ": 1)",
	}
	return lean
}

// candidateMap describes a candidate for the delivery plan. A normal response
// leaves out candidates that were not delivered, so outside debug mode those
// get only the fields the server itself reads afterwards: the injection
// lineage and the reason shown for a recommendation that was not delivered.
// Describing all of them in full took gigabytes on a long session.
func (p *prepareTurnRequestPreparation) candidateMap(candidate prepareTurnPriorityMemoryCandidate, exposeText bool) map[string]any {
	if p == nil || !p.leanItems || candidate.SelectionStatus == "selected" {
		return prepareTurnPriorityCandidateMap(candidate, exposeText)
	}
	return map[string]any{
		"canonical_fact_id": candidate.CanonicalFactID,
		"source_table":      candidate.SourceTable,
		"source_row_id":     candidate.SourceRowID,
		"final_score":       candidate.FinalScore,
		"final_rank":        candidate.FinalRank,
		"selection_status":  candidate.SelectionStatus,
		"selection_reason":  candidate.SelectionReason,
	}
}

// withoutNestedKey returns m with key removed from the map at path, cloning
// only the maps along that path; m itself is never modified.
func withoutNestedKey(m map[string]any, path []string, key string) map[string]any {
	out, _ := withoutNestedKeyChanged(m, path, key)
	return out
}

func withoutNestedKeyChanged(m map[string]any, path []string, key string) (map[string]any, bool) {
	if len(path) == 0 {
		if _, ok := m[key]; !ok {
			return m, false
		}
		out := maps.Clone(m)
		delete(out, key)
		return out, true
	}
	child, ok := m[path[0]].(map[string]any)
	if !ok {
		return m, false
	}
	trimmed, changed := withoutNestedKeyChanged(child, path[1:], key)
	if !changed {
		return m, false
	}
	out := maps.Clone(m)
	out[path[0]] = trimmed
	return out, true
}

// withoutRenderBlockTexts returns the input transparency model with the text of
// its blocks left out; title, status, count and chars stay. Only the plugin's
// debug tab shows those texts, over a million characters in a long session.
// model itself is never modified.
func withoutRenderBlockTexts(model map[string]any) map[string]any {
	blocks, ok := model["blocks"].([]map[string]any)
	if !ok {
		return model
	}
	lean := make([]map[string]any, len(blocks))
	for i, block := range blocks {
		lean[i] = withoutNestedKey(block, nil, "text")
	}
	out := maps.Clone(model)
	out["blocks"] = lean
	return out
}

// withoutRepeatedPlans returns a compact prepare-turn response that has each
// large plan once, in injection_pack, where the plugin looks for all of them.
// The copies at the top level and in the input transparency model were more
// than half of the response. response itself is never modified.
func withoutRepeatedPlans(response map[string]any) map[string]any {
	for _, key := range []string{"payload_application_plan", "source_to_payload_lineage", "memory_transport_plan"} {
		if mapFromAny(response["injection_pack"])[key] == nil {
			continue
		}
		response = withoutNestedKey(response, nil, key)
		if key != "source_to_payload_lineage" {
			response = withoutNestedKey(response, []string{"input_transparency_model"}, key)
		}
	}
	// The plugin reads the baseline from the lineage, and there only its id
	// and surfaces.
	response = withoutNestedKey(response, nil, "memory_injection_baseline")
	response = withoutNestedKey(response, []string{"injection_pack"}, "memory_injection_baseline")
	return withoutNestedKey(response, []string{"injection_pack", "source_to_payload_lineage", "memory_injection_baseline"}, "semantic_duplicate_candidates")
}

// completeTurnResponseCriticTrace leaves the list of every memory considered
// for the critic, nearly all of a turn save's response in a long session, to
// debug mode. The plugin does not read it and its counts stay.
func completeTurnResponseCriticTrace(r *http.Request, trace map[string]any) map[string]any {
	if clientDebugRequested(r) {
		return trace
	}
	for _, list := range []string{"selected", "excluded"} {
		trace = withoutNestedKey(trace, []string{"context_selection", "auxiliary_input"}, list)
	}
	return withoutNestedKey(trace, []string{"context_selection"}, "memory_selection")
}
