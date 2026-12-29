package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// handleRollbackDecision decides whether turns are to be deleted because their
// messages are gone from the chat, or because the user asked. What the client
// reports is checked against what is stored; an allowed deletion gets a token
// that the rollback itself must present.
func (s *Server) handleRollbackDecision(w http.ResponseWriter, r *http.Request) {
	var req rollbackDecisionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"status": "error", "code": "invalid_rollback_observation"})
		return
	}
	ctx := r.Context()
	manual := strings.EqualFold(strings.TrimSpace(req.RequestSource), "manual") && req.AllowManualCandidate
	if !manual {
		req.AssistantObservations, req.AssistantObservationDigest, req.IncompleteAssistantObservations = normalizeRollbackAssistantObservations(req.AssistantObservationScope, req.AssistantObservations)
		if blocked := s.routeRollbackDecision(ctx, &req); blocked != "" {
			writeJSON(w, http.StatusOK, rollbackDecisionResponse{
				Status: "ok", ContractVersion: rollbackDecisionContractVersion,
				Decision: "blocked", Reason: blocked,
				ChatSessionID:                   strings.TrimSpace(req.ChatSessionID),
				RequestedFromTurn:               req.CandidateFromTurn,
				RouteBindingRevision:            req.RouteBindingRevision,
				AssistantObservationDigest:      req.AssistantObservationDigest,
				IncompleteAssistantObservations: req.IncompleteAssistantObservations,
			})
			return
		}
	}
	req.Baseline = s.resolveDurableSessionRoutingBaseline(ctx, req.ChatSessionID, req.Baseline)
	latestKnown := s.readRollbackLatestTurn(ctx, &req)
	if manual {
		s.checkManualRollbackTarget(ctx, &req)
	} else {
		s.checkRemovedAnswers(ctx, &req)
	}
	s.checkUnansweredTail(ctx, &req, latestKnown)

	resp := calculateRollbackDecision(req)
	resp.RouteBindingRevision = req.RouteBindingRevision
	resp.AssistantObservationDigest = req.AssistantObservationDigest
	resp.IncompleteAssistantObservations = req.IncompleteAssistantObservations
	if resp.Allowed {
		s.issueRollbackToken(req, &resp)
	}
	writeJSON(w, http.StatusOK, resp)
}

// routeRollbackDecision finds the session the chat belongs to, which must be
// the one the client named. It returns why the deletion is blocked, or "".
func (s *Server) routeRollbackDecision(ctx context.Context, req *rollbackDecisionRequest) (blocked string) {
	if strings.TrimSpace(req.StableCharacterIDState) != "observed" ||
		strings.TrimSpace(req.HostChatIDState) != "observed" ||
		strings.TrimSpace(req.StableCharacterID) == "" ||
		strings.TrimSpace(req.HostChatID) == "" {
		return "session_route_identity_unobserved"
	}
	binding, err := resolveExistingRollbackRoute(ctx, s.Store, req.StableCharacterID, req.HostChatID)
	if errors.Is(err, store.ErrNotFound) {
		return "session_route_binding_not_found"
	}
	if err != nil {
		return "session_route_binding_failed"
	}
	named := strings.TrimSpace(req.ChatSessionID)
	req.ChatSessionID = strings.TrimSpace(binding.CanonicalSessionID)
	req.RouteBindingRevision = binding.Revision
	if req.ChatSessionID != named {
		return "session_route_canonical_mismatch"
	}
	return ""
}

// readRollbackLatestTurn replaces the latest turn the client reported with the
// stored one, and reports whether it could.
func (s *Server) readRollbackLatestTurn(ctx context.Context, req *rollbackDecisionRequest) bool {
	turns, ok := s.Store.(interface {
		LatestSessionTurnIndex(context.Context, string) (int, error)
	})
	if !ok {
		return false
	}
	latest, err := turns.LatestSessionTurnIndex(ctx, strings.TrimSpace(req.ChatSessionID))
	if err != nil {
		return false
	}
	req.BackendLatestTurn = latest
	return true
}

// checkManualRollbackTarget looks whether the turn the user wants to delete
// from belongs to the session.
func (s *Server) checkManualRollbackTarget(ctx context.Context, req *rollbackDecisionRequest) {
	if req.CandidateFromTurn <= 0 || s.Store == nil {
		return
	}
	sid := strings.TrimSpace(req.ChatSessionID)
	logs, err := s.Store.ListChatLogs(ctx, sid, req.CandidateFromTurn, req.CandidateFromTurn)
	if err != nil {
		return
	}
	req.ManualTargetOwnershipObserved = true
	req.ManualTargetOwned = slices.ContainsFunc(logs, func(item store.ChatLog) bool {
		return item.TurnIndex == req.CandidateFromTurn && strings.TrimSpace(item.ChatSessionID) == sid
	})
}

// checkRemovedAnswers compares the answers in the chat with the stored ones.
// What this finds replaces the client's own counts.
func (s *Server) checkRemovedAnswers(ctx context.Context, req *rollbackDecisionRequest) {
	scope := strings.TrimSpace(req.AssistantObservationScope)
	if req.IncompleteTailCandidate || scope == "" || strings.TrimSpace(req.LifecycleActionObservation) == store.LogicalTurnLifecycleSuperseded {
		return
	}
	req.AssistantEvidenceRequired = true
	if scope != "full_active_chat" {
		req.AssistantEvidenceReason = "assistant_observation_scope_invalid"
		return
	}
	if len(req.IncompleteAssistantObservations) > 0 && len(req.AssistantObservations) == 0 {
		req.AssistantEvidenceReason = "assistant_observations_incomplete"
		return
	}
	// When the stored answers cannot be read, the evidence is unverified and
	// says why.
	evidence, _ := verifyRollbackAssistantDeletionEvidence(ctx, s.Store, req.ChatSessionID, req.AssistantObservations, req.PendingInputObservation, req.Baseline)
	req.AssistantEvidenceReason = evidence.Reason
	if !evidence.Verified {
		return
	}
	req.AssistantEvidenceVerified = true
	req.AssistantOutputRemoved = evidence.RemovedCount > 0
	req.RemovedAssistantCount = evidence.RemovedCount
	req.FirstRemovedTurn = evidence.FirstRemovedTurn
	req.LedgerVerified = false
	req.DeletionObserved = evidence.RemovedCount > 0
}

// checkUnansweredTail looks whether the one removed message was the input of
// the latest turn, and that turn has no answer stored.
func (s *Server) checkUnansweredTail(ctx context.Context, req *rollbackDecisionRequest, latestKnown bool) {
	latest := req.BackendLatestTurn
	oneInputRemoved := req.DeletionObserved && req.RemovedAssistantCount == 0 && req.RemovedUserCount == 1 && req.RemovedMessageCount == 1
	if !req.IncompleteTailCandidate || !oneInputRemoved || latest <= 0 || req.CandidateFromTurn != latest || s.Store == nil {
		return
	}
	// A latest turn that only the client reported is checked against every log.
	fromTurn, toTurn := 0, 0
	if latestKnown {
		fromTurn, toTurn = latest, latest
	}
	logs, err := s.Store.ListChatLogs(ctx, strings.TrimSpace(req.ChatSessionID), fromTurn, toTurn)
	if err != nil {
		return
	}
	inputs := 0
	for _, item := range logs {
		if item.TurnIndex > latest {
			return
		}
		if item.TurnIndex == latest {
			if !strings.EqualFold(strings.TrimSpace(item.Role), "user") {
				return
			}
			inputs++
		}
	}
	req.BackendIncompleteTailVerified = inputs > 0
}

// issueRollbackToken adds to an allowed decision the token for the rollback,
// and the notice shown meanwhile.
func (s *Server) issueRollbackToken(req rollbackDecisionRequest, resp *rollbackDecisionResponse) {
	requestSource := extractionFirstNonEmpty(req.RequestSource, "auto")
	record := s.rollbackDecisionLedger().issue(rollbackDecisionRecord{
		SessionID: resp.ChatSessionID, FromTurn: resp.FromTurn,
		RequestSource: requestSource, LifecycleAction: resp.LifecycleAction,
		StableCharacterID:          strings.TrimSpace(req.StableCharacterID),
		HostChatID:                 strings.TrimSpace(req.HostChatID),
		CanonicalSessionID:         resp.ChatSessionID,
		RouteBindingRevision:       req.RouteBindingRevision,
		AssistantObservationDigest: req.AssistantObservationDigest,
	})
	resp.DecisionToken = record.Token
	resp.TurnWorkflowHUD = s.turnWorkflowHUDOperationNotice(
		fmt.Sprintf("rollback:%s:%d:%s", resp.ChatSessionID, resp.FromTurn, requestSource),
		resp.ChatSessionID,
		resp.FromTurn,
		"running",
		"notice",
		"turn_hud.notice.delete_detected",
		"turn_hud.notice.delete_detected_detail",
		"ASSISTANT_OUTPUT_DELETE_DETECTED",
	)
}
