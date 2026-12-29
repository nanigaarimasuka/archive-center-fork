package httpapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// explorerTurn is a turn of the chat history with its rows, the newest first.
type explorerTurn []store.ChatLog

func (s *Server) handleExplorerChatLogs(w http.ResponseWriter, r *http.Request) {
	ctx, query := r.Context(), r.URL.Query()
	number := func(name string) int {
		value, _ := strconv.Atoi(query.Get(name))
		return value
	}
	sid, limit, offset := query.Get("chat_session_id"), number("limit"), max(number("offset"), 0)
	if limit <= 0 {
		limit = 30
	}
	historyScope := explorerHistoryScope(ctx, s.Store, sid, number("from_turn"), number("to_turn"))
	listLogs := func(ctx context.Context) ([]store.ChatLog, error) {
		return listPrepareTurnHistoryChatLogs(ctx, s.Store, historyScope.Segments)
	}
	var logs []store.ChatLog
	if s.Store != nil {
		var err error
		if logs, err = listLogs(store.WithRowOutline(ctx)); errors.Is(err, store.ErrNotEnabled) {
			logs = nil
		} else if err != nil {
			writeInternalError(w, err.Error())
			return
		}
	}
	turns := explorerTurns(logs)
	complete := 0
	for _, turn := range turns {
		if turn.completeness() == "complete" {
			complete++
		}
	}
	page := turns[min(offset, len(turns)):]
	page = page[:min(limit, len(page))]
	pageLogs, err := loadPageRows(ctx, slices.Concat(page...), func(l store.ChatLog) int64 { return l.ID }, listLogs)
	if err != nil {
		writeInternalError(w, err.Error())
		return
	}
	contents := make(map[int64]string, len(pageLogs))
	for _, log := range pageLogs {
		contents[log.ID] = log.Content
	}
	items := make([]any, 0, len(page))
	for _, turn := range page {
		items = append(items, explorerHistoryItem(turn.item(contents), sid, turn[0].ChatSessionID))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":                "ok",
		"items":                 items,
		"total":                 len(turns),
		"raw_row_total":         len(logs),
		"complete_turn_total":   complete,
		"incomplete_turn_total": len(turns) - complete,
		"has_more":              offset+len(items) < len(turns),
		"limit":                 limit,
		"offset":                offset,
		"history_scope":         prepareTurnHistoryScopeTrace(historyScope),
	})
}

// explorerTurns sorts the rows, the newest first, and groups them by turn.
func explorerTurns(logs []store.ChatLog) []explorerTurn {
	sort.SliceStable(logs, func(i, j int) bool {
		if logs[i].TurnIndex == logs[j].TurnIndex {
			return logs[i].ID > logs[j].ID
		}
		return logs[i].TurnIndex > logs[j].TurnIndex
	})
	type turnKey struct {
		chatSessionID string
		turnIndex     int
	}
	turns := []explorerTurn{}
	places := map[turnKey]int{}
	for _, log := range logs {
		key := turnKey{log.ChatSessionID, log.TurnIndex}
		place, known := places[key]
		if !known {
			place = len(turns)
			places[key] = place
			turns = append(turns, nil)
		}
		turns[place] = append(turns[place], log)
	}
	return turns
}

// split finds the newest row of the user and of the assistant, or -1, and
// counts how many more there are of either.
func (turn explorerTurn) split() (user, assistant, duplicates int) {
	user, assistant = -1, -1
	for index, log := range turn {
		var newest *int
		switch strings.ToLower(strings.TrimSpace(log.Role)) {
		case "user":
			newest = &user
		case "assistant":
			newest = &assistant
		default:
			continue
		}
		if *newest < 0 {
			*newest = index
		} else {
			duplicates++
		}
	}
	return user, assistant, duplicates
}

func (turn explorerTurn) completeness() string {
	switch user, assistant, _ := turn.split(); {
	case user < 0 && assistant < 0:
		return "missing_user_and_assistant"
	case user < 0:
		return "missing_user"
	case assistant < 0:
		return "missing_assistant"
	default:
		return "complete"
	}
}

// item shows the turn with the texts in contents.
func (turn explorerTurn) item(contents map[int64]string) map[string]any {
	user, assistant, duplicates := turn.split()
	var userRow, assistantRow map[string]any
	otherRows := []any{}
	for index, log := range turn {
		row := map[string]any{
			"id":         log.ID,
			"role":       log.Role,
			"created_at": formatKSTTime(log.CreatedAt),
		}
		if content, ok := contents[log.ID]; ok {
			row["content"] = content
			row["preview"] = pythonTextPreview(content, 120)
		}
		switch index {
		case user:
			userRow = row
		case assistant:
			assistantRow = row
		default:
			otherRows = append(otherRows, row)
		}
	}
	newest := turn[0]
	return map[string]any{
		"id":                  newest.ID,
		"chat_session_id":     newest.ChatSessionID,
		"turn_index":          newest.TurnIndex,
		"created_at":          formatKSTTime(newest.CreatedAt),
		"user":                userRow,
		"assistant":           assistantRow,
		"other_rows":          otherRows,
		"raw_row_count":       len(turn),
		"duplicate_row_count": duplicates,
		"completeness":        turn.completeness(),
	}
}
