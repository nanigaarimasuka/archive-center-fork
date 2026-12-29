package httpapi

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

type subjectiveEntityAliasRepairPlan struct {
	Scanned             int                                 `json:"scanned"`
	ReviewRequiredCount int                                 `json:"review_required_count"`
	Groups              []subjectiveEntityAliasRepairGroup  `json:"groups"`
	Changes             []subjectiveEntityAliasRepairChange `json:"changes"`
}

type subjectiveEntityAliasRepairGroup struct {
	CanonicalOwnerKey   string                              `json:"canonical_owner_key"`
	CanonicalOwnerName  string                              `json:"canonical_owner_name"`
	OwnerEntityRole     string                              `json:"owner_entity_role"`
	OwnerVisibility     string                              `json:"owner_visibility"`
	MemoryCount         int                                 `json:"memory_count"`
	RepairableCount     int                                 `json:"repairable_count"`
	ReviewRequiredCount int                                 `json:"review_required_count"`
	Decision            string                              `json:"decision"`
	EvidenceStatus      string                              `json:"evidence_status"`
	CandidateReasons    []string                            `json:"candidate_reasons"`
	Aliases             []subjectiveEntityAliasRepairAlias  `json:"aliases"`
	Changes             []subjectiveEntityAliasRepairChange `json:"changes"`
}

type subjectiveEntityAliasRepairAlias struct {
	OwnerEntityKey  string   `json:"owner_entity_key"`
	OwnerEntityName string   `json:"owner_entity_name"`
	Count           int      `json:"count"`
	MemoryIDs       []int64  `json:"memory_ids"`
	SourceTurns     []int    `json:"source_turns"`
	MemoryPreviews  []string `json:"memory_previews"`
}

type subjectiveEntityAliasRepairChange struct {
	ID             int64  `json:"id"`
	FromOwnerKey   string `json:"from_owner_key"`
	FromOwnerName  string `json:"from_owner_name"`
	ToOwnerKey     string `json:"to_owner_key"`
	ToOwnerName    string `json:"to_owner_name"`
	SourceTurn     int    `json:"source_turn_index"`
	Decision       string `json:"decision"`
	EvidenceReason string `json:"evidence_reason"`
	TargetTagsJSON string `json:"-"`
}

func (s *Server) buildSubjectiveEntityAliasRepairPlan(ctx context.Context, sourceSID string, memories []store.ProtagonistEntityMemory) subjectiveEntityAliasRepairPlan {
	type groupState struct {
		subjectiveEntityAliasRepairGroup
		aliasIndex map[string]int
	}
	plan := subjectiveEntityAliasRepairPlan{Scanned: len(memories)}
	order := []string{}
	groups := map[string]*groupState{}
	canonicalBySurface := s.characterCanonicalSurfaceMapForRead(ctx, sourceSID)
	for _, memory := range memories {
		originalOwnerKey, originalOwnerName := entityMemoryOwnerKey(memory), entityMemoryOwnerName(memory)
		ownerRole := extractionFirstNonEmpty(memory.OwnerEntityRole, "protagonist")
		ownerVisibility := extractionFirstNonEmpty(memory.OwnerVisibility, "player_known")
		canonicalMemory := canonicalizeSubjectiveEntityMemoryWithReadMap(memory, canonicalBySurface)
		canonicalKey := entityMemoryOwnerKey(canonicalMemory)
		if canonicalKey == "" {
			continue
		}
		canonicalName := entityMemoryOwnerName(canonicalMemory)
		groupKey := canonicalKey + "\x1f" + ownerRole + "\x1f" + ownerVisibility
		group := groups[groupKey]
		if group == nil {
			group = &groupState{
				subjectiveEntityAliasRepairGroup: subjectiveEntityAliasRepairGroup{
					CanonicalOwnerKey:  canonicalKey,
					CanonicalOwnerName: canonicalName,
					OwnerEntityRole:    ownerRole,
					OwnerVisibility:    ownerVisibility,
				},
				aliasIndex: map[string]int{},
			}
			groups[groupKey] = group
			order = append(order, groupKey)
		}
		group.MemoryCount++
		aliasKey := originalOwnerKey + "\x1f" + originalOwnerName
		idx, known := group.aliasIndex[aliasKey]
		if !known {
			idx = len(group.Aliases)
			group.aliasIndex[aliasKey] = idx
			group.Aliases = append(group.Aliases, subjectiveEntityAliasRepairAlias{
				OwnerEntityKey: originalOwnerKey, OwnerEntityName: originalOwnerName, MemoryPreviews: []string{},
			})
		}
		group.Aliases[idx].add(memory)
		if !subjectiveEntityMemoryOwnerNeedsRepair(memory, canonicalMemory) {
			continue
		}
		decision, evidenceReason := subjectiveEntityAliasRepairDecision(memory)
		group.CandidateReasons = appendUniqueString(group.CandidateReasons, evidenceReason)
		if decision != "confirmed_auto_apply" {
			group.ReviewRequiredCount++
			plan.ReviewRequiredCount++
			continue
		}
		change := subjectiveEntityAliasRepairChange{
			ID:             memory.ID,
			FromOwnerKey:   originalOwnerKey,
			FromOwnerName:  originalOwnerName,
			ToOwnerKey:     canonicalKey,
			ToOwnerName:    canonicalName,
			SourceTurn:     memory.SourceTurn,
			Decision:       decision,
			EvidenceReason: evidenceReason,
			TargetTagsJSON: subjectiveEntityAliasRepairTags(memory, canonicalMemory),
		}
		group.RepairableCount++
		group.Changes = append(group.Changes, change)
		plan.Changes = append(plan.Changes, change)
	}
	for _, key := range order {
		group := groups[key]
		switch {
		case group.RepairableCount > 0 && group.ReviewRequiredCount > 0:
			group.Decision = "mixed"
			group.EvidenceStatus = "partially_confirmed"
		case group.RepairableCount > 0:
			group.Decision = "confirmed_auto_apply"
			group.EvidenceStatus = "confirmed_identity_evidence"
		case group.ReviewRequiredCount > 0:
			group.Decision = "review_required"
			group.EvidenceStatus = "name_similarity_only"
		default:
			group.Decision = "clean"
			group.EvidenceStatus = "no_change"
		}
		if group.RepairableCount == 0 && len(group.Aliases) <= 1 {
			continue
		}
		plan.Groups = append(plan.Groups, group.subjectiveEntityAliasRepairGroup)
	}
	return plan
}

func (alias *subjectiveEntityAliasRepairAlias) add(memory store.ProtagonistEntityMemory) {
	alias.Count++
	alias.MemoryIDs = append(alias.MemoryIDs, memory.ID)
	if !slices.Contains(alias.SourceTurns, memory.SourceTurn) {
		alias.SourceTurns = append(alias.SourceTurns, memory.SourceTurn)
	}
	if preview := truncateRunes(strings.TrimSpace(memory.MemoryText), 120); preview != "" {
		alias.MemoryPreviews = appendUniqueString(alias.MemoryPreviews, preview)
	}
}

func subjectiveEntityAliasRepairDecision(memory store.ProtagonistEntityMemory) (string, string) {
	if subjectiveEntityMemoryHasAnyTag(memory, "confirmed_identity_alias_canonicalized") {
		if strings.TrimSpace(memory.EvidenceExcerpt) != "" {
			return "confirmed_auto_apply", "confirmed_same_entity_record_with_grounded_evidence"
		}
		return "review_required", "confirmed_identity_tag_without_grounded_evidence"
	}
	if subjectiveEntityMemoryHasAnyTag(memory, "entity_alias_repaired", "entity_force_merged") {
		return "confirmed_auto_apply", "previous_explicit_user_merge"
	}
	return "review_required", "name_similarity_without_confirmed_identity"
}

func subjectiveEntityMemoryOwnerNeedsRepair(before, after store.ProtagonistEntityMemory) bool {
	return entityMemoryOwnerKey(before) != strings.TrimSpace(after.OwnerEntityKey) ||
		extractionFirstNonEmpty(before.PersonaEntityKey, before.OwnerEntityKey) != strings.TrimSpace(after.PersonaEntityKey) ||
		extractionFirstNonEmpty(before.OwnerEntityName, before.PersonaEntityName) != strings.TrimSpace(after.OwnerEntityName) ||
		extractionFirstNonEmpty(before.PersonaEntityName, before.OwnerEntityName) != strings.TrimSpace(after.PersonaEntityName)
}

func subjectiveEntityAliasRepairTags(before, after store.ProtagonistEntityMemory) string {
	beforeKey, beforeName := entityMemoryOwnerKey(before), entityMemoryOwnerName(before)
	afterKey, afterName := strings.TrimSpace(after.OwnerEntityKey), strings.TrimSpace(after.OwnerEntityName)
	tags := append(entityMemoryTags(before), "subjective_entity_memory", "entity_alias_repaired", "owner_entity_key:"+afterKey, "owner_entity_name:"+afterName)
	if beforeKey != afterKey {
		tags = append(tags, "owner_entity_alias_key:"+beforeKey, "raw_owner_entity_key:"+beforeKey)
	}
	if beforeName != afterName {
		tags = append(tags, "owner_entity_alias:"+beforeName, "raw_owner_entity_name:"+beforeName)
	}
	return mustCompactJSON(uniqueTags(tags))
}

func subjectiveEntityAliasRepairPolicy() map[string]any {
	return map[string]any{
		"surface":                    "subjective_entity_alias_repair",
		"default_mode":               "dry_run",
		"apply_requires_explicit":    true,
		"mutation_scope":             "owner_persona_identity_fields_only",
		"memory_text_mutation":       false,
		"evidence_mutation":          false,
		"delete_duplicate_rows":      false,
		"merge_mode":                 "canonical_owner_key_rewrite_no_delete",
		"automatic_apply_gate":       "confirmed_identity_tag_plus_grounded_evidence_or_previous_explicit_merge",
		"memory_text_is_proof":       false,
		"name_similarity_is_proof":   false,
		"ambiguous_candidate_action": "review_or_manual_force_merge",
	}
}

func subjectiveEntityForceMergeTags(before store.ProtagonistEntityMemory, req subjectiveEntityForceMergeRequest) string {
	tags := append(entityMemoryTags(before), "subjective_entity_memory", "entity_force_merged",
		"owner_entity_key:"+req.TargetOwnerKey, "owner_entity_name:"+req.TargetOwnerName,
		"owner_entity_role:"+req.TargetOwnerRole, "owner_visibility:"+req.TargetVisibility)
	for _, change := range [][3]string{
		{"force_merge_source_owner_key:", entityMemoryOwnerKey(before), req.TargetOwnerKey},
		{"force_merge_source_owner_name:", entityMemoryOwnerName(before), req.TargetOwnerName},
		{"force_merge_source_owner_role:", before.OwnerEntityRole, req.TargetOwnerRole},
		{"force_merge_source_visibility:", before.OwnerVisibility, req.TargetVisibility},
	} {
		if old := change[1]; old != "" && old != change[2] {
			tags = append(tags, change[0]+old)
		}
	}
	return mustCompactJSON(uniqueTags(tags))
}

func subjectiveEntityManualEditTags(existing []string, ownerKey, ownerName string) string {
	tags := []string{}
	for _, tag := range existing {
		tag = strings.TrimSpace(tag)
		if old, ok := strings.CutPrefix(tag, "owner_entity_key:"); ok {
			if old = strings.TrimSpace(old); old != "" && old != ownerKey {
				tags = append(tags, "owner_entity_alias_key:"+old)
			}
		} else if old, ok := strings.CutPrefix(tag, "owner_entity_name:"); ok {
			if old = strings.TrimSpace(old); old != "" && old != ownerName {
				tags = append(tags, "owner_entity_alias:"+old)
			}
		} else {
			tags = append(tags, tag)
		}
	}
	return mustCompactJSON(uniqueTags(append(tags, "subjective_entity_memory", "entity_manual_owner_edit", "owner_entity_key:"+ownerKey, "owner_entity_name:"+ownerName)))
}

// entityMemoryTags are the tags of a memory, none if they cannot be read.
func entityMemoryTags(memory store.ProtagonistEntityMemory) []string {
	var tags []string
	_ = json.Unmarshal([]byte(memory.TagsJSON), &tags)
	return tags
}

// uniqueTags gives every tag once, in the order they first come, without
// spaces around them and without empty ones.
func uniqueTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		if tag = strings.TrimSpace(tag); tag != "" && !slices.Contains(out, tag) {
			out = append(out, tag)
		}
	}
	return out
}

func subjectiveEntityForceMergePolicy() map[string]any {
	return map[string]any{
		"surface":                 "subjective_entity_force_merge",
		"apply_requires_explicit": true,
		"mutation_scope":          "selected_memory_owner_persona_role_visibility_fields_only",
		"memory_text_mutation":    false,
		"evidence_mutation":       false,
		"delete_duplicate_rows":   false,
		"merge_mode":              "manual_selected_owner_rewrite_no_delete",
	}
}
