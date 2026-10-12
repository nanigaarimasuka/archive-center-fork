package httpapi

import (
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// narrativeClosedGoal is a current state that says a goal is no longer open.
// It holds only what comparing it with an artifact needs, so checking many
// artifacts reads each state's payload and evidence once.
type narrativeClosedGoal struct {
	explicitRepair bool
	lifecycleKey   string
	subject        string // normalized for comparison
	observedTurn   int
}

// narrativeClosedGoals keeps the views that can close an open artifact:
// objective ones with a closing transition, enough confidence or a confirmed
// source, and an owner and turn that agree with their evidence.
func narrativeClosedGoals(views []narrativeCurrentStateView) []narrativeClosedGoal {
	closed := []narrativeClosedGoal{}
	for _, view := range views {
		if view.Scope != "objective" {
			continue
		}
		switch normalizeNarrativeTransition(extractionStringFromAny(view.Payload["transition"])) {
		case "defer", "abandon", "complete", "supersede", "resolve", "clear", "cancel", "pause":
		default:
			continue
		}
		subjectType := normalizeNarrativeSubjectType(extractionStringFromAny(view.Payload["subject_type"]))
		lifecycleKey := normalizeNarrativeLifecycleKey(extractionStringFromAny(view.Payload["lifecycle_key"]))
		evidence := parseJSONMap(view.Value.EvidenceJSON)
		explicitRepair := stringFromMap(evidence, "source_contract") == store.StateRepairContract
		source := stringFromMap(evidence, "source")
		confirmed := explicitRepair || source == "critic.resolved_threads" || source == "critic.pending_threads"
		if (!confirmed && extractionFloatFromAny(view.Payload["confidence"], 0) < narrativeStateMinimumConfidence) ||
			(lifecycleKey == "" && (subjectType != "entity" || view.Slot != "goal_status")) {
			continue
		}
		claim := narrativeStateClaim{
			Subject:          view.Subject,
			SubjectType:      subjectType,
			StateSlot:        view.Slot,
			LifecycleKey:     lifecycleKey,
			ClaimScope:       view.Scope,
			PerspectiveOwner: view.Perspective,
		}
		if view.Value.OwnerScope != narrativeStateOwnerScope(claim) || view.Value.OwnerID != narrativeStateOwnerID(claim) {
			continue
		}
		if (!confirmed && strings.TrimSpace(extractionStringFromAny(evidence["evidence_excerpt"])) == "") ||
			intFromAny(evidence["source_turn"], 0) != view.Value.SourceTurn {
			continue
		}
		closed = append(closed, narrativeClosedGoal{
			explicitRepair: explicitRepair, lifecycleKey: lifecycleKey,
			subject:      normalizeArtifactDedupeText(view.Subject),
			observedTurn: store.StatusCurrentObservationTurn(view.Value),
		})
	}
	return closed
}

// narrativeClosedGoalsSupersedeArtifact reports whether a closed goal names the
// open artifact: by lifecycle key, or by a later goal status of its subject.
// An artifact without a turn yields only to an explicit repair.
func narrativeClosedGoalsSupersedeArtifact(closed []narrativeClosedGoal, sourceTurn int, text string) bool {
	text = strings.TrimSpace(text)
	if text == "" || len(closed) == 0 {
		return false
	}
	artifact := parseJSONMap(text)
	lifecycleKey := normalizeNarrativeLifecycleKey(extractionStringFromAny(artifact["lifecycle_key"]))
	isGoalStatus := normalizeNarrativeStateSlot(extractionStringFromAny(artifact["state_slot"])) == "goal_status"
	subject := normalizeArtifactDedupeText(extractionStringFromAny(artifact["subject"]))
	for _, goal := range closed {
		if sourceTurn <= 0 && !goal.explicitRepair {
			continue
		}
		if goal.lifecycleKey != "" && goal.lifecycleKey == lifecycleKey {
			return true
		}
		if isGoalStatus && goal.observedTurn > sourceTurn && goal.subject == subject {
			return true
		}
	}
	return false
}
