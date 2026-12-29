package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func (s *Server) handleTimelineItem(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	itemType, idText := query.Get("type"), query.Get("id")
	if itemType == "" || idText == "" {
		writeError(w, http.StatusBadRequest, CodeBadRequest, "type and id are required")
		return
	}
	id, err := strconv.ParseInt(idText, 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeBadRequest, "id must be numeric")
		return
	}
	if s.Store == nil {
		writeError(w, http.StatusNotFound, CodeNotFound, "store not available")
		return
	}
	item, err := s.timelineItem(store.WithRowIDs(r.Context(), []int64{id}), query.Get("sessionId"), itemType, id)
	switch {
	case errors.Is(err, errTimelineItemType):
		writeError(w, http.StatusBadRequest, CodeBadRequest, err.Error())
	case err != nil:
		writeInternalError(w, err.Error())
	case item == nil:
		writeJSON(w, http.StatusNotFound, map[string]any{
			"status": "not_found",
			"code":   "not_found",
			"type":   itemType,
			"id":     id,
		})
	default:
		writeJSON(w, http.StatusOK, map[string]any{
			"status":    "ok",
			"item":      presentationTimelineItem(item),
			"read_only": true,
		})
	}
}

var errTimelineItemType = errors.New("unsupported type")

// timelineItemFrom shows the first row that show has something to say about. A
// store without this kind of rows has none.
func timelineItemFrom[Row any](rows []Row, err error, show func(Row) map[string]any) (map[string]any, error) {
	if err != nil && !errors.Is(err, store.ErrNotEnabled) {
		return nil, err
	}
	for _, row := range rows {
		if item := show(row); item != nil {
			return item, nil
		}
	}
	return nil, nil
}

// timelineItem reads one entry of the timeline in full, or nil when there is
// none with this id.
func (s *Server) timelineItem(ctx context.Context, sid, itemType string, id int64) (map[string]any, error) {
	switch itemType {
	case "chat_log":
		rows, err := s.Store.ListChatLogs(ctx, sid, 0, 0)
		return timelineItemFrom(rows, err, func(l store.ChatLog) map[string]any {
			if l.ID != id || !timelineMatchesSession(l.ChatSessionID, sid) {
				return nil
			}
			return map[string]any{
				"id":              l.ID,
				"type":            "chat_log",
				"chat_session_id": l.ChatSessionID,
				"turn_index":      l.TurnIndex,
				"role":            l.Role,
				"content":         l.Content,
				"created_at":      formatKSTTime(l.CreatedAt),
			}
		})
	case "memory":
		rows, err := s.Store.ListMemories(ctx, sid, 0, 0)
		return timelineItemFrom(rows, err, func(m store.Memory) map[string]any {
			if m.ID != id || !timelineMatchesSession(m.ChatSessionID, sid) {
				return nil
			}
			return map[string]any{
				"id":              m.ID,
				"type":            "memory",
				"chat_session_id": m.ChatSessionID,
				"turn_index":      m.TurnIndex,
				"summary_json":    m.SummaryJSON,
				"importance":      m.Importance,
				"created_at":      formatKSTTime(m.CreatedAt),
			}
		})
	case "evidence":
		rows, err := s.Store.ListEvidence(ctx, sid)
		return timelineItemFrom(rows, err, func(e store.DirectEvidence) map[string]any {
			if e.ID != id || !timelineMatchesSession(e.ChatSessionID, sid) {
				return nil
			}
			return map[string]any{
				"id":                e.ID,
				"type":              "evidence",
				"chat_session_id":   e.ChatSessionID,
				"evidence_kind":     e.EvidenceKind,
				"evidence_text":     e.EvidenceText,
				"source_turn_start": e.SourceTurnStart,
				"source_turn_end":   e.SourceTurnEnd,
				"turn_anchor":       e.TurnAnchor,
				"archive_state":     e.ArchiveState,
				"capture_stage":     e.CaptureStage,
				"created_at":        formatKSTTime(e.CreatedAt),
			}
		})
	case "kg_triple":
		rows, err := s.Store.ListKGTriples(ctx, sid)
		return timelineItemFrom(rows, err, func(t store.KGTriple) map[string]any {
			if t.ID != id || !timelineMatchesSession(t.ChatSessionID, sid) {
				return nil
			}
			return map[string]any{
				"id":              t.ID,
				"type":            "kg_triple",
				"chat_session_id": t.ChatSessionID,
				"subject":         t.Subject,
				"predicate":       t.Predicate,
				"object":          t.Object,
				"valid_from":      t.ValidFrom,
				"valid_to":        t.ValidTo,
				"source_turn":     t.SourceTurn,
				"created_at":      formatKSTTime(t.CreatedAt),
			}
		})
	case "episode":
		rows, err := s.Store.ListEpisodeSummaries(ctx, sid, 0, 0, 0)
		return timelineItemFrom(rows, err, func(ep store.EpisodeSummary) map[string]any {
			if ep.ID != id || !timelineMatchesSession(ep.ChatSessionID, sid) {
				return nil
			}
			return map[string]any{
				"id":                        ep.ID,
				"type":                      "episode",
				"chat_session_id":           ep.ChatSessionID,
				"from_turn":                 ep.FromTurn,
				"to_turn":                   ep.ToTurn,
				"summary_text":              ep.SummaryText,
				"key_entities":              ep.KeyEntities,
				"key_events":                ep.KeyEvents,
				"open_loops_json":           ep.OpenLoopsJSON,
				"relationship_changes_json": ep.RelationshipChangesJSON,
				"created_at":                formatKSTTime(ep.CreatedAt),
			}
		})
	default:
		return nil, errTimelineItemType
	}
}
