package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// Episodes: R1 read/search, R2 generate/write

type episodeSummaryIDDeleter interface {
	DeleteEpisodeSummary(ctx context.Context, episodeID int64) error
}

type episodeSummaryRangeDeleter interface {
	DeleteEpisodeSummariesInRange(ctx context.Context, chatSessionID string, fromTurn, toTurn int) (int64, error)
}

func (s *Server) handleEpisodesGet(w http.ResponseWriter, r *http.Request) {
	sid := r.PathValue("chat_session_id")
	if sid == "" {
		writeError(w, http.StatusBadRequest, "missing_param", "chat_session_id is required")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	fromTurn, _ := strconv.Atoi(r.URL.Query().Get("from_turn"))
	toTurn, _ := strconv.Atoi(r.URL.Query().Get("to_turn"))
	items, err := s.Store.ListEpisodeSummaries(r.Context(), sid, limit, fromTurn, toTurn)
	if err != nil {
		if errors.Is(err, store.ErrNotEnabled) {
			items = []store.EpisodeSummary{}
		} else {
			writeInternalError(w, err.Error())
			return
		}
	}
	if items == nil {
		items = []store.EpisodeSummary{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":          "ok",
		"chat_session_id": sid,
		"episodes":        items,
		"count":           len(items),
	})
}

func (s *Server) generateEpisodeSummaryResponse(ctx context.Context, req narrativeSearchRequest, episodeStore store.EpisodeSummaryStore, successCode string) (map[string]any, int) {
	interval := normalizedEpisodeInterval(req.Interval)
	fromTurn, toTurn := req.normalizedTurnRange()
	if fromTurn <= 0 || toTurn <= 0 {
		fromTurn, toTurn = episodeRangeFromTurn(req.TurnIndex, interval)
	}
	if fromTurn <= 0 || toTurn <= 0 || fromTurn > toTurn {
		return map[string]any{
			"status":           "skipped",
			"code":             "episode_range_not_ready",
			"chat_session_id":  req.ChatSessionID,
			"turn_index":       req.TurnIndex,
			"interval":         interval,
			"blocking_reasons": []string{"episode_range_not_ready"},
			"llm_attempted":    false,
			"saved":            false,
		}, http.StatusOK
	}

	if !req.Force && s.Store != nil {
		if existing, err := s.Store.ListEpisodeSummaries(ctx, req.ChatSessionID, 0, fromTurn, toTurn); err == nil {
			for _, item := range existing {
				if item.FromTurn == fromTurn && item.ToTurn == toTurn {
					return map[string]any{
						"status":          "skipped",
						"code":            "episode_already_exists",
						"chat_session_id": req.ChatSessionID,
						"from_turn":       fromTurn,
						"to_turn":         toTurn,
						"interval":        interval,
						"episode":         item,
						"llm_attempted":   false,
						"saved":           false,
					}, http.StatusOK
				}
			}
		}
	}

	ev := s.collectNarrativeEvidence(ctx, req.ChatSessionID, narrativeChatLogs, narrativeMemories, narrativeDirectEvidence)
	chatLogs := filterChatLogsForTurnRange(ev.ChatLogs, fromTurn, toTurn, req.normalizedLimit(24))
	if len(chatLogs) == 0 {
		return map[string]any{
			"status":           "skipped",
			"code":             "no_chat_logs",
			"chat_session_id":  req.ChatSessionID,
			"from_turn":        fromTurn,
			"to_turn":          toTurn,
			"interval":         interval,
			"blocking_reasons": []string{"no_chat_logs"},
			"llm_attempted":    false,
			"saved":            false,
		}, http.StatusOK
	}

	if missing := episodeMissingMemoryTurns(req.ChatSessionID, fromTurn, toTurn, ev.ChatLogs, ev.Memories); len(missing) > 0 {
		return map[string]any{
			"status":               "skipped",
			"code":                 "blocked_missing_memory",
			"chat_session_id":      req.ChatSessionID,
			"from_turn":            fromTurn,
			"to_turn":              toTurn,
			"interval":             interval,
			"blocking_reasons":     []string{"blocked_missing_memory"},
			"missing_memory_turns": missing,
			"llm_attempted":        false,
			"saved":                false,
		}, http.StatusOK
	}

	replaced := int64(0)
	if req.Force {
		deleter, ok := s.Store.(episodeSummaryRangeDeleter)
		if !ok {
			return map[string]any{
				"status":          "error",
				"code":            "episode_range_delete_not_available",
				"chat_session_id": req.ChatSessionID,
				"from_turn":       fromTurn,
				"to_turn":         toTurn,
				"saved":           false,
			}, http.StatusServiceUnavailable
		}
		n, err := deleter.DeleteEpisodeSummariesInRange(ctx, req.ChatSessionID, fromTurn, toTurn)
		if err != nil {
			return map[string]any{
				"status":          "error",
				"code":            "episode_range_delete_failed",
				"chat_session_id": req.ChatSessionID,
				"from_turn":       fromTurn,
				"to_turn":         toTurn,
				"detail":          err.Error(),
				"saved":           false,
			}, http.StatusInternalServerError
		}
		replaced = n
	}

	episode, generationTrace := buildEpisodeSummaryForRangeWithArtifacts(req.ChatSessionID, fromTurn, toTurn, chatLogs,
		filterMemoriesForTurnRange(ev.Memories, req.ChatSessionID, fromTurn, toTurn),
		filterEvidenceForTurnRange(ev.Evidence, req.ChatSessionID, fromTurn, toTurn))
	if err := episodeStore.SaveEpisodeSummary(ctx, &episode); err != nil {
		return map[string]any{
			"status":          "error",
			"code":            "episode_summary_save_failed",
			"chat_session_id": req.ChatSessionID,
			"from_turn":       fromTurn,
			"to_turn":         toTurn,
			"detail":          err.Error(),
			"saved":           false,
		}, http.StatusInternalServerError
	}
	if successCode == "" {
		successCode = "episode_generated"
	}
	return map[string]any{
		"status":           "ok",
		"code":             successCode,
		"chat_session_id":  req.ChatSessionID,
		"from_turn":        fromTurn,
		"to_turn":          toTurn,
		"interval":         interval,
		"episode":          episode,
		"generation_trace": generationTrace,
		"llm_attempted":    false,
		"replaced":         replaced,
		"saved":            true,
	}, http.StatusOK
}

func (s *Server) handleEpisodePatch(w http.ResponseWriter, r *http.Request) {
	writeShadowGuard(w, "PATCH /episodes/{episode_id}")
}

func (s *Server) handleEpisodeDelete(w http.ResponseWriter, r *http.Request) {
	episodeID, ok := parseNarrativeInt64Path(w, r, "episode_id")
	if !ok {
		return
	}
	if !s.usesShadowWriteStore() {
		writeShadowGuard(w, "DELETE /episodes/{episode_id}")
		return
	}
	deleter, ok := s.Store.(episodeSummaryIDDeleter)
	if !ok {
		writeShadowGuard(w, "DELETE /episodes/{episode_id}")
		return
	}
	if err := deleter.DeleteEpisodeSummary(r.Context(), episodeID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeNotFound(w, fmt.Sprintf("episode %d not found", episodeID))
			return
		}
		if errors.Is(err, store.ErrNotEnabled) {
			writeShadowGuard(w, "DELETE /episodes/{episode_id}")
			return
		}
		writeInternalError(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":     "ok",
		"episode_id": episodeID,
		"deleted":    true,
	})
}

func (s *Server) handleEpisodeRegenerate(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeNarrativeSearchRequest(w, r)
	if !ok {
		return
	}
	if req.ChatSessionID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"status": "error", "detail": "chat_session_id is required"})
		return
	}
	if !s.usesShadowWriteStore() {
		writeShadowGuard(w, "POST /episodes/regenerate")
		return
	}
	episodeStore, ok := s.Store.(store.EpisodeSummaryStore)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status": "error",
			"code":   "episode_store_not_available",
			"detail": "episode summary store is not available",
		})
		return
	}
	req.Force = true
	resp, statusCode := s.generateEpisodeSummaryResponse(r.Context(), req, episodeStore, "episode_regenerated")
	if resp["saved"] == true {
		// The chapter over this episode still describes the old one.
		resp["hierarchy_cascade"] = s.cascadeAfterEpisodeRebuild(r.Context(), req.ChatSessionID, intFromAny(resp["from_turn"], 0))
	}
	writeJSON(w, statusCode, resp)
}

func (s *Server) handleEpisodeMerge(w http.ResponseWriter, r *http.Request) {
	writeShadowGuard(w, "POST /episodes/merge")
}
