package httpapi

import (
	"net/http"
	"regexp"
)

var htmlImgTagPattern = regexp.MustCompile(`<img=[^>]*>`)

// registerNarrativeRoutes mounts session, narrative, character, world-rule,
// metric, feedback, and import endpoints.
func (s *Server) registerNarrativeRoutes(mux *http.ServeMux) {
	// Session read: R1
	mux.HandleFunc("GET /sessions", s.handleSessionsList)
	mux.HandleFunc("GET /sessions/{chat_session_id}/export", s.handleSessionExport)
	mux.HandleFunc("GET /sessions/compare", s.handleSessionsCompare)
	mux.HandleFunc("GET /sessions/{sid}", s.handleSessionsGet404)
	mux.HandleFunc("DELETE /sessions/{chat_session_id}", s.handleSessionDelete)
	mux.HandleFunc("GET /session-state/{chat_session_id}", s.handleSessionState)
	mux.HandleFunc("GET /pending-threads/{chat_session_id}", s.handlePendingThreads)
	mux.HandleFunc("GET /session/{chat_session_id}/active-scope", s.handleActiveScopeGet)
	mux.HandleFunc("GET /session/{sid}", s.handleSessionGet404)

	// Session write: R2
	mux.HandleFunc("PATCH /session/{chat_session_id}/active-scope", s.handleActiveScopePatch)

	// Storyline: R1 read, R2 write
	mux.HandleFunc("GET /storylines/{chat_session_id}", s.handleStorylinesGet)
	mux.HandleFunc("PATCH /storylines/{storyline_id}", s.handleStorylinePatch)
	mux.HandleFunc("PATCH /storylines/{storyline_id}/trust", s.handleStorylineTrust)
	mux.HandleFunc("DELETE /storylines/{storyline_id}", s.handleStorylineDelete)

	// Character: R1 read, R2 write
	mux.HandleFunc("GET /characters/{chat_session_id}", s.handleCharactersGet)
	mux.HandleFunc("POST /characters/{chat_session_id}/identity-merge/preview", s.handleCharacterIdentityMergePreview)
	mux.HandleFunc("POST /characters/{chat_session_id}/identity-merge", s.handleCharacterIdentityMerge)
	mux.HandleFunc("POST /characters/{chat_session_id}/identity-merge/unmerge", s.handleCharacterIdentityUnmerge)
	mux.HandleFunc("GET /items/{chat_session_id}", s.handleItemsGet)
	mux.HandleFunc("POST /items/{chat_session_id}/identity-merge/preview", s.handleItemIdentityMergePreview)
	mux.HandleFunc("POST /items/{chat_session_id}/identity-merge", s.handleItemIdentityMerge)
	mux.HandleFunc("POST /items/{chat_session_id}/identity-merge/unmerge", s.handleItemIdentityUnmerge)
	mux.HandleFunc("GET /characters/{chat_session_id}/{character_name}", s.handleCharacterDetail)
	mux.HandleFunc("GET /characters/{chat_session_id}/{character_name}/events", s.handleCharacterEvents)
	mux.HandleFunc("PATCH /characters/{chat_session_id}/{character_name}", s.handleCharacterPatch)
	mux.HandleFunc("PATCH /characters/{chat_session_id}/{character_name}/speech", s.handleCharacterSpeech)
	mux.HandleFunc("DELETE /characters/{chat_session_id}/{character_name}", s.handleCharacterDelete)

	// World rules: R1 read, R2 write
	mux.HandleFunc("GET /world-rules/{chat_session_id}", s.handleWorldRulesGet)
	mux.HandleFunc("GET /world-rules/{chat_session_id}/inherited", s.handleWorldRulesInherited)
	mux.HandleFunc("PATCH /world-rules/{rule_id}", s.handleWorldRulePatch)
	mux.HandleFunc("PATCH /world-rules/{rule_id}/trust", s.handleWorldRuleTrust)
	mux.HandleFunc("DELETE /world-rules/{rule_id}", s.handleWorldRuleDelete)

	// Episodes: R1 read/search, R2 generate/write
	mux.HandleFunc("GET /episodes/{chat_session_id}", s.handleEpisodesGet)
	mux.HandleFunc("PATCH /episodes/{episode_id}", s.handleEpisodePatch)
	mux.HandleFunc("DELETE /episodes/{episode_id}", s.handleEpisodeDelete)
	mux.HandleFunc("POST /episodes/regenerate", s.handleEpisodeRegenerate)
	mux.HandleFunc("POST /episodes/merge", s.handleEpisodeMerge)

	// Pending threads: R1 read, R2 write
	mux.HandleFunc("PATCH /pending-threads/{hook_id}", s.handlePendingThreadPatch)
	mux.HandleFunc("PATCH /pending-threads/{hook_id}/trust", s.handlePendingThreadTrust)
	mux.HandleFunc("DELETE /pending-threads/{hook_id}", s.handlePendingThreadDelete)

	// Metrics: R1 read

	// Audit / feedback / import
	mux.HandleFunc("GET /audit", s.handleAuditGet)
	mux.HandleFunc("POST /feedback", s.handleFeedbackPost)
	mux.HandleFunc("GET /feedback/latest", s.handleFeedbackLatest)
	mux.HandleFunc("POST /import/hypamemory", s.handleImportHypamemory)
}
