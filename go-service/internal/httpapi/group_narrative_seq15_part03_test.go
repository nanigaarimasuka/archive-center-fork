package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// TestSeq15P147RelationDescriptorLaneSmoke verifies P147:
// buildCharacterRelationshipLane produces a well-formed relationship descriptor
// surface with required fields and proper typing.
func TestSeq15P147RelationDescriptorLaneSmoke(t *testing.T) {
	item := store.CharacterState{
		ID:                147,
		ChatSessionID:     "sess-seq15-p147",
		CharacterName:     "Elara",
		RelationshipsJSON: `{"{{user}}":{"trust":"high","closeness":"warm","summary":"trusted companion"},"Kael":{"trust":"medium","tension":"rising","summary":"uneasy ally"}}`,
		TurnIndex:         31,
	}

	lane := buildCharacterRelationshipLane(item)

	if lane == nil {
		t.Fatal("relationship lane must not be nil")
	}

	if lane["surface_type"] != "relationship_lane" {
		t.Fatalf("relationship lane surface_type = %v, want relationship_lane", lane["surface_type"])
	}

	if lane["summary_text"] == nil {
		t.Fatal("relationship lane missing summary_text")
	}

	items := mapAnySlice(lane["items"])
	if len(items) == 0 {
		t.Fatal("relationship lane items should not be empty for populated input")
	}

	firstItem := items[0]
	if firstItem["target"] != "{{user}}" {
		t.Fatalf("first item target = %v, want {{user}}", firstItem["target"])
	}
}

// TestSeq15P152StableCurrentSnapshotFieldBoundary verifies P152:
// current snapshot data belongs to dynamic/current surfaces, while the stable
// character sheet only points volatile readers toward the dynamic lane.
func TestSeq15P152StableCurrentSnapshotFieldBoundary(t *testing.T) {
	item := store.CharacterState{
		ID:              152,
		ChatSessionID:   "sess-seq15-p152",
		CharacterName:   "Riven",
		AppearanceJSON:  `{"height":"tall","outfit":"rain-dark coat","expression":"tired","internal_feeling":"hiding fear"}`,
		PersonalityJSON: `{"core":"protective","flaw":"secretive"}`,
		SpeechStyleJSON: `{"tone":"dry","pace":"quick"}`,
		StatusJSON:      `{"location":"north bridge","mood":"wary","goal":"stall the envoy"}`,
		RelationshipsJSON: `{
			"{{user}}":{"trust":"high","closeness":"guarded","summary":"trusted but tested ally"}
		}`,
		TurnIndex: 18,
	}

	snapshot := characterStaleSnapshot(item, nil, 18, "", map[string]struct{}{})
	relationshipLane := buildCharacterRelationshipLane(item)
	digest := buildDynamicCharacterDigest(item, snapshot, relationshipLane, nil, nil)
	stable := buildStableCharacterSheet(item, snapshot)

	currentSnapshot := asMap(digest["current_snapshot"])
	if len(currentSnapshot) == 0 {
		t.Fatal("dynamic digest missing current_snapshot")
	}
	if _, ok := currentSnapshot["status"].(map[string]any); !ok {
		t.Fatalf("current_snapshot.status should be map, got %T", currentSnapshot["status"])
	}
	appearanceSnapshot := asMap(currentSnapshot["appearance"])
	for _, want := range []string{"outfit", "expression"} {
		if _, ok := appearanceSnapshot[want]; !ok {
			t.Fatalf("current_snapshot.appearance missing transient key %q: %+v", want, appearanceSnapshot)
		}
	}
	if _, ok := currentSnapshot["relationship_focus"].(map[string]any); !ok {
		t.Fatalf("current_snapshot.relationship_focus should be map, got %T", currentSnapshot["relationship_focus"])
	}

	for _, forbidden := range []string{"current_snapshot", "current_status", "relationship_focus", "relationship_lane", "latest_interaction_anchor", "stale_guard"} {
		if _, ok := stable[forbidden]; ok {
			t.Fatalf("stable sheet must not own current snapshot field %q", forbidden)
		}
	}
	stableRedirects := stringsFromAny(asMap(stable["sparse_policy"])["dynamic_redirects"])
	mustContainAll(t, stableRedirects, []string{"current_status", "relationship_lane", "latest_interaction_anchor", "appearance_snapshot"})
}

// TestSeq15P153DigestBudgetPerFieldCharacterBudget verifies P153:
// compactness is expressed as explicit per-field digest budget caps and used
// counts, not as an opaque whole-character budget.
func TestSeq15P153DigestBudgetPerFieldCharacterBudget(t *testing.T) {
	item := store.CharacterState{
		ID:            153,
		ChatSessionID: "sess-seq15-p153",
		CharacterName: "Maia",
		StatusJSON:    `{"location":"archive vault","mood":"alert"}`,
		RelationshipsJSON: `{
			"{{user}}":{"trust":"high","summary":"field partner"},
			"Aren":{"trust":"medium","summary":"old friend"},
			"Bryn":{"tension":"rising","summary":"rival"},
			"Cato":{"closeness":"warm","summary":"student"},
			"Dena":{"distance":"far","summary":"distant sibling"},
			"Eris":{"stance":"hostile","summary":"enemy agent"}
		}`,
		TurnIndex: 40,
	}
	events := []store.CharacterEvent{
		{CharacterName: "Maia", TurnIndex: 12, EventType: "status_change", DetailsJSON: `{"summary":"opened the vault"}`},
		{CharacterName: "Maia", TurnIndex: 18, EventType: "relationship_shift", DetailsJSON: `{"summary":"trusted the player with the cipher"}`},
		{CharacterName: "Maia", TurnIndex: 26, EventType: "personality_change", DetailsJSON: `{"summary":"became less cautious"}`},
		{CharacterName: "Maia", TurnIndex: 34, EventType: "appearance_change", DetailsJSON: `{"summary":"changed disguise"}`},
	}
	snapshot := characterStaleSnapshot(item, events, 40, "", map[string]struct{}{})
	relationshipLane := buildCharacterRelationshipLane(item)
	latest := buildCharacterLatestInteractionAnchor(&events[len(events)-1])
	digest := buildDynamicCharacterDigest(item, snapshot, relationshipLane, latest, events)

	if _, ok := digest["character_budget"]; ok {
		t.Fatal("dynamic digest should not expose opaque character_budget")
	}
	budget := asMap(digest["digest_budget"])
	expected := map[string]any{
		"policy":                     "priority_capped",
		"relationship_lane_cap":      4,
		"milestone_cap":              3,
		"milestone_read_window":      8,
		"milestone_selection_policy": "latest_plus_priority_events",
	}
	for key, want := range expected {
		if got := budget[key]; got != want {
			t.Fatalf("digest_budget[%q] = %v, want %v", key, got, want)
		}
	}
	if used, ok := budget["relationship_lane_used"].(int); !ok || used > 4 {
		t.Fatalf("relationship_lane_used = %v, want int <= 4", budget["relationship_lane_used"])
	}
	if used, ok := budget["milestones_used"].(int); !ok || used > 3 {
		t.Fatalf("milestones_used = %v, want int <= 3", budget["milestones_used"])
	}
	if len(mapAnySlice(digest["relationship_descriptor_lane"])) > 4 {
		t.Fatal("relationship_descriptor_lane exceeds digest relationship cap")
	}
	if len(mapAnySlice(digest["milestone_ledger"])) > 3 {
		t.Fatal("milestone_ledger exceeds digest milestone cap")
	}
}

// TestSeq15P154RelationDescriptorBandGranularity verifies P154:
// descriptor bands stay readable and coarse-grained, prioritizing trust,
// closeness, and tension while capping output size.
func TestSeq15P154RelationDescriptorBandGranularity(t *testing.T) {
	item := store.CharacterState{
		ID:            154,
		ChatSessionID: "sess-seq15-p154",
		CharacterName: "Selene",
		RelationshipsJSON: `{
			"{{user}}":{
				"trust":"high",
				"closeness":"warm",
				"tension":"low",
				"bond":"oath-bound",
				"distance":"near",
				"stance":"protective",
				"summary":"trusted protagonist anchor"
			},
			"Orin":{"trust":"low","tension":"high","summary":"dangerous rival"}
		}`,
		TurnIndex: 22,
	}
	lane := buildCharacterRelationshipLane(item)
	protagonist := asMap(lane["protagonist_relation"])
	bands := mapAnyOrEmptyStringSlice(protagonist, "descriptor_bands")

	if len(bands) != 3 {
		t.Fatalf("descriptor_bands length = %d, want cap of 3: %v", len(bands), bands)
	}
	want := []string{"trust: high", "closeness: warm", "tension: low"}
	for i, expected := range want {
		if bands[i] != expected {
			t.Fatalf("descriptor_bands[%d] = %q, want %q; all=%v", i, bands[i], expected, bands)
		}
	}
	for _, forbidden := range []string{"bond: oath-bound", "distance: near", "stance: protective"} {
		for _, band := range bands {
			if band == forbidden {
				t.Fatalf("descriptor bands should not include overflow band %q", forbidden)
			}
		}
	}
	if !strings.Contains(stringFromMap(lane, "descriptor_summary"), "trust: high") {
		t.Fatalf("descriptor_summary = %v, want primary readable band summary", lane["descriptor_summary"])
	}
}

// TestSeq15P155MilestoneLedgerNarrativeSummaryRoleSplit verifies P155:
// milestone ledger remains a compact event ledger, while the latest narrative
// summary is represented separately through latest_interaction/recent_change.
func TestSeq15P155MilestoneLedgerNarrativeSummaryRoleSplit(t *testing.T) {
	item := store.CharacterState{
		ID:            155,
		ChatSessionID: "sess-seq15-p155",
		CharacterName: "Ilya",
		StatusJSON:    `{"location":"harbor","goal":"protect witness"}`,
		TurnIndex:     60,
	}
	events := []store.CharacterEvent{
		{CharacterName: "Ilya", TurnIndex: 44, EventType: "relationship_shift", DetailsJSON: `{"summary":"swore to protect the witness","detail":"lasting relationship promise"}`},
		{CharacterName: "Ilya", TurnIndex: 48, EventType: "status_change", DetailsJSON: `{"summary":"moved to the harbor"}`},
		{CharacterName: "Ilya", TurnIndex: 52, EventType: "personality_change", DetailsJSON: `{"summary":"became willing to trust help"}`},
		{CharacterName: "Ilya", TurnIndex: 58, EventType: "dialogue", DetailsJSON: `{"summary":"warned that the ship was watched"}`},
	}
	snapshot := characterStaleSnapshot(item, events, 60, "", map[string]struct{}{})
	relationshipLane := buildCharacterRelationshipLane(item)
	latest := buildCharacterLatestInteractionAnchor(&events[len(events)-1])
	digest := buildDynamicCharacterDigest(item, snapshot, relationshipLane, latest, events)

	ledger := mapAnySlice(digest["milestone_ledger"])
	if len(ledger) == 0 || len(ledger) > 3 {
		t.Fatalf("milestone_ledger length = %d, want 1..3", len(ledger))
	}
	for i, entry := range ledger {
		for _, key := range []string{"event_type", "turn_index", "summary_text", "details"} {
			if _, ok := entry[key]; !ok {
				t.Fatalf("milestone_ledger[%d] missing %q: %+v", i, key, entry)
			}
		}
		for _, forbidden := range []string{"narrative_summary", "recent_change_summary", "latest_interaction_anchor"} {
			if _, ok := entry[forbidden]; ok {
				t.Fatalf("milestone_ledger[%d] must not own summary surface %q", i, forbidden)
			}
		}
	}
	if got := digest["recent_change_summary"]; got != "warned that the ship was watched" {
		t.Fatalf("recent_change_summary = %v, want latest interaction summary", got)
	}
	latestMap := asMap(digest["latest_interaction_anchor"])
	if latestMap["event_type"] != "dialogue" {
		t.Fatalf("latest_interaction_anchor.event_type = %v, want dialogue", latestMap["event_type"])
	}
}

func TestSeq1415AuditCharactersRouteExposesClosedCharacterSurfaces(t *testing.T) {
	fake := &narrativeFakeStore{
		characterStates: []store.CharacterState{
			{
				ID:              141501,
				ChatSessionID:   "sess-seq1415-audit-char",
				CharacterName:   "AuditRiven",
				AppearanceJSON:  `{"height":"tall","outfit":"travel coat","internal_feeling":"hiding fear"}`,
				PersonalityJSON: `{"core":"protective","flaw":"secretive"}`,
				SpeechStyleJSON: `{"tone":"dry","pace":"quick"}`,
				StatusJSON:      `{"location":"north bridge","mood":"wary","goal":"stall the envoy"}`,
				RelationshipsJSON: `{
					"{{user}}":{"trust":"high","closeness":"guarded","tension":"low","summary":"trusted but tested ally"},
					"Orin":{"trust":"low","tension":"high","summary":"dangerous rival"}
				}`,
				TurnIndex: 18,
			},
		},
		characterEvents: []store.CharacterEvent{
			{
				ID:            141502,
				ChatSessionID: "sess-seq1415-audit-char",
				CharacterName: "AuditRiven",
				TurnIndex:     19,
				EventType:     "dialogue",
				DetailsJSON:   `{"summary":"warned the player not to trust Orin"}`,
			},
		},
		chatLogs: []store.ChatLog{
			{ID: 1, ChatSessionID: "sess-seq1415-audit-char", TurnIndex: 20, Role: "assistant", Content: "AuditRiven keeps watch on the bridge."},
		},
	}
	srv := setupTestServer()
	srv.Store = fake
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodGet, "/characters/sess-seq1415-audit-char", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /characters status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode characters response: %v", err)
	}
	items := mapAnySlice(resp["characters"])
	if len(items) != 1 {
		t.Fatalf("characters length = %d, want 1; resp=%+v", len(items), resp)
	}
	item := items[0]

	stable := asMap(item["stable_character_sheet"])
	if stable["surface_type"] != "stable_character_sheet" {
		t.Fatalf("route stable surface_type = %v, want stable_character_sheet", stable["surface_type"])
	}
	for _, forbidden := range []string{"current_status", "current_snapshot", "relationship_lane", "latest_interaction_anchor"} {
		if _, ok := stable[forbidden]; ok {
			t.Fatalf("route stable sheet leaked current/dynamic key %q", forbidden)
		}
	}
	stableRedirects := stringsFromAny(asMap(stable["sparse_policy"])["dynamic_redirects"])
	mustContainAll(t, stableRedirects, []string{"current_status", "relationship_lane", "latest_interaction_anchor", "appearance_snapshot"})

	dynamic := asMap(item["dynamic_continuity_digest"])
	if dynamic["surface_type"] != "dynamic_continuity_digest" {
		t.Fatalf("route dynamic surface_type = %v, want dynamic_continuity_digest", dynamic["surface_type"])
	}
	if _, ok := dynamic["current_snapshot"].(map[string]any); !ok {
		t.Fatalf("route dynamic digest missing current_snapshot map, got %T", dynamic["current_snapshot"])
	}
	budget := asMap(dynamic["digest_budget"])
	if budget["relationship_lane_cap"] != float64(4) && budget["relationship_lane_cap"] != 4 {
		t.Fatalf("route digest relationship_lane_cap = %v, want 4", budget["relationship_lane_cap"])
	}
	if budget["milestone_cap"] != float64(3) && budget["milestone_cap"] != 3 {
		t.Fatalf("route digest milestone_cap = %v, want 3", budget["milestone_cap"])
	}

	relationshipLane := asMap(item["relationship_lane"])
	if relationshipLane["surface_type"] != "relationship_lane" {
		t.Fatalf("route relationship_lane surface_type = %v, want relationship_lane", relationshipLane["surface_type"])
	}
	primaryBands := stringsFromAny(relationshipLane["primary_descriptor_bands"])
	mustContainAll(t, primaryBands, []string{"trust: high", "closeness: guarded", "tension: low"})

	anchor := asMap(item["latest_interaction_anchor"])
	if anchor["surface_type"] != "latest_interaction_anchor" {
		t.Fatalf("route latest_interaction_anchor surface_type = %v, want latest_interaction_anchor", anchor["surface_type"])
	}
	if anchor["summary_text"] != "warned the player not to trust Orin" {
		t.Fatalf("route latest_interaction_anchor summary = %v", anchor["summary_text"])
	}
}
