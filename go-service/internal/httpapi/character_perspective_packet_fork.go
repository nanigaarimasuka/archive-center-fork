package httpapi

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// buildCharacterPerspectivePacket collects what the point-of-view character
// knows, believes or remembers: the latest claim about each matter. It returns
// what was chosen, and why the rest was not, with the text.
func buildCharacterPerspectivePacket(units []store.PreciseMemoryUnit, perspectiveContext map[string]any, maxChars int) (map[string]any, string) {
	holderID := strings.TrimSpace(extractionStringFromAny(perspectiveContext["current_pov_entity_id"]))
	identityState := extractionStringFromAny(perspectiveContext["identity_state"])
	dropped, candidateStates := map[string]any{}, map[string]any{}
	drop := func(reason string) { countUp(dropped, reason) }
	packet := map[string]any{
		"contract_version": "character_perspective_packet.v1",
		"status":           "empty",
		"identity_state":   extractionFirstNonEmpty(identityState, "unobserved"),
		"input_count":      len(units),
		"selected_count":   0,
		"candidate_count":  0,
		"candidate_states": candidateStates,
		"selected_states":  map[string]any{},
		"dropped_counts":   dropped,
		"used_chars":       0,
		"truncated":        false,
	}
	if holderID == "" || identityState != "resolved" {
		drop("stable_pov_identity_required")
		return packet, ""
	}
	if maxChars <= 0 {
		drop("delivery_budget_unavailable")
		return packet, ""
	}
	byMatter := map[string][]perspectiveClaim{}
	for _, unit := range units {
		claim, unusable := readPerspectiveClaim(unit, holderID)
		if unusable != "" {
			drop(unusable)
			continue
		}
		key := claim.matter(holderID)
		byMatter[key] = append(byMatter[key], claim)
	}

	lines := []string{}
	recollections := []prepareTurnPriorityFactSeed{}
	protectedUnits := map[string]store.PreciseMemoryUnit{}
	for _, claim := range latestPerspectiveClaims(byMatter, drop) {
		if claim.state == "unknown" || claim.state == "hidden" {
			drop("not_known_by_current_holder")
			continue
		}
		line := claim.line(holderID)
		// Ordinary experiences use the same scoped candidate selection as other
		// memories. Their number must not consume the protected-guidance budget.
		// The existing writer assigns this subtype only to non-secret recollections.
		if claim.unit.Subtype == "subjective_memory" {
			recollections = append(recollections, claim.factSeed(holderID, strings.TrimPrefix(line, "- ")))
		} else {
			// Keep whole protected candidates until the independent protected budget
			// owner selects them. A main-memory cap cannot establish their delivery.
			protectedUnits[line] = claim.unit
		}
		lines = append(lines, line)
		countUp(candidateStates, claim.state)
	}
	if len(lines) == 0 {
		return packet, ""
	}
	text := "[Character Perspective]\n" + strings.Join(lines, "\n")
	packet["status"] = "candidate"
	packet["candidate_count"] = len(lines)
	packet["candidate_chars"] = utf8.RuneCountInString(text)
	packet["_character_perspective_fact_seeds"] = recollections
	packet["_character_perspective_protected_units"] = protectedUnits
	return packet, text
}

func countUp(counts map[string]any, key string) {
	counts[key] = intFromAny(counts[key], 0) + 1
}

// perspectiveClaim is something a character knows, believes or remembers.
type perspectiveClaim struct {
	unit                       store.PreciseMemoryUnit
	payload                    map[string]any
	state, subject, slot, text string
	turn                       int
}

// readPerspectiveClaim reads a unit as a claim of the holder, or returns why it
// is not one.
func readPerspectiveClaim(unit store.PreciseMemoryUnit, holderID string) (claim perspectiveClaim, unusable string) {
	if strings.TrimSpace(unit.KnowledgeHolderEntityID) != holderID {
		return claim, "wrong_knowledge_holder"
	}
	if unit.Kind != "observation" || unit.LifecycleState != "active" {
		return claim, "inactive_or_unsupported"
	}
	state, valid := normalizePerspectiveMemoryState(unit.EpistemicMode)
	if !valid {
		return claim, "unsupported_epistemic_state"
	}
	payload := map[string]any{}
	if err := json.Unmarshal([]byte(unit.PayloadJSON), &payload); err != nil {
		return claim, "invalid_payload"
	}
	value := func(key string) string { return strings.TrimSpace(extractionStringFromAny(payload[key])) }
	if extractionStringFromAny(payload["contract_version"]) != "perspective_memory.v1" ||
		value("knowledge_holder_entity_id") != holderID || extractionStringFromAny(payload["epistemic_state"]) != state {
		return claim, "payload_identity_or_contract_mismatch"
	}
	claim = perspectiveClaim{
		unit: unit, payload: payload, state: state, slot: value("state_slot"), text: value("claim"), turn: unit.SourceTurnEnd,
		subject: strings.TrimSpace(extractionFirstNonEmpty(extractionStringFromAny(payload["subject"]), extractionStringFromAny(payload["subject_entity_id"]))),
	}
	if claim.turn <= 0 {
		claim.turn = unit.SourceTurnStart
	}
	if claim.subject == "" || claim.slot == "" || claim.text == "" {
		return claim, "incomplete_claim"
	}
	return claim, ""
}

// matter is what the claim is about. A later claim about it replaces the claim.
func (claim perspectiveClaim) matter(holderID string) string {
	subject := strings.TrimSpace(extractionStringFromAny(claim.payload["subject_entity_id"]))
	if subject == "" {
		subject = comparableEntityKey(claim.subject)
	}
	key := strings.Join([]string{holderID, subject, comparableEntityKey(claim.slot)}, "\x1f")
	// A secret category and an episodic recollection are collections, not
	// single-valued state slots. Keep independent claims in those collections.
	if stringFromMap(claim.payload, "secret_kind") != "" || claim.unit.Subtype == "subjective_memory" {
		key += "\x1f" + extractionFirstNonEmpty(stringFromMap(claim.payload, "secret_id"), stringFromMap(claim.payload, "artifact_id"), normalizeArtifactDedupeText(claim.text))
	}
	return key
}

// latestPerspectiveClaims keeps the latest claim about each matter, newest
// first, and none about a matter whose latest claims disagree.
func latestPerspectiveClaims(byMatter map[string][]perspectiveClaim, drop func(string)) []perspectiveClaim {
	current := make([]perspectiveClaim, 0, len(byMatter))
	for _, claims := range byMatter {
		latestTurn := slices.MaxFunc(claims, func(a, b perspectiveClaim) int { return cmp.Compare(a.turn, b.turn) }).turn
		latest, distinct := []perspectiveClaim{}, map[string]bool{}
		for _, claim := range claims {
			if claim.turn != latestTurn {
				drop("superseded_epistemic_state")
				continue
			}
			latest = append(latest, claim)
			distinct[perspectiveMemoryStateIdentity(claim.state)+"\x1f"+normalizeArtifactDedupeText(claim.text)] = true
		}
		if len(distinct) != 1 {
			for range latest {
				drop("conflicting_latest_epistemic_state")
			}
			continue
		}
		current = append(current, latest[0])
		for range latest[1:] {
			drop("duplicate_latest_epistemic_state")
		}
	}
	slices.SortFunc(current, func(a, b perspectiveClaim) int {
		return cmp.Or(cmp.Compare(b.turn, a.turn), cmp.Compare(a.unit.UnitID, b.unit.UnitID))
	})
	return current
}

func (claim perspectiveClaim) line(holderID string) string {
	line := fmt.Sprintf("- %s | %s / %s: %s", claim.state, claim.subject, claim.slot, claim.text)
	if acquisition := strings.TrimSpace(extractionStringFromAny(claim.payload["acquisition_mode"])); acquisition != "" {
		line += " | acquisition=" + acquisition
	}
	return line + fmt.Sprintf(" | holder=%s | source_turn=%d | source=%s", holderID, claim.turn, claim.unit.UnitID)
}

func (claim perspectiveClaim) factSeed(holderID, text string) prepareTurnPriorityFactSeed {
	return prepareTurnPriorityFactSeed{
		Lane: "subjective_relationship", SourceTable: "precise_memory_units", Tier: "required",
		Fact:        prepareTurnPriorityMemoryFact{Text: text, SourceSession: claim.unit.ChatSessionID, ExplicitRefs: prepareTurnKnowledgeRefs(claim.payload), KnowledgeBoundaries: prepareTurnOwnKnowledgeBoundary(claim.payload)},
		SourceRowID: claim.unit.UnitID, SourceOccurrence: "precise-memory-unit:" + claim.unit.UnitID,
		SourceTurn: claim.turn, Visibility: "owner_private",
		PerspectiveOwner: holderID, AllowedViewers: []string{holderID},
		ProjectionSource: "character_perspective", ParentLineKey: text, SourceFactCount: 1,
	}
}
