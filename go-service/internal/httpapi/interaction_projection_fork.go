package httpapi

import (
	"sort"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// buildPrepareTurnActiveInteractionProjection reads atomic precise-memory
// observations as source-backed constraints. It does not materialize durable
// relationship current/history state; that owner remains outside 3.8-D.
func buildPrepareTurnActiveInteractionProjection(
	units []store.PreciseMemoryUnit,
	perspectiveContext map[string]any,
	rawUserInput string,
	currentSceneEntities []string,
	currentTurn int,
	deliveryEnabled bool,
) (map[string]any, string, string) {
	projection := interactionProjection{
		rawUserInput: rawUserInput, sceneEntities: currentSceneEntities, currentTurn: currentTurn, dropped: map[string]any{},
	}
	povID := strings.TrimSpace(extractionStringFromAny(perspectiveContext["current_pov_entity_id"]))
	if extractionStringFromAny(perspectiveContext["identity_state"]) == "resolved" {
		projection.povID = povID
	}
	items := []map[string]any{}
	publicLines, guardedLines := []string{}, []string{}
	if deliveryEnabled {
		for _, candidate := range projection.selectFrom(units) {
			line := renderPrepareTurnInteractionCandidate(candidate)
			if candidate.guardedWriter {
				guardedLines = append(guardedLines, line)
			} else {
				publicLines = append(publicLines, line)
			}
			items = append(items, interactionCandidateItem(candidate, line))
		}
	} else {
		for range units {
			projection.drop("delivery_disabled")
		}
	}
	status := "empty"
	if len(items) > 0 {
		status = "candidate"
	}
	packet := map[string]any{
		"contract_version":         activeInteractionProjectionContract,
		"status":                   status,
		"authority":                "source_observation_only",
		"relationship_state_owner": "not_materialized_by_3.8_d",
		"input_count":              len(units),
		"candidate_count":          len(items),
		"selected_count":           0,
		"public_selected_count":    0,
		"guarded_selected_count":   0,
		"used_chars":               0,
		"dropped_counts":           projection.dropped,
		"items":                    items,
	}
	if !deliveryEnabled {
		return packet, "", ""
	}
	return packet,
		makePrepareTurnSection("[Directional Interaction Evidence - source observations only; no reciprocity, cross-domain inference, or current-state authority]", publicLines),
		makePrepareTurnSection("[Guarded Interaction Context - current POV writer context; do not reveal, reciprocate, or treat as general consent]", guardedLines)
}

// interactionProjection chooses the observations that hold now and may be
// shown, and counts why the others are left out.
type interactionProjection struct {
	rawUserInput  string
	sceneEntities []string
	currentTurn   int
	povID         string // whose view the scene is told from; empty when unclear
	dropped       map[string]any
}

func (p *interactionProjection) drop(reason string) {
	p.dropped[reason] = intFromAny(p.dropped[reason], 0) + 1
}

// selectFrom returns the chosen observations, the newest first.
func (p *interactionProjection) selectFrom(units []store.PreciseMemoryUnit) []prepareTurnInteractionCandidate {
	groups := map[string][]prepareTurnInteractionCandidate{}
	for _, unit := range units {
		candidate, reason := normalizePrepareTurnInteractionCandidate(unit)
		if reason != "" {
			p.drop(reason)
			continue
		}
		key := candidate.kind + "\x00" + candidate.groupKey
		groups[key] = append(groups[key], candidate)
	}
	selected := []prepareTurnInteractionCandidate{}
	for _, group := range groups {
		for _, candidate := range p.current(group) {
			if reason := p.hidden(&candidate); reason != "" {
				p.drop(reason)
				continue
			}
			selected = append(selected, candidate)
		}
	}
	sort.SliceStable(selected, func(i, j int) bool {
		if selected[i].sourceTurn != selected[j].sourceTurn {
			return selected[i].sourceTurn > selected[j].sourceTurn
		}
		if selected[i].kind != selected[j].kind {
			return selected[i].kind == "boundary"
		}
		return selected[i].unit.UnitID < selected[j].unit.UnitID
	})
	return selected
}

// current keeps what the last turn of a group says: every different
// observation of a relationship, but only the strongest decision on a boundary.
func (p *interactionProjection) current(group []prepareTurnInteractionCandidate) []prepareTurnInteractionCandidate {
	latestTurn := latestPrepareTurnInteractionSourceTurn(group)
	latest := []prepareTurnInteractionCandidate{}
	seen := map[string]bool{}
	for _, candidate := range group {
		if candidate.sourceTurn != latestTurn {
			p.drop("superseded_by_later_source_turn")
			continue
		}
		if candidate.kind == "relationship" {
			key := normalizeArtifactDedupeText(extractionStringFromAny(candidate.payload["observation"]))
			if seen[key] {
				p.drop("duplicate_latest_observation")
				continue
			}
			seen[key] = true
		}
		latest = append(latest, candidate)
	}
	if len(latest) < 2 || latest[0].kind != "boundary" {
		return latest
	}
	strongest := latest[0]
	for _, candidate := range latest[1:] {
		p.drop("lower_priority_same_turn_boundary")
		if candidate.decisionRank > strongest.decisionRank ||
			candidate.decisionRank == strongest.decisionRank && candidate.unit.UnitID < strongest.unit.UnitID {
			strongest = candidate
		}
	}
	return []prepareTurnInteractionCandidate{strongest}
}

// hidden says why an observation is not shown in this scene, and marks the
// ones that only the writer may see.
func (p *interactionProjection) hidden(candidate *prepareTurnInteractionCandidate) string {
	if candidate.kind == "boundary" &&
		strings.EqualFold(extractionStringFromAny(candidate.payload["decision"]), "allow") &&
		strings.EqualFold(extractionStringFromAny(candidate.payload["effective_scope"]), "event") &&
		(p.currentTurn <= 0 || candidate.sourceTurn < p.currentTurn) {
		return "event_scoped_allow_not_current"
	}
	switch candidate.visibility {
	case "public":
		if !prepareTurnInteractionEndpointRelevant(p.rawUserInput, p.sceneEntities, candidate.actor, candidate.target) {
			return "public_endpoints_not_current"
		}
	case "owner_private", "restricted":
		if p.povID == "" || candidate.actorID != p.povID {
			return "resolved_actor_pov_required"
		}
		candidate.guardedWriter = true
	case "user_private":
		return "user_private_not_in_world_delivery"
	default:
		return "unsupported_visibility"
	}
	return ""
}

func interactionCandidateItem(candidate prepareTurnInteractionCandidate, line string) map[string]any {
	return map[string]any{
		"unit_id":           candidate.unit.UnitID,
		"source_turn":       candidate.sourceTurn,
		"source_ref":        "precise_memory:" + candidate.unit.UnitID,
		"kind":              candidate.kind,
		"actor_entity_id":   candidate.actorID,
		"target_entity_id":  candidate.targetID,
		"visibility":        candidate.visibility,
		"perspective_owner": extractionFirstNonEmpty(stringFromMap(candidate.payload, "perspective_owner"), candidate.unit.KnowledgeHolderEntityID),
		"allowed_viewers":   stringsFromAny(candidate.payload["allowed_viewers"]),
		"temporal_context":  prepareTurnSourceTemporalContext(nil, candidate.payload),
		"writer_guarded":    candidate.guardedWriter,
		"disposition":       "candidate",
		"reason_code":       "latest_source_backed_observation",
		"line":              line,
	}
}
