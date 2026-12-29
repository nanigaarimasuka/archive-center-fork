package httpapi

import (
	"context"
	"errors"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// resolveObservedRisuSessionIdentity finds the session that belongs to the
// chat RisuAI is showing: by the stored binding of character and chat, or for
// a character without a stable ID by the chat ID and the latest turn.
func (s *Server) resolveObservedRisuSessionIdentity(ctx context.Context, req sessionRoutingTurnResolutionRequest) observedRisuSessionIdentityResolution {
	requested, hostChatID := strings.TrimSpace(req.ChatSessionID), strings.TrimSpace(req.HostChatID)
	chatObserved := req.HostChatIDState == "observed" && hostChatID != ""
	if chatObserved && req.StableCharacterIDState == "observed" && strings.TrimSpace(req.StableCharacterID) != "" {
		return s.bindObservedRisuSession(ctx, req)
	}
	stay := func(resolution string) observedRisuSessionIdentityResolution {
		return observedRisuSessionIdentityResolution{sessionID: requested, resolution: resolution}
	}
	if !chatObserved || s.Store == nil {
		return stay("host_chat_id_unobserved")
	}
	sessions, err := s.Store.ListSessions(ctx)
	if err != nil {
		return stay("session_list_unavailable")
	}
	candidates := []store.SessionSummary{}
	for _, session := range sessions {
		session.ChatSessionID = strings.TrimSpace(session.ChatSessionID)
		if session.ChatSessionID == "cid_"+hostChatID || strings.HasSuffix(session.ChatSessionID, "_cid_"+hostChatID) {
			candidates = append(candidates, session)
		}
	}
	if len(candidates) == 0 {
		return stay("new_host_chat_id")
	}
	if strings.TrimSpace(req.LatestUserHash) != "" || strings.TrimSpace(req.LatestAssistantHash) != "" {
		matched, otherTurn := s.sessionsWithLatestTurn(ctx, candidates, req)
		switch {
		case len(matched) == 1:
			return observedRisuSessionIdentityResolution{sessionID: matched[0].ChatSessionID, resolution: "existing_host_chat_tail_match", canonicalTailAligned: true}
		case len(matched) > 1:
			candidates = matched
		// A matching CID alone is not enough to reconnect an index alias.
		// Copy/cold-start damage can leave that CID attached to a backend
		// tail that is not the chat RisuAI is currently showing.
		case len(candidates) == 1 && otherTurn:
			return stay("existing_host_chat_turn_mismatch")
		case len(candidates) == 1:
			return stay("existing_host_chat_tail_mismatch")
		}
	}
	if len(candidates) == 1 {
		return observedRisuSessionIdentityResolution{sessionID: candidates[0].ChatSessionID, resolution: "existing_host_chat_id"}
	}
	if longest, alone := longestSession(candidates); alone {
		return observedRisuSessionIdentityResolution{sessionID: longest.ChatSessionID, resolution: "existing_host_chat_most_complete"}
	}
	for _, candidate := range candidates {
		if candidate.ChatSessionID == requested {
			return stay("existing_host_chat_requested_alias")
		}
	}
	return stay("host_chat_id_ambiguous")
}

// bindObservedRisuSession reads the stored binding of the character and chat,
// or creates it.
func (s *Server) bindObservedRisuSession(ctx context.Context, req sessionRoutingTurnResolutionRequest) observedRisuSessionIdentityResolution {
	resolution := observedRisuSessionIdentityResolution{
		sessionID: strings.TrimSpace(req.ChatSessionID), resolution: "durable_binding_required",
		bindingContractVersion: store.SessionRouteBindingContractVersion, bindingRequired: true,
	}
	bindings, ok := s.Store.(store.SessionRouteBindingStore)
	if !ok {
		resolution.bindingError = errors.New("session route binding store unavailable")
		return resolution
	}
	mode := extractionFirstNonEmpty(req.BindingMode, store.SessionRouteBindingModeResolveOrCreate)
	if req.BindRequestedSession && mode == store.SessionRouteBindingModeResolveOrCreate {
		mode = store.SessionRouteBindingModeManualAttach
	}
	result, err := bindings.BindSessionRoute(ctx, store.SessionRouteBindingRequest{
		StableCharacterID: strings.TrimSpace(req.StableCharacterID), HostChatID: strings.TrimSpace(req.HostChatID),
		RequestedSessionID: resolution.sessionID, Mode: mode,
	})
	if err == nil && (result == nil || !result.ReadbackVerified || strings.TrimSpace(result.Binding.CanonicalSessionID) == "") {
		err = errors.New("session route binding readback unverified")
	}
	if err != nil {
		resolution.bindingError = err
		return resolution
	}
	resolution.sessionID = strings.TrimSpace(result.Binding.CanonicalSessionID)
	resolution.bindingAcknowledged = true
	resolution.bindingCreated, resolution.bindingUpdated = result.Created, result.Updated
	resolution.lockedSourceRedirect = result.LockedSourceRedirect
	switch {
	case result.LockedSourceRedirect:
		resolution.resolution = "durable_binding_locked_source_redirect"
	case result.Created:
		resolution.resolution = "durable_binding_created"
	case result.Updated:
		resolution.resolution = "durable_binding_updated"
	default:
		resolution.resolution = "durable_binding_existing"
	}
	return resolution
}

// sessionsWithLatestTurn keeps the sessions whose latest turn has the texts
// the chat shows last. otherTurn says that one had the texts at another turn
// number than the chat.
func (s *Server) sessionsWithLatestTurn(ctx context.Context, sessions []store.SessionSummary, req sessionRoutingTurnResolutionRequest) (matched []store.SessionSummary, otherTurn bool) {
	matches := func(text, hash string) bool {
		hash = strings.TrimSpace(hash)
		return hash == "" || prepareOR1CHash(strings.TrimSpace(text)) == hash
	}
	for _, session := range sessions {
		logs, err := s.latestTurnChatLogs(ctx, session.ChatSessionID)
		if err != nil {
			continue
		}
		turn, user, assistant := latestTurnTexts(logs)
		switch {
		case !matches(user, req.LatestUserHash) || !matches(assistant, req.LatestAssistantHash):
		case req.VisibleCompletedTurns > 0 && turn != req.VisibleCompletedTurns:
			otherTurn = true
		default:
			matched = append(matched, session)
		}
	}
	return matched, otherTurn
}

func latestTurnTexts(logs []store.ChatLog) (turn int, user, assistant string) {
	for _, log := range logs {
		if log.TurnIndex > turn {
			turn, user, assistant = log.TurnIndex, "", ""
		}
		if log.TurnIndex != turn {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(log.Role)) {
		case "user":
			user = log.Content
		case "assistant":
			assistant = log.Content
		}
	}
	return turn, user, assistant
}

// longestSession is the session with the most messages, and whether it is the
// only one with that many.
func longestSession(sessions []store.SessionSummary) (longest store.SessionSummary, alone bool) {
	longest, alone = sessions[0], true
	for _, session := range sessions[1:] {
		switch {
		case session.ChatLogsCount > longest.ChatLogsCount:
			longest, alone = session, true
		case session.ChatLogsCount == longest.ChatLogsCount:
			alone = false
		}
	}
	return longest, alone
}
