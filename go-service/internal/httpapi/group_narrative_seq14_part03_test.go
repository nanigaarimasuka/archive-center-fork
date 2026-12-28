package httpapi

import (
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// TestSeq14P95RelationLaneDescriptorStructuredSlot verifies that the
// relationship_lane surface exposes descriptor_bands as a structured slot
// on each item, and that descriptor_summary and primary_descriptor_bands
// are present at the surface root.
func TestSeq14P95RelationLaneDescriptorStructuredSlot(t *testing.T) {
	item := store.CharacterState{
		ID:                95,
		ChatSessionID:     "sess-seq14-p95",
		CharacterName:     "Nyx",
		AppearanceJSON:    `{"core":"short stature"}`,
		PersonalityJSON:   `{"core":"cunning"}`,
		RelationshipsJSON: `{"user":{"summary":"wary respect","trust":"high","closeness":"moderate","tension":"low"}}`,
		TurnIndex:         4,
	}
	relLane := buildCharacterRelationshipLane(item)

	if relLane["surface_version"] != "rl14a.v1" {
		t.Fatalf("P95: surface_version = %v, want rl14a.v1", relLane["surface_version"])
	}
	if relLane["surface_type"] != "relationship_lane" {
		t.Fatalf("P95: surface_type = %v, want relationship_lane", relLane["surface_type"])
	}

	items := seq14RelationItems(t, relLane["items"])
	if len(items) == 0 {
		t.Fatal("P95: expected at least 1 item in relationship_lane")
	}
	foundBands := false
	for _, entry := range items {
		bands := seq14StringSlice(t, entry["descriptor_bands"], "descriptor_bands")
		if len(bands) > 0 {
			foundBands = true
			break
		}
	}
	if !foundBands {
		t.Fatal("P95: no item in relationship_lane has non-empty descriptor_bands")
	}

	seq14AssertStringSlice(t, relLane, "primary_descriptor_bands", 0)

	if _, ok := relLane["descriptor_summary"]; !ok {
		t.Fatal("P95: relationship_lane missing descriptor_summary")
	}

	if relLane["display_mode"] != "protagonist_first_then_observed_order" {
		t.Fatalf("P95: display_mode = %v", relLane["display_mode"])
	}

	for i, entry := range items {
		for _, key := range []string{"target", "summary_text", "state_snapshot", "descriptor_bands", "display_priority"} {
			if _, ok := entry[key]; !ok {
				t.Fatalf("P95: item[%d] missing key %q", i, key)
			}
		}
	}
}

// TestSeq14P96WeakInputBaselineFocusPriority verifies that the stale_guard
// correctly handles weak-input baselines: a character with anchor data should
// have allow_weak_input_carry_forward=true, while a character with no anchors
// and a large freshness gap should be stale.
func TestSeq14P96WeakInputBaselineFocusPriority(t *testing.T) {

	anchored := store.CharacterState{
		ID:              96,
		ChatSessionID:   "sess-seq14-p96a",
		CharacterName:   "Serin",
		AppearanceJSON:  `{"core":"bright eyes"}`,
		PersonalityJSON: `{"core":"loyal"}`,
		StatusJSON:      `{"location":"camp"}`,
		TurnIndex:       7,
	}
	snapshotA := characterStaleSnapshot(anchored, nil, 8, "", map[string]struct{}{})
	guardA := seq14SubMap(t, snapshotA, "stale_guard")
	if guardA["active"] == true {
		t.Fatal("P96-A: anchored character stale_guard.active must not be true")
	}
	if carryForward, ok := guardA["allow_weak_input_carry_forward"].(bool); !ok || !carryForward {
		t.Fatalf("P96-A: anchored character allow_weak_input_carry_forward = %v, want true", guardA["allow_weak_input_carry_forward"])
	}
	if snapshotA["is_stale"] == true {
		t.Fatal("P96-A: anchored character must not be stale")
	}

	transient := store.CharacterState{
		ID:            96,
		ChatSessionID: "sess-seq14-p96b",
		CharacterName: "unknown woman",
		TurnIndex:     2,
	}
	snapshotB := characterStaleSnapshot(transient, nil, 10, "", map[string]struct{}{})
	if snapshotB["is_stale"] != true {
		t.Fatal("P96-B: transient descriptor with no anchors and large gap must be stale")
	}
	guardB := seq14SubMap(t, snapshotB, "stale_guard")
	if carryForward, ok := guardB["allow_weak_input_carry_forward"].(bool); !ok || carryForward {
		t.Fatalf("P96-B: transient stale_guard allow_weak_input_carry_forward = %v, want false", guardB["allow_weak_input_carry_forward"])
	}

	if snapshotA["admission_class"] != "major_recurring" {
		t.Fatalf("P96-C: anchored character admission_class = %v, want major_recurring", snapshotA["admission_class"])
	}
	if snapshotB["admission_class"] != "transient_descriptor" {
		t.Fatalf("P96-C: transient descriptor admission_class = %v, want transient_descriptor", snapshotB["admission_class"])
	}
}
