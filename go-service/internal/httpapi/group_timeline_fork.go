package httpapi

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// timelineDerivedItem says how many derived rows of one type a turn has. An
// episode is listed on its own, on its last turn, with the range it covers.
type timelineDerivedItem struct {
	Type      string `json:"type"`
	TurnIndex int    `json:"turn_index"`
	Count     int    `json:"count"`
	FromTurn  int    `json:"from_turn,omitempty"`
	ToTurn    int    `json:"to_turn,omitempty"`
}

// handleTimelineDerivedTurns answers in one read what the plugin used to
// count by paging through the whole timeline, where every page read the whole
// session again.
func (s *Server) handleTimelineDerivedTurns(w http.ResponseWriter, r *http.Request) {
	sid := strings.TrimSpace(r.URL.Query().Get("sessionId"))
	if sid == "" {
		writeBadRequest(w, "sessionId is required")
		return
	}
	if s.Store == nil {
		writeError(w, http.StatusNotFound, CodeNotFound, "store not available")
		return
	}
	items, total, err := s.timelineDerivedTurns(r.Context(), sid)
	if err != nil {
		writeInternalError(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "items": items, "total": total, "read_only": true})
}

func (s *Server) timelineDerivedTurns(ctx context.Context, sid string) ([]timelineDerivedItem, int, error) {
	total := 0
	type key struct {
		kind string
		turn int
	}
	counts := map[key]int{}
	count := func(kind, itemSession string, turn int) {
		if timelineMatchesSession(itemSession, sid) {
			counts[key{kind, turn}]++
			total++
		}
	}
	failed := func(err error) bool { return err != nil && !errors.Is(err, store.ErrNotEnabled) }

	memories, err := s.Store.ListMemories(store.WithRowOutline(ctx), sid, 0, 0)
	if failed(err) {
		return nil, 0, err
	}
	for _, item := range memories {
		count("memory", item.ChatSessionID, item.TurnIndex)
	}
	evidence, err := s.Store.ListEvidence(store.WithRowOutline(ctx), sid)
	if failed(err) {
		return nil, 0, err
	}
	for _, item := range evidence {
		count("evidence", item.ChatSessionID, item.TurnAnchor)
	}
	triples, err := s.Store.ListKGTriples(store.WithRowOutline(ctx), sid)
	if failed(err) {
		return nil, 0, err
	}
	for _, item := range triples {
		count("kg_triple", item.ChatSessionID, item.SourceTurn)
	}
	items := make([]timelineDerivedItem, 0, len(counts))
	for k, n := range counts {
		items = append(items, timelineDerivedItem{Type: k.kind, TurnIndex: k.turn, Count: n})
	}
	episodes, err := s.Store.ListEpisodeSummaries(store.WithRowOutline(ctx), sid, 0, 0, 0)
	if failed(err) {
		return nil, 0, err
	}
	for _, item := range episodes {
		if timelineMatchesSession(item.ChatSessionID, sid) {
			items = append(items, timelineDerivedItem{Type: "episode", TurnIndex: item.ToTurn, Count: 1, FromTurn: item.FromTurn, ToTurn: item.ToTurn})
			total++
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.TurnIndex != b.TurnIndex {
			return a.TurnIndex > b.TurnIndex
		}
		return a.Type < b.Type
	})
	return items, total, nil
}
