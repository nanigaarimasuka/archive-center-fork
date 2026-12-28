package httpapi

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/dto"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

const (
	prepareTurnProductionProjectionV1 = "prepare_turn.production_compact.v1"
	prepareTurnHistoryMaxDepth        = 32
)

type prepareTurnHistorySegment struct {
	SessionID string
	FromTurn  int
	ToTurn    int
}

type prepareTurnHistoryScope struct {
	Segments []prepareTurnHistorySegment
	State    string
	Reason   string
}

func resolvePrepareTurnHistoryScope(ctx context.Context, st store.Store, sessionID string, currentTurnFence int) prepareTurnHistoryScope {
	sid := strings.TrimSpace(sessionID)
	scope := prepareTurnHistoryScope{State: "current_only", Reason: "no_confirmed_fork_lineage"}
	if sid == "" {
		return scope
	}
	upperTurn := 0
	if currentTurnFence > 0 {
		upperTurn = currentTurnFence - 1
	}
	segments := make([]prepareTurnHistorySegment, 0, 4)
	seen := map[string]bool{}
	cursor := sid
	confirmedDepth := 0
	for depth := 0; cursor != "" && depth < prepareTurnHistoryMaxDepth; depth++ {
		if seen[cursor] {
			scope.State = "partial"
			scope.Reason = "confirmed_worldline_cycle"
			break
		}
		seen[cursor] = true
		worldline := currentWorldlineViewModel(ctx, st, cursor)
		if worldline.State != "confirmed" || strings.TrimSpace(worldline.ParentSessionID) == "" || strings.TrimSpace(worldline.ForkSourceRole) == "" {
			segments = appendPrepareTurnHistorySegment(segments, prepareTurnHistorySegment{
				SessionID: cursor,
				FromTurn:  0,
				ToTurn:    upperTurn,
			})
			if worldline.State == "unresolved" || worldline.State == "conflict" || worldline.State == "confirmed" {
				scope.State = "partial"
				scope.Reason = worldline.Reason
			}
			break
		}
		boundary := worldline.InheritedThroughTurn
		segments = appendPrepareTurnHistorySegment(segments, prepareTurnHistorySegment{
			SessionID: cursor,
			FromTurn:  boundary + 1,
			ToTurn:    upperTurn,
		})
		confirmedDepth++
		cursor = strings.TrimSpace(worldline.ParentSessionID)
		// A child can fork inside its parent's inherited prefix. Keep the
		// earlier child's cut while walking through more distant ancestors.
		if upperTurn == 0 || (upperTurn > 0 && boundary < upperTurn) {
			upperTurn = boundary
		}
		if upperTurn == 0 {
			upperTurn = -1
		}
	}
	if cursor != "" && len(seen) >= prepareTurnHistoryMaxDepth {
		scope.State = "partial"
		scope.Reason = "confirmed_worldline_depth_limit"
	}
	for left, right := 0, len(segments)-1; left < right; left, right = left+1, right-1 {
		segments[left], segments[right] = segments[right], segments[left]
	}
	scope.Segments = segments
	if confirmedDepth > 0 && scope.State == "current_only" {
		scope.State = "ready"
		scope.Reason = "confirmed_worldline_history_composed"
	}
	return scope
}

func appendPrepareTurnHistorySegment(segments []prepareTurnHistorySegment, segment prepareTurnHistorySegment) []prepareTurnHistorySegment {
	segment.SessionID = strings.TrimSpace(segment.SessionID)
	if segment.SessionID == "" || segment.ToTurn < 0 || (segment.ToTurn > 0 && segment.FromTurn > segment.ToTurn) {
		return segments
	}
	return append(segments, segment)
}

func prepareTurnHistorySegmentContains(segment prepareTurnHistorySegment, turn int) bool {
	if segment.ToTurn < 0 {
		return false
	}
	// Negative turns are external memory imports, not positions in the RP
	// message timeline. The segment still establishes their session scope.
	if turn < 0 {
		return true
	}
	if turn < segment.FromTurn {
		return false
	}
	return segment.ToTurn <= 0 || turn <= segment.ToTurn
}

func prepareTurnHistoryScopeTrace(scope prepareTurnHistoryScope) map[string]any {
	segments := make([]map[string]any, 0, len(scope.Segments))
	for _, segment := range scope.Segments {
		segments = append(segments, map[string]any{
			"chat_session_id": segment.SessionID,
			"from_turn":       segment.FromTurn,
			"to_turn":         segment.ToTurn,
		})
	}
	return map[string]any{
		"state":    scope.State,
		"reason":   scope.Reason,
		"segments": segments,
	}
}

func listPrepareTurnHistoryMemories(ctx context.Context, reader store.PrepareTurnRangeStore, segments []prepareTurnHistorySegment, includeIDs []int64) ([]store.Memory, error) {
	items := []store.Memory{}
	var firstErr error
	for _, segment := range segments {
		rows, err := reader.ListMemoriesRange(ctx, segment.SessionID, segment.FromTurn, segment.ToTurn, includeIDs)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for _, row := range rows {
			if prepareTurnHistorySegmentContains(segment, row.TurnIndex) {
				items = append(items, row)
			}
		}
	}
	return items, firstErr
}

func listPrepareTurnHistoryEvidence(ctx context.Context, reader store.PrepareTurnRangeStore, segments []prepareTurnHistorySegment, includeIDs []int64) ([]store.DirectEvidence, error) {
	items := []store.DirectEvidence{}
	var firstErr error
	for _, segment := range segments {
		rows, err := reader.ListEvidenceRange(ctx, segment.SessionID, segment.FromTurn, segment.ToTurn, includeIDs)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for _, row := range rows {
			turn := row.TurnAnchor
			if turn <= 0 {
				turn = row.SourceTurnEnd
			}
			if turn <= 0 {
				turn = row.SourceTurnStart
			}
			if prepareTurnHistorySegmentContains(segment, turn) {
				items = append(items, row)
			}
		}
	}
	return items, firstErr
}

func listPrepareTurnHistoryKGTriples(ctx context.Context, reader store.PrepareTurnRangeStore, segments []prepareTurnHistorySegment) ([]store.KGTriple, error) {
	items := []store.KGTriple{}
	var firstErr error
	for _, segment := range segments {
		rows, err := reader.ListKGTriplesRange(ctx, segment.SessionID, segment.FromTurn, segment.ToTurn)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for _, row := range rows {
			if prepareTurnHistorySegmentContains(segment, row.SourceTurn) {
				items = append(items, row)
			}
		}
	}
	return items, firstErr
}

func listPrepareTurnHistoryChatLogs(ctx context.Context, reader store.Store, segments []prepareTurnHistorySegment) ([]store.ChatLog, error) {
	items := []store.ChatLog{}
	var firstErr error
	for _, segment := range segments {
		rows, err := reader.ListChatLogs(ctx, segment.SessionID, segment.FromTurn, segment.ToTurn)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for _, row := range rows {
			if prepareTurnHistorySegmentContains(segment, row.TurnIndex) {
				items = append(items, row)
			}
		}
	}
	return items, firstErr
}

func prepareTurnPreprocessingSearchTrace(shadow map[string]any) map[string]any {
	trace := map[string]any{
		"status": shadow["status"], "query_text_count": shadow["query_text_count"], "query_embedding_count": shadow["query_embedding_count"],
		"search_skipped_reason": shadow["search_skipped_reason"], "memory_search_result": shadow["memory_search_result"], "search_result": shadow["search_result"],
		"precise_search_result": shadow["precise_memory_search_result"], "precise_hydration": "unavailable",
	}
	if timings, ok := shadow["breakdown_ms"].(map[string]float64); ok {
		copyTimings := make(map[string]float64, len(timings))
		for key, elapsed := range timings {
			copyTimings[key] = elapsed
		}
		trace["breakdown_ms"] = copyTimings
	}
	for _, key := range []string{"search_error", "memory_search_error", "precise_memory_search_error", "query_embedding_error", "health_error"} {
		if detail := extractionStringFromAny(shadow[key]); detail != "" {
			trace[key] = truncateRunes(scrubCriticFailureText(detail, ""), 500)
		}
	}
	if shadow["precise_memory_search_result"] == "error" && shadow["memory_search_result"] == "ok" {
		trace["status"] = "partial"
		trace["reason_code"] = "precise_search_failed_memory_search_available"
	}
	return trace
}

func (s *Server) handlePrepareTurn(w http.ResponseWriter, r *http.Request) {
	s.prepareTurn(w, r)
}

// prepareTurn finds what the model should remember for the turn that is about
// to be sent and answers the request. Each step leaves its results in run for
// the later ones.
func (s *Server) prepareTurn(w http.ResponseWriter, r *http.Request) *prepareTurnRun {
	run := &prepareTurnRun{s: s, w: w, r: r}
	defer releaseJSONMapCacheAfterRequest()
	run.measurement = newPrepareTurnMeasurement()
	run.timing = newBackendTimingTrace("prepare_turn.backend_timing.v1")
	run.decodeStartedAt = time.Now()
	if err := dto.DecodeWithDefaults(run.r.Body, &run.request); err != nil {
		writeError(run.w, http.StatusBadRequest, "bad_request", err.Error())
		return run
	}
	run.req = run.request.PrepareTurnRequest
	run.timing.addElapsed("request_decode", run.decodeStartedAt)

	run.sid = strings.TrimSpace(run.req.ChatSessionID)
	if run.sid == "" {
		writeError(run.w, http.StatusBadRequest, "missing_param", "chat_session_id is required")
		return run
	}
	run.prepareSourceContract = buildPrepareTurnSourceContract(run.request, run.sid)
	run.diagnosticID = prepareTurnWorkflowRequestID(run.prepareSourceContract, run.request)
	var finishDiagnostic func()
	run.diagnosticCtx, finishDiagnostic = diagnosticTurnRequest(run.r.Context(), "prepare_turn", run.diagnosticID)
	defer finishDiagnostic()
	if run.checkInput() {
		return run
	}
	if run.checkMigration() {
		return run
	}
	run.resolveSettings()
	run.resolveScope()
	run.startReads()
	run.recallVectors()
	run.readRows()
	run.keepHistory()
	if run.selectLorebook() {
		return run
	}
	run.filterRecollections()
	run.selectState()
	run.assembleMemory()
	run.recallReferences()
	run.selectInputContext()
	run.buildInputPacks()
	if run.prepareGuidance() {
		return run
	}
	if run.callPublisher() {
		return run
	}
	run.planPayload()
	run.describeAnswer()
	run.writeAnswer()
	return run
}

func (s *Server) resolvePrepareTurnCurrentLogicalTurn(
	ctx context.Context,
	request dto.PrepareTurnContractRequest,
	decision dto.PrepareTurnCurrentInputDecisionV1,
	sessionID string,
) (int, map[string]any) {
	if requested := intPtrValue(request.TurnIndex, 0); requested > 0 {
		return requested, map[string]any{"status": "provided", "source": "turn_index"}
	}
	if decision.Envelope == nil || decision.Envelope.Identity.MessageIndex == nil {
		return 0, map[string]any{"status": "unobserved", "source": "host_message_position_unavailable"}
	}
	messageIndex := *decision.Envelope.Identity.MessageIndex
	selectedRef := stringPtrValue(decision.SelectedObservationRef, "")
	_, observedPairOrdinal := prepareTurnObservedInputGroup(request.HostObservations, selectedRef)
	resolution := calculateSessionRoutingTurnResolution(sessionRoutingTurnResolutionRequest{
		Mode:                      "pair",
		RisuUserMessageIndex:      &messageIndex,
		ObservedPairOrdinal:       observedPairOrdinal,
		Baseline:                  s.resolveDurableSessionRoutingBaseline(ctx, sessionID, nil),
		ObservedInputGroupOrdinal: observedPairOrdinal,
	})
	if resolution.TurnIndex <= 0 {
		return 0, map[string]any{"status": "unobserved", "source": resolution.LocalTurnSource}
	}
	return resolution.TurnIndex, map[string]any{
		"status":                "resolved",
		"source":                resolution.LocalTurnSource,
		"message_index":         messageIndex,
		"observed_pair_ordinal": observedPairOrdinal,
		"baseline_applied":      resolution.BaselineApplied,
	}
}

func prepareTurnHistoryBeforeCurrent[T any](items []T, currentTurn int, sourceTurn func(T) int) []T {
	if currentTurn <= 0 || len(items) == 0 {
		return items
	}
	kept := make([]T, 0, len(items))
	for _, item := range items {
		turn := sourceTurn(item)
		if turn <= 0 || turn < currentTurn {
			kept = append(kept, item)
		}
	}
	return kept
}

func countPrepareTurnSupervisorDirectiveItems(items []prepareTurnGuidanceItem) int {
	count := 0
	for _, item := range items {
		if strings.EqualFold(strings.TrimSpace(item.Status), "failed") || strings.TrimSpace(item.Text) == "" {
			continue
		}
		count++
	}
	return count
}

func buildPrepareTurnCompactOrchestrationProjection(supervisorStatus string, guidanceItemCount int, lineage, publisherLedger map[string]any) map[string]any {
	memoryCount := maxInt(intFromAny(lineage["final_delivered_count"], 0), 0)
	supervisorCallCount := 0
	switch strings.TrimSpace(supervisorStatus) {
	case "applied", "applied_partial", "valid_empty", "publisher_plan_no_valid_items", "publisher_response_container_invalid", "publisher_llm_empty_content", "publisher_json_malformed", "publisher_json_truncated", "publisher_schema_invalid", "failed_open":
		supervisorCallCount = 1
	}
	if attempts, observed := publisherLedger["attempt_count"]; observed {
		supervisorCallCount = intFromAny(attempts, supervisorCallCount)
	}
	return map[string]any{
		"contract_version": "prepare_turn.compact_orchestration.v1",
		"search_result": map[string]any{
			"status":        "ok",
			"source":        "prepare_turn.production_compact.v1",
			"items":         []any{},
			"paths":         []any{},
			"itemCount":     memoryCount,
			"memoryCount":   memoryCount,
			"fallbackCount": 0,
			"dedupeStats": map[string]any{
				"before":  memoryCount,
				"after":   memoryCount,
				"removed": 0,
			},
			"pathBUsed":       false,
			"multiMatchCount": 0,
		},
		"supervisor": map[string]any{
			"status":       strings.TrimSpace(supervisorStatus),
			"hasDirective": guidanceItemCount > 0,
			"source":       "prepare_turn.production_compact.v1",
		},
		"activity": map[string]any{
			"counts": map[string]any{
				"memories":        memoryCount,
				"kgTriples":       0,
				"episodes":        0,
				"activeStates":    0,
				"storylines":      0,
				"characters":      0,
				"worldRules":      0,
				"pendingThreads":  0,
				"locationContext": 0,
			},
			"llmCalls": map[string]any{
				"supervisor":          supervisorCallCount,
				"supervisorLatencyMs": 0,
			},
		},
	}
}

func (s *Server) handleEffectiveInputs(w http.ResponseWriter, r *http.Request) {
	var req dto.SaveEffectiveInputRequest
	if err := dto.DecodeWithDefaults(r.Body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}

	sid := strings.TrimSpace(*req.ChatSessionID)
	if sid == "" {
		sid = "default"
	}

	// Store save boundary: active only when the configured mode allows writes.
	saveOK := false
	saveErr := "shadow_mode: save disabled in R0/R1"
	effectiveInputSaved := 0
	auditSaved := 0
	storeWriteAttempted := 0
	storeWriteErrors := 0
	var storeWriteErrorDetails []string

	now := time.Now().UTC()
	text := strings.TrimSpace(*req.EffectiveInput)
	writeSource := s.storeWriteSource()

	if s.usesShadowWriteStore() && text != "" {
		ctx := r.Context()
		storeWriteAttempted++
		if err := s.Store.SaveEffectiveInput(ctx, &store.EffectiveInput{
			ChatSessionID:  sid,
			TurnIndex:      req.TurnIndex,
			EffectiveInput: text,
			CreatedAt:      now,
		}); err != nil {
			storeWriteErrors++
			storeWriteErrorDetails = append(storeWriteErrorDetails, "SaveEffectiveInput: "+err.Error())
		} else {
			effectiveInputSaved++
			saveOK = true
		}

		if saveOK {
			storeWriteAttempted++
			if err := s.Store.SaveAuditLog(ctx, &store.AuditLog{
				ChatSessionID: sid,
				EventType:     "effective_input_saved",
				TargetType:    "turn",
				TargetID:      int64(req.TurnIndex),
				Summary:       fmt.Sprintf("effective input saved turn %d", req.TurnIndex),
				DetailsJSON:   fmt.Sprintf(`{"turn_index":%d,"length":%d}`, req.TurnIndex, len(text)),
				Source:        writeSource,
				CreatedAt:     now,
			}); err != nil {
				storeWriteErrors++
				storeWriteErrorDetails = append(storeWriteErrorDetails, "SaveAuditLog(effective_input_saved): "+err.Error())
			} else {
				auditSaved = 1
			}
		}

		if storeWriteAttempted > 0 && storeWriteErrors == 0 {
			saveOK = true
			saveErr = ""
		}
	}

	storeWriteErrorDetails = completeTurnPersistenceDiagnosticMessages(s.completeTurnPersistenceDiagnostics(storeWriteErrorDetails))
	if len(storeWriteErrorDetails) > 0 {
		saveErr = strings.Join(storeWriteErrorDetails, "; ")
		slog.ErrorContext(r.Context(), "effective input persistence failed", "chat_session_id", sid, "turn_index", req.TurnIndex, "errors", storeWriteErrorDetails)
	}
	note := "effective-inputs is a shadow skeleton; no live DB mutation performed"
	if s.usesShadowWriteStore() {
		if saveOK {
			note = "effective-inputs saved in " + writeSource + " mode"
		} else {
			note = "effective-inputs write attempted in " + writeSource + " mode but failed"
		}
	}

	inputTransparency := buildInputTransparency(sid, req.TurnIndex, text, s.usesShadowWriteStore(), writeSource)

	writeJSON(w, http.StatusOK, map[string]any{
		"status":                    "ok",
		"source":                    writeSource,
		"turn_index":                req.TurnIndex,
		"chat_session_id":           sid,
		"id":                        nil,
		"save_ok":                   saveOK,
		"save_error":                saveErr,
		"effective_input_saved":     effectiveInputSaved,
		"audit_saved":               auditSaved,
		"store_write_attempted":     storeWriteAttempted,
		"store_write_errors":        storeWriteErrors,
		"store_write_error_details": storeWriteErrorDetails,
		"input_transparency":        inputTransparency,
		"trace_handoff": map[string]any{
			"shadow_mode": true,
			"store_mode":  string(s.Cfg.StoreMode),
		},
		"note": note,
	})
}
