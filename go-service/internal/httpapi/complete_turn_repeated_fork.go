package httpapi

import (
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// checkRepeated answers a repeated request without saving the turn twice.
func (run *completeTurnRun) checkRepeated() (answered bool) {
	if !run.s.usesShadowWriteStore() {
		return false
	}
	if run.req.TurnIndex > 0 && !run.rawTurnAlreadyPersisted && run.checkSameTurn() {
		return true
	}
	return strings.TrimSpace(run.userText) != "" && strings.TrimSpace(run.assistantText) != "" && run.checkSameTexts()
}

// checkSameTurn looks at what is stored for this turn number. Other texts are
// kept as they are; the same texts are answered when their memories exist too.
func (run *completeTurnRun) checkSameTurn() (answered bool) {
	turn := run.req.TurnIndex
	logs, err := run.s.Store.ListChatLogs(run.ctx, run.sid, turn, turn)
	if err != nil {
		return false
	}
	userSaved, assistantSaved := completeTurnRawRolePresence(logs, run.sid, turn)
	sameUser, sameAssistant := completeTurnRawRoleContentMatches(logs, run.sid, turn, run.userText, run.assistantText)
	samePair := completeTurnAlreadyPersistedWithContent(logs, run.sid, turn, run.userText, run.assistantText)
	run.rawUserAlreadyPersisted, run.rawAssistantAlreadyPersisted = userSaved, assistantSaved
	run.requestedTurnHasAnyRaw = userSaved || assistantSaved
	run.rawTurnAlreadyPersisted = samePair || userSaved && assistantSaved
	run.rawTurnContentConflict = strings.TrimSpace(run.userText) != "" && userSaved && !sameUser ||
		strings.TrimSpace(run.assistantText) != "" && assistantSaved && !sameAssistant ||
		userSaved && assistantSaved && !samePair
	if run.rawTurnContentConflict {
		run.answerRepeated(repeatedTurn{
			status: "partial", turn: turn, reason: "raw_turn_content_conflict", failReasons: []string{"raw_turn_content_conflict"},
			hud: [4]string{"duplicate_turn_conflict", "DUPLICATE_TURN_CONFLICT", "turn_hud.warning.duplicate_turn_conflict", "turn_hud.notice.duplicate_conflict_preserved"},
			trace: map[string]any{
				"existing_chat_logs": len(logs),
				"duplicate_guard":    "same_turn_role_pair_exists_with_different_content",
				"note":               "complete-turn refused duplicate raw/derived writes for an existing turn with conflicting raw text",
			},
			warning: "complete_turn_raw_content_conflict: existing user+assistant logs for this turn differ; duplicate writes skipped",
			note:    "complete-turn duplicate guard kept existing raw turn; use explicit rollback/delete+rebuild to replace it",
		})
		return true
	}
	if !samePair || !completeTurnHasDerivedArtifacts(run.ctx, run.s.Store, run.sid, turn) {
		return false
	}
	run.answerRepeated(repeatedTurn{
		status: "ok", turn: turn, reason: "idempotent_replay", failReasons: []string{},
		hud: [4]string{"duplicate_turn_replay", "DUPLICATE_TURN_REPLAY", "turn_hud.warning.duplicate_turn_replay", "turn_hud.notice.duplicate_existing_preserved"},
		trace: map[string]any{
			"idempotent_replay":    true,
			"llm_config_trace":     run.llmConfigTrace,
			"existing_chat_logs":   len(logs),
			"derived_write_policy": "skip_when_raw_and_derived_artifacts_exist",
			"note":                 "complete-turn retry detected existing raw and derived turn artifacts and skipped duplicate writes",
		},
		warning: "complete_turn_idempotent_replay: existing raw and derived turn artifacts found; duplicate writes skipped",
		note:    "complete-turn idempotent replay; existing turn artifacts kept",
	})
	return true
}

// checkSameTexts looks for the same input and reply under another turn number.
// Without memories yet, the request goes on as that turn.
func (run *completeTurnRun) checkSameTexts() (answered bool) {
	logs, err := run.s.completeTurnLogsWithUserInput(run.ctx, run.sid, run.userText)
	if err != nil {
		return false
	}
	turn, found := completeTurnFindPersistedTurnWithContent(logs, run.sid, run.userText, run.assistantText)
	if !found || turn <= 0 || turn == run.req.TurnIndex {
		return false
	}
	if !completeTurnHasDerivedArtifacts(run.ctx, run.s.Store, run.sid, turn) {
		run.req.TurnIndex, run.requestedTurnIndex = turn, turn
		run.rawUserAlreadyPersisted, run.rawAssistantAlreadyPersisted = true, true
		run.rawTurnAlreadyPersisted, run.requestedTurnHasAnyRaw = true, true
		return false
	}
	run.answerRepeated(repeatedTurn{
		status: "ok", turn: turn, reason: "idempotent_pair_replay", failReasons: []string{},
		hud: [4]string{"duplicate_pair_replay", "DUPLICATE_PAIR_REPLAY", "turn_hud.warning.duplicate_pair_replay", "turn_hud.notice.duplicate_existing_preserved"},
		trace: map[string]any{
			"idempotent_replay":      true,
			"idempotent_pair_replay": true,
			"requested_turn_index":   run.requestedTurnIndex,
			"llm_config_trace":       run.llmConfigTrace,
			"existing_chat_logs":     len(logs),
			"duplicate_guard":        "same_session_exact_pair_exists_on_another_turn",
			"note":                   "complete-turn detected the same raw user+assistant pair on another turn and skipped duplicate writes",
		},
		warning: "complete_turn_idempotent_pair_replay: same raw user+assistant pair already exists on turn " + strconv.Itoa(turn) + "; duplicate writes skipped",
		note:    "complete-turn idempotent pair replay; existing turn artifacts kept",
	})
	return true
}

// repeatedTurn is what a request that saves nothing is answered with.
type repeatedTurn struct {
	status      string
	turn        int // the turn that is kept
	reason      string
	failReasons []string
	hud         [4]string // reason, code and the two message keys of the progress display
	trace       map[string]any
	warning     string
	note        string
}

func (run *completeTurnRun) answerRepeated(kept repeatedTurn) {
	generatedAt := time.Now().UTC().Format(time.RFC3339)
	hud := run.s.completeTurnWorkflowHUDDuplicate(run.workflowRequestID, run.sid, run.req.TurnIndex, kept.hud[0], kept.hud[1], kept.hud[2], kept.hud[3])
	notChecked := map[string]any{"checked": false, "triggered": false, "range": nil, "reason": kept.reason}
	trace := map[string]any{
		"skeleton":           false,
		"turn_index":         kept.turn,
		"save_ok":            true,
		"critic_triggered":   false,
		"store_mode":         string(run.s.Cfg.StoreMode),
		"store_write_source": run.s.storeWriteSource(),
	}
	maps.Copy(trace, kept.trace)
	writeJSON(run.w, http.StatusOK, map[string]any{
		"status":                  kept.status,
		"source":                  run.s.storeWriteSource(),
		"chat_session_id":         run.sid,
		"turn_index":              kept.turn,
		"generated_at":            generatedAt,
		"save_ok":                 true,
		"save_error":              "",
		"chat_logs_saved":         0,
		"memories_saved":          0,
		"evidence_saved":          0,
		"kg_triples_saved":        0,
		"vectors_upserted":        0,
		"derived_artifacts_saved": 0,
		"critic_triggered":        false,
		"critic_result":           nil,
		"llm_config_trace":        run.llmConfigTrace,
		"episode_result":          notChecked,
		"chapter_result":          notChecked,
		"maintenance_enqueued":    false,
		"fail_reasons":            kept.failReasons,
		"trace_handoff":           trace,
		"warnings":                []string{kept.warning},
		"turn_workflow_hud":       hud,
		"note":                    kept.note,
	})
}
