package httpapi

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/dto"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

func (s *Server) runChatLogRepairReplay(ctx context.Context, sid string, req dto.ChatLogRepairReplayRequest) (map[string]any, error) {
	return s.runChatLogRepairReplayWithProgress(ctx, sid, req, nil)
}

// runChatLogRepairReplayWithProgress saves the supplied turns' texts that the
// store does not have. A text that differs from the stored one is reported as a
// conflict and changes nothing.
func (s *Server) runChatLogRepairReplayWithProgress(ctx context.Context, sid string, req dto.ChatLogRepairReplayRequest, progress adminJobProgressFunc) (map[string]any, error) {
	run := &chatLogRepairReplay{
		s: s, ctx: ctx, sid: sid, entries: req.Entries, dryRun: req.DryRun != nil && *req.DryRun,
		progress: progress, now: time.Now().UTC(),
		repairedTurns: []int{}, failedTurns: []map[string]any{}, conflicts: []map[string]any{},
	}
	run.report(-1, "repair_replay_start")
	for _, entry := range run.entries {
		if err := ctx.Err(); err != nil {
			return run.result("cancelled"), err
		}
		repaired, err := run.repair(entry)
		if err != nil && err != errChatLogRepairEntry {
			return run.result("cancelled"), err
		}
		run.processed++
		switch {
		case err != nil:
			run.failed++
		case repaired:
			run.succeeded++
		default:
			run.skipped++
		}
		run.report(entry.TurnIndex, "entry_complete")
	}
	if !run.dryRun && run.repairedRoles > 0 {
		run.saveAudit()
	}
	return run.result("ok"), nil
}

type chatLogRepairReplay struct {
	s        *Server
	ctx      context.Context
	sid      string
	entries  []dto.ChatLogRepairEntryRequest
	dryRun   bool
	progress adminJobProgressFunc
	now      time.Time

	checkedTurns, repairedTurns, conflictTurns, failedTurnIndices []int

	failedTurns []map[string]any
	conflicts   []map[string]any

	missingRoles, repairedRoles, conflictRoles, existingRoles int

	processed, succeeded, failed, skipped int // entries
}

var errChatLogRepairEntry = errors.New("chat log repair entry failed")

func (run *chatLogRepairReplay) fail(turn map[string]any) error {
	run.failedTurns = append(run.failedTurns, turn)
	run.failedTurnIndices = append(run.failedTurnIndices, turn["turn_index"].(int))
	return errChatLogRepairEntry
}

// repair saves the missing texts of a turn, or only counts them in a dry run,
// and tells whether there were any.
func (run *chatLogRepairReplay) repair(entry dto.ChatLogRepairEntryRequest) (bool, error) {
	turn := entry.TurnIndex
	if turn < 0 {
		return false, run.fail(map[string]any{"turn_index": turn, "reason": "invalid_turn_index"})
	}
	run.checkedTurns = append(run.checkedTurns, turn)
	run.report(turn, "list_chat_logs")
	rows, err := run.s.Store.ListChatLogs(run.ctx, run.sid, turn, turn)
	if err := run.ctx.Err(); err != nil {
		return false, err
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return false, run.fail(map[string]any{"turn_index": turn, "reason": "list_chat_logs_failed: " + err.Error()})
	}
	run.report(turn, "repair_roles")
	existing := map[string]string{}
	for _, row := range rows {
		if row.ChatSessionID == run.sid && row.TurnIndex == turn {
			existing[strings.ToLower(strings.TrimSpace(row.Role))] = row.Content
		}
	}

	missing := []store.ChatLog{}
	createdAt := parseRepairReplayCreatedAt(entry.CreatedAt, run.now)
	conflicted := false
	for _, supplied := range []struct {
		role string
		text *string
	}{{"user", entry.UserContent}, {"assistant", entry.AssistantContent}} {
		if supplied.text == nil {
			continue
		}
		text := sanitizeCriticStorageText(*supplied.text)
		if strings.TrimSpace(text) == "" {
			continue
		}
		stored, exists := existing[supplied.role]
		switch {
		case !exists:
			missing = append(missing, store.ChatLog{ChatSessionID: run.sid, TurnIndex: turn, Role: supplied.role, Content: text, CreatedAt: createdAt})
		case strings.TrimSpace(stored) == strings.TrimSpace(text):
			run.existingRoles++
		default:
			run.conflictRoles++
			conflicted = true
			run.conflicts = append(run.conflicts, map[string]any{"turn_index": turn, "role": supplied.role, "reason": "existing_role_content_conflict"})
		}
	}
	if conflicted {
		run.conflictTurns = append(run.conflictTurns, turn)
	}
	if run.dryRun {
		run.missingRoles += len(missing)
		return len(missing) > 0, nil
	}
	return run.save(turn, missing)
}

func (run *chatLogRepairReplay) save(turn int, missing []store.ChatLog) (saved bool, failure error) {
	for i := range missing {
		run.missingRoles++
		if err := run.s.Store.SaveChatLog(run.ctx, &missing[i]); err != nil {
			if err := run.ctx.Err(); err != nil {
				return saved, err
			}
			failure = run.fail(map[string]any{"turn_index": turn, "role": missing[i].Role, "reason": "save_chat_log_failed: " + err.Error()})
			continue
		}
		run.repairedRoles++
		saved = true
	}
	if saved {
		run.repairedTurns = append(run.repairedTurns, turn)
	}
	return saved, failure
}

func (run *chatLogRepairReplay) report(turn int, phase string) {
	if run.progress == nil {
		return
	}
	run.progress(map[string]any{
		"status":           "running",
		"phase":            phase,
		"processed":        run.processed,
		"candidate_count":  len(run.entries),
		"succeeded":        run.succeeded,
		"failed_count":     run.failed,
		"skipped_count":    run.skipped,
		"processed_turns":  uniqueSortedInts(run.checkedTurns),
		"failed_turns":     append([]map[string]any{}, run.failedTurns...),
		"last_processed":   turn,
		"progress_percent": adminJobProgressPercent(run.processed, len(run.entries)),
	})
}

func (run *chatLogRepairReplay) result(status string) map[string]any {
	return map[string]any{
		"status":                    status,
		"source":                    run.s.storeWriteSource(),
		"chat_session_id":           run.sid,
		"dry_run":                   run.dryRun,
		"entries_count":             len(run.entries),
		"checked_turns":             uniqueSortedInts(run.checkedTurns),
		"repaired_turns":            uniqueSortedInts(run.repairedTurns),
		"conflict_turns":            uniqueSortedInts(run.conflictTurns),
		"conflicts":                 run.conflicts,
		"failed_turns":              run.failedTurns,
		"failed_turn_indices":       uniqueSortedInts(run.failedTurnIndices),
		"total_missing_role_count":  run.missingRoles,
		"total_repaired_role_count": run.repairedRoles,
		"total_conflict_role_count": run.conflictRoles,
		"total_existing_role_count": run.existingRoles,
		"processed":                 run.processed,
		"succeeded":                 run.succeeded,
		"failed":                    run.failed,
		"skipped":                   run.skipped,
		"note":                      "repair-replay checked supplied failed-queue/delete-snapshot/active-chat entries and inserted only missing raw chat_log roles",
	}
}

func (run *chatLogRepairReplay) saveAudit() {
	_ = run.s.Store.SaveAuditLog(run.ctx, &store.AuditLog{
		ChatSessionID: run.sid,
		EventType:     "repair_replay",
		TargetType:    "session",
		Summary:       fmt.Sprintf("Repair replay restored %d chat log roles", run.repairedRoles),
		DetailsJSON: mustCompactJSON(map[string]any{
			"repaired_turns":            run.repairedTurns,
			"conflict_turns":            uniqueSortedInts(run.conflictTurns),
			"total_repaired_role_count": run.repairedRoles,
			"total_conflict_role_count": run.conflictRoles,
		}),
		Source:    run.s.storeWriteSource(),
		CreatedAt: run.now,
	})
}

func parseRepairReplayCreatedAt(raw *string, fallback time.Time) time.Time {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return fallback
	}
	text := strings.TrimSpace(*raw)
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if parsed, err := time.Parse(layout, text); err == nil {
			return parsed.UTC()
		}
	}
	return fallback
}
