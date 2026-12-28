package httpapi

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

// TestCompleteTurnConflictResolutionAndRetentionInTrace verifies EA-1h/EA-1i/EA-1l
// policy helpers without relying on a full live provider replay.
func TestCompleteTurnConflictResolutionAndRetentionInTrace(t *testing.T) {
	lineage := parseJSONMap(`{"conflict_class":"hard_contradiction","confidence":0.72,"field_class":"identity","high_impact":true,"importance_tier":"critical"}`)
	decision := directEvidenceConflictResolution(
		store.DirectEvidence{ID: 1, EvidenceKind: "turn_excerpt", EvidenceText: "Alice no longer trusts Bob.", CaptureVerification: "verified"},
		lineage,
		"verified_direct",
		"verified",
		"finalize",
		"critical",
	)
	if decision["policy_version"] != "ea1h.v1" || decision["confidence_policy_version"] != "ea1i.v1" {
		t.Fatalf("conflict policy versions mismatch: %#v", decision)
	}
	if decision["classification"] != "hard_contradiction" || decision["route"] != "manual_review" || decision["requires_manual_review"] != true {
		t.Fatalf("conflict decision = %#v, want hard_contradiction/manual_review", decision)
	}
	contract := directEvidenceStateContract()
	if contract["retention_policy_version"] != "ea1l.v1" {
		t.Fatalf("retention policy version = %v, want ea1l.v1", contract["retention_policy_version"])
	}
	if contract["retention_windows_turns"] != nil || contract["retention_basis"] != "lifecycle_lineage_no_turn_expiry" {
		t.Fatalf("turn-count retention window still active: %#v", contract)
	}
}

// TestCompleteTurnRelationshipV2SurvivesCanonicalPromotion (P452 HS-1g, P502 HS-1j).
// V2 additive fields must survive save and canonical promotion with provenance.
func TestCompleteTurnRelationshipV2SurvivesCanonicalPromotion(t *testing.T) {
	fake := &turnRecordingStore{}
	srv := NewServer(config.Default())
	srv.Store = fake
	srv.StoreOpenError = nil

	extraction := normalizeCriticExtraction(map[string]any{
		"turn_summary":     "Elena reveals her hidden fear to Kael under moonlight.",
		"importance_score": 8,
		"relationship_memory": map[string]any{
			"bond_and_distance": "Elena trusts Kael deeply after the ritual.",
			"trust":             0.92,
			"confidence":        0.88,
			"identity":          map[string]any{"self_concept": "protector"},
			"core_state":        map[string]any{"affection": 0.9, "tension": 0.2},
			"dynamics":          map[string]any{"power_balance": "equal"},
			"context":           map[string]any{"setting": "moonlit garden"},
			"history":           map[string]any{"first_meeting": "archive hall"},
			"verification":      map[string]any{"source": "critic_v2"},
			"desire":            map[string]any{"stated": "protect Kael"},
			"fear":              map[string]any{"revealed": "losing Kael"},
			"wound":             map[string]any{"old": "betrayed by mentor"},
			"mask":              map[string]any{"public": "aloof scholar"},
			"bond":              map[string]any{"type": "trust"},
			"fixation":          map[string]any{"topic": "ancient seals"},
		},
	})

	result := srv.saveCriticExtractionArtifacts(context.Background(), "sess-v2", 15, extraction, "Elena trusts Kael.", completeTurnEmbeddingConfig{}, time.Unix(1500, 0))
	if result.CanonicalStateLayers != 1 || len(fake.savedCanonicalLayers) != 1 {
		t.Fatalf("expected 1 canonical layer, got result=%d store=%d", result.CanonicalStateLayers, len(fake.savedCanonicalLayers))
	}
	cl := fake.savedCanonicalLayers[0]
	if cl.LayerType != "relationship_state" {
		t.Fatalf("layer type = %q, want relationship_state", cl.LayerType)
	}
	if cl.SourceTurn != 15 || cl.LastVerifiedTurn != 15 || cl.Confidence < 0.7 {
		t.Fatalf("provenance not preserved: %#v", cl)
	}

	var content map[string]any
	if err := json.Unmarshal([]byte(cl.Content), &content); err != nil {
		t.Fatalf("content decode: %v", err)
	}
	for _, key := range []string{"identity", "core_state", "dynamics", "context", "history", "verification", "desire", "fear", "wound", "mask", "bond", "fixation"} {
		if _, ok := content[key]; !ok {
			t.Fatalf("missing v2 field %q in content", key)
		}
	}
	if content["bond_and_distance"] != "Elena trusts Kael deeply after the ritual." {
		t.Fatalf("v1 bond_and_distance lost: %v", content["bond_and_distance"])
	}
}

// TestCompleteTurnRelationshipV1BackfillDefaults (P518 HS-1k).
// Missing v2 sections should receive safe minimal defaults without destructive rewrite.
func TestCompleteTurnRelationshipV1BackfillDefaults(t *testing.T) {
	fake := &turnRecordingStore{}
	srv := NewServer(config.Default())
	srv.Store = fake
	srv.StoreOpenError = nil

	extraction := normalizeCriticExtraction(map[string]any{
		"turn_summary":     "Old v1 payload without v2 sections.",
		"importance_score": 5,
		"relationship_memory": map[string]any{
			"bond_and_distance": "Mina tolerates Rowan.",
			"trust":             0.6,
			"confidence":        0.85,
			"verification":      "verified",
		},
	})

	result := srv.saveCriticExtractionArtifacts(context.Background(), "sess-v1", 10, extraction, "Mina tolerates Rowan.", completeTurnEmbeddingConfig{}, time.Unix(1000, 0))
	if result.CanonicalStateLayers != 1 || len(fake.savedCanonicalLayers) != 1 {
		t.Fatalf("expected 1 canonical layer, got result=%d store=%d", result.CanonicalStateLayers, len(fake.savedCanonicalLayers))
	}
	cl := fake.savedCanonicalLayers[0]
	var content map[string]any
	if err := json.Unmarshal([]byte(cl.Content), &content); err != nil {
		t.Fatalf("content decode: %v", err)
	}
	if content["bond_and_distance"] != "Mina tolerates Rowan." {
		t.Fatalf("v1 bond_and_distance lost: %v", content["bond_and_distance"])
	}
	if content["trust"] != 0.6 {
		t.Fatalf("v1 trust lost: %v", content["trust"])
	}
	for _, key := range []string{"identity", "core_state", "dynamics", "context", "history", "desire", "fear", "wound", "mask", "bond", "fixation"} {
		v, ok := content[key]
		if !ok {
			t.Fatalf("missing v2 default field %q", key)
		}
		m, isMap := v.(map[string]any)
		if !isMap || len(m) != 0 {
			t.Fatalf("v2 default field %q should be empty map, got %v", key, v)
		}
	}
}

// TestCompleteTurnWorldStatePromotesWhenVerified (P469 HS-1h).
// World rules / faction status / region pressure should promote to canonical world_state.
func TestCompleteTurnWorldStatePromotesWhenVerified(t *testing.T) {
	fake := &turnRecordingStore{}
	srv := NewServer(config.Default())
	srv.Store = fake
	srv.StoreOpenError = nil

	extraction := normalizeCriticExtraction(map[string]any{
		"turn_summary":     "The Northern faction gains influence after the treaty.",
		"importance_score": 7,
		"world_rules": []any{
			map[string]any{"key": "faction_north", "value": "ascendant", "scope": "global"},
			map[string]any{"key": "region_pressure", "value": "high", "scope": "borderlands"},
		},
		"faction_status":    map[string]any{"north": "rising", "south": "stable"},
		"region_pressure":   map[string]any{"borderlands": 0.8},
		"offscreen_threads": []any{map[string]any{"title": "spy network", "status": "active"}},
	})

	result := srv.saveCriticExtractionArtifacts(context.Background(), "sess-world", 20, extraction, "Northern faction ascendant.", completeTurnEmbeddingConfig{}, time.Unix(2000, 0))
	if result.ActiveStates != 1 {
		t.Fatalf("active states saved = %d, want 1", result.ActiveStates)
	}
	if result.CanonicalStateLayers != 1 || len(fake.savedCanonicalLayers) != 1 {
		t.Fatalf("expected 1 canonical layer, got result=%d store=%d", result.CanonicalStateLayers, len(fake.savedCanonicalLayers))
	}
	cl := fake.savedCanonicalLayers[0]
	if cl.LayerType != "world_state" {
		t.Fatalf("layer type = %q, want world_state", cl.LayerType)
	}
	if cl.SourceTurn != 20 || cl.LastVerifiedTurn != 20 || cl.Confidence < 0.7 {
		t.Fatalf("provenance not preserved: %#v", cl)
	}
	var content map[string]any
	if err := json.Unmarshal([]byte(cl.Content), &content); err != nil {
		t.Fatalf("content decode: %v", err)
	}
	rules, ok := content["rules"].([]any)
	if !ok || len(rules) != 2 {
		t.Fatalf("expected 2 rules, got %v", content["rules"])
	}
	if content["version"] != "world_state.v1" {
		t.Fatalf("version mismatch: %v", content["version"])
	}
	if _, ok := content["faction_status"]; !ok {
		t.Fatalf("faction_status missing")
	}
	if _, ok := content["region_pressure"]; !ok {
		t.Fatalf("region_pressure missing")
	}
	if _, ok := content["offscreen_threads"]; !ok {
		t.Fatalf("offscreen_threads missing")
	}
}

func TestCompleteTurnWorldStateRulesAlsoSaveWorldRules(t *testing.T) {
	fake := &turnRecordingStore{}
	srv := NewServer(config.Default())
	srv.Store = fake
	srv.StoreOpenError = nil

	extraction := normalizeCriticExtraction(map[string]any{
		"turn_summary":     "The heated beam can crack under river ice shock.",
		"importance_score": 7,
		"world_state": map[string]any{
			"version":      "world_state.v1",
			"confidence":   0.9,
			"verification": "verified",
			"rules": []any{
				map[string]any{"category": "setting", "key": "ice_wedge_effect", "scope": "session", "scope_name": "Demolition Logic", "value": "Superheated steel can fracture when shocked with freezing river water."},
			},
		},
	})

	result := srv.saveCriticExtractionArtifacts(context.Background(), "sess-world-rules", 22, extraction, "The team confirms the ice wedge demolition logic.", completeTurnEmbeddingConfig{}, time.Unix(2200, 0))
	if result.WorldRules != 1 || len(fake.savedWorldRules) != 1 {
		t.Fatalf("world_state.rules should save 1 world rule, got result=%d store=%d", result.WorldRules, len(fake.savedWorldRules))
	}
	saved := fake.savedWorldRules[0]
	if saved.Key != "ice_wedge_effect" || saved.Category != "setting" || saved.ScopeName != "Demolition Logic" {
		t.Fatalf("world rule fields not preserved: %+v", saved)
	}
	if result.CanonicalStateLayers != 1 || len(fake.savedCanonicalLayers) != 1 {
		t.Fatalf("world_state should still promote to canonical layer, got result=%d store=%d", result.CanonicalStateLayers, len(fake.savedCanonicalLayers))
	}
}

// TestCompleteTurnWorldStateLowConfidenceBlocked (P469 HS-1h filtering).
// Low-confidence or unverified world state must not promote to canonical.
func TestCompleteTurnWorldStateLowConfidenceBlocked(t *testing.T) {
	fake := &turnRecordingStore{}
	srv := NewServer(config.Default())
	srv.Store = fake
	srv.StoreOpenError = nil

	extraction := normalizeCriticExtraction(map[string]any{
		"turn_summary":     "Rumors about world changes remain unverified.",
		"importance_score": 4,
		"world_rules": []any{
			map[string]any{"key": "rumor", "value": "maybe true", "scope": "global"},
		},
		"world_state": map[string]any{
			"confidence":   0.4,
			"verification": "pending",
		},
	})

	result := srv.saveCriticExtractionArtifacts(context.Background(), "sess-world-low", 21, extraction, "Rumors.", completeTurnEmbeddingConfig{}, time.Unix(2100, 0))
	if result.ActiveStates != 1 {
		t.Fatalf("active states saved = %d, want 1", result.ActiveStates)
	}
	if result.CanonicalStateLayers != 0 || len(fake.savedCanonicalLayers) != 0 {
		t.Fatalf("low-confidence/unverified world state should not promote, got result=%d layers=%#v", result.CanonicalStateLayers, fake.savedCanonicalLayers)
	}
}

func TestCompleteTurnLegacyPhysicalConditionDoesNotWriteLooseStatusEffect(t *testing.T) {
	fake := &turnRecordingStore{}
	srv := NewServer(config.Default())
	srv.Store = fake
	srv.StoreOpenError = nil

	extraction := normalizeCriticExtraction(map[string]any{
		"turn_summary":      "Mina fell from the stairs and fractured her left arm.",
		"importance_score":  8,
		"evidence_excerpts": []any{"Mina fell from the stairs and fractured her left arm."},
		"entities": map[string]any{
			"characters": []any{map[string]any{"name": "Mina", "entity_type": "character"}},
		},
		"physical_conditions": []any{
			map[string]any{
				"owner_entity_key":          "Mina",
				"condition_label":           "fractured left arm",
				"effect_kind":               "injury",
				"severity_text":             "painful and movement-limiting",
				"body_area":                 "left arm",
				"duration_policy":           "unknown_until_updated",
				"age_or_vulnerability_note": "age not specified; do not infer healing speed",
				"evidence_excerpt":          "Mina fell from the stairs and fractured her left arm.",
			},
		},
	})

	result := srv.saveCriticExtractionArtifacts(context.Background(), "sess-physical-condition", 23, extraction, "Mina fell from the stairs and fractured her left arm.", completeTurnEmbeddingConfig{}, time.Unix(2300, 0))
	if result.PhysicalConditions != 0 || result.StatusEffects != 0 {
		t.Fatalf("legacy physical condition must not write loose effects: PhysicalConditions=%d StatusEffects=%d errors=%v", result.PhysicalConditions, result.StatusEffects, result.ErrorDetails)
	}
	if result.StatusSchemaDefinitions != 0 || len(fake.savedStatusDefinitions) != 0 || len(fake.savedStatusEffects) != 0 {
		t.Fatalf("legacy physical condition left canonical status artifacts: definitions=%d effects=%d", len(fake.savedStatusDefinitions), len(fake.savedStatusEffects))
	}
}

func TestCompleteTurnLegacyEntityConditionDoesNotDurablyMergeOrWriteEffect(t *testing.T) {
	fake := &turnRecordingStore{}
	srv := NewServer(config.Default())
	srv.Store = fake
	srv.StoreOpenError = nil

	extraction := normalizeCriticExtraction(map[string]any{
		"turn_summary":      "The sacred sword broke during the duel.",
		"importance_score":  8,
		"evidence_excerpts": []any{"The sacred sword broke during the duel."},
		"entities": map[string]any{
			"items": []any{map[string]any{
				"name": "sacred sword", "entity_type": "item", "description": "a legendary blade",
				"reference_contract": "critic_entity_reference.v1", "reference_scope": "session_stable", "name_expression": "sacred sword", "evidence_excerpt": "sacred sword broke",
			}},
		},
		"entity_conditions": []any{
			map[string]any{
				"owner_entity_key":  "Sacred Sword",
				"owner_entity_type": "item",
				"condition_label":   "blade broken",
				"effect_kind":       "debuff",
				"evidence_excerpt":  "The sacred sword broke during the duel.",
				"duration_policy":   "unknown_until_updated",
			},
		},
	})

	result := srv.saveCriticExtractionArtifacts(context.Background(), "sess-entity-condition", 24, extraction, "The sacred sword broke during the duel.", completeTurnEmbeddingConfig{}, time.Unix(2400, 0))
	if result.EntityConditions != 0 || result.StatusEffects != 0 {
		t.Fatalf("legacy entity condition must not write loose effects: EntityConditions=%d StatusEffects=%d errors=%v", result.EntityConditions, result.StatusEffects, result.ErrorDetails)
	}
	if result.StatusSchemaDefinitions != 0 || len(fake.savedStatusDefinitions) != 0 || len(fake.savedStatusEffects) != 0 {
		t.Fatalf("legacy entity condition left canonical status artifacts: definitions=%d effects=%d", len(fake.savedStatusDefinitions), len(fake.savedStatusEffects))
	}
	if len(fake.savedEntities) != 1 {
		t.Fatalf("expected one saved item entity, got %d", len(fake.savedEntities))
	}
	if fake.savedEntities[0].Description != "a legendary blade" {
		t.Fatalf("legacy condition must not become durable entity description text, got %q", fake.savedEntities[0].Description)
	}
}
