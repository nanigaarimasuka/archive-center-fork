package httpapi

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func resolvePrepareTurnPerspectiveIdentity(
	ctx context.Context,
	candidateStore store.Store,
	sid string,
	perspectiveContext map[string]any,
) map[string]any {
	out := normalizePrepareTurnPerspectiveContext(perspectiveContext)
	if len(out) == 0 {
		return nil
	}
	delete(out, "current_pov_entity_id")
	out["identity_state"] = "unobserved"
	surfaceKey := comparableEntityKey(extractionStringFromAny(out["current_pov"]))
	resolver, ok := candidateStore.(store.UniqueActiveEntitySurfaceResolver)
	if !ok {
		out["identity_state"] = "resolver_unavailable"
		return out
	}
	if surfaceKey == "" {
		return out
	}
	resolvedID, err := resolver.ResolveUniqueActiveEntityIDBySurface(ctx, sid, surfaceKey)
	switch {
	case err == nil && strings.TrimSpace(resolvedID) != "":
		requestedID := strings.TrimSpace(extractionStringFromAny(perspectiveContext["current_pov_entity_id"]))
		if requestedID != "" && requestedID != strings.TrimSpace(resolvedID) {
			out["identity_state"] = "needs_review"
			return out
		}
		out["current_pov_entity_id"] = strings.TrimSpace(resolvedID)
		out["identity_state"] = "resolved"
	case errors.Is(err, store.ErrReviewedEntityIdentityAmbiguous):
		out["identity_state"] = "needs_review"
	default:
		out["identity_state"] = "unobserved"
	}
	return out
}

// The protected source card already carries the named knowledge boundary. Its
// known projection is the same fact, while suspicion, misinformation and a
// different source/claim remain independent perspective material.
func characterPerspectiveKnownCoveredByProtectedSource(unit store.PreciseMemoryUnit, payload map[string]any, memories []store.Memory, perspective map[string]any) bool {
	if unit.EpistemicMode != "known" || stringFromMap(payload, "secret_kind") == "" {
		return false
	}
	claim := strings.Join(strings.Fields(stringFromMap(payload, "claim")), " ")
	holder := extractionFirstNonEmpty(stringFromMap(payload, "knowledge_holder"), stringFromMap(perspective, "current_pov"))
	turn := unit.SourceTurnEnd
	if turn <= 0 {
		turn = unit.SourceTurnStart
	}
	for _, memory := range memories {
		if turn <= 0 || memory.TurnIndex != turn || memory.ChatSessionID != unit.ChatSessionID {
			continue
		}
		parsed := parseJSONMap(memory.SummaryJSON)
		if revision := stringFromMap(parsed, "source_revision"); revision != "" && unit.SourceRevision != "" && revision != unit.SourceRevision {
			continue
		}
		for _, raw := range sliceFromAny(parsed["protected_secrets"]) {
			secret := mapFromAny(raw)
			body := extractionFirstNonEmpty(stringFromMap(secret, "summary"), stringFromMap(secret, "secret_summary"), stringFromMap(secret, "text"))
			if claim != strings.Join(strings.Fields(body), " ") || !protectedSecretRequiresGuard(secret, "disclosure_policy") {
				continue
			}
			if normalizeProtectedSecretToken(stringFromMap(secret, "secret_kind")) != normalizeProtectedSecretToken(stringFromMap(payload, "secret_kind")) {
				continue
			}
			if comparableEntityKey(stringFromMap(secret, "owner")) != comparableEntityKey(stringFromMap(payload, "owner")) {
				continue
			}
			subject := extractionFirstNonEmpty(firstStringFromAny(secret["subject"]), stringFromMap(secret, "owner"))
			if comparableEntityKey(subject) != comparableEntityKey(stringFromMap(payload, "subject")) {
				continue
			}
			secretID := extractionFirstNonEmpty(stringFromMap(secret, "secret_id"), stringFromMap(secret, "artifact_id"))
			projectionID := extractionFirstNonEmpty(stringFromMap(payload, "secret_id"), stringFromMap(payload, "artifact_id"))
			if projectionID != "" && secretID != projectionID {
				continue
			}
			if prepareTurnRelationshipNameInList(holder, stringsFromAny(mapFromAny(secret["knowledge_scope"])["known_by"])) {
				return true
			}
		}
	}
	return false
}

// Attach identity to the already admitted/rendered representations, without a
// second relevance pass or a delivery decision. CoverageKey retains the exact
// protected fact, artifact and boundary from the existing grouping owner.
func attachCharacterPerspectiveProtectedFactKeys(out *prepareTurnInjectionAssembly, selection prepareTurnMemoryLaneSelection, memories []store.Memory, trace map[string]any, units map[string]store.PreciseMemoryUnit, perspective map[string]any, prepared *prepareTurnRequestPreparation) {
	if len(units) == 0 {
		return
	}
	out.protectedFactKeys = map[string][]string{}
	lines := stringsFromAny(trace["protected_lines"])
	lineIndex := 0
	renderedKeys := map[string]bool{}
	for _, raw := range prepareTurnMemoryLineageSlice(trace["delivery_lineage_items"]) {
		item := mapFromAny(raw)
		key := stringFromMap(item, "protected_coverage_key")
		if key == "" || !boolFromAny(item["delivered"]) {
			continue
		}
		line := lines[lineIndex]
		lineIndex++
		out.protectedFactKeys[line] = append(out.protectedFactKeys[line], key)
		renderedKeys[key] = true
	}
	groups, _ := buildPrepareTurnProtectedDeliveryGroupsPrepared(selection, prepared, memories...)
	sources := map[string]store.Memory{}
	for _, memory := range memories {
		sources[fmt.Sprint(prepareTurnMemorySourceRowID(memory))] = memory
	}
	for line, unit := range units {
		keys := map[string]bool{}
		payload := prepared.sourceMap(unit.PayloadJSON)
		for _, sourceGroups := range groups {
			for _, group := range sourceGroups {
				if !renderedKeys[group.CoverageKey] || group.Disclosure != nil || group.ProtectionField != "protected_secrets" {
					continue
				}
				for _, id := range group.SourceRowIDs {
					if memory, ok := sources[fmt.Sprint(id)]; ok {
						memory.SummaryJSON = group.Memory.SummaryJSON
						if characterPerspectiveKnownCoveredByProtectedSource(unit, payload, []store.Memory{memory}, perspective) {
							keys[group.CoverageKey] = true
						}
					}
				}
			}
		}
		// An ambiguous projection must not merge distinct artifacts or scopes.
		if len(keys) == 1 {
			for key := range keys {
				out.protectedFactKeys[line] = []string{key}
			}
		}
	}
}

func finalizeCharacterPerspectivePacket(
	packet map[string]any,
	candidateText string,
	finalMemoryText string,
	protectedDuplicates ...map[string]bool,
) (map[string]any, string) {
	delete(packet, "_character_perspective_fact_seeds")
	delete(packet, "_character_perspective_protected_units")
	if len(packet) == 0 || strings.TrimSpace(candidateText) == "" {
		return packet, ""
	}
	delivered := []string{}
	selectedStates := map[string]any{}
	if len(protectedDuplicates) > 0 {
		dropped := mapFromAny(packet["dropped_counts"])
		dropped["same_source_protected_secret"] = len(protectedDuplicates[0])
	}
	for _, line := range strings.Split(candidateText, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line == "[Character Perspective]" {
			continue
		}
		if strings.Contains(finalMemoryText, strings.TrimPrefix(line, "- ")) {
			delivered = append(delivered, line)
			state := strings.TrimSpace(strings.SplitN(strings.TrimPrefix(line, "- "), " |", 2)[0])
			if normalized, valid := normalizePerspectiveMemoryState(state); valid {
				selectedStates[normalized] = intFromAny(selectedStates[normalized], 0) + 1
			}
		}
	}
	packet["selected_count"] = len(delivered)
	packet["selected_states"] = selectedStates
	if len(delivered) == 0 {
		packet["status"] = "deferred_by_memory_delivery_plan"
		packet["used_chars"] = 0
		return packet, ""
	}
	text := "[Character Perspective]\n" + strings.Join(delivered, "\n")
	packet["status"] = "ready"
	packet["used_chars"] = utf8.RuneCountInString(text)
	return packet, text
}
