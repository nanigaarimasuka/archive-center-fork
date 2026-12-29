package httpapi

import (
	"context"
	"sort"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// applyAssistantSourceRoutingResolution finds the saved turn of every reply
// the plugin sees in the chat, by the saved replies.
func (s *Server) applyAssistantSourceRoutingResolution(
	ctx context.Context,
	req sessionRoutingTurnResolutionRequest,
	resp sessionRoutingTurnResolutionResponse,
) sessionRoutingTurnResolutionResponse {
	if req.Mode != "batch" || !anyAssistantEvidence(req.Observations) {
		return resp
	}
	sources, failure := s.savedAssistantReplies(ctx, req)
	if failure != "" {
		resp.Status, resp.Code, resp.Resolution = "error", failure, failure
		resp.ResolvedObservations = nil
		return resp
	}
	sources = comparableAssistantReplies(req, sources)
	matches := matchAssistantReplies(req.Observations, sources)
	for index := range min(len(resp.ResolvedObservations), len(req.Observations)) {
		var source *store.MemorySourceRevision
		if position, matched := matches[index]; matched {
			source = &sources[position]
		}
		describeAssistantObservation(&resp.ResolvedObservations[index], req.Observations[index], source)
	}
	resp = resolveAssistantObservationTurnIdentities(req, sources, resp)
	resp.ObservationCounts = countAssistantObservations(resp.ResolvedObservations)
	return resp
}

// hasAssistantEvidence tells whether there is anything to recognize the reply by.
func (o *routingTurnObservation) hasAssistantEvidence() bool {
	return strings.TrimSpace(o.AssistantMessageID) != "" ||
		strings.TrimSpace(o.AssistantGenerationID) != "" ||
		strings.TrimSpace(o.AssistantContentHash) != ""
}

func anyAssistantEvidence(observations []routingTurnObservation) bool {
	for i := range observations {
		if observations[i].hasAssistantEvidence() {
			return true
		}
	}
	return false
}

// eligible tells whether the reply is a finished one that is in use.
func (o *routingTurnObservation) eligible() bool {
	return rollbackAssistantObservationEligible(rollbackAssistantObservation{
		DisabledState:  o.AssistantDisabledState,
		StreamingState: o.AssistantStreamingState,
		FinalState:     o.AssistantFinalState,
	})
}

// savedAssistantReplies reads the saved replies of the session. A full sweep
// also sees replaced ones, and turns of which only the chat log exists.
func (s *Server) savedAssistantReplies(ctx context.Context, req sessionRoutingTurnResolutionRequest) (sources []store.MemorySourceRevision, failure string) {
	sid := strings.TrimSpace(req.ChatSessionID)
	fullSweep := strings.TrimSpace(req.RoutingContext) == automaticActiveChatFullSweep
	history, readsHistory := s.Store.(store.SourceRevisionHistoryLister)
	active, readsActive := s.Store.(store.ActiveSourceRevisionLister)
	var err error
	switch {
	case fullSweep && readsHistory:
		sources, err = history.ListSourceRevisions(ctx, sid, 0, 0)
	case readsActive:
		sources, err = active.ListActiveSourceRevisions(ctx, sid, 0, 0)
	default:
		return nil, "assistant_source_resolution_unavailable"
	}
	if err != nil {
		return nil, "assistant_source_resolution_failed"
	}
	if fullSweep {
		if logs, err := s.Store.ListChatLogs(ctx, sid, 0, 0); err == nil {
			sources = append(sources, repliesOnlyInChatLog(sid, logs, sources)...)
		}
	}
	return sources, ""
}

// repliesOnlyInChatLog returns the replies of the turns without a source.
func repliesOnlyInChatLog(sid string, logs []store.ChatLog, sources []store.MemorySourceRevision) []store.MemorySourceRevision {
	hasSource := map[int]bool{}
	for i := range sources {
		hasSource[sources[i].TurnIndex] = true
	}
	type turnTexts struct{ user, assistant string }
	turns := map[int]turnTexts{}
	for i := range logs {
		turn := logs[i].TurnIndex
		if turn <= 0 || hasSource[turn] {
			continue
		}
		texts := turns[turn]
		switch strings.ToLower(strings.TrimSpace(logs[i].Role)) {
		case "user":
			texts.user = logs[i].Content
		case "assistant":
			texts.assistant = logs[i].Content
		}
		turns[turn] = texts
	}
	replies := []store.MemorySourceRevision{}
	for turn, texts := range turns {
		assistant := strings.TrimSpace(texts.assistant)
		if assistant == "" {
			continue
		}
		replies = append(replies, store.MemorySourceRevision{
			ChatSessionID:                sid,
			TurnIndex:                    turn,
			UserContent:                  strings.TrimSpace(texts.user),
			AssistantContent:             assistant,
			AssistantObservedContentHash: prepareOR1CHash(assistant),
			LifecycleState:               "canonical_raw",
		})
	}
	return replies
}

// comparableAssistantReplies returns the replies that may be compared, by
// turn; of one turn the active one first, then the newest.
func comparableAssistantReplies(req sessionRoutingTurnResolutionRequest, sources []store.MemorySourceRevision) []store.MemorySourceRevision {
	firstTurn := 1
	if req.Baseline != nil && req.Baseline.Reason == "timeline_stitch" {
		firstTurn = max(firstTurn, req.Baseline.BackendTurnAtRoute+1)
	}
	sid := strings.TrimSpace(req.ChatSessionID)
	comparable := make([]store.MemorySourceRevision, 0, len(sources))
	for _, source := range sources {
		if source.TurnIndex >= firstTurn && strings.TrimSpace(source.ChatSessionID) == sid && strings.TrimSpace(source.AssistantContent) != "" {
			comparable = append(comparable, source)
		}
	}
	sort.SliceStable(comparable, func(i, j int) bool {
		left, right := &comparable[i], &comparable[j]
		if left.TurnIndex != right.TurnIndex {
			return left.TurnIndex < right.TurnIndex
		}
		if leftActive := left.LifecycleState == "active"; leftActive != (right.LifecycleState == "active") {
			return leftActive
		}
		if left.HostObservedAtMS != right.HostObservedAtMS {
			return left.HostObservedAtMS > right.HostObservedAtMS
		}
		return left.ID > right.ID
	})
	return comparable
}

// matchAssistantReplies gives every turn, in order, the first observation in
// the chat that is its reply and not taken yet: observation index to source.
func matchAssistantReplies(observations []routingTurnObservation, sources []store.MemorySourceRevision) map[int]int {
	byMessage, byGeneration, byHash := map[string][]int{}, map[string][]int{}, map[string][]int{}
	list := func(in map[string][]int, key string, index int) {
		if key = strings.TrimSpace(key); key != "" {
			in[key] = append(in[key], index)
		}
	}
	for index := range observations {
		if o := &observations[index]; o.eligible() {
			list(byMessage, o.AssistantMessageID, index)
			list(byGeneration, o.AssistantGenerationID, index)
			list(byHash, o.AssistantContentHash, index)
		}
	}
	matches, matchedTurns := map[int]int{}, map[int]bool{}
	firstFree := func(candidates []int) int {
		for _, index := range candidates {
			if _, taken := matches[index]; !taken {
				return index
			}
		}
		return len(observations)
	}
	matchPass := func(candidates func(*store.MemorySourceRevision) ([]int, []int)) {
		for position := range sources {
			source := &sources[position]
			if matchedTurns[source.TurnIndex] {
				continue
			}
			one, other := candidates(source)
			if index := min(firstFree(one), firstFree(other)); index < len(observations) {
				matches[index] = position
				matchedTurns[source.TurnIndex] = true
			}
		}
	}
	// Stable RisuAI message/generation identity wins. Content hash is only the
	// fallback for hosts or historical rows that did not expose an identity.
	matchPass(func(source *store.MemorySourceRevision) ([]int, []int) {
		return byMessage[strings.TrimSpace(source.SourceMessageID)], byGeneration[strings.TrimSpace(source.SourceGenerationID)]
	})
	matchPass(func(source *store.MemorySourceRevision) ([]int, []int) {
		return byHash[strings.TrimSpace(source.AssistantObservedContentHash)], byHash[prepareOR1CHash(source.AssistantContent)]
	})
	return matches
}

// describeAssistantObservation notes the saved turn of a reply, if one was
// found, and where the user's input of that turn comes from.
func describeAssistantObservation(item *routingTurnResolvedObservation, seen routingTurnObservation, source *store.MemorySourceRevision) {
	if !seen.eligible() {
		item.Resolution = "inactive_assistant_observation"
		item.Source = "host_observation"
		item.TurnIndex = 0
		item.TurnIdentityState = "inactive"
		return
	}
	if !seen.hasAssistantEvidence() {
		return
	}
	if source == nil {
		item.Resolution = "new_assistant_observation"
		item.Source = "assistant_observation_order"
		item.StoredAssistantContent = seen.AssistantContent
	} else {
		item.LocalTurnIndex = source.TurnIndex
		item.TurnIndex = source.TurnIndex
		item.Resolution = "existing_turn_by_assistant_source"
		item.Source = "source_revision"
		item.SourceRevision = strings.TrimSpace(source.SourceRevision)
		item.SourceLifecycleState = strings.TrimSpace(source.LifecycleState)
		item.TurnIdentityState = "source_matched"
		item.StoredAssistantContent = extractionFirstNonEmpty(seen.AssistantContent, source.AssistantContent)
	}
	switch {
	case seen.AdjacentUserPresent:
		item.InputMode = "paired"
		item.UserInputState = "observed"
		item.StoredUserContent = seen.AdjacentUserContent
	case source != nil && strings.TrimSpace(source.UserContent) != "":
		item.InputMode = "stored_pair_recovered"
		item.UserInputState = "restored_from_source_revision"
		item.StoredUserContent = source.UserContent
	default:
		item.InputMode = "assistant_only"
		item.UserInputState = "missing"
	}
}

func countAssistantObservations(items []routingTurnResolvedObservation) map[string]int {
	counts := map[string]int{}
	for i := range items {
		item := &items[i]
		if item.InputMode != "" {
			counts[item.InputMode]++
		}
		switch {
		case item.TurnIdentityState == "inactive", item.TurnIdentityState == "unresolved":
			counts[item.TurnIdentityState]++
		case item.TurnIndex > 0:
			counts["resolved"]++
		}
	}
	return counts
}
