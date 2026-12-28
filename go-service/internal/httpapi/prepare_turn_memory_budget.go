package httpapi

import (
	"fmt"
	"strings"
)

const (
	prepareTurnProtectedBudgetBaseChars  = 4000
	prepareTurnMemoryDeliveryPlanVersion = "memory_delivery_plan.v1"
)

var prepareTurnMemoryDeliveryOrder = []string{
	"direct_evidence",
	"protected_secret",
	"event_recent",
	"character_objective",
	"subjective_relationship",
	"world_state",
	"unresolved_goal",
}

var prepareTurnMemoryDeliveryTitles = map[string]string{
	"direct_evidence":         "Latest Direct Evidence",
	"protected_secret":        "Protected Memory Guidance",
	"event_recent":            "Event and Recent Memories",
	"character_objective":     "Character Objective States",
	"subjective_relationship": "Subjective Memories and Relationships",
	"world_state":             "Item, Location, and World States",
	"unresolved_goal":         "Unresolved Goals",
	"body_tracking":           "Body State Context",
}

func prepareTurnResolveMemoryBudgets(selection prepareTurnMemorySelectionContext) (string, map[string]int) {
	mode := strings.ToLower(strings.TrimSpace(selection.BudgetMode))
	if mode != "custom" {
		return "auto", nil
	}
	custom := selection.Budgets
	budgets := map[string]int{}
	for _, key := range prepareTurnMemoryDeliveryOrder {
		value := custom[key]
		if value < 0 {
			value = 0
		}
		budgets[key] = value
	}
	return "custom", budgets
}

func prepareTurnDeliveryItems(texts ...string) []string {
	items := []string{}
	for _, text := range texts {
		lines := strings.Split(strings.TrimSpace(text), "\n")
		for index, line := range lines {
			line = strings.TrimSpace(line)
			if line == "" || (index == 0 && strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]")) {
				continue
			}
			items = append(items, line)
		}
	}
	return items
}

func prepareTurnDistinctDeliveryItems(texts ...string) []string {
	items := []string{}
	seen := map[string]bool{}
	for _, text := range texts {
		for index, line := range strings.Split(strings.TrimSpace(text), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || (index == 0 && strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]")) {
				continue
			}
			if seen[line] {
				continue
			}
			seen[line] = true
			items = append(items, line)
		}
	}
	return items
}

func buildPrepareTurnMemoryDeliveryPlan(out *prepareTurnInjectionAssembly, maxChars int, selection prepareTurnMemorySelectionContext) map[string]any {
	mode, budgets := prepareTurnResolveMemoryBudgets(selection)
	return buildPrepareTurnPriorityMemoryDeliveryPlan(out, maxChars, selection.MaxItems, mode, budgets, selection)
}

func finalizePrepareTurnMemoryDeliveryLineage(lineage, plan map[string]any) map[string]any {
	if len(lineage) == 0 || len(plan) == 0 {
		return lineage
	}
	deliveryMatchKey := func(line string, fallbackTurn int) string {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "-"))
		turn := fallbackTurn
		if strings.HasPrefix(line, "[") {
			if end := strings.Index(line, "]"); end >= 0 {
				for _, part := range strings.Split(line[1:end], ",") {
					part = strings.TrimSpace(part)
					if strings.HasPrefix(part, "turn ") {
						turn = intFromAny(strings.TrimSpace(strings.TrimPrefix(part, "turn ")), turn)
					}
				}
				line = strings.TrimSpace(line[end+1:])
			}
		}
		if turn == 0 || collapseTextKey(line) == "" {
			return ""
		}
		line = strings.ReplaceAll(line, prepareTurnProtectedCardGuard, "")
		return fmt.Sprintf("%d\x1f%s", turn, collapseTextKey(line))
	}
	deliveredByClass := map[string]map[string]int{}
	for _, rawClass := range prepareTurnMemoryLineageSlice(plan["classes"]) {
		class := mapFromAny(rawClass)
		key := extractionStringFromAny(class["key"])
		if key == "" {
			continue
		}
		deliveredByClass[key] = map[string]int{}
		for _, item := range prepareTurnDeliveryItems(extractionStringFromAny(class["text"])) {
			if matchKey := deliveryMatchKey(item, 0); matchKey != "" {
				deliveredByClass[key][matchKey]++
			}
		}
	}
	coreContract := mapFromAny(plan["core_objective_memory"])
	priorityOutcomeByRow := map[string]map[string]any{}
	for _, raw := range prepareTurnMemoryLineageSlice(plan["turn_summary_items"]) {
		summaryItem := mapFromAny(raw)
		rowKey := strings.TrimSpace(fmt.Sprint(summaryItem["source_row_id"]))
		if rowKey == "" || rowKey == "<nil>" {
			continue
		}
		summaryItem["canonical_fact_id"] = summaryItem["summary_id"]
		priorityOutcomeByRow[rowKey] = summaryItem
	}
	for _, raw := range prepareTurnMemoryLineageSlice(plan["priority_items"]) {
		priorityItem := mapFromAny(raw)
		if extractionStringFromAny(priorityItem["source_table"]) != "memories" {
			continue
		}
		rowKey := strings.TrimSpace(fmt.Sprint(priorityItem["source_row_id"]))
		if rowKey == "" || rowKey == "<nil>" {
			continue
		}
		current := priorityOutcomeByRow[rowKey]
		if current == nil || extractionStringFromAny(priorityItem["selection_status"]) == "selected" {
			priorityOutcomeByRow[rowKey] = priorityItem
		}
	}

	items := prepareTurnMemoryLineageSlice(lineage["items"])
	deliveredActual := 0
	deliveredProtected := 0
	for _, rawItem := range items {
		item := mapFromAny(rawItem)
		if !boolFromAny(item["delivered"]) {
			continue
		}
		classKey := "event_recent"
		if boolFromAny(item["protected_guard"]) {
			classKey = "protected_secret"
		}
		if classKey == "event_recent" && len(priorityOutcomeByRow) > 0 {
			rowKey := strings.TrimSpace(fmt.Sprint(item["source_row_id"]))
			if outcome := priorityOutcomeByRow[rowKey]; outcome != nil {
				item["priority_fact_id"] = outcome["canonical_fact_id"]
				item["priority_final_score"] = outcome["final_score"]
				item["priority_final_rank"] = outcome["final_rank"]
				if extractionStringFromAny(outcome["selection_status"]) == "selected" {
					deliveredActual++
					item["delivery_status"] = "delivered_final"
					item["reason_code"] = "selected_by_priority_group_rank"
					item["core_objective_k_consumption"] = "counted_priority_group_item"
					continue
				}
				item["delivered"] = false
				item["delivery_status"] = "deferred_priority_memory"
				item["reason_code"] = outcome["selection_reason"]
				item["core_objective_k_consumption"] = "deferred_by_priority_group_plan"
				continue
			}
		}
		matchKey := deliveryMatchKey(extractionStringFromAny(item["final_text"]), intFromAny(item["turn_index"], 0))
		if matchKey != "" && deliveredByClass[classKey][matchKey] > 0 {
			deliveredByClass[classKey][matchKey]--
			if classKey == "protected_secret" {
				deliveredProtected++
			} else {
				deliveredActual++
				item["core_objective_k_consumption"] = "counted"
			}
			item["delivery_status"] = "delivered_final"
			item["reason_code"] = "selected_within_final_delivery_plan"
			continue
		}
		item["delivered"] = false
		item["delivery_status"] = "deferred_final_char_budget"
		item["reason_code"] = "memory_delivery_char_budget"
		if !boolFromAny(item["protected_guard"]) {
			item["core_objective_k_consumption"] = "deferred_by_char_budget"
		}
	}
	lineage["items"] = items
	lineage["final_delivered_count"] = deliveredActual + deliveredProtected
	lineage["final_actual_memory_count"] = deliveredActual
	lineage["final_protected_guard_count"] = deliveredProtected
	lineage["core_objective_memory"] = coreContract
	issueCodes := []string{}
	switch {
	case deliveredActual == 0 && deliveredProtected == 0:
		lineage["status"] = "empty"
	case deliveredActual == 0:
		lineage["status"] = "protected_guard_only"
		issueCodes = append(issueCodes, "actual_memory_absent")
	case deliveredProtected == 0:
		lineage["status"] = "actual_memory_only"
	default:
		lineage["status"] = "mixed"
	}
	lineage["known_issue_codes"] = issueCodes
	return lineage
}
