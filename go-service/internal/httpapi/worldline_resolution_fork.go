package httpapi

import (
	"context"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// resolveRisuWorldlineObservation tells which session, and which of its turns,
// a chat was branched from. What it finds out is stored; when the host has to
// send more of a chat for that, the answer asks for it.
func (s *Server) resolveRisuWorldlineObservation(ctx context.Context, req sessionRoutingTurnResolutionRequest, childSessionID string) worldlineViewModel {
	observation := req.WorldlineObservation
	ancestorRead := s.resolveRisuWorldlineParentObservation(ctx, req)
	vm := s.resolveRisuWorldline(ctx, req, childSessionID)
	if ancestorRead != nil {
		vm.OriginReadRequest = ancestorRead
		return vm
	}
	if observation == nil || (vm.MessageOriginsRecorded && req.Mode != "recover_inherited") || observation.MessageOrigins != nil {
		return vm
	}
	if parent, _, source, ok := parseExactRisuBranchMarker(observation.BranchMarker); ok {
		vm.OriginReadRequest = &risuWorldlineOriginReadRequest{ParentHostChatID: parent, SourceMessageID: source, ChildHostChatID: req.HostChatID, ChildMarkerIndex: observation.MarkerIndex}
	}
	return vm
}

func (s *Server) resolveRisuWorldline(ctx context.Context, req sessionRoutingTurnResolutionRequest, childSessionID string) worldlineViewModel {
	observation := req.WorldlineObservation
	durable := currentWorldlineViewModel(ctx, s.Store, childSessionID)
	if durable.State == "confirmed" && durable.ForkSourceRole != "" {
		if observation != nil && observation.MessageOrigins != nil {
			s.enrichRisuWorldlineOrigins(ctx, childSessionID, req.StableCharacterID, observation)
			return currentWorldlineViewModel(ctx, s.Store, childSessionID)
		}
		return durable
	}
	if observation == nil {
		return durable
	}
	if strings.TrimSpace(observation.MarkerState) == "absent" && strings.TrimSpace(observation.BranchMarker) == "" {
		if durable.State == "not_applicable" {
			durable.Reason = "official_branch_marker_absent"
		}
		return durable
	}
	run := &risuWorldlineResolution{
		server: s, ctx: ctx, req: req, observation: observation,
		childSessionID: strings.TrimSpace(childSessionID),
		coordinates:    strings.TrimSpace(observation.BranchMarker),
		vm: worldlineViewModel{
			ContractVersion:  worldlineViewModelContract,
			State:            "unresolved",
			CurrentSessionID: strings.TrimSpace(childSessionID),
			Reason:           "worldline_observation_unresolved",
		},
	}
	if run.readMarker() && run.readMessages() && run.findParent() && run.findForkTurn() {
		run.confirm()
	}
	return run.persist()
}

// risuWorldlineResolution finds the parent of one branched chat. Its steps
// report whether the next one can go on; when not, vm says why.
type risuWorldlineResolution struct {
	server         *Server
	ctx            context.Context
	req            sessionRoutingTurnResolutionRequest
	observation    *risuWorldlineObservation
	childSessionID string
	vm             worldlineViewModel

	parentHostChatID    string
	userAnchorMessageID string
	parentSessionID     string
	confirmedReason     string

	// What is stored with the assessment, as far as it is known.
	assessedParentID string
	sourceMessageID  string
	sourceRole       string
	forkTurn         int
	coordinates      string
}

func (run *risuWorldlineResolution) unresolved(reason string) bool {
	run.vm.State, run.vm.Reason = "unresolved", reason
	return false
}

func (run *risuWorldlineResolution) conflict(reason string) bool {
	run.vm.State, run.vm.Reason = "conflict", reason
	return false
}

// readMarker reads the parent chat and the message the branch marker names.
func (run *risuWorldlineResolution) readMarker() bool {
	observation := run.observation
	if observation.ContractVersion != risuWorldlineObservationContract ||
		!risuWorldlineHostSignalSupported(observation.HostSignalSource) ||
		observation.BranchShapeContract != risuBranchShapeContract ||
		observation.ObservedAtMS <= 0 ||
		strings.TrimSpace(observation.MarkerState) != "observed" {
		return run.conflict("worldline_observation_contract_conflict")
	}
	hostChatID := strings.TrimSpace(run.req.HostChatID)
	if strings.TrimSpace(run.req.HostChatIDState) != "observed" || hostChatID == "" {
		return run.unresolved("child_host_chat_unresolved")
	}
	parentHostChatID, _, sourceMessageID, ok := parseExactRisuBranchMarker(run.coordinates)
	if !ok {
		return run.conflict("official_branch_marker_malformed")
	}
	run.parentHostChatID, run.sourceMessageID = parentHostChatID, sourceMessageID
	run.coordinates = strings.Join([]string{parentHostChatID, sourceMessageID}, "\x1f")
	if parentHostChatID == hostChatID {
		return run.conflict("branch_parent_matches_child_chat")
	}
	return true
}

// readMessages reads the messages around the marker: the one before it, where
// the chat was branched, and the user message of that turn.
func (run *risuWorldlineResolution) readMessages() bool {
	observation := run.observation
	if len(observation.Messages) < 2 || len(observation.Messages) > 3 {
		return run.conflict("worldline_message_observation_not_bounded")
	}
	messageByIndex := make(map[int]risuWorldlineMessageObservation, len(observation.Messages))
	for _, message := range observation.Messages {
		if message.MessageIndex < 0 {
			continue
		}
		if _, exists := messageByIndex[message.MessageIndex]; exists {
			return run.conflict("worldline_message_index_conflict")
		}
		messageByIndex[message.MessageIndex] = message
	}
	marker, present := messageByIndex[observation.MarkerIndex]
	if !present || !marker.Disabled || observation.MarkerIndex <= 0 {
		return run.unresolved("branch_marker_message_unresolved")
	}
	source, present := messageByIndex[observation.MarkerIndex-1]
	if !present || strings.TrimSpace(source.MessageChatID) == "" ||
		source.Disabled || (source.Role != "user" && source.Role != "char") {
		return run.unresolved("fork_source_message_unresolved")
	}
	run.sourceRole = source.Role
	if !run.readUserAnchor() {
		return false
	}
	// The marker names a message in the parent, not an ID in the child.
	// Official hosts may either preserve or reissue the child's IDs.
	if parentAnchor := risuWorldlineParentUserAnchor(observation, run.parentHostChatID, run.sourceMessageID); parentAnchor != "" {
		run.userAnchorMessageID = parentAnchor
	}
	return true
}

// readUserAnchor reads the user message of the turn the chat was branched at:
// the source message itself, or the one message beside it and the marker.
func (run *risuWorldlineResolution) readUserAnchor() bool {
	messages, markerIndex := run.observation.Messages, run.observation.MarkerIndex
	if run.sourceRole == "user" {
		if len(messages) != 2 {
			return run.conflict("worldline_message_observation_not_bounded")
		}
		run.userAnchorMessageID = run.sourceMessageID
		return true
	}
	if len(messages) != 3 {
		return run.unresolved("fork_user_anchor_unresolved")
	}
	var anchor *risuWorldlineMessageObservation
	for index := range messages {
		if at := messages[index].MessageIndex; at == markerIndex || at == markerIndex-1 {
			continue
		}
		if anchor != nil {
			return run.conflict("fork_user_anchor_conflict")
		}
		anchor = &messages[index]
	}
	if anchor == nil || anchor.MessageIndex < 0 || anchor.MessageIndex >= markerIndex-1 ||
		anchor.Role != "user" || anchor.Disabled || strings.TrimSpace(anchor.MessageChatID) == "" {
		return run.unresolved("fork_user_anchor_unresolved")
	}
	run.userAnchorMessageID = strings.TrimSpace(anchor.MessageChatID)
	return true
}

// findParent finds the session of the parent chat.
func (run *risuWorldlineResolution) findParent() bool {
	bindingStore, ok := run.server.Store.(store.SessionRouteBindingStore)
	if !ok {
		return run.unresolved("parent_route_store_unavailable")
	}
	binding, err := bindingStore.BindSessionRoute(run.ctx, store.SessionRouteBindingRequest{
		StableCharacterID: strings.TrimSpace(run.req.StableCharacterID),
		HostChatID:        run.parentHostChatID,
		Mode:              store.SessionRouteBindingModeResolveExisting,
	})
	if err != nil || binding == nil || !binding.ReadbackVerified {
		return run.unresolved("parent_route_unresolved")
	}
	run.parentSessionID = strings.TrimSpace(binding.Binding.CanonicalSessionID)
	if run.parentSessionID == "" {
		return run.unresolved("parent_session_unresolved")
	}
	if run.parentSessionID == run.childSessionID {
		return run.conflict("parent_child_session_conflict")
	}
	return true
}

// findForkTurn finds the parent's turn the chat was branched at, first among
// its active sources.
func (run *risuWorldlineResolution) findForkTurn() bool {
	lister, ok := run.server.Store.(store.ActiveSourceRevisionLister)
	if !ok {
		return run.unresolved("parent_active_source_store_unavailable")
	}
	sources, err := lister.ListActiveSourceRevisions(store.WithRowOutline(run.ctx), run.parentSessionID, 0, 0)
	if err != nil {
		return run.unresolved("parent_active_source_read_unavailable")
	}
	run.assessedParentID = run.parentSessionID
	turns := run.sourceTurns(sources)
	switch len(turns) {
	case 0:
		return run.findPastForkTurn(sources)
	case 1:
		run.forkTurn, run.confirmedReason = turns[0], "official_branch_marker_validated"
		return true
	}
	run.vm.CandidateParentID, run.vm.CandidateForkTurns = run.parentSessionID, turns
	return run.conflict("parent_active_fork_source_conflict")
}

// findPastForkTurn looks for the turn among the parent's replaced sources,
// those it inherited itself, and the messages the host sent.
func (run *risuWorldlineResolution) findPastForkTurn(active []store.MemorySourceRevision) bool {
	run.vm.CandidateParentID = run.parentSessionID
	lister, ok := run.server.Store.(store.SourceRevisionHistoryLister)
	if !ok {
		return run.unresolved("parent_source_history_store_unavailable")
	}
	history, err := lister.ListSourceRevisions(store.WithRowOutline(run.ctx), run.parentSessionID, 0, 0)
	if err != nil {
		return run.unresolved("parent_source_history_read_unavailable")
	}
	reason := "official_branch_marker_historical_source_validated"
	turns := run.sourceTurns(history)
	if len(turns) == 0 {
		turns = run.server.risuWorldlineInheritedSourceTurns(run.ctx, run.parentSessionID, run.parentHostChatID, run.sourceMessageID, run.userAnchorMessageID, run.sourceRole)
	}
	if len(turns) == 0 {
		index := newWorldlineSourceIndex(append(active, history...))
		if turn := run.server.risuWorldlineObservedSourceTurn(run.ctx, run.observation, run.parentSessionID, run.parentHostChatID, run.sourceMessageID, index); turn > 0 {
			turns, reason = []int{turn}, "official_branch_marker_observed_prefix_validated"
		}
	}
	run.vm.CandidateForkTurns = turns
	switch len(turns) {
	case 0:
		return run.unresolved("parent_fork_source_history_unresolved")
	case 1:
		run.forkTurn, run.confirmedReason = turns[0], reason
		return true
	}
	return run.conflict("parent_fork_source_history_ambiguous")
}

// sourceTurns are the turns of the sources that hold the branched message.
func (run *risuWorldlineResolution) sourceTurns(sources []store.MemorySourceRevision) []int {
	userLogicalTurnID := completeTurnLogicalTurnID(run.parentSessionID, completeTurnSourceObservation{
		HostChatID:             run.parentHostChatID,
		HostChatIDState:        "observed",
		UserMessageChatID:      run.userAnchorMessageID,
		UserMessageChatIDState: "observed",
	})
	return prioritizedWorldlineSourceTurns(sources, userLogicalTurnID, run.sourceRole, run.sourceMessageID)
}

func (run *risuWorldlineResolution) confirm() {
	inheritedThroughTurn, _ := worldlineInheritedThroughTurn(run.forkTurn, run.sourceRole)
	run.vm = worldlineViewModel{
		ContractVersion:      worldlineViewModelContract,
		State:                "confirmed",
		CurrentSessionID:     run.childSessionID,
		ParentSessionID:      run.parentSessionID,
		ForkTurn:             run.forkTurn,
		ForkSourceMessageID:  run.sourceMessageID,
		ForkSourceRole:       run.sourceRole,
		InheritedThroughTurn: inheritedThroughTurn,
		Reason:               run.confirmedReason,
	}
}

// persist stores what was found out, also when that is a conflict.
func (run *risuWorldlineResolution) persist() worldlineViewModel {
	persisted, err := persistRisuWorldlineAssessment(
		run.ctx, run.server.Store, run.vm, run.observation, run.assessedParentID,
		run.sourceMessageID, run.sourceRole, run.forkTurn, run.coordinates,
	)
	if err != nil {
		vm := run.vm
		vm.State = "unresolved"
		vm.ParentSessionID = ""
		vm.ForkTurn = 0
		vm.ForkSourceMessageID = ""
		vm.Reason = "worldline_assessment_persistence_failed"
		return vm
	}
	return persisted
}
