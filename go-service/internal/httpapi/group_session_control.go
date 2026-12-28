package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

func (s *Server) handleActiveScopeGet(w http.ResponseWriter, r *http.Request) {
	sid := r.PathValue("chat_session_id")
	if strings.TrimSpace(sid) == "" {
		writeError(w, http.StatusBadRequest, "missing_param", "chat_session_id is required")
		return
	}
	ctx := r.Context()
	item, source, err := s.resolveActiveScope(ctx, sid)
	if err != nil {
		writeInternalError(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, activeScopeResponse(sid, item, source))
}

func firstPositiveInt(values ...int) int {
	for _, value := range values {
		if value > 0 {
			return value
		}
	}
	return 0
}

func (s *Server) handleSessionsGet404(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusNotFound, map[string]any{"detail": "Not Found"})
}

func (s *Server) handleSessionDelete(w http.ResponseWriter, r *http.Request) {
	sid := strings.TrimSpace(r.PathValue("chat_session_id"))
	if sid == "" {
		writeBadRequest(w, "chat_session_id is required")
		return
	}
	if requestSource := strings.TrimSpace(r.URL.Query().Get("req_source")); requestSource != "timeline_manual_delete" {
		writeJSON(w, http.StatusConflict, map[string]any{
			"status":          "error",
			"code":            "session_delete_requires_manual_action",
			"detail":          "session deletion is only allowed from the explicit Archive Center delete action",
			"chat_session_id": sid,
			"deleted":         false,
		})
		return
	}

	rollbackStore, hasRollback := s.Store.(store.RollbackStore)
	if !hasRollback || !s.usesShadowWriteStore() {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":           "ok",
			"source":           "shadow",
			"chat_session_id":  sid,
			"deleted":          false,
			"mutation_enabled": false,
			"note":             "session delete is a shadow plan; no mutations performed",
		})
		return
	}

	ctx := r.Context()
	deleteFenceObservedAtMS := time.Now().UTC().UnixMilli()
	s.invalidateCompleteTurnSourceAcceptances(
		ctx, sid, 1, "session_delete", deleteFenceObservedAtMS,
	)
	if err := rollbackStore.DeleteSession(ctx, sid); err != nil {
		writeInternalError(w, err.Error())
		return
	}
	s.invalidateCompleteTurnSourceAcceptances(
		ctx, sid, 1, "session_delete", time.Now().UTC().UnixMilli(),
	)

	vectorCleanup := map[string]any{
		"attempted": false,
		"ok":        true,
		"error":     nil,
	}
	lifecycleOutbox := false
	if _, ok := s.Store.(store.SourceRevisionStore); ok {
		lifecycleOutbox = true
		if availability, hasAvailability := s.Store.(store.MemoryDerivationLifecycleAvailability); hasAvailability &&
			!availability.MemoryDerivationLifecycleEnabled() {
			lifecycleOutbox = false
		}
	}
	if lifecycleOutbox {
		s.wakeMemoryWorkers()
		vectorCleanup = map[string]any{
			"attempted":           false,
			"ok":                  true,
			"mode":                "durable_outbox",
			"canonical_committed": true,
			"vector_cleanup":      "queued",
			"queued":              true,
			"drain_attempted":     false,
			"processed":           0,
			"error":               nil,
			"canonical_note":      "MariaDB session deletion is committed; vector cleanup is queued for the bounded worker",
		}
	} else if s.Vector != nil {
		vectorCleanup["attempted"] = true
		if err := s.Vector.DeleteSession(ctx, sid); err != nil {
			if errors.Is(err, vector.ErrNotEnabled) {
				vectorCleanup["ok"] = true
				vectorCleanup["error"] = "vector_not_enabled"
				vectorCleanup["warning"] = "vector store is not enabled"
			} else {
				vectorCleanup["ok"] = false
				vectorCleanup["error"] = err.Error()
			}
		}
	}

	status := "ok"
	if vectorCleanup["ok"] == false {
		status = "partial_error"
	}
	s.saveAuditLogBestEffort(ctx, &store.AuditLog{
		ChatSessionID: sid,
		EventType:     "session_delete",
		TargetType:    "session",
		TargetID:      0,
		Summary:       "Session deleted",
		DetailsJSON:   mustCompactJSON(map[string]any{"vector_cleanup": vectorCleanup, "status": status}),
		Source:        s.storeWriteSource(),
		CreatedAt:     time.Now().UTC(),
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"status":           status,
		"source":           s.storeWriteSource(),
		"chat_session_id":  sid,
		"deleted":          true,
		"mutation_enabled": true,
		"vector_cleanup":   vectorCleanup,
		"note":             "session deleted",
	})
}

func (s *Server) handleSessionGet404(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusNotFound, map[string]any{"detail": "Not Found"})
}

// Session write guards (R2)

func (s *Server) handleActiveScopePatch(w http.ResponseWriter, r *http.Request) {
	sid := r.PathValue("chat_session_id")
	if strings.TrimSpace(sid) == "" {
		writeError(w, http.StatusBadRequest, "missing_param", "chat_session_id is required")
		return
	}
	activeStore, ok := s.Store.(store.ActiveScopeStore)
	if !ok {
		writeShadowGuard(w, "PATCH /session/{chat_session_id}/active-scope")
		return
	}
	payload, err := decodeNarrativeJSONMap(r)
	if err != nil {
		writeBadRequest(w, "invalid JSON body")
		return
	}
	activeScope := strings.TrimSpace(extractionStringFromAny(payload["active_scope"]))
	if activeScope == "" {
		activeScope = "root"
	}
	if !isValidWorldRuleScope(activeScope) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"status": "error",
			"detail": "active_scope must be one of [root region location faction system session]",
		})
		return
	}
	scopeName := strings.TrimSpace(extractionStringFromAny(payload["scope_name"]))
	item := &store.SessionActiveScope{
		ChatSessionID: sid,
		ActiveScope:   activeScope,
		ScopeName:     scopeName,
		UpdatedAt:     time.Now().UTC(),
	}
	if err := activeStore.UpsertActiveScope(r.Context(), item); err != nil {
		if errors.Is(err, store.ErrNotEnabled) {
			writeShadowGuard(w, "PATCH /session/{chat_session_id}/active-scope")
			return
		}
		writeInternalError(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, activeScopeResponse(sid, item, "store"))
}
