package httpapi

import (
	"fmt"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

const activeInteractionProjectionContract = "active_interaction_projection.v1"

type prepareTurnInteractionCandidate struct {
	unit          store.PreciseMemoryUnit
	payload       map[string]any
	kind          string
	groupKey      string
	actorID       string
	targetID      string
	actor         string
	target        string
	visibility    string
	sourceTurn    int
	decisionRank  int
	line          string
	guardedWriter bool
}

func normalizePrepareTurnInteractionCandidate(unit store.PreciseMemoryUnit) (prepareTurnInteractionCandidate, string) {
	candidate := prepareTurnInteractionCandidate{unit: unit}
	if unit.LifecycleState != "active" {
		return candidate, "inactive"
	}
	if strings.TrimSpace(unit.SourceRevision) == "" {
		return candidate, "source_revision_missing"
	}
	record := readMemoryRelations(memoryRelationInput{PreciseUnits: []store.PreciseMemoryUnit{unit}}).Records[0]
	frame := record.Frames[0]
	payload := frame.Fields
	if !record.Documents[0].Parsed || (record.Documents[0].Value != nil && payload == nil) {
		return candidate, "invalid_payload"
	}
	actorID := strings.TrimSpace(unit.ActorEntityID)
	targetID := strings.TrimSpace(unit.AffectedEntityID)
	if actorID == "" || targetID == "" || actorID == targetID {
		return candidate, "stable_directional_identity_required"
	}
	visibility := strings.ToLower(strings.TrimSpace(unit.Visibility))
	payloadVisibility := strings.ToLower(strings.TrimSpace(extractionStringFromAny(payload["visibility"])))
	if payloadVisibility == "" || visibility != payloadVisibility {
		return candidate, "visibility_mismatch"
	}
	actor := ""
	target := ""
	sourceTurn := unit.SourceTurnEnd
	if sourceTurn <= 0 {
		sourceTurn = unit.SourceTurnStart
	}
	if sourceTurn <= 0 {
		return candidate, "source_turn_missing"
	}
	candidate.payload = payload
	candidate.actorID = actorID
	candidate.targetID = targetID
	candidate.visibility = visibility
	candidate.sourceTurn = sourceTurn

	switch {
	case unit.Kind == "observation" && extractionStringFromAny(payload["contract_version"]) == relationshipObservationContract:
		actor = strings.TrimSpace(extractionStringFromAny(payload["source_entity"]))
		target = strings.TrimSpace(extractionStringFromAny(payload["target_entity"]))
		domain := strings.ToLower(strings.TrimSpace(extractionStringFromAny(payload["domain"])))
		observation := strings.TrimSpace(extractionStringFromAny(payload["observation"]))
		if actor == "" || target == "" || observation == "" || domain == "" {
			return candidate, "invalid_relationship_observation"
		}
		candidate.kind = "relationship"
		candidate.groupKey = strings.Join([]string{"relationship", actorID, targetID, domain}, "\x1f")
	case unit.Kind == "boundary" && extractionStringFromAny(payload["contract_version"]) == interactionBoundaryContract:
		actor = strings.TrimSpace(extractionStringFromAny(payload["actor"]))
		target = strings.TrimSpace(extractionStringFromAny(payload["counterpart"]))
		actionScope := strings.TrimSpace(extractionStringFromAny(payload["action_scope"]))
		decision := strings.ToLower(strings.TrimSpace(extractionStringFromAny(payload["decision"])))
		effectiveScope := strings.ToLower(strings.TrimSpace(extractionStringFromAny(payload["effective_scope"])))
		if actor == "" || target == "" || actionScope == "" || effectiveScope == "" || !validInteractionBoundaryDecision(decision) {
			return candidate, "invalid_interaction_boundary"
		}
		candidate.kind = "boundary"
		candidate.decisionRank = interactionBoundaryDecisionPriority(decision)
		candidate.groupKey = strings.Join([]string{
			"boundary", actorID, targetID, normalizeArtifactComparableText(actionScope),
			effectiveScope,
		}, "\x1f")
	default:
		return candidate, "unsupported_contract"
	}
	candidate.actor = actor
	candidate.target = target
	return candidate, ""
}

func latestPrepareTurnInteractionSourceTurn(candidates []prepareTurnInteractionCandidate) int {
	latest := 0
	for _, candidate := range candidates {
		if candidate.sourceTurn > latest {
			latest = candidate.sourceTurn
		}
	}
	return latest
}

func prepareTurnInteractionEndpointRelevant(rawUserInput string, currentSceneEntities []string, actor, target string) bool {
	if prepareTurnRecallContainsAnchor(rawUserInput, actor) || prepareTurnRecallContainsAnchor(rawUserInput, target) {
		return true
	}
	actorKey := comparableEntityKey(actor)
	targetKey := comparableEntityKey(target)
	for _, entity := range currentSceneEntities {
		key := comparableEntityKey(entity)
		if key != "" && (key == actorKey || key == targetKey) {
			return true
		}
	}
	return false
}

func renderPrepareTurnInteractionCandidate(candidate prepareTurnInteractionCandidate) string {
	source := fmt.Sprintf("source_turn=%d", candidate.sourceTurn)
	prefix := "[Directional Interaction Evidence]"
	if candidate.guardedWriter {
		prefix = "[Guarded Interaction Context]"
	}
	if candidate.kind == "relationship" {
		return fmt.Sprintf("- %s relationship | %s -> %s | domain=%s | %s | %s",
			prefix, candidate.actor, candidate.target,
			extractionStringFromAny(candidate.payload["domain"]),
			extractionStringFromAny(candidate.payload["observation"]), source)
	}
	return fmt.Sprintf("- %s boundary | %s -> %s | action=%s | decision=%s | effective_scope=%s | %s",
		prefix, candidate.actor, candidate.target,
		extractionStringFromAny(candidate.payload["action_scope"]),
		extractionStringFromAny(candidate.payload["decision"]),
		extractionStringFromAny(candidate.payload["effective_scope"]), source)
}

func finalizePrepareTurnActiveInteractionProjection(packet map[string]any, publicCandidateText, guardedCandidateText, finalMemoryText string) (map[string]any, string, string) {
	if len(packet) == 0 {
		return packet, "", ""
	}
	items, _ := packet["items"].([]map[string]any)
	publicLines := []string{}
	guardedLines := []string{}
	selected := 0
	for _, item := range items {
		line := strings.TrimSpace(extractionStringFromAny(item["line"]))
		// Delivery may put source provenance between the list bullet and the
		// original body. Compare that exact body, retaining its direction/scope.
		body := strings.TrimSpace(strings.TrimPrefix(line, "-"))
		if body != "" && strings.Contains(finalMemoryText, body) {
			item["disposition"] = "delivered"
			item["reason_code"] = "selected_within_memory_delivery_plan"
			selected++
			if boolFromAny(item["writer_guarded"]) {
				guardedLines = append(guardedLines, line)
			} else {
				publicLines = append(publicLines, line)
			}
			continue
		}
		item["disposition"] = "deferred"
		item["reason_code"] = "memory_delivery_char_budget"
	}
	packet["selected_count"] = selected
	packet["public_selected_count"] = len(publicLines)
	packet["guarded_selected_count"] = len(guardedLines)
	packet["used_chars"] = len([]rune(strings.Join(append(append([]string{}, publicLines...), guardedLines...), "\n")))
	packet["items"] = items
	if selected == 0 {
		if intFromAny(packet["candidate_count"], 0) > 0 {
			packet["status"] = "deferred_by_memory_delivery_plan"
		}
		return packet, "", ""
	}
	packet["status"] = "ready"
	publicHeader := firstPrepareTurnSectionHeader(publicCandidateText)
	guardedHeader := firstPrepareTurnSectionHeader(guardedCandidateText)
	return packet,
		makePrepareTurnSection(publicHeader, publicLines),
		makePrepareTurnSection(guardedHeader, guardedLines)
}

func firstPrepareTurnSectionHeader(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			return line
		}
	}
	return "[Source-backed Interaction Context]"
}
