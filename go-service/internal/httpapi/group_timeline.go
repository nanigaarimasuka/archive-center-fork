package httpapi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// registerTimelineRoutes mounts read-only timeline endpoints.
func (s *Server) registerTimelineRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /timeline", s.handleTimeline)
	mux.HandleFunc("GET /timeline-item", s.handleTimelineItem)
	mux.HandleFunc("GET /timeline/derived-turns", s.handleTimelineDerivedTurns)
}

// timelineItem is a unified read-only entry for the timeline view.
type timelineItem struct {
	ID            int64  `json:"id"`
	Type          string `json:"type"`
	SourceID      string `json:"source_id"`
	ChatSessionID string `json:"chat_session_id"`
	TurnIndex     int    `json:"turn_index"`
	FromTurn      int    `json:"from_turn,omitempty"`
	ToTurn        int    `json:"to_turn,omitempty"`
	Role          string `json:"role,omitempty"`
	Title         string `json:"title"`
	Preview       string `json:"preview"`
	CreatedAt     any    `json:"created_at"`
	DetailRef     string `json:"detail_ref"`
}

func timelineMatchesSession(itemSessionID, requestedSessionID string) bool {
	return requestedSessionID != "" && itemSessionID == requestedSessionID
}

// timelineRow is what sorting and paging the timeline needs of a stored row.
type timelineRow struct {
	source    int
	id        int64
	turn      int
	sessionID string
}

// timelineSource is one kind of stored row the timeline shows.
type timelineSource struct {
	name string
	// list returns every row, without reading its text.
	list func(ctx context.Context, source int) ([]timelineRow, error)
	// load returns the items of the source's rows in a page by row id.
	load func(ctx context.Context, page []timelineRow, source int) (map[int64]timelineItem, error)
}

func newTimelineSource[T any](name string, list func(context.Context) ([]T, error), item func(T) timelineItem) timelineSource {
	return timelineSource{
		name: name,
		list: func(ctx context.Context, source int) ([]timelineRow, error) {
			stored, err := list(store.WithRowOutline(ctx))
			if err != nil {
				return nil, err
			}
			rows := make([]timelineRow, len(stored))
			for i := range stored {
				outline := item(stored[i])
				rows[i] = timelineRow{source, outline.ID, outline.TurnIndex, outline.ChatSessionID}
			}
			return rows, nil
		},
		load: func(ctx context.Context, page []timelineRow, source int) (map[int64]timelineItem, error) {
			ids := []int64{}
			for _, row := range page {
				if row.source == source {
					ids = append(ids, row.id)
				}
			}
			if len(ids) == 0 {
				return nil, nil
			}
			stored, err := list(store.WithRowIDs(ctx, ids))
			if err != nil {
				return nil, err
			}
			items := make(map[int64]timelineItem, len(ids))
			for i := range stored {
				loaded := item(stored[i])
				loaded.SourceID = strconv.FormatInt(loaded.ID, 10)
				loaded.DetailRef = "/timeline-item?type=" + loaded.Type + "&id=" + loaded.SourceID + "&sessionId=" + loaded.ChatSessionID
				items[loaded.ID] = loaded
			}
			return items, nil
		},
	}
}

// timelineSources lists what the timeline is made of. Rows of the same turn
// and id keep this order.
func (s *Server) timelineSources(sid string) []timelineSource {
	if s.Store == nil {
		return nil
	}
	return []timelineSource{
		newTimelineSource("chat_logs", func(ctx context.Context) ([]store.ChatLog, error) {
			return s.Store.ListChatLogs(ctx, sid, 0, 0)
		}, func(l store.ChatLog) timelineItem {
			return timelineItem{
				ID: l.ID, Type: "chat_log", ChatSessionID: l.ChatSessionID, TurnIndex: l.TurnIndex,
				Role: l.Role, Title: l.Role, Preview: pythonTextPreview(l.Content, 120), CreatedAt: formatKSTTime(l.CreatedAt),
			}
		}),
		newTimelineSource("memories", func(ctx context.Context) ([]store.Memory, error) {
			return s.Store.ListMemories(ctx, sid, 0, 0)
		}, func(m store.Memory) timelineItem {
			return timelineItem{
				ID: m.ID, Type: "memory", ChatSessionID: m.ChatSessionID, TurnIndex: m.TurnIndex,
				Title: "Memory", Preview: pythonTextPreview(m.SummaryJSON, 120), CreatedAt: formatKSTTime(m.CreatedAt),
			}
		}),
		newTimelineSource("evidence", func(ctx context.Context) ([]store.DirectEvidence, error) {
			return s.Store.ListEvidence(ctx, sid)
		}, func(e store.DirectEvidence) timelineItem {
			return timelineItem{
				ID: e.ID, Type: "evidence", ChatSessionID: e.ChatSessionID, TurnIndex: e.TurnAnchor,
				Title: e.EvidenceKind, Preview: pythonTextPreview(e.EvidenceText, 120), CreatedAt: formatKSTTime(e.CreatedAt),
			}
		}),
		newTimelineSource("kg_triples", func(ctx context.Context) ([]store.KGTriple, error) {
			return s.Store.ListKGTriples(ctx, sid)
		}, func(t store.KGTriple) timelineItem {
			text := t.Subject + " " + t.Predicate + " " + t.Object
			return timelineItem{
				ID: t.ID, Type: "kg_triple", ChatSessionID: t.ChatSessionID, TurnIndex: t.SourceTurn,
				Title: text, Preview: text, CreatedAt: formatKSTTime(t.CreatedAt),
			}
		}),
		newTimelineSource("episodes", func(ctx context.Context) ([]store.EpisodeSummary, error) {
			return s.Store.ListEpisodeSummaries(ctx, sid, 0, 0, 0)
		}, func(ep store.EpisodeSummary) timelineItem {
			return timelineItem{
				ID: ep.ID, Type: "episode", ChatSessionID: ep.ChatSessionID, TurnIndex: ep.ToTurn,
				FromTurn: ep.FromTurn, ToTurn: ep.ToTurn,
				Title:   "Episode " + strconv.Itoa(ep.FromTurn) + "-" + strconv.Itoa(ep.ToTurn),
				Preview: pythonTextPreview(ep.SummaryText, 120), CreatedAt: formatKSTTime(ep.CreatedAt),
			}
		}),
	}
}

// timelinePage returns the page of rows, newest first, and the turn the next
// page starts before, or 0 on the last one.
func timelinePage(rows []timelineRow, limit, beforeTurn, exactTurn int) ([]timelineRow, int) {
	rows = slices.DeleteFunc(slices.Clone(rows), func(row timelineRow) bool {
		return exactTurn > 0 && row.turn != exactTurn || beforeTurn > 0 && row.turn >= beforeTurn
	})
	slices.SortStableFunc(rows, func(a, b timelineRow) int {
		return cmp.Or(cmp.Compare(b.turn, a.turn), cmp.Compare(b.id, a.id))
	})
	// The next page starts before the last returned turn, so a page ends
	// with that turn's last item; otherwise the rest of it is never read.
	end := min(limit, len(rows))
	for end < len(rows) && rows[end].turn == rows[end-1].turn {
		end++
	}
	if end == len(rows) {
		return rows, 0
	}
	return rows[:end], rows[end-1].turn
}

func (s *Server) handleTimeline(w http.ResponseWriter, r *http.Request) {
	sid := r.URL.Query().Get("sessionId")
	beforeTurn, _ := strconv.Atoi(r.URL.Query().Get("beforeTurn"))
	exactTurn, _ := strconv.Atoi(r.URL.Query().Get("turn"))
	if exactTurn < 0 {
		exactTurn = 0
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	// Explicit metadata projection for input preparation; the ordinary timeline
	// and its filters remain unchanged. Legacy/non-authority stores use the
	// existing list path below, which the caller already understands.
	if r.URL.Query().Get("latestOnly") == "true" && beforeTurn <= 0 && exactTurn == 0 && sid != "" {
		if reader, ok := s.Store.(store.TimelineTurnIndexStore); ok {
			latest, err := reader.LatestTimelineTurnIndex(r.Context(), sid)
			if err == nil {
				writeJSON(w, http.StatusOK, map[string]any{
					"status": "ok", "items": []timelineItem{},
					"meta": map[string]any{"session_id": sid, "latest_turn_index": latest, "read_only": true},
				})
				return
			}
			if !errors.Is(err, store.ErrNotEnabled) {
				writeInternalError(w, err.Error())
				return
			}
		}
	}

	// The rows are listed without their text, which in a long chat is tens of
	// megabytes; only those of the page are read in full.
	ctx := r.Context()
	rows := []timelineRow{}
	sources := s.timelineSources(sid)
	sourceCounts := map[string]int{}
	for i, source := range sources {
		listed, err := source.list(ctx, i)
		if errors.Is(err, store.ErrNotEnabled) {
			continue
		}
		if err != nil {
			writeInternalError(w, err.Error())
			return
		}
		sourceCounts[source.name] = len(listed)
		for _, row := range listed {
			if timelineMatchesSession(row.sessionID, sid) {
				rows = append(rows, row)
			}
		}
	}

	page, nextBeforeTurn := timelinePage(rows, limit, beforeTurn, exactTurn)
	paged := make([]timelineItem, 0, len(page))
	full := make([]map[int64]timelineItem, len(sources))
	for i, source := range sources {
		loaded, err := source.load(ctx, page, i)
		if err != nil {
			writeInternalError(w, err.Error())
			return
		}
		full[i] = loaded
	}
	for _, row := range page {
		// A row deleted since it was listed is left out.
		if item, ok := full[row.source][row.id]; ok {
			paged = append(paged, item)
		}
	}

	response := map[string]any{
		"status": "ok",
		"items":  paged,
		"meta": map[string]any{
			"session_id":       sid,
			"limit":            limit,
			"before_turn":      beforeTurn,
			"turn":             exactTurn,
			"next_before_turn": nextBeforeTurn,
			"source_counts":    sourceCounts,
			"generated_at":     time.Now().UTC().Format(time.RFC3339Nano),
			"read_only":        true,
			"total_unpaged":    len(rows),
			"worldline":        currentWorldlineViewModel(r.Context(), s.Store, sid),
		},
	}
	// view=1 adds what the plugin draws the page from, so it never sends the
	// page back to be laid out. The worldline graph comes with the first page.
	if r.URL.Query().Get("view") == "1" {
		source := make([]map[string]any, 0, len(paged))
		if encoded, err := json.Marshal(paged); err == nil {
			_ = json.Unmarshal(encoded, &source)
		}
		view := buildTimelinePageView(source)
		response["items"] = view.Items
		response["groups"] = view.Groups
		response["current_turn"] = view.CurrentTurn
		if beforeTurn <= 0 {
			response["worldline_topology"] = s.timelineWorldlineTopology(r.Context(), r.URL.Query().Get("currentSessionId"), sid)
		}
	}
	writeJSON(w, http.StatusOK, response)
}
