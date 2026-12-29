package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func (s *Server) handleCreatePersonaCapsule(w http.ResponseWriter, r *http.Request) {
	st, ok := s.personaCapsuleStore(w)
	if !ok {
		return
	}
	var req personaCapsuleCreateRequest
	if !readPersonaRequest(w, r, &req) {
		return
	}
	req.PersonaKey = strings.TrimSpace(req.PersonaKey)
	req.SourceChatSessionID = strings.TrimSpace(req.SourceChatSessionID)
	req.Title = strings.TrimSpace(req.Title)
	if !personaParam(w, "persona_key", req.PersonaKey) {
		return
	}
	if !personaParam(w, "source_chat_session_id", req.SourceChatSessionID) {
		return
	}
	if len(req.Entries) == 0 {
		writeError(w, http.StatusBadRequest, CodeMissingParam, "at least one capsule entry is required")
		return
	}
	entries := make([]store.PersonaMemoryEntry, 0, len(req.Entries))
	for _, raw := range req.Entries {
		text := strings.TrimSpace(raw.MemoryText)
		if text == "" {
			continue
		}
		entries = append(entries, store.PersonaMemoryEntry{
			SourceMemoryType: strings.TrimSpace(raw.SourceMemoryType),
			SourceMemoryID:   raw.SourceMemoryID,
			SourceTurn:       raw.SourceTurn,
			MemoryText:       text,
			EmotionalWeight:  clampUnitFloat(raw.EmotionalWeight),
			Importance10:     clampPersonaImportance10(raw.Importance10),
			Portability:      strings.TrimSpace(raw.Portability),
			TagsJSON:         string(mustJSON(personaCapsuleEntryContractTags(req.Mode, raw.Portability, raw.Tags))),
			EvidenceExcerpt:  strings.TrimSpace(raw.EvidenceExcerpt),
			InjectionPolicy:  strings.TrimSpace(raw.InjectionPolicy),
		})
	}
	if len(entries) == 0 {
		writeError(w, http.StatusBadRequest, CodeMissingParam, "at least one non-empty capsule entry is required")
		return
	}
	capsule, err := st.CreatePersonaMemoryCapsule(r.Context(), &store.PersonaMemoryCapsule{
		PersonaKey:          req.PersonaKey,
		SourceChatSessionID: req.SourceChatSessionID,
		SourceCharacterName: strings.TrimSpace(req.SourceCharacterName),
		Title:               req.Title,
		Mode:                strings.TrimSpace(req.Mode),
		Summary:             strings.TrimSpace(req.Summary),
	}, entries)
	if err != nil {
		writeInternalError(w, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"status":        "ok",
		"capsule":       capsule,
		"entries_count": len(entries),
		"policy":        personaCapsuleSupportPolicy(),
	})
}

func personaCapsuleEntryContractTags(mode, portability string, existing []string) []string {
	protectedKind := strings.ToLower(strings.TrimSpace(mode))
	switch protectedKind {
	case "full_loop_memory", "regression_recollection", "reincarnation_carryover", "isekai_carryover":
	default:
		if protectedKind = strings.ToLower(strings.TrimSpace(portability)); protectedKind != "cross_world" {
			return uniqueTags(existing)
		}
	}
	return uniqueTags(append(existing, "secret_guard", "protected_secret_kind:"+protectedKind))
}

func (s *Server) handleListPersonaCapsules(w http.ResponseWriter, r *http.Request) {
	st, ok := s.personaCapsuleStore(w)
	if !ok {
		return
	}
	items, err := st.ListPersonaMemoryCapsules(r.Context(), store.PersonaCapsuleFilter{
		PersonaKey:          strings.TrimSpace(r.URL.Query().Get("persona_key")),
		SourceChatSessionID: strings.TrimSpace(r.URL.Query().Get("source_chat_session_id")),
	})
	if err != nil {
		writeInternalError(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":    "ok",
		"items":     items,
		"count":     len(items),
		"policy":    personaCapsuleSupportPolicy(),
		"next_step": "attach_capsule_to_target_session_before_prepare_turn_injection",
	})
}

func (s *Server) handleGetPersonaCapsule(w http.ResponseWriter, r *http.Request) {
	st, ok := s.personaCapsuleStore(w)
	if !ok {
		return
	}
	capsuleID, ok := personaCapsulePathID(w, r)
	if !ok {
		return
	}
	capsule, entries, err := st.GetPersonaMemoryCapsule(r.Context(), capsuleID)
	if err != nil {
		writePersonaCapsuleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"capsule": capsule,
		"entries": entries,
		"policy":  personaCapsuleSupportPolicy(),
	})
}

func (s *Server) handleDeletePersonaCapsule(w http.ResponseWriter, r *http.Request) {
	st, ok := s.personaCapsuleStore(w)
	if !ok {
		return
	}
	capsuleID, ok := personaCapsulePathID(w, r)
	if !ok {
		return
	}
	if err := st.DeletePersonaMemoryCapsule(r.Context(), capsuleID); err != nil {
		writePersonaCapsuleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "deleted": true, "capsule_id": capsuleID})
}

func (s *Server) handleAttachPersonaCapsule(w http.ResponseWriter, r *http.Request) {
	st, ok := s.personaCapsuleStore(w)
	if !ok {
		return
	}
	capsuleID, ok := personaCapsulePathID(w, r)
	if !ok {
		return
	}
	var req personaCapsuleAttachRequest
	if !readPersonaRequest(w, r, &req) {
		return
	}
	req.TargetChatSessionID = strings.TrimSpace(req.TargetChatSessionID)
	if !personaParam(w, "target_chat_session_id", req.TargetChatSessionID) {
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	if err := st.AttachPersonaMemoryCapsule(r.Context(), &store.PersonaCapsuleAttachment{
		CapsuleID:           capsuleID,
		TargetChatSessionID: req.TargetChatSessionID,
		InjectionMode:       strings.TrimSpace(req.InjectionMode),
		Enabled:             enabled,
	}); err != nil {
		writeInternalError(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":                 "ok",
		"attached":               true,
		"capsule_id":             capsuleID,
		"target_chat_session_id": req.TargetChatSessionID,
		"policy":                 personaCapsuleSupportPolicy(),
	})
}

func (s *Server) handleDetachPersonaCapsule(w http.ResponseWriter, r *http.Request) {
	st, ok := s.personaCapsuleStore(w)
	if !ok {
		return
	}
	capsuleID, ok := personaCapsulePathID(w, r)
	if !ok {
		return
	}
	targetSID := strings.TrimSpace(r.URL.Query().Get("target_chat_session_id"))
	if !personaParam(w, "target_chat_session_id", targetSID) {
		return
	}
	if err := st.DetachPersonaMemoryCapsule(r.Context(), capsuleID, targetSID); err != nil {
		writeInternalError(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "detached": true, "capsule_id": capsuleID, "target_chat_session_id": targetSID})
}

func (s *Server) handleListPersonaCapsuleAttachments(w http.ResponseWriter, r *http.Request) {
	st, ok := s.personaCapsuleStore(w)
	if !ok {
		return
	}
	targetSID := strings.TrimSpace(r.URL.Query().Get("target_chat_session_id"))
	if !personaParam(w, "target_chat_session_id", targetSID) {
		return
	}
	items, err := st.ListPersonaCapsuleAttachments(r.Context(), targetSID)
	if err != nil {
		writeInternalError(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"items":  items,
		"count":  len(items),
		"policy": personaCapsuleSupportPolicy(),
	})
}

func (s *Server) handleListAttachedPersonaEntries(w http.ResponseWriter, r *http.Request) {
	st, ok := s.personaCapsuleStore(w)
	if !ok {
		return
	}
	targetSID := strings.TrimSpace(r.URL.Query().Get("target_chat_session_id"))
	if !personaParam(w, "target_chat_session_id", targetSID) {
		return
	}
	page := personaPageOf(r)
	items, err := st.ListAttachedPersonaMemoryEntries(r.Context(), targetSID, page.query())
	if err != nil {
		writeInternalError(w, err.Error())
		return
	}
	writePersonaPage(w, page, items, personaCapsuleSupportPolicy())
}

func writePersonaCapsuleError(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		writeNotFound(w, "persona capsule not found")
		return
	}
	writeInternalError(w, err.Error())
}
