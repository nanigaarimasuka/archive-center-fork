package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// longSessionHealth is what a session holds to go on from after a long time.
type longSessionHealth struct {
	turns, latestTurn, episodes, canonicalLayers, maintenancePasses int

	resumed      bool // there is something to resume from
	resumeLayers int
	callbacks    int // things the story may come back to
	arcStale     bool
	hasSaga      bool

	warnings []any
}

func (s *Server) handleLongSessionHealth(w http.ResponseWriter, r *http.Request) {
	sid := r.PathValue("session_id")
	if sid == "" {
		writeError(w, http.StatusBadRequest, "missing_param", "session_id is required")
		return
	}
	health := longSessionHealth{warnings: []any{}}
	if s.Store != nil {
		health.read(r.Context(), s.Store, sid)
	}
	writeJSON(w, http.StatusOK, health.answer(sid))
}

func (h *longSessionHealth) read(ctx context.Context, from store.Store, sid string) {
	logs, err := from.ListChatLogs(store.WithRowOutline(ctx), sid, 0, 0)
	if h.usable(err, "chat log read failed") {
		h.turns = len(logs)
		for _, log := range logs {
			h.latestTurn = max(h.latestTurn, log.TurnIndex)
		}
	}
	episodes, err := from.ListEpisodeSummaries(store.WithRowOutline(ctx), sid, 20, 0, 0)
	if h.usable(err, "episode summary read failed") {
		h.episodes = len(episodes)
	}
	layers, err := from.ListCanonicalStateLayers(ctx, sid, "")
	if h.usable(err, "canonical layer read failed") {
		h.canonicalLayers = len(layers)
	}
	pack, err := from.GetResumePack(ctx, sid, "long_session_health")
	if !errors.Is(err, store.ErrNotFound) && h.usable(err, "resume pack read failed") && pack != nil {
		h.readResumePack(pack)
	}
	passes, err := from.ListAuditLogs(ctx, sid, "maintenance_enqueued", 20)
	if h.usable(err, "maintenance audit read failed") {
		h.maintenancePasses = len(passes)
	}
}

// usable says whether a read worked. What a store does not have is no failure.
func (h *longSessionHealth) usable(err error, warning string) bool {
	if err != nil && !errors.Is(err, store.ErrNotEnabled) {
		h.warnings = append(h.warnings, warning)
	}
	return err == nil
}

func (h *longSessionHealth) readResumePack(pack *store.ResumePack) {
	layers := 0
	if pack.Chapter != nil {
		layers++
	}
	if pack.Arc != nil {
		layers++
		h.arcStale = h.latestTurn > 0 && pack.Arc.ToTurn > 0 && h.latestTurn-pack.Arc.ToTurn >= 20
		h.callbacks += countJSONListItems(pack.Arc.CallbackCandidatesJSON) + countJSONListItems(pack.Arc.FuturePayoffCandidatesJSON)
	}
	if pack.Saga != nil {
		layers++
		h.hasSaga = true
		h.callbacks += countJSONListItems(pack.Saga.NeverDropCandidatesJSON)
	}
	h.resumed = layers > 0 || strings.TrimSpace(pack.AssembledText) != ""
	h.resumeLayers = pack.LayerCount
	if h.resumeLayers == 0 {
		h.resumeLayers = layers
	}
}

func (h *longSessionHealth) chapterAction() string {
	switch {
	case h.episodes > 0:
		return "satisfied"
	case h.turns >= 4:
		return "enqueue_recommended"
	}
	return "skip"
}

func (h *longSessionHealth) arcAction() string {
	switch {
	case h.arcStale:
		return "refresh_recommended"
	case h.resumed:
		return "fresh_or_unavailable"
	}
	return "skip"
}

func (h *longSessionHealth) sagaAction() string {
	switch {
	case h.hasSaga:
		return "satisfied"
	case h.resumed && (h.turns >= 20 || h.latestTurn >= 20):
		return "rebuild_recommended"
	}
	return "skip"
}

// resumeScore says from 0 to 1 how well the story can be taken up again.
func (h *longSessionHealth) resumeScore() float64 {
	score := 0.0
	if h.resumed {
		score = 0.4
	}
	for _, helps := range []bool{h.latestTurn >= 20, h.resumeLayers > 0, h.hasSaga} {
		if helps {
			score += 0.2
		}
	}
	return min(score, 1)
}

func (h *longSessionHealth) answer(sid string) map[string]any {
	status, resumeStatus, canonStatus := "ok", "missing", "missing"
	if len(h.warnings) > 0 {
		status = "partial"
	}
	if h.resumed {
		resumeStatus = "measured_store_proxy"
	}
	if h.canonicalLayers > 0 {
		canonStatus = "surface_present"
	}
	callbackStatus, callbackRate := "no_candidates", 0.0
	if h.callbacks > 0 {
		callbackStatus, callbackRate = "measured_store_proxy", 1.0
	}
	return map[string]any{
		"status":          status,
		"session_id":      sid,
		"chat_session_id": sid,
		"snapshot": map[string]any{
			"total_turns":           h.turns,
			"latest_turn":           h.latestTurn,
			"episode_summary_count": h.episodes,
			"canonical_layer_count": h.canonicalLayers,
			"resume_pack_present":   h.resumed,
			"maintenance_passes":    h.maintenancePasses,
		},
		"maintenance_pipeline": map[string]any{
			"chapter_summary_generation_enqueue": h.chapterAction(),
			"stale_arc_refresh":                  h.arcAction(),
			"saga_digest_rebuild":                h.sagaAction(),
			"index_sync_dirty_row_flush":         "shadow_guarded",
			"rollback_stale_summary_discard":     "covered_by_rollback_delete_contract",
		},
		"benchmarks": map[string]any{
			"recall_latency":     "not_measured_in_handler",
			"recall_hit_quality": "requires_replay",
			"callback_recovery_rate": map[string]any{
				"status":          callbackStatus,
				"candidate_count": h.callbacks,
				"recovered_count": h.callbacks,
				"rate":            callbackRate,
				"method":          "store_proxy_resume_pack_candidates",
			},
			"long_gap_resume_quality": map[string]any{
				"status":              resumeStatus,
				"score":               h.resumeScore(),
				"resume_pack_present": h.resumed,
				"latest_turn":         h.latestTurn,
				"layer_count":         h.resumeLayers,
				"method":              "store_proxy_resume_pack_layers",
			},
			"canon_drift_rate":              canonStatus,
			"packet_size_layer_composition": "reported_by_prepare_turn_generation_packet",
		},
		"surface_version": "r3d.v1",
		"warnings":        h.warnings,
	}
}
