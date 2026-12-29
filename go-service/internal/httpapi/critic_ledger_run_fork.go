package httpapi

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// criticLedgerRun fills the lanes of one critic archive ledger, each from its
// own table. A table that cannot be read leaves a warning and an empty lane.
type criticLedgerRun struct {
	*criticArchiveLedgerBuilder
	ctx              context.Context
	store            store.Store
	sid              string
	fromTurn, toTurn int
	perLane          int
	narrative        []narrativeCurrentStateView
	lifecycles       map[string][]*prepareTurnMemoryPart
}

// readNarrative reads the current narrative states the lanes refer to.
func (l *criticLedgerRun) readNarrative() {
	l.sourceCounts["narrative_current_values"] = 0
	if valueStore, ok := l.store.(store.StatusCurrentValueStore); ok {
		values, err := valueStore.ListStatusCurrentValues(l.ctx, l.sid, "", "", narrativeStateStatusKey, -1)
		if err != nil {
			l.warn("narrative_current_values_unavailable: " + err.Error())
		}
		l.narrative = narrativeCurrentStateViews(values)
		l.sourceCounts["narrative_current_values"] = len(values)
	}
	l.lifecycles = prepareTurnLifecycleReadings(l.narrative)
}

// lifecycleText tells what is current of one plot, a line for each part.
func (l *criticLedgerRun) lifecycleText(key string) string {
	lines := []string{}
	for _, part := range l.lifecycles[key] {
		lines = append(lines, part.Label+": "+part.Value)
	}
	return strings.Join(lines, "\n")
}

func (l *criticLedgerRun) laneFull(lane string) bool {
	return l.laneCount(lane) >= l.perLane || l.full()
}

// addDirectEvidence lists the newest evidence.
func (l *criticLedgerRun) addDirectEvidence() {
	evidence, err := l.store.ListEvidence(l.ctx, l.sid)
	if err != nil {
		l.warn("direct_evidence_unavailable: " + err.Error())
		return
	}
	l.sourceCounts["direct_evidence_records"] = len(evidence)
	sort.SliceStable(evidence, func(i, j int) bool {
		if evidence[i].SourceTurnStart == evidence[j].SourceTurnStart {
			return evidence[i].ID > evidence[j].ID
		}
		return evidence[i].SourceTurnStart > evidence[j].SourceTurnStart
	})
	for _, item := range evidence {
		if l.laneFull("direct_evidence") {
			break
		}
		if item.Tombstoned {
			l.skip("direct_evidence", item.ID, "tombstoned")
			continue
		}
		text := firstNonEmptyLedgerString(item.EvidenceText, item.LineageJSON)
		l.add("direct_evidence", fmt.Sprintf("direct_evidence_%d", item.ID), "mariadb_canonical", firstNonEmptyLedgerString(item.CaptureVerification, item.ArchiveState, "accepted"), text, item.CreatedAt, map[string]any{
			"type": "direct_evidence",
			"id":   item.ID,
		})
	}
}

// addMemories lists the memories of the last turns, the most important first, each with
// what is current of the plots it touches.
func (l *criticLedgerRun) addMemories() {
	memories, err := l.store.ListMemories(store.WithoutEmbeddings(l.ctx), l.sid, l.fromTurn, l.toTurn)
	if err != nil {
		l.warn("memories_unavailable: " + err.Error())
		return
	}
	l.sourceCounts["memories"] = len(memories)
	sort.SliceStable(memories, func(i, j int) bool {
		if memories[i].TurnIndex == memories[j].TurnIndex {
			if memories[i].Importance == memories[j].Importance {
				return memories[i].ID > memories[j].ID
			}
			return memories[i].Importance > memories[j].Importance
		}
		return memories[i].TurnIndex > memories[j].TurnIndex
	})
	for _, item := range memories {
		if l.laneFull("recent_accepted_memory") {
			break
		}
		text := ledgerSummaryFromJSONOrText(item.SummaryJSON)
		facts, _ := prepareTurnPriorityFactsFromMemory(item)
		linked := map[string]bool{}
		for _, fact := range facts {
			key := normalizeNarrativeLifecycleKey(fact.LifecycleKey)
			if !linked[key] {
				if current := l.lifecycleText(key); current != "" {
					text += "\n" + current
					linked[key] = true
				}
			}
		}
		l.add("recent_accepted_memory", fmt.Sprintf("memory_%d", item.ID), "mariadb_canonical", "accepted", text, item.CreatedAt, map[string]any{
			"type":       "memory",
			"id":         item.ID,
			"turn_index": item.TurnIndex,
		})
	}
}

// addLifecycles lists the plots with a current state. Closed lifecycle evidence
// is still part of the Critic's existing resolution lane even after it has
// disappeared from the open pending-thread projection.
func (l *criticLedgerRun) addLifecycles() {
	seenLifecycle := map[string]bool{}
	for _, view := range l.narrative {
		if l.laneFull("recent_resolution_event") {
			break
		}
		key := normalizeNarrativeLifecycleKey(stringFromMap(view.Payload, "lifecycle_key"))
		text := l.lifecycleText(key)
		if text == "" || seenLifecycle[key] {
			continue
		}
		seenLifecycle[key] = true
		l.add("recent_resolution_event", fmt.Sprintf("narrative_current_%d", view.Value.ID), "mariadb_canonical", stringFromMap(view.Payload, "transition"), text, view.Value.UpdatedAt, map[string]any{
			"type": "status_current_value", "id": view.Value.ID, "lifecycle_key": key, "source_turn": view.Value.SourceTurn,
		})
	}
}

// addActiveStates lists the active states.
func (l *criticLedgerRun) addActiveStates() {
	states, err := l.store.ListActiveStates(l.ctx, l.sid, "")
	if err != nil {
		l.warn("active_states_unavailable: " + err.Error())
		return
	}
	l.sourceCounts["active_states"] = len(states)
	for _, item := range states {
		if l.laneFull("active_state_snapshot") {
			break
		}
		l.add("active_state_snapshot", fmt.Sprintf("active_state_%d", item.ID), "mariadb_canonical", "active", item.StateType+": "+item.Content, item.CreatedAt, map[string]any{
			"type":       "active_state",
			"id":         item.ID,
			"state_type": item.StateType,
			"turn_index": item.TurnIndex,
		})
	}
}

// addCanonicalLayers lists the canonical state layers, in the lane of the active states.
func (l *criticLedgerRun) addCanonicalLayers() {
	layers, err := l.store.ListCanonicalStateLayers(l.ctx, l.sid, "")
	if err != nil {
		l.warn("canonical_state_layers_unavailable: " + err.Error())
		return
	}
	l.sourceCounts["canonical_state_layers"] = len(layers)
	for _, item := range layers {
		if l.laneFull("active_state_snapshot") {
			break
		}
		l.add("active_state_snapshot", fmt.Sprintf("canonical_state_layer_%d", item.ID), "mariadb_canonical", "active", item.LayerType+": "+item.Content, item.CreatedAt, map[string]any{
			"type":       "canonical_state_layer",
			"id":         item.ID,
			"layer_type": item.LayerType,
			"turn_index": item.TurnIndex,
		})
	}
}

// addPendingThreads lists the open threads.
func (l *criticLedgerRun) addPendingThreads() {
	threads, err := l.store.ListPendingThreads(l.ctx, l.sid, "")
	if err != nil {
		l.warn("pending_threads_unavailable: " + err.Error())
		return
	}
	l.sourceCounts["pending_threads"] = len(threads)
	for _, item := range threads {
		if l.laneFull("unresolved_pending_thread") {
			break
		}
		if item.Suppressed {
			l.skip("unresolved_pending_thread", item.ID, "suppressed")
			continue
		}
		text := firstNonEmptyLedgerString(item.Title, item.Description, item.ThreadKey, item.HookMetadataJSON)
		if description := strings.TrimSpace(item.Description); description != "" && description != strings.TrimSpace(text) {
			text += "\n" + description
		}
		sourceRef := map[string]any{
			"type":        "pending_thread",
			"id":          item.ID,
			"source_turn": item.SourceTurn,
		}
		if lifecycleKey := normalizeNarrativeLifecycleKey(stringFromMap(parseJSONMap(item.HookMetadataJSON), "lifecycle_key")); lifecycleKey != "" {
			sourceRef["lifecycle_key"] = lifecycleKey
			if current := l.lifecycleText(lifecycleKey); current != "" {
				text += "\n" + current
			}
		}
		l.add("unresolved_pending_thread", fmt.Sprintf("pending_thread_%d", item.ID), "mariadb_canonical", firstNonEmptyLedgerString(item.Status, "open"), text, item.UpdatedAt, sourceRef)
	}
}

// addResolutionAudits lists the audit entries that tell of something resolved.
func (l *criticLedgerRun) addResolutionAudits() {
	audits, err := l.store.ListAuditLogs(l.ctx, l.sid, "", l.perLane*8)
	if err != nil {
		l.warn("audit_logs_unavailable: " + err.Error())
		return
	}
	l.sourceCounts["audit_logs"] = len(audits)
	for _, item := range audits {
		if l.laneFull("recent_resolution_event") {
			break
		}
		if !criticLedgerLooksLikeResolutionEvent(item.EventType, item.Summary) {
			continue
		}
		text := firstNonEmptyLedgerString(item.Summary, item.EventType, item.DetailsJSON)
		l.add("recent_resolution_event", fmt.Sprintf("audit_%d", item.ID), "mariadb_canonical", "audit", text, item.CreatedAt, map[string]any{
			"type":       "audit_log",
			"id":         item.ID,
			"event_type": item.EventType,
		})
	}
}

// addCriticFeedback lists the feedback given to the critic.
func (l *criticLedgerRun) addCriticFeedback() {
	feedback, err := l.store.ListCriticFeedback(l.ctx, l.sid, "", 0)
	if err != nil {
		l.warn("critic_feedback_unavailable: " + err.Error())
		return
	}
	l.sourceCounts["critic_feedback"] = len(feedback)
	for _, item := range feedback {
		if l.laneFull("recent_resolution_event") {
			break
		}
		text := firstNonEmptyLedgerString(item.FeedbackNote, item.FeedbackValue)
		l.add("recent_resolution_event", fmt.Sprintf("critic_feedback_%d", item.ID), "mariadb_canonical", item.FeedbackValue, text, item.CreatedAt, map[string]any{
			"type":        "critic_feedback",
			"id":          item.ID,
			"target_type": item.TargetType,
			"target_id":   item.TargetID,
		})
	}
}

// boundTotal applies the shared ceiling, taking one item of every lane in turn.
func (l *criticLedgerRun) boundTotal(limits criticArchiveLedgerLimits) {
	lanes := map[string][]criticArchiveLedgerItem{}
	for _, item := range l.items {
		lanes[item.Lane] = append(lanes[item.Lane], item)
	}
	bounded := &criticArchiveLedgerBuilder{limits: limits, remaining: limits.MaxCharsTotal, counts: map[string]int{}}
	for index := 0; index < limits.MaxItemsPerLane; index++ {
		for _, lane := range criticArchiveLedgerLaneOrder {
			if index >= len(lanes[lane]) {
				continue
			}
			item := lanes[lane][index]
			bounded.add(item.Lane, item.ID, item.Authority, item.Status, item.Summary, time.Time{}, item.SourceRef)
			if len(bounded.items) > 0 && bounded.items[len(bounded.items)-1].ID == item.ID {
				bounded.items[len(bounded.items)-1].UpdatedAt = item.UpdatedAt
			}
		}
	}
	l.items, l.counts = bounded.items, bounded.counts
	l.skipped = append(l.skipped, bounded.skipped...)
}
