package httpapi

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/dto"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

// Session normalize works on the whole session unless the request narrows it:
// from_turn and to_turn keep it to those turns, redo_turns derives them again
// even when nothing is missing, and vector_only leaves out everything but the
// vectors.

// normalizeTurnRange is the turns a repair may touch; 0 leaves a side open.
type normalizeTurnRange struct{ From, To int }

func (r normalizeTurnRange) active() bool { return r.From > 0 || r.To > 0 }

func (r normalizeTurnRange) holds(turn int) bool {
	return !r.active() || (turn >= r.From && (r.To <= 0 || turn <= r.To))
}

func (r normalizeTurnRange) keep(turns []int) []int {
	if !r.active() {
		return turns
	}
	kept := []int{}
	for _, turn := range turns {
		if r.holds(turn) {
			kept = append(kept, turn)
		}
	}
	return kept
}

func (r normalizeTurnRange) keepEntries(entries []dto.ChatLogRepairEntryRequest) []dto.ChatLogRepairEntryRequest {
	if !r.active() {
		return entries
	}
	kept := []dto.ChatLogRepairEntryRequest{}
	for _, entry := range entries {
		if r.holds(entry.TurnIndex) {
			kept = append(kept, entry)
		}
	}
	return kept
}

func (r normalizeTurnRange) keepWorldRules(rules []store.WorldRule) []store.WorldRule {
	if !r.active() {
		return rules
	}
	kept := []store.WorldRule{}
	for _, rule := range rules {
		if r.holds(rule.SourceTurn) {
			kept = append(kept, rule)
		}
	}
	return kept
}

func (req adminSessionNormalizeRequest) turnRange() normalizeTurnRange {
	return normalizeTurnRange{From: req.FromTurn, To: req.ToTurn}
}

// scopeError says why the request's turn range cannot run, or "".
func (req adminSessionNormalizeRequest) scopeError() string {
	switch {
	case req.FromTurn < 0 || req.ToTurn < 0:
		return "from_turn and to_turn must not be negative"
	case req.FromTurn > 0 && req.ToTurn > 0 && req.FromTurn > req.ToTurn:
		return "from_turn must not be after to_turn"
	case req.turnRange().active() && req.ReplayFromTurn > 0:
		return "replay_from_turn cannot be combined with from_turn or to_turn"
	case req.RedoTurns && (req.FromTurn == 0 || req.ToTurn == 0):
		return "redo_turns needs from_turn and to_turn"
	case req.RedoTurns && (req.VectorOnly || req.SkipRescan):
		return "redo_turns cannot be combined with vector_only or skip_rescan"
	}
	return ""
}

// scoped drops what the request asks for outside its turn range, and all but
// the vector work when only vectors were asked for.
func (req adminSessionNormalizeRequest) scoped() adminSessionNormalizeRequest {
	turns := req.turnRange()
	req.TurnIndices = turns.keep(req.TurnIndices)
	req.ApplyTurnEdits = turns.keep(req.ApplyTurnEdits)
	req.RepairEntries = turns.keepEntries(req.RepairEntries)
	req.Entries = turns.keepEntries(req.Entries)
	if req.RedoTurns {
		req.MaxItems = 0
	}
	if req.VectorOnly {
		req.SkipRepair, req.SkipRescan, req.SkipReindex = true, true, false
		req.TurnIndices, req.ApplyTurnEdits = nil, nil
		req.RebuildHierarchy, req.ReplayFromTurn = false, 0
	}
	return req
}

// reviewTurns keeps the raw conflicts this repair is about.
func (req adminSessionNormalizeRequest) reviewTurns(turns []int) []int {
	if req.VectorOnly {
		return []int{}
	}
	return req.turnRange().keep(turns)
}

// addScope reports the narrowed scope in a job request or result.
func (req adminSessionNormalizeRequest) addScope(out map[string]any) {
	if req.turnRange().active() {
		out["from_turn"], out["to_turn"] = req.FromTurn, req.ToTurn
	}
	if req.RedoTurns {
		out["redo_turns"] = true
	}
	if req.VectorOnly {
		out["vector_only"] = true
	}
}

// storedTurnsInRange lists the turns with raw text in the range. A rescan with
// no turn list covers the whole session, so a range is spelled out instead.
func (s *Server) storedTurnsInRange(ctx context.Context, sid string, turns normalizeTurnRange) ([]int, error) {
	logs, err := s.Store.ListChatLogs(store.WithRowOutline(ctx), sid, 0, 0)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	found := []int{}
	for _, log := range logs {
		if log.TurnIndex > 0 && turns.holds(log.TurnIndex) {
			found = append(found, log.TurnIndex)
		}
	}
	return uniqueSortedNonNegativeInts(found), nil
}

// normalizeTurnEdits takes over edited turns, or redoes every turn in the
// range when the request asks for that.
func (s *Server) normalizeTurnEdits(ctx context.Context, sid string, req adminSessionNormalizeRequest, entries []dto.ChatLogRepairEntryRequest, conflictTurns []int, progress adminJobProgressFunc) (map[string]any, error) {
	if !req.RedoTurns {
		return s.applyNormalizeTurnEdits(ctx, sid, req, entries, conflictTurns), nil
	}
	return s.redoTurnsInRange(ctx, sid, req, entries, progress)
}

// redoTurnsInRange clears what was derived from each turn of the range alone,
// as an edit of that turn does, so the rescan derives it again. The raw text
// is RisuAI's when the plugin sent it, else the stored one. Later turns and
// the records they share with these stay; those are listed for review.
func (s *Server) redoTurnsInRange(ctx context.Context, sid string, req adminSessionNormalizeRequest, entries []dto.ChatLogRepairEntryRequest, progress adminJobProgressFunc) (map[string]any, error) {
	result := map[string]any{"status": "skipped", "redo": true, "edited_turns": []int{}}
	editor, ok := s.Store.(store.HistoricalTurnEditStore)
	if !ok {
		result["status"], result["reason"] = "error", "turn_edit_store_unavailable"
		return result, nil
	}
	turns := req.turnRange()
	logs, err := s.Store.ListChatLogs(ctx, sid, turns.From, turns.To)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	texts := map[int]map[string]string{}
	stored := []int{}
	for _, log := range logs {
		if log.TurnIndex <= 0 || !turns.holds(log.TurnIndex) {
			continue
		}
		if texts[log.TurnIndex] == nil {
			texts[log.TurnIndex] = map[string]string{}
			stored = append(stored, log.TurnIndex)
		}
		role := strings.ToLower(strings.TrimSpace(log.Role))
		texts[log.TurnIndex][role] = appendUniqueTurnRoleText(texts[log.TurnIndex][role], log.Content)
	}
	stored = uniqueSortedNonNegativeInts(stored)
	for _, entry := range entries {
		if texts[entry.TurnIndex] == nil {
			continue
		}
		if user := sanitizeCriticStorageText(stringFromOptional(entry.UserContent)); strings.TrimSpace(user) != "" {
			texts[entry.TurnIndex]["user"] = user
		}
		if assistant := sanitizeCriticStorageText(stringFromOptional(entry.AssistantContent)); strings.TrimSpace(assistant) != "" {
			texts[entry.TurnIndex]["assistant"] = assistant
		}
	}
	redone, candidates := []int{}, []int{}
	skipped, failed := []map[string]any{}, []map[string]any{}
	reviewItems := []store.HistoricalTurnReviewItem{}
	for index, turn := range stored {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		user, assistant := texts[turn]["user"], texts[turn]["assistant"]
		if strings.TrimSpace(user) == "" || strings.TrimSpace(assistant) == "" {
			skipped = append(skipped, map[string]any{"turn_index": turn, "reason": "edit_needs_both_messages"})
			continue
		}
		if req.DryRun {
			candidates = append(candidates, turn)
			continue
		}
		if progress != nil {
			progress(map[string]any{"current_turn": turn, "processed": index, "candidate_count": len(stored)})
		}
		review, err := editor.ReviseHistoricalTurn(ctx, store.HistoricalTurnEdit{
			ChatSessionID: sid, TurnIndex: turn, UserContent: user, AssistantContent: assistant, EditedAt: time.Now().UTC(),
		})
		if err != nil {
			failed = append(failed, map[string]any{"turn_index": turn, "reason": "turn_redo_failed", "detail": err.Error()})
			continue
		}
		redone = append(redone, turn)
		// What two redone turns share is derived again with them.
		for _, item := range review {
			if !turns.holds(item.OtherTurn) {
				reviewItems = append(reviewItems, item)
			}
		}
	}
	result["status"] = "ok"
	if len(failed) > 0 {
		result["status"] = "partial_error"
	}
	result["requested"] = len(stored)
	result["edited_turns"] = redone
	result["candidates"] = candidates
	result["skipped"] = skipped
	result["failed"] = failed
	result["review_items"] = reviewItems
	if len(reviewItems) > 0 {
		result["replay_candidate"] = s.replayCandidate(ctx, sid, reviewItems)
	}
	return result, nil
}
