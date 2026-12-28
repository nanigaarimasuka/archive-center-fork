package httpapi

import (
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// TestSeq14P78StableDynamicNoOverwriteReplay verifies that the
// dynamic_continuity_digest (current_status, relationship_lane,
// latest_interaction_anchor, milestone_ledger, recent_change_summary) never
// overwrites stable_character_sheet or durable_profile content. Both surfaces
// must remain independent read lanes in the character response item.
func TestSeq14P78StableDynamicNoOverwriteReplay(t *testing.T) {
	item := store.CharacterState{
		ID:                78,
		ChatSessionID:     "sess-seq14-p78",
		CharacterName:     "Mira",
		AppearanceJSON:    `{"appearance_observable":"tall, black hair","appearance_non_observable":"quiet presence"}`,
		PersonalityJSON:   `{"core":"guarded but loyal","flaw":"slow to trust"}`,
		SpeechStyleJSON:   `{"tone":"clipped"}`,
		StatusJSON:        `{"location":"bridge","emotion":"calm","goal":"stand watch"}`,
		RelationshipsJSON: `{"user":{"summary":"trusted ally","trust":0.9},"Rowan":{"summary":"uneasy rivalry","tension":0.6}}`,
		TurnIndex:         25,
	}
	snapshot := characterStaleSnapshot(item, nil, 25, "", map[string]struct{}{})
	relLane := buildCharacterRelationshipLane(item)

	events := []store.CharacterEvent{
		{
			ID:            780,
			ChatSessionID: "sess-seq14-p78",
			CharacterName: "Mira",
			EventType:     "relationship_shift",
			TurnIndex:     24,
			DetailsJSON:   `{"summary":"Mira chose to trust the protagonist.","before":{"trust":0.3},"after":{"trust":0.9}}`,
		},
	}
	anchor := buildCharacterLatestInteractionAnchor(&events[0])

	stable := buildStableCharacterSheet(item, snapshot)
	dynamic := buildDynamicCharacterDigest(item, snapshot, relLane, anchor, events)
	resp := characterResponseItem(item, snapshot, &events[0], events)

	if stable["surface_type"] != "stable_character_sheet" {
		t.Fatalf("stable surface_type = %v", stable["surface_type"])
	}

	for _, key := range []string{"appearance_observable", "appearance_non_observable", "durable_profile", "sparse_policy"} {
		if _, ok := stable[key]; !ok {
			t.Fatalf("stable missing durable axis %q", key)
		}
	}

	volatileKeys := []string{
		"current_status", "current_snapshot",
		"relationship_lane", "relationship_descriptor_lane",
		"latest_interaction_anchor", "milestone_ledger",
		"recent_change_summary", "digest_budget",
		"other_relations", "protagonist_relation",
		"relationship_summary_text", "relationship_display_mode",
	}
	for _, key := range volatileKeys {
		if _, ok := stable[key]; ok {
			t.Fatalf("REPLAY: stable sheet must NOT contain volatile key %q", key)
		}
	}

	if dynamic["surface_type"] != "dynamic_continuity_digest" {
		t.Fatalf("dynamic surface_type = %v", dynamic["surface_type"])
	}

	for _, key := range []string{
		"current_status", "current_snapshot",
		"relationship_lane", "relationship_descriptor_lane",
		"latest_interaction_anchor", "milestone_ledger",
		"recent_change_summary", "digest_budget",
	} {
		if _, ok := dynamic[key]; !ok {
			t.Fatalf("dynamic missing current-surface key %q", key)
		}
	}

	durableKeys := []string{
		"appearance_observable", "appearance_non_observable",
		"appearance_core", "durable_profile", "sparse_policy",
	}
	for _, key := range durableKeys {
		if _, ok := dynamic[key]; ok {
			t.Fatalf("REPLAY: dynamic digest must NOT contain durable key %q", key)
		}
	}

	dp := seq14SubMap(t, stable, "durable_profile")
	if dp["personality"] == nil {
		t.Fatal("durable_profile.personality must remain intact")
	}

	if _, ok := resp["stable_character_sheet"]; !ok {
		t.Fatal("response missing stable_character_sheet")
	}
	if _, ok := resp["dynamic_continuity_digest"]; !ok {
		t.Fatal("response missing dynamic_continuity_digest")
	}

	sparse := seq14SubMap(t, stable, "sparse_policy")
	redirects := seq14StringSlice(t, sparse["dynamic_redirects"], "dynamic_redirects")
	for _, want := range []string{"current_status", "relationship_lane", "latest_interaction_anchor"} {
		if !seq14Contains(redirects, want) {
			t.Fatalf("REPLAY: sparse_policy.dynamic_redirects missing %q", want)
		}
	}
}

// TestSeq14P79RelationLaneContinuityReplay verifies that relationship_lane
// and latest_interaction_anchor are connected within the same dynamic continuity
// digest read surface. Protagonist relation, other relations, and the latest
// interaction anchor must all reside in the dynamic digest, and none must leak
// into the stable sheet.
func TestSeq14P79RelationLaneContinuityReplay(t *testing.T) {
	item := store.CharacterState{
		ID:                79,
		ChatSessionID:     "sess-seq14-p79",
		CharacterName:     "Mira",
		PersonalityJSON:   `{"core":"steadfast"}`,
		StatusJSON:        `{"location":"bridge"}`,
		RelationshipsJSON: `{"user":{"summary":"trusted ally","trust":0.9},"Rowan":{"summary":"uneasy rivalry","tension":0.6},"Nia":{"summary":"old debt","trust":0.5}}`,
		TurnIndex:         30,
	}
	snapshot := characterStaleSnapshot(item, nil, 30, "", map[string]struct{}{})
	relLane := buildCharacterRelationshipLane(item)

	event := store.CharacterEvent{
		ID:            790,
		ChatSessionID: "sess-seq14-p79",
		CharacterName: "Mira",
		EventType:     "relationship_shift",
		TurnIndex:     29,
		DetailsJSON:   `{"summary":"Mira defended the protagonist in council.","before":{"trust":0.5},"after":{"trust":0.9}}`,
	}
	anchor := buildCharacterLatestInteractionAnchor(&event)

	dynamic := buildDynamicCharacterDigest(item, snapshot, relLane, anchor, []store.CharacterEvent{event})
	stable := buildStableCharacterSheet(item, snapshot)

	prot, ok := dynamic["protagonist_relation"].(map[string]any)
	if !ok || prot == nil {
		t.Fatal("REPLAY: dynamic digest missing protagonist_relation")
	}
	if prot["target"] == nil || prot["target"] == "" {
		t.Fatal("protagonist_relation must have target")
	}

	otherRels := seq14RelationItems(t, dynamic["other_relations"])
	if len(otherRels) == 0 {
		t.Fatal("REPLAY: dynamic digest missing other_relations")
	}

	rlItems := seq14RelationItems(t, dynamic["relationship_lane"])
	if len(rlItems) == 0 {
		t.Fatal("REPLAY: dynamic digest missing relationship_lane items")
	}

	anchorMap, ok := dynamic["latest_interaction_anchor"].(map[string]any)
	if !ok || anchorMap == nil {
		t.Fatal("REPLAY: dynamic digest missing latest_interaction_anchor")
	}
	if anchorMap["event_type"] != "relationship_shift" {
		t.Fatalf("anchor event_type = %v, want relationship_shift", anchorMap["event_type"])
	}
	if anchorMap["turn_index"] != 29 {
		t.Fatalf("anchor turn_index = %v, want 29", anchorMap["turn_index"])
	}

	if dynamic["relationship_display_mode"] != "protagonist_first_then_observed_order" {
		t.Fatalf("relationship_display_mode = %v", dynamic["relationship_display_mode"])
	}

	rdlRaw, ok := dynamic["relationship_descriptor_lane"]
	if !ok {
		t.Fatal("REPLAY: dynamic digest missing relationship_descriptor_lane")
	}
	rdl, ok := rdlRaw.([]any)
	if !ok || len(rdl) == 0 {
		t.Fatal("relationship_descriptor_lane must be a non-empty slice")
	}

	relationKeys := []string{
		"protagonist_relation", "other_relations",
		"relationship_lane", "relationship_descriptor_lane",
		"latest_interaction_anchor", "relationship_summary_text",
		"relationship_display_mode",
	}
	for _, key := range relationKeys {
		if _, ok := stable[key]; ok {
			t.Fatalf("REPLAY: stable sheet must NOT contain relation/anchor key %q", key)
		}
	}

	dp := seq14SubMap(t, stable, "durable_profile")
	if dp["personality"] == nil {
		t.Fatal("durable_profile.personality must remain stable")
	}
}

// TestSeq14P86StableDynamicContinuitySurfaceSmoke is a smoke-level check that
// buildStableCharacterSheet and buildDynamicCharacterDigest produce distinct
// surfaces with correct surface_type labels and that characterResponseItem
// exposes both side by side.
func TestSeq14P86StableDynamicContinuitySurfaceSmoke(t *testing.T) {
	item := store.CharacterState{
		ID:                86,
		ChatSessionID:     "sess-seq14-p86",
		CharacterName:     "Mira",
		AppearanceJSON:    `{"appearance_observable":"tall, scar on left cheek","appearance_non_observable":"secretly anxious"}`,
		PersonalityJSON:   `{"core":"loyal, quiet"}`,
		StatusJSON:        `{"location":"bridge","emotion":"calm"}`,
		RelationshipsJSON: `{"user":{"summary":"trusts deeply","trust":0.8}}`,
		TurnIndex:         5,
	}
	snapshot := characterStaleSnapshot(item, nil, 5, "", map[string]struct{}{})
	relLane := buildCharacterRelationshipLane(item)

	stable := buildStableCharacterSheet(item, snapshot)
	dynamic := buildDynamicCharacterDigest(item, snapshot, relLane, nil, nil)

	if stable["surface_type"] != "stable_character_sheet" {
		t.Fatalf("SMOKE P86: stable surface_type = %v, want stable_character_sheet", stable["surface_type"])
	}
	if dynamic["surface_type"] != "dynamic_continuity_digest" {
		t.Fatalf("SMOKE P86: dynamic surface_type = %v, want dynamic_continuity_digest", dynamic["surface_type"])
	}

	if _, ok := stable["surface_version"]; !ok {
		t.Fatal("SMOKE P86: stable missing surface_version")
	}
	if _, ok := dynamic["surface_version"]; !ok {
		t.Fatal("SMOKE P86: dynamic missing surface_version")
	}

	for _, key := range []string{"current_status", "relationship_lane", "latest_interaction_anchor", "recent_change_summary"} {
		if _, ok := stable[key]; ok {
			t.Fatalf("SMOKE P86: stable must NOT carry volatile key %q", key)
		}
	}

	for _, key := range []string{"current_status", "relationship_lane", "latest_interaction_anchor"} {
		if _, ok := dynamic[key]; !ok {
			t.Fatalf("SMOKE P86: dynamic must carry volatile key %q", key)
		}
	}

	resp := characterResponseItem(item, snapshot, nil, nil)
	if _, ok := resp["stable_character_sheet"]; !ok {
		t.Fatal("SMOKE P86: response missing stable_character_sheet")
	}
	if _, ok := resp["dynamic_continuity_digest"]; !ok {
		t.Fatal("SMOKE P86: response missing dynamic_continuity_digest")
	}
}

// TestSeq14P87RelationLaneLatestInteractionReplaySmoke is a smoke-level check
// that relationship_lane and latest_interaction_anchor are connected inside
// the dynamic_continuity_digest and never leak into the stable_character_sheet.
func TestSeq14P87RelationLaneLatestInteractionReplaySmoke(t *testing.T) {
	item := store.CharacterState{
		ID:                87,
		ChatSessionID:     "sess-seq14-p87",
		CharacterName:     "Mira",
		AppearanceJSON:    `{"core":"short, silver hair"}`,
		PersonalityJSON:   `{"core":"calm"}`,
		StatusJSON:        `{"location":"bridge"}`,
		RelationshipsJSON: `{"user":{"summary":"wary ally","trust":0.6},"Kael":{"summary":"rival","tension":0.7},"Lira":{"summary":"mentor","trust":0.8}}`,
		TurnIndex:         12,
	}
	snapshot := characterStaleSnapshot(item, nil, 12, "", map[string]struct{}{})
	relLane := buildCharacterRelationshipLane(item)

	events := []store.CharacterEvent{
		{
			ID:            870,
			ChatSessionID: "sess-seq14-p87",
			CharacterName: "Mira",
			EventType:     "relationship_shift",
			TurnIndex:     11,
			DetailsJSON:   `{"summary":"Kael challenged the protagonist publicly."}`,
		},
	}
	anchor := buildCharacterLatestInteractionAnchor(&events[0])
	dynamic := buildDynamicCharacterDigest(item, snapshot, relLane, anchor, events)

	relItems := seq14RelationItems(t, dynamic["relationship_lane"])
	if len(relItems) == 0 {
		t.Fatal("SMOKE P87: relationship_lane must have items")
	}

	if _, ok := dynamic["protagonist_relation"].(map[string]any); !ok {
		t.Fatal("SMOKE P87: dynamic missing protagonist_relation")
	}
	otherRels := seq14RelationItems(t, dynamic["other_relations"])
	if len(otherRels) == 0 {
		t.Fatal("SMOKE P87: dynamic missing other_relations")
	}

	anchorMap, ok := dynamic["latest_interaction_anchor"].(map[string]any)
	if !ok {
		t.Fatalf("SMOKE P87: latest_interaction_anchor must be map, got %T", dynamic["latest_interaction_anchor"])
	}
	if anchorMap["event_type"] != "relationship_shift" {
		t.Fatalf("SMOKE P87: latest_interaction_anchor event_type = %v", anchorMap["event_type"])
	}

	stable := buildStableCharacterSheet(item, snapshot)
	for _, key := range []string{"relationship_lane", "latest_interaction_anchor", "current_status", "protagonist_relation"} {
		if _, ok := stable[key]; ok {
			t.Fatalf("SMOKE P87: stable must NOT leak dynamic key %q", key)
		}
	}
}

// TestSeq14P93StableCharacterSheetSurfaceFinalSmoke performs a final smoke test
// for the stable_character_sheet surface. Every expected key, axis label,
// version marker, and policy block must be present with the correct schema.
func TestSeq14P93StableCharacterSheetSurfaceFinalSmoke(t *testing.T) {
	item := store.CharacterState{
		ID:              93,
		ChatSessionID:   "sess-seq14-p93",
		CharacterName:   "Elara",
		AppearanceJSON:  `{"core":"tall, silver hair","outfit":"dark cloak"}`,
		PersonalityJSON: `{"core":"calm","quirk":"dry humor"}`,
		StatusJSON:      `{"location":"harbor","mood":"focused"}`,
		SpeechStyleJSON: `{"tone":"measured","pace":"slow"}`,
		TurnIndex:       5,
	}
	snapshot := characterStaleSnapshot(item, nil, 5, "", map[string]struct{}{})
	stable := buildStableCharacterSheet(item, snapshot)

	if stable["surface_version"] != "cc14a.v1" {
		t.Fatalf("P93: surface_version = %v, want cc14a.v1", stable["surface_version"])
	}
	if stable["surface_type"] != "stable_character_sheet" {
		t.Fatalf("P93: surface_type = %v, want stable_character_sheet", stable["surface_type"])
	}

	status, ok := stable["status"].(string)
	if !ok || status == "" {
		t.Fatal("P93: missing or empty status")
	}

	filledAxes := seq14StringSlice(t, stable["filled_axes"], "filled_axes")
	for _, axis := range []string{"appearance", "personality", "speech_style"} {
		if !seq14Contains(filledAxes, axis) {
			t.Fatalf("P93: filled_axes missing %q", axis)
		}
	}

	for _, key := range []string{"appearance", "appearance_core", "appearance_observable", "appearance_non_observable", "appearance_snapshot_keys", "personality", "speech_style"} {
		if _, ok := stable[key]; !ok {
			t.Fatalf("P93: stable missing top-level key %q", key)
		}
	}

	dp := seq14SubMap(t, stable, "durable_profile")
	for _, key := range []string{"appearance", "personality", "speech_style"} {
		if _, ok := dp[key]; !ok {
			t.Fatalf("P93: durable_profile missing key %q", key)
		}
	}

	sp := seq14SubMap(t, stable, "sparse_policy")
	if sp["mode"] != "omit_unknown_fields" {
		t.Fatalf("P93: sparse_policy.mode = %v, want omit_unknown_fields", sp["mode"])
	}
	seq14AssertStringSlice(t, sp, "filled_axes", 1)
	seq14AssertStringSlice(t, sp, "empty_axes", 0)
	seq14AssertStringSlice(t, sp, "dynamic_redirects", 1)
	redirects := seq14StringSlice(t, sp["dynamic_redirects"], "dynamic_redirects")
	for _, want := range []string{"current_status", "relationship_lane", "latest_interaction_anchor"} {
		if !seq14Contains(redirects, want) {
			t.Fatalf("P93: dynamic_redirects missing %q", want)
		}
	}

	if stable["source_turn"] != snapshot["last_observed_turn"] {
		t.Fatalf("P93: source_turn = %v, snapshot last_observed_turn = %v", stable["source_turn"], snapshot["last_observed_turn"])
	}
}

// TestSeq14P94DynamicDigestSurfaceFinalSmoke performs a final smoke test for
// the dynamic_continuity_digest surface. All expected keys, version markers,
// axis labels, admission metadata, budget block, and milestone ledger must be
// present and structurally correct.
func TestSeq14P94DynamicDigestSurfaceFinalSmoke(t *testing.T) {
	item := store.CharacterState{
		ID:                94,
		ChatSessionID:     "sess-seq14-p94",
		CharacterName:     "Kael",
		AppearanceJSON:    `{"core":"lean build","outfit":"traveler gear"}`,
		PersonalityJSON:   `{"core":"resourceful"}`,
		StatusJSON:        `{"location":"market","emotion":"alert"}`,
		RelationshipsJSON: `{"user":{"summary":"trusting ally","trust":0.8}}`,
		TurnIndex:         6,
	}
	events := []store.CharacterEvent{
		{ID: 200, ChatSessionID: "sess-seq14-p94", CharacterName: "Kael", EventType: "relationship_shift", TurnIndex: 5, DetailsJSON: `{"interaction":"helped defend"}`},
	}
	snapshot := characterStaleSnapshot(item, events, 6, "", map[string]struct{}{})
	relLane := buildCharacterRelationshipLane(item)
	latestEvent := events[0]
	latestAnchor := buildCharacterLatestInteractionAnchor(&latestEvent)
	dynamic := buildDynamicCharacterDigest(item, snapshot, relLane, latestAnchor, events)

	if dynamic["surface_version"] != "cc14b.v1" {
		t.Fatalf("P94: surface_version = %v, want cc14b.v1", dynamic["surface_version"])
	}
	if dynamic["surface_type"] != "dynamic_continuity_digest" {
		t.Fatalf("P94: surface_type = %v, want dynamic_continuity_digest", dynamic["surface_type"])
	}

	if _, ok := dynamic["status"].(string); !ok {
		t.Fatal("P94: missing status string")
	}

	filledAxes := seq14StringSlice(t, dynamic["filled_axes"], "filled_axes")
	if len(filledAxes) == 0 {
		t.Fatal("P94: filled_axes must not be empty")
	}
	if !seq14Contains(filledAxes, "current_status") {
		t.Fatal("P94: filled_axes missing current_status")
	}

	if dynamic["admission_class"] == nil {
		t.Fatal("P94: missing admission_class")
	}
	if dynamic["admission_basis"] == nil {
		t.Fatal("P94: missing admission_basis")
	}

	sg := seq14SubMap(t, dynamic, "stale_guard")
	if _, ok := sg["active"]; !ok {
		t.Fatal("P94: stale_guard missing active")
	}

	if dynamic["current_status"] == nil {
		t.Fatal("P94: missing current_status")
	}
	if _, ok := dynamic["current_status_summary"].(string); !ok {
		t.Fatal("P94: missing current_status_summary")
	}

	if _, ok := dynamic["current_snapshot"].(map[string]any); !ok {
		t.Fatal("P94: missing current_snapshot map")
	}

	if _, ok := dynamic["appearance_snapshot"]; !ok {
		t.Fatal("P94: missing appearance_snapshot")
	}

	for _, key := range []string{"relationship_summary_text", "relationship_primary_target", "relationship_display_mode", "protagonist_relation", "relationship_lane", "other_relations", "relationship_descriptor_lane"} {
		if _, ok := dynamic[key]; !ok {
			t.Fatalf("P94: dynamic missing relationship field %q", key)
		}
	}

	if dynamic["latest_interaction_anchor"] == nil {
		t.Fatal("P94: missing latest_interaction_anchor")
	}

	if _, ok := dynamic["milestone_ledger"].([]any); !ok {
		t.Fatal("P94: milestone_ledger must be []any")
	}

	db := seq14SubMap(t, dynamic, "digest_budget")
	if db["policy"] != "priority_capped" {
		t.Fatalf("P94: digest_budget.policy = %v, want priority_capped", db["policy"])
	}
	for _, key := range []string{"relationship_lane_cap", "milestone_cap", "milestone_read_window", "milestone_selection_policy", "relationship_lane_used", "milestones_used"} {
		if _, ok := db[key]; !ok {
			t.Fatalf("P94: digest_budget missing key %q", key)
		}
	}

	if _, ok := dynamic["recent_change_summary"]; !ok {
		t.Fatal("P94: missing recent_change_summary")
	}

	if dynamic["source_turn"] == nil {
		t.Fatal("P94: missing source_turn")
	}
}
