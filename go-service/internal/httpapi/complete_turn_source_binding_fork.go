package httpapi

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/dto"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

// beginCompleteTurnSourceAcceptance decides whether an observed answer is
// saved: as which turn, and whether it replaces what that turn has now. An
// accepted one becomes the turn's current source, and work on the source it
// replaces is stopped.
func (s *Server) beginCompleteTurnSourceAcceptance(ctx context.Context, req dto.M4CompleteTurnRequest) completeTurnSourceAcceptanceDecision {
	if !completeTurnSourceAcceptanceRequired(req.ClientMeta) {
		return completeTurnSourceAcceptanceDecision{Status: "legacy_unobserved", Reason: "source_acceptance_not_required"}
	}
	observation, err := completeTurnSourceObservationFromMeta(req.ClientMeta)
	if err != nil {
		return rejectedCompleteTurnSourceAcceptance(err.Error(), false, observation)
	}
	decision := validateCompleteTurnSourceObservation(req, observation)
	if !decision.Accepted {
		return decision
	}
	if s.SourceAcceptances == nil {
		s.SourceAcceptances = newCompleteTurnSourceAcceptanceLedger()
	}
	run := &completeTurnSourceBinding{
		server: s, ledger: s.SourceAcceptances, observation: observation, decision: decision,
		sid: strings.TrimSpace(req.ChatSessionID), turnIndex: max(req.TurnIndex, 1),
	}
	if observation.UserObservedContentHash != "" {
		run.decision.LogicalTurnID = completeTurnLogicalTurnID(run.sid, observation)
	}
	run.ledger.mu.Lock()
	defer func() {
		run.ledger.mu.Unlock()
		_ = waitForCompleteTurnSourceWorkers(run.stoppedWorkers)
	}()
	run.ledger.loadDurableStateLocked(ctx, s.Store, run.sid)
	run.findInputGroup(ctx)
	run.findTurn(ctx, req)
	if settled, done := run.settled(); done {
		return settled
	}
	run.describeReplacement()
	run.stopReplacedWork()
	run.save(ctx)
	return run.decision
}

// completeTurnSourceBinding binds one observed answer to a turn.
type completeTurnSourceBinding struct {
	server      *Server
	ledger      *completeTurnSourceAcceptanceLedger
	observation completeTurnSourceObservation
	decision    completeTurnSourceAcceptanceDecision
	sid         string
	turnIndex   int
	// inputGroupIDs are the ids the logical turn may be known by.
	inputGroupIDs []string
	// storedUnobserved is set if the turn is stored with the same input and
	// another answer, but was saved without an observation.
	storedUnobserved bool
	previous         completeTurnSourceAcceptanceState // of the turn
	stoppedWorkers   []<-chan struct{}
}

func (run *completeTurnSourceBinding) findInputGroup(ctx context.Context) {
	run.inputGroupIDs = completeTurnInputGroupLogicalIDs(run.sid, run.observation)
	if baseline := run.server.resolveDurableSessionRoutingBaseline(ctx, run.sid, nil); baseline != nil && baseline.Reason == "timeline_stitch" {
		run.inputGroupIDs = stitchedInputGroupLogicalIDs(run.inputGroupIDs, run.observation, baseline)
	}
}

// findTurn finds the turn the answer belongs to. RisuAI message indexes
// identify the observed Host message; they are not canonical Archive Center
// turn numbers. An existing logical turn is reused for rerolls and edits,
// otherwise the answer is appended after the committed DB tail.
func (run *completeTurnSourceBinding) findTurn(ctx context.Context, req dto.M4CompleteTurnRequest) {
	if !run.findObservedTurn() && !run.isStoredTurn(ctx, req) {
		if latest, err := run.server.latestChatTurn(ctx, run.sid); err == nil && latest > 0 && run.turnIndex <= latest {
			run.turnIndex = latest + 1
		}
	}
	decision := &run.decision
	decision.Revision = completeTurnSourceRevision(run.sid, run.turnIndex, run.observation)
	decision.BoundTurn = run.turnIndex
	run.previous = run.ledger.current[run.key()]
	decision.Previous, decision.previousState, decision.hasPreviousState = run.previous.Revision, run.previous, run.previous.Revision != ""
}

func (run *completeTurnSourceBinding) key() string {
	return sourceAcceptanceStateKey(run.sid, run.turnIndex)
}

// findObservedTurn takes the turn of the latest accepted answer to the same
// input, if it is not older than that of the requested turn.
func (run *completeTurnSourceBinding) findObservedTurn() bool {
	if run.decision.LogicalTurnID == "" {
		return false
	}
	var latest completeTurnSourceAcceptanceState
	for _, candidate := range run.ledger.current {
		if candidate.SessionID != run.sid || candidate.Lifecycle != "active_final" || !completeTurnInputGroupMatches(candidate, run.inputGroupIDs) {
			continue
		}
		if cmp.Or(cmp.Compare(candidate.ObservedAtMS, latest.ObservedAtMS), cmp.Compare(candidate.TurnIndex, latest.TurnIndex)) > 0 {
			latest = candidate
		}
	}
	if latest.ObservedAtMS <= 0 || latest.ObservedAtMS < run.ledger.current[run.key()].ObservedAtMS {
		return false
	}
	run.turnIndex, run.decision.LogicalTurnID = latest.TurnIndex, latest.LogicalTurnID
	return true
}

// isStoredTurn reports whether the requested turn is stored with this input.
func (run *completeTurnSourceBinding) isStoredTurn(ctx context.Context, req dto.M4CompleteTurnRequest) bool {
	if run.decision.LogicalTurnID == "" || run.server.Store == nil {
		return false
	}
	logs, err := run.server.Store.ListChatLogs(ctx, run.sid, run.turnIndex, run.turnIndex)
	if err != nil {
		return false
	}
	userMatches, assistantMatches := completeTurnRawRoleContentMatches(logs, run.sid, run.turnIndex, *req.UserInput, *req.AssistantContent)
	_, hasAssistant := completeTurnRawRolePresence(logs, run.sid, run.turnIndex)
	run.storedUnobserved = userMatches && hasAssistant && !assistantMatches
	return userMatches && hasAssistant
}

// latestChatTurn is the last turn of the session's chat, or 0 if it has none.
func (s *Server) latestChatTurn(ctx context.Context, sid string) (int, error) {
	if reader, ok := s.Store.(interface {
		LatestSessionTurnIndex(context.Context, string) (int, error)
	}); ok {
		if latest, err := reader.LatestSessionTurnIndex(ctx, sid); err == nil {
			return latest, nil
		}
	}
	if s.Store == nil {
		return 0, nil
	}
	logs, err := s.Store.ListChatLogs(store.WithRowOutline(ctx), sid, 0, 0)
	latest := 0
	for _, log := range logs {
		latest = max(latest, log.TurnIndex)
	}
	return latest, err
}

// settled reports whether the answer needs nothing more: it failed for good
// before, is older than what the turn has, or is what the turn has.
func (run *completeTurnSourceBinding) settled() (completeTurnSourceAcceptanceDecision, bool) {
	decision, observation, previous := run.decision, run.observation, run.previous
	if failure, failed := run.ledger.replacementFailures[decision.Revision]; failed && failure.Terminal {
		terminal := rejectedCompleteTurnSourceAcceptance(failure.Code, false, observation)
		terminal.Revision, terminal.Previous = decision.Revision, previous.Revision
		terminal.BoundTurn, terminal.LogicalTurnID = run.turnIndex, decision.LogicalTurnID
		terminal.ReplacementStatus = "terminal_failure"
		return terminal, true
	}
	if invalidation := run.ledger.invalidations[run.sid]; invalidation.FromTurn > 0 && run.turnIndex >= invalidation.FromTurn && observation.ObservedAtMS <= invalidation.ObservedAtMS {
		return rejectedCompleteTurnSourceAcceptance("source_acceptance_deleted_or_rolled_back", false, observation), true
	}
	if previous.Revision == "" || previous.Lifecycle != "active_final" {
		return decision, false
	}
	if previous.Revision == decision.Revision {
		decision.Reason = "active_final_observation_idempotent"
		decision.ReplaceExisting = previous.ReplacementStatus == "pending"
		return decision, true
	}
	if observation.ObservedAtMS <= previous.ObservedAtMS {
		stale := rejectedCompleteTurnSourceAcceptance("source_acceptance_stale_or_superseded", false, observation)
		stale.Revision, stale.Previous = decision.Revision, previous.Revision
		return stale, true
	}
	return decision, false
}

// describeReplacement notes whether the answer replaces the turn's. Revision
// identity, not only text inequality, owns supersession. A reroll may
// legitimately produce byte-identical text under a new Host-observed
// generation/message identity; that new accepted revision still supersedes the
// prior active worker fence.
func (run *completeTurnSourceBinding) describeReplacement() {
	decision, previous := &run.decision, run.previous
	replacesObserved := previous.Revision != "" && previous.LogicalTurnID == decision.LogicalTurnID && previous.Revision != decision.Revision
	decision.ReplaceExisting = replacesObserved || run.storedUnobserved
	if !decision.ReplaceExisting {
		return
	}
	decision.ReplacementKind = completeTurnReplacementKind(previous, run.observation)
	// Keep observed member aliases through edits of this same logical group.
	// This is existing source-acceptance metadata, not a retry identity.
	for _, id := range previous.UserLogicalTurnIDs {
		if !slices.Contains(run.inputGroupIDs, id) {
			run.inputGroupIDs = append(run.inputGroupIDs, id)
		}
	}
}

func completeTurnReplacementKind(previous completeTurnSourceAcceptanceState, observation completeTurnSourceObservation) string {
	if previous.Revision == "" {
		return "canonical_content_replacement"
	}
	sameAnswer := previous.MessageChatID == observation.MessageChatID && previous.GenerationID == observation.GenerationID &&
		(previous.MessageChatID != "" || previous.GenerationID != "")
	if sameAnswer && !completeTurnObservedSwipeTransition(previous, observation) {
		return "host_observed_edit"
	}
	return "host_observed_reroll"
}

func (run *completeTurnSourceBinding) stopReplacedWork() {
	ledger, revision := run.ledger, run.decision.Revision
	if worker := ledger.workers[run.key()]; worker.cancel != nil && worker.revision != revision {
		worker.cancel()
		run.stoppedWorkers = append(run.stoppedWorkers, worker.done)
		delete(ledger.workers, run.key())
	}
	if run.previous.Revision == "" || run.previous.Revision == revision {
		return
	}
	if worker := ledger.reprocessingWorkers[run.previous.Revision]; worker != nil {
		worker.cancel()
		run.stoppedWorkers = append(run.stoppedWorkers, worker.done)
		delete(ledger.reprocessingWorkers, run.previous.Revision)
	}
}

// save makes the answer the turn's current source.
func (run *completeTurnSourceBinding) save(ctx context.Context) {
	observation := run.observation
	state := completeTurnSourceAcceptanceState{
		UserMessageRefs:    append([]completeTurnUserMessageReference(nil), observation.UserMessageRefs...),
		UserLogicalTurnIDs: run.inputGroupIDs,
		SessionID:          run.sid, TurnIndex: run.turnIndex, Revision: run.decision.Revision,
		GenerationID: observation.GenerationID, MessageChatID: observation.MessageChatID,
		HostChatID: observation.HostChatID, BranchID: observedCompleteTurnBranchIdentity(observation),
		BranchIDState:  firstNonEmpty(observation.BranchIDState, "not_exposed_by_risuai"),
		MessageSwipeID: observation.MessageSwipeID, MessageSwipeState: observation.MessageSwipeIDState,
		ContentHash: observation.ObservedContentHash, ObservedAtMS: observation.ObservedAtMS,
		Lifecycle: "active_final", LogicalTurnID: run.decision.LogicalTurnID,
	}
	if run.decision.ReplaceExisting {
		state.ReplacementStatus = "pending"
		superseded := run.previous
		superseded.Lifecycle = "superseded"
		if observation.ObservedAtMS > superseded.ObservedAtMS {
			superseded.ObservedAtMS = observation.ObservedAtMS - 1
		}
		run.saveTransition(ctx, "superseded", superseded)
	}
	run.ledger.current[run.key()] = state
	run.saveTransition(ctx, "active final", state)
}

func (run *completeTurnSourceBinding) saveTransition(ctx context.Context, change string, state completeTurnSourceAcceptanceState) {
	s := run.server
	if s.Store == nil || !s.usesShadowWriteStore() {
		return
	}
	_ = s.Store.SaveAuditLog(context.WithoutCancel(ctx), &store.AuditLog{
		ChatSessionID: run.sid, EventType: sourceAcceptanceTransitionEvent, TargetType: "turn", TargetID: int64(run.turnIndex),
		Summary: fmt.Sprintf("source acceptance %s turn %d", change, run.turnIndex), DetailsJSON: mustCompactJSON(state),
		Source: s.storeWriteSource(), CreatedAt: time.Now().UTC(),
	})
}
