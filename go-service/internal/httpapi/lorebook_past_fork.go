package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// The earlier lorebooks of a session, for the user to look at, to put back
// into the host, or to delete.
func (s *Server) registerLorebookPastRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /sessions/{chat_session_id}/lorebook-reference/past", s.lorebookPastRoute(
		func(ctx context.Context, history store.LorebookReferenceHistoryStore, sessionID, _ string) (map[string]any, error) {
			items, err := history.ListLorebookReferencePast(ctx, sessionID)
			return map[string]any{"items": items}, err
		}))
	mux.HandleFunc("GET /sessions/{chat_session_id}/lorebook-reference/past/{snapshot_id}", s.lorebookPastRoute(
		func(ctx context.Context, history store.LorebookReferenceHistoryStore, sessionID, snapshotID string) (map[string]any, error) {
			items, err := history.GetLorebookReferencePastEntries(ctx, sessionID, snapshotID)
			return map[string]any{"snapshot_id": snapshotID, "items": items}, err
		}))
	remove := s.lorebookPastRoute(
		func(ctx context.Context, history store.LorebookReferenceHistoryStore, sessionID, snapshotID string) (map[string]any, error) {
			deleted, err := history.DeleteLorebookReferencePast(ctx, sessionID, snapshotID)
			return map[string]any{"deleted": deleted}, err
		})
	mux.HandleFunc("DELETE /sessions/{chat_session_id}/lorebook-reference/past", remove)
	mux.HandleFunc("DELETE /sessions/{chat_session_id}/lorebook-reference/past/{snapshot_id}", remove)
}

func (s *Server) lorebookPastRoute(answer func(ctx context.Context, history store.LorebookReferenceHistoryStore, sessionID, snapshotID string) (map[string]any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		history, ok := s.Store.(store.LorebookReferenceHistoryStore)
		if !ok {
			writeError(w, http.StatusServiceUnavailable, "lorebook_reference_history_unavailable", "MariaDB lorebook history is unavailable")
			return
		}
		sessionID := strings.TrimSpace(r.PathValue("chat_session_id"))
		if sessionID == "" {
			writeError(w, http.StatusBadRequest, CodeMissingParam, "chat_session_id is required")
			return
		}
		body, err := answer(r.Context(), history, sessionID, strings.TrimSpace(r.PathValue("snapshot_id")))
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, "lorebook_reference_past_not_found", "the session has no such earlier lorebook")
		case errors.Is(err, store.ErrLorebookReferenceInUse):
			writeError(w, http.StatusConflict, "lorebook_reference_in_use", err.Error())
		case err != nil:
			writeInternalError(w, err.Error())
		default:
			body["status"] = "ok"
			writeJSON(w, http.StatusOK, body)
		}
	}
}

// lorebookEntryOrigin leaves out what is no place in the host or would not fit
// its column.
func lorebookEntryOrigin(origin string) string {
	origin = strings.TrimSpace(origin)
	if len(origin) > 255 || origin != "character" && origin != "chat" && !strings.HasPrefix(origin, "module:") {
		return ""
	}
	return origin
}
