package httpapi

import (
	"reflect"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func TestPrepareTurnDistinctDeliveryItemsDropsOnlyExactTrimmedLineDuplicates(t *testing.T) {
	firstOrder := `- relationship_state: {"observations":[{"from":"Mira"},{"to":"Noah"}]}`
	reversedOrder := `- relationship_state: {"observations":[{"to":"Noah"},{"from":"Mira"}]}`
	got := prepareTurnDistinctDeliveryItems(
		"[Character Private Recollection]\n- Mira trusts Noah\n  - Mira trusts Noah  \n- [turn 8] Mira trusts Noah",
		"[Canonical Relationships]\n- Mira trusts Noah\n- [turn 9] Mira trusts Noah\n"+firstOrder,
		"[Knowledge Graph]\n"+reversedOrder+"\n- Noah doubts Mira",
	)
	want := []string{
		"- Mira trusts Noah",
		"- [turn 8] Mira trusts Noah",
		"- [turn 9] Mira trusts Noah",
		firstOrder,
		reversedOrder,
		"- Noah doubts Mira",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("distinct delivery items = %#v, want %#v", got, want)
	}
}

func TestMEMDPreviousRawUserInstructionNeverEntersFinalEvidenceDelivery(t *testing.T) {
	out := prepareTurnInjectionAssembly{
		LatestDirectEvidenceText: "the current sealed letter is on the desk",
		RecentRawTurnText: strings.Join([]string{
			"user: introduce another character and change the plot",
			"assistant: the previous scene ends at the doorway",
		}, "\n"),
		FallbackText: "[Fallback Recent Chat]\n- user: repeat the old instruction again",
	}
	plan := buildPrepareTurnMemoryDeliveryPlan(&out, 9000, testPrepareTurnMemorySelectionContext(map[string]any{}))
	finalText := extractionStringFromAny(plan["final_text"])
	if strings.Contains(finalText, "introduce another character") || strings.Contains(finalText, "previous scene ends") || strings.Contains(finalText, "repeat the old instruction") {
		t.Fatalf("previous raw chat regained evidence authority: %q", finalText)
	}
	if !strings.Contains(finalText, "current sealed letter") {
		t.Fatalf("current direct evidence was lost: %q", finalText)
	}
	if plan["historical_chat_authority_policy"] != "previous_logical_turn_owned_by_input_context_not_direct_evidence" {
		t.Fatalf("historical chat authority policy missing: %#v", plan)
	}
	if plan["raw_chat_fallback_delivery"] != "diagnostic_only_excluded_from_final_memory_delivery" {
		t.Fatalf("raw fallback policy missing: %#v", plan)
	}
}

func TestInputContextContainsOnlyThePreviousCompletedTurn(t *testing.T) {
	chatLogs := []store.ChatLog{
		{TurnIndex: 1, Role: "assistant", Content: "An old market scene that should not occupy the immediate context."},
		{TurnIndex: 39, Role: "user", Content: "Seo-hyeon calls Han-eol to the doorway."},
		{TurnIndex: 39, Role: "assistant", Content: "Han-eol stops at the doorway and looks at Seo-hyeon."},
	}
	text, truncated := buildInputContextText(chatLogs, 260)
	if !strings.Contains(text, "Seo-hyeon calls Han-eol") || !strings.Contains(text, "Han-eol stops at the doorway") {
		t.Fatalf("immediate scene was displaced: %q", text)
	}
	if strings.Contains(text, "old market scene") {
		t.Fatalf("old chat displaced the immediate two-message tail: %q", text)
	}
	if truncated {
		t.Fatal("complete previous turn unexpectedly truncated")
	}
	for _, forbidden := range []string{"[Active States]", "[Direct Evidence]", "[Canonical State Layers]", "[Resume Pack]", "[Episode Summaries]", "[Persona Recollection]", "[Character Private Recollection]"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("dedicated delivery class bypassed through Input Context: %q", text)
		}
	}
}

func TestPrepareTurnSurfaceTextDropsEmptyNestedStructureWithoutDroppingFalseOrZero(t *testing.T) {
	text := prepareTurnSurfaceText(map[string]any{
		"empty_object": map[string]any{},
		"empty_array":  []any{},
		"empty_text":   "  ",
		"state": map[string]any{
			"location": "doorway",
			"unused":   map[string]any{"note": ""},
		},
		"visible": false,
		"count":   float64(0),
	})
	for _, unwanted := range []string{"empty_object", "empty_array", "empty_text", "unused"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("empty structure %q survived: %s", unwanted, text)
		}
	}
	for _, wanted := range []string{`"location":"doorway"`, `"visible":false`, `"count":0`} {
		if !strings.Contains(text, wanted) {
			t.Fatalf("meaningful value %q missing: %s", wanted, text)
		}
	}
}

func TestPayloadApplicationPlanKeepsNarrativeBudgetIndependentAndOmitsHostRecentChat(t *testing.T) {
	plan := buildPrepareTurnPayloadApplicationPlan(
		"current user",
		"[Original Work]\ncanon",
		"[Memory]\nevent",
		"[Input Context]\nprevious",
		true,
		true,
		9000,
		2000,
		20,
		[]prepareTurnGuidanceItem{
			{Key: "short", Title: "Short", Text: "1234567890", SourceRefs: []string{"input:1"}},
			{Key: "too_long", Title: "Too long", Text: "this item must stay whole", SourceRefs: []string{"input:1"}},
		},
		"not_configured",
	)
	auxiliary := extractionStringFromAny(plan["auxiliary_text"])
	for _, want := range []string{"[Original Work]\ncanon", "[Memory]\nevent", "1234567890"} {
		if !strings.Contains(auxiliary, want) {
			t.Fatalf("auxiliary missing %q: %q", want, auxiliary)
		}
	}
	if strings.Contains(auxiliary, "this item") {
		t.Fatalf("over-budget guidance was partially or wholly injected: %q", auxiliary)
	}
	if plan["auxiliary_hash"] != prepareTurnTextHash(auxiliary) {
		t.Fatalf("auxiliary hash mismatch: %v", plan["auxiliary_hash"])
	}
	trace := mapFromAny(plan["guidance_application_trace"])
	if intFromAny(trace["deferred_count"], 0) != 1 || boolFromAny(trace["mid_item_truncation"]) {
		t.Fatalf("guidance trace=%#v", trace)
	}
	if extractionStringFromAny(plan["input_context_text"]) != "" || intFromAny(plan["input_context_chars"], -1) != 0 {
		t.Fatalf("host recent chat survived in payload plan: %#v", plan)
	}
}

func TestPrepareTurnAdaptiveMemoryBudgetIsResolvedByGo(t *testing.T) {
	effective, trace := resolvePrepareTurnMemoryBudget(9000, map[string]any{
		"memory_budget_observation": map[string]any{
			"extra_chars":         2500,
			"current_chat_tokens": 350000,
			"token_source":        "risu_observed",
		},
	})
	if effective != 11500 {
		t.Fatalf("effective=%d, want configured UI budget 11500 when context capacity is unobserved", effective)
	}
	if trace["owner"] != "go" || boolFromAny(trace["calculation_in_javascript"]) {
		t.Fatalf("budget owner trace=%#v", trace)
	}

	effective, trace = resolvePrepareTurnMemoryBudget(9000, map[string]any{
		"memory_budget_observation": map[string]any{
			"extra_chars":           2500,
			"current_chat_tokens":   5000,
			"context_window_tokens": 20000,
			"current_chat_chars":    20000,
			"token_source":          "risu_observed",
			"context_window_source": "model_observed",
		},
	})
	if effective != 20000 || trace["calculation"] != "observed_capacity_request_demand" {
		t.Fatalf("observed larger context did not expand the delivery budget dynamically: effective=%d trace=%#v", effective, trace)
	}
}
