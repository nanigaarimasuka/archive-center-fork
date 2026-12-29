package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// registerPersonaRoutes mounts portable persona-memory capsule endpoints.
func (s *Server) registerPersonaRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /subjective-entity-memories", s.handleCreateProtagonistEntityMemory)
	mux.HandleFunc("GET /subjective-entity-memories", s.handleListProtagonistEntityMemories)
	mux.HandleFunc("PATCH /subjective-entity-memories/{memory_id}", s.handlePatchProtagonistEntityMemory)
	mux.HandleFunc("DELETE /subjective-entity-memories/{memory_id}", s.handleDeleteProtagonistEntityMemory)
	mux.HandleFunc("GET /subjective-entity-memories/entities", s.handleListSubjectiveEntityMemoryEntities)
	mux.HandleFunc("POST /subjective-entity-memories/capsule", s.handleCreateSubjectiveEntityMemoryCapsule)
	mux.HandleFunc("POST /subjective-entity-memories/alias-repair", s.handleRepairSubjectiveEntityMemoryAliases)
	mux.HandleFunc("POST /subjective-entity-memories/force-merge", s.handleForceMergeSubjectiveEntityMemories)
	mux.HandleFunc("POST /persona-capsules", s.handleCreatePersonaCapsule)
	mux.HandleFunc("GET /persona-capsules", s.handleListPersonaCapsules)
	mux.HandleFunc("GET /persona-capsules/attachments", s.handleListPersonaCapsuleAttachments)
	mux.HandleFunc("GET /persona-capsules/attached-entries", s.handleListAttachedPersonaEntries)
	mux.HandleFunc("GET /persona-capsules/{capsule_id}", s.handleGetPersonaCapsule)
	mux.HandleFunc("DELETE /persona-capsules/{capsule_id}", s.handleDeletePersonaCapsule)
	mux.HandleFunc("POST /persona-capsules/{capsule_id}/attach", s.handleAttachPersonaCapsule)
	mux.HandleFunc("DELETE /persona-capsules/{capsule_id}/attach", s.handleDetachPersonaCapsule)
}

type personaCapsuleCreateRequest struct {
	PersonaKey          string                     `json:"persona_key"`
	SourceChatSessionID string                     `json:"source_chat_session_id"`
	SourceCharacterName string                     `json:"source_character_name"`
	Title               string                     `json:"title"`
	Mode                string                     `json:"mode"`
	Summary             string                     `json:"summary"`
	Entries             []personaCapsuleEntryInput `json:"entries"`
}

type personaCapsuleEntryInput struct {
	SourceMemoryType string   `json:"source_memory_type"`
	SourceMemoryID   int64    `json:"source_memory_id"`
	SourceTurn       int      `json:"source_turn_index"`
	MemoryText       string   `json:"memory_text"`
	EmotionalWeight  float64  `json:"emotional_weight"`
	Importance10     float64  `json:"importance_10"`
	Portability      string   `json:"portability"`
	Tags             []string `json:"tags"`
	EvidenceExcerpt  string   `json:"evidence_excerpt"`
	InjectionPolicy  string   `json:"injection_policy"`
}

type subjectiveEntityMemoryCapsuleRequest struct {
	OwnerEntityKey      string  `json:"owner_entity_key"`
	OwnerEntityName     string  `json:"owner_entity_name"`
	OwnerEntityRole     string  `json:"owner_entity_role"`
	OwnerVisibility     string  `json:"owner_visibility"`
	SourceChatSessionID string  `json:"source_chat_session_id"`
	SourceCharacterName string  `json:"source_character_name"`
	Title               string  `json:"title"`
	Mode                string  `json:"mode"`
	Summary             string  `json:"summary"`
	TargetRevealPolicy  string  `json:"target_reveal_policy"`
	MemoryIDs           []int64 `json:"memory_ids"`
}

type personaCapsuleAttachRequest struct {
	TargetChatSessionID string `json:"target_chat_session_id"`
	InjectionMode       string `json:"injection_mode"`
	Enabled             *bool  `json:"enabled"`
}

type protagonistEntityMemoryRequest struct {
	PersonaEntityKey    string   `json:"persona_entity_key"`
	PersonaEntityName   string   `json:"persona_entity_name"`
	OwnerEntityKey      string   `json:"owner_entity_key"`
	OwnerEntityName     string   `json:"owner_entity_name"`
	OwnerEntityRole     string   `json:"owner_entity_role"`
	OwnerVisibility     string   `json:"owner_visibility"`
	SourceChatSessionID string   `json:"source_chat_session_id"`
	SourceCharacterName string   `json:"source_character_name"`
	SourceTurn          int      `json:"source_turn_index"`
	MemoryText          string   `json:"memory_text"`
	EvidenceExcerpt     string   `json:"evidence_excerpt"`
	SecretGuard         bool     `json:"secret_guard"`
	Portability         string   `json:"portability"`
	TargetRevealPolicy  string   `json:"target_reveal_policy"`
	Tags                []string `json:"tags"`
	Importance10        float64  `json:"importance_10"`
	EmotionalWeight     float64  `json:"emotional_weight"`
}

type subjectiveEntityAliasRepairRequest struct {
	SourceChatSessionID string `json:"source_chat_session_id"`
	Apply               bool   `json:"apply"`
	Limit               int    `json:"limit"`
}

type subjectiveEntityForceMergeRequest struct {
	SourceChatSessionID string   `json:"source_chat_session_id"`
	TargetOwnerKey      string   `json:"target_owner_key"`
	TargetOwnerName     string   `json:"target_owner_name"`
	TargetOwnerRole     string   `json:"target_owner_role"`
	TargetVisibility    string   `json:"target_visibility"`
	SourceOwnerKeys     []string `json:"source_owner_keys"`
	MemoryIDs           []int64  `json:"memory_ids"`
	Limit               int      `json:"limit"`
}

// protagonistEntityMemoryUpdateRequest replaces a memory as a whole. Its
// session and turn stay as they are.
type protagonistEntityMemoryUpdateRequest struct {
	protagonistEntityMemoryRequest
	TagsJSON string `json:"tags_json"`
}

// personaCapsuleStore gives the store for capsules. If ok is false it has
// answered that there is none; so do the two below.
func (s *Server) personaCapsuleStore(w http.ResponseWriter) (st store.PersonaCapsuleStore, ok bool) {
	if st, ok = s.Store.(store.PersonaCapsuleStore); !ok {
		writeError(w, http.StatusNotImplemented, "persona_capsule_store_not_enabled", "persona capsule store is not enabled")
	}
	return st, ok
}

func (s *Server) protagonistEntityMemoryStore(w http.ResponseWriter) (st store.ProtagonistEntityMemoryStore, ok bool) {
	if st, ok = s.Store.(store.ProtagonistEntityMemoryStore); !ok {
		writeError(w, http.StatusNotImplemented, "protagonist_entity_memory_store_not_enabled", "protagonist entity memory store is not enabled")
	}
	return st, ok
}

// managedEntityMemory gives the store that can change single memories and the
// one that the path names.
func (s *Server) managedEntityMemory(w http.ResponseWriter, r *http.Request) (st store.ProtagonistEntityMemoryManagementStore, id int64, ok bool) {
	if st, ok = s.Store.(store.ProtagonistEntityMemoryManagementStore); !ok {
		writeError(w, http.StatusNotImplemented, "protagonist_entity_memory_management_store_not_enabled", "subjective entity memory management store is not enabled")
		return nil, 0, false
	}
	id, ok = subjectiveEntityMemoryPathID(w, r)
	return st, id, ok
}

func readPersonaRequest(w http.ResponseWriter, r *http.Request, req any) bool {
	if err := json.NewDecoder(r.Body).Decode(req); err != nil {
		writeBadRequest(w, err.Error())
		return false
	}
	return true
}

// personaParam tells whether a needed value was given, and answers if not.
func personaParam(w http.ResponseWriter, name, value string) bool {
	if value == "" {
		writeError(w, http.StatusBadRequest, CodeMissingParam, name+" is required")
	}
	return value != ""
}

// setOwner cleans the owner of a memory: what is missing of the key and the
// name under one label is taken from the other, a missing name from the key.
func (req *protagonistEntityMemoryRequest) setOwner(w http.ResponseWriter) bool {
	req.OwnerEntityKey = extractionFirstNonEmpty(req.OwnerEntityKey, req.PersonaEntityKey)
	req.PersonaEntityKey = extractionFirstNonEmpty(req.PersonaEntityKey, req.OwnerEntityKey)
	req.OwnerEntityName = extractionFirstNonEmpty(req.OwnerEntityName, req.PersonaEntityName, req.PersonaEntityKey)
	req.PersonaEntityName = extractionFirstNonEmpty(req.PersonaEntityName, req.OwnerEntityName)
	req.OwnerEntityRole = normalizeSubjectiveEntityRole(req.OwnerEntityRole)
	req.OwnerVisibility = normalizeSubjectiveEntityVisibility(req.OwnerVisibility)
	req.SourceChatSessionID = strings.TrimSpace(req.SourceChatSessionID)
	req.MemoryText = strings.TrimSpace(req.MemoryText)
	req.Portability = extractionFirstNonEmpty(req.Portability, "portable_persona_recollection")
	return personaParam(w, "owner_entity_key", req.OwnerEntityKey)
}

func (s *Server) handleCreateProtagonistEntityMemory(w http.ResponseWriter, r *http.Request) {
	st, ok := s.protagonistEntityMemoryStore(w)
	if !ok {
		return
	}
	var req protagonistEntityMemoryRequest
	if !readPersonaRequest(w, r, &req) || !req.setOwner(w) ||
		!personaParam(w, "source_chat_session_id", req.SourceChatSessionID) || !personaParam(w, "memory_text", req.MemoryText) {
		return
	}
	canonicalOwner := s.canonicalSubjectiveEntityOwner(r.Context(), req.SourceChatSessionID, req.OwnerEntityKey, req.OwnerEntityName)
	req.OwnerEntityKey, req.PersonaEntityKey = canonicalOwner.Key, canonicalOwner.Key
	req.OwnerEntityName, req.PersonaEntityName = canonicalOwner.Name, canonicalOwner.Name
	req.Tags = append(req.Tags, canonicalOwner.AliasTags...)
	if canonicalOwner.Changed {
		req.Tags = append(req.Tags, "entity_alias_canonicalized")
	}
	item, err := st.CreateProtagonistEntityMemory(r.Context(), &store.ProtagonistEntityMemory{
		PersonaEntityKey:    req.PersonaEntityKey,
		PersonaEntityName:   req.PersonaEntityName,
		OwnerEntityKey:      req.OwnerEntityKey,
		OwnerEntityName:     req.OwnerEntityName,
		OwnerEntityRole:     req.OwnerEntityRole,
		OwnerVisibility:     req.OwnerVisibility,
		SourceChatSessionID: req.SourceChatSessionID,
		SourceCharacterName: strings.TrimSpace(req.SourceCharacterName),
		SourceTurn:          req.SourceTurn,
		MemoryText:          req.MemoryText,
		EvidenceExcerpt:     strings.TrimSpace(req.EvidenceExcerpt),
		SecretGuard:         req.SecretGuard,
		Portability:         req.Portability,
		TargetRevealPolicy:  normalizeTargetRevealPolicy(req.TargetRevealPolicy),
		TagsJSON:            string(mustJSON(req.Tags)),
		Importance10:        clampPersonaImportance10(req.Importance10),
		EmotionalWeight:     clampUnitFloat(req.EmotionalWeight),
	})
	if err != nil {
		writeInternalError(w, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"status": "ok",
		"item":   item,
		"policy": protagonistEntityMemoryPolicy(),
	})
}

// personaPage is how many rows a list was asked for; 0 is all of them.
type personaPage int

func personaPageOf(r *http.Request) personaPage {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	return personaPage(max(limit, 0))
}

// query is the limit to read with: one more row tells whether there are more.
func (page personaPage) query() int {
	if page == 0 || page == math.MaxInt {
		return int(page)
	}
	return int(page) + 1
}

// writePersonaPage answers with the rows up to the limit.
func writePersonaPage[T any](w http.ResponseWriter, page personaPage, items []T, policy map[string]any) {
	hasMore, mode := false, "all_matching_rows"
	if page > 0 {
		hasMore, mode = len(items) > int(page), "explicit_limit"
		items = items[:min(len(items), int(page))]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":          "ok",
		"items":           items,
		"count":           len(items),
		"has_more":        hasMore,
		"complete_result": !hasMore,
		"selection_mode":  mode,
		"policy":          policy,
	})
}

// entityMemoryOwnerKey and entityMemoryOwnerName tell whose memory it is; rows
// from before there were owners name only the persona.
func entityMemoryOwnerKey(memory store.ProtagonistEntityMemory) string {
	return extractionFirstNonEmpty(memory.OwnerEntityKey, memory.PersonaEntityKey)
}

func entityMemoryOwnerName(memory store.ProtagonistEntityMemory) string {
	return extractionFirstNonEmpty(memory.OwnerEntityName, memory.PersonaEntityName, memory.OwnerEntityKey, memory.PersonaEntityKey)
}

// entityMemoriesOfName keeps the memories of the owner with that name, all if
// the name is empty.
func entityMemoriesOfName(memories []store.ProtagonistEntityMemory, name string) []store.ProtagonistEntityMemory {
	if name == "" {
		return memories
	}
	wanted := comparableEntityKey(name)
	return slices.DeleteFunc(memories, func(memory store.ProtagonistEntityMemory) bool {
		return comparableEntityKey(entityMemoryOwnerName(memory)) != wanted
	})
}

func (s *Server) handleListProtagonistEntityMemories(w http.ResponseWriter, r *http.Request) {
	st, ok := s.protagonistEntityMemoryStore(w)
	if !ok {
		return
	}
	query, page := r.URL.Query(), personaPageOf(r)
	personaEntityKey := strings.TrimSpace(query.Get("persona_entity_key"))
	ownerEntityName := strings.TrimSpace(query.Get("owner_entity_name"))
	filter := store.ProtagonistEntityMemoryFilter{
		PersonaEntityKey:    personaEntityKey,
		OwnerEntityKey:      extractionFirstNonEmpty(query.Get("owner_entity_key"), personaEntityKey),
		OwnerEntityRole:     normalizeSubjectiveEntityRoleFilter(query.Get("owner_entity_role")),
		OwnerVisibility:     normalizeSubjectiveEntityVisibilityFilter(query.Get("owner_visibility")),
		SourceChatSessionID: strings.TrimSpace(query.Get("source_chat_session_id")),
	}
	// The name is looked at here, so a limit may count only what has it.
	if ownerEntityName == "" {
		filter.Limit = page.query()
	}
	items, err := s.listProtagonistEntityMemoriesByCanonicalOwner(r.Context(), st, filter)
	if err != nil {
		writeInternalError(w, err.Error())
		return
	}
	writePersonaPage(w, page, entityMemoriesOfName(items, ownerEntityName), protagonistEntityMemoryPolicy())
}

func (s *Server) handlePatchProtagonistEntityMemory(w http.ResponseWriter, r *http.Request) {
	st, memoryID, ok := s.managedEntityMemory(w, r)
	if !ok {
		return
	}
	var req protagonistEntityMemoryUpdateRequest
	if !readPersonaRequest(w, r, &req) || !req.setOwner(w) || !personaParam(w, "memory_text", req.MemoryText) {
		return
	}
	if req.TagsJSON = strings.TrimSpace(req.TagsJSON); req.TagsJSON != "" {
		req.Tags = nil
		if json.Unmarshal([]byte(req.TagsJSON), &req.Tags) != nil {
			writeBadRequest(w, "tags_json must be a JSON list of texts")
			return
		}
	}
	if !answerEntityMemoryChange(w, st.UpdateProtagonistEntityMemory(r.Context(), store.ProtagonistEntityMemoryUpdate{
		ID:                  memoryID,
		PersonaEntityKey:    req.PersonaEntityKey,
		PersonaEntityName:   req.PersonaEntityName,
		OwnerEntityKey:      req.OwnerEntityKey,
		OwnerEntityName:     req.OwnerEntityName,
		OwnerEntityRole:     req.OwnerEntityRole,
		OwnerVisibility:     req.OwnerVisibility,
		SourceCharacterName: strings.TrimSpace(req.SourceCharacterName),
		MemoryText:          req.MemoryText,
		EvidenceExcerpt:     strings.TrimSpace(req.EvidenceExcerpt),
		SecretGuard:         req.SecretGuard,
		Portability:         req.Portability,
		TargetRevealPolicy:  normalizeTargetRevealPolicy(req.TargetRevealPolicy),
		TagsJSON:            subjectiveEntityManualEditTags(req.Tags, req.OwnerEntityKey, req.OwnerEntityName),
		Importance10:        clampPersonaImportance10(req.Importance10),
		EmotionalWeight:     clampUnitFloat(req.EmotionalWeight),
	})) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "ok",
		"id":             memoryID,
		"updated_fields": []string{"owner_entity", "memory_text", "evidence_excerpt", "secret_guard", "portability", "target_reveal_policy", "importance_10", "emotional_weight", "tags_json"},
		"policy": map[string]any{
			"surface":              "subjective_entity_memory_manual_edit",
			"memory_text_mutation": true,
			"evidence_mutation":    true,
			"single_row_scope":     true,
		},
	})
}

// answerEntityMemoryChange tells whether a memory was changed, and answers if not.
func answerEntityMemoryChange(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]any{"detail": "Not Found"})
	case err != nil:
		writeInternalError(w, err.Error())
	}
	return err == nil
}

func (s *Server) handleDeleteProtagonistEntityMemory(w http.ResponseWriter, r *http.Request) {
	st, memoryID, ok := s.managedEntityMemory(w, r)
	if !ok || !answerEntityMemoryChange(w, st.DeleteProtagonistEntityMemory(r.Context(), memoryID)) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"id":     memoryID,
		"policy": map[string]any{
			"surface":          "subjective_entity_memory_manual_delete",
			"delete_duplicate": false,
			"single_row_scope": true,
		},
	})
}

func (s *Server) handleListSubjectiveEntityMemoryEntities(w http.ResponseWriter, r *http.Request) {
	st, ok := s.protagonistEntityMemoryStore(w)
	if !ok {
		return
	}
	sourceSID := strings.TrimSpace(r.URL.Query().Get("source_chat_session_id"))
	if !personaParam(w, "source_chat_session_id", sourceSID) {
		return
	}
	memories, err := st.ListProtagonistEntityMemories(r.Context(), store.ProtagonistEntityMemoryFilter{
		SourceChatSessionID: sourceSID,
	})
	if err != nil {
		writeInternalError(w, err.Error())
		return
	}
	items := s.subjectiveEntityMemoryGroups(r.Context(), sourceSID, memories)
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"items":  items,
		"count":  len(items),
		"policy": subjectiveEntityBundlePolicy(),
	})
}

func (s *Server) handleCreateSubjectiveEntityMemoryCapsule(w http.ResponseWriter, r *http.Request) {
	entityStore, ok := s.protagonistEntityMemoryStore(w)
	if !ok {
		return
	}
	capsuleStore, ok := s.personaCapsuleStore(w)
	if !ok {
		return
	}
	var req subjectiveEntityMemoryCapsuleRequest
	if !readPersonaRequest(w, r, &req) {
		return
	}
	req.OwnerEntityKey = strings.TrimSpace(req.OwnerEntityKey)
	req.OwnerEntityName = strings.TrimSpace(req.OwnerEntityName)
	req.OwnerEntityRole = normalizeSubjectiveEntityRoleFilter(req.OwnerEntityRole)
	req.OwnerVisibility = normalizeSubjectiveEntityVisibilityFilter(req.OwnerVisibility)
	req.SourceChatSessionID = strings.TrimSpace(req.SourceChatSessionID)
	req.TargetRevealPolicy = normalizeTargetRevealPolicy(req.TargetRevealPolicy)
	if !personaParam(w, "owner_entity_key", req.OwnerEntityKey) || !personaParam(w, "source_chat_session_id", req.SourceChatSessionID) {
		return
	}
	canonicalOwner := s.canonicalSubjectiveEntityOwner(r.Context(), req.SourceChatSessionID, req.OwnerEntityKey, req.OwnerEntityName)
	req.OwnerEntityKey = canonicalOwner.Key
	if req.OwnerEntityName != "" || canonicalOwner.Name != canonicalOwner.Key {
		req.OwnerEntityName = canonicalOwner.Name
	}
	idSet := map[int64]bool{}
	for _, id := range req.MemoryIDs {
		if id > 0 {
			idSet[id] = true
		}
	}
	autoSelect := len(idSet) == 0
	memories, err := s.listProtagonistEntityMemoriesByCanonicalOwner(r.Context(), entityStore, store.ProtagonistEntityMemoryFilter{
		OwnerEntityKey:      req.OwnerEntityKey,
		OwnerEntityRole:     req.OwnerEntityRole,
		OwnerVisibility:     req.OwnerVisibility,
		SourceChatSessionID: req.SourceChatSessionID,
	})
	if err != nil {
		writeInternalError(w, err.Error())
		return
	}
	memories = slices.DeleteFunc(entityMemoriesOfName(memories, req.OwnerEntityName), func(memory store.ProtagonistEntityMemory) bool {
		return !autoSelect && !idSet[memory.ID] || strings.TrimSpace(memory.MemoryText) == ""
	})
	req.setScope(memories)
	entries := make([]store.PersonaMemoryEntry, 0, len(memories))
	sourceMemoryIDs := []int64{}
	for _, memory := range memories {
		entries = append(entries, store.PersonaMemoryEntry{
			SourceMemoryType: "subjective_entity_memory",
			SourceMemoryID:   memory.ID,
			SourceTurn:       memory.SourceTurn,
			MemoryText:       strings.TrimSpace(memory.MemoryText),
			EmotionalWeight:  clampUnitFloat(memory.EmotionalWeight),
			Importance10:     clampPersonaImportance10(memory.Importance10),
			Portability:      subjectiveEntityCapsulePortability(memory, req),
			TagsJSON:         string(mustJSON(subjectiveEntityCapsuleTags(memory, req))),
			EvidenceExcerpt:  strings.TrimSpace(memory.EvidenceExcerpt),
			InjectionPolicy:  subjectiveEntityCapsuleInjectionPolicy(memory, req),
		})
		sourceMemoryIDs = append(sourceMemoryIDs, memory.ID)
	}
	if len(entries) == 0 {
		writeError(w, http.StatusBadRequest, CodeMissingParam, "no matching subjective entity memories found for this owner/source scope")
		return
	}
	capsule, err := capsuleStore.CreatePersonaMemoryCapsule(r.Context(), &store.PersonaMemoryCapsule{
		PersonaKey:          req.OwnerEntityKey,
		SourceChatSessionID: req.SourceChatSessionID,
		SourceCharacterName: extractionFirstNonEmpty(req.SourceCharacterName, req.OwnerEntityName),
		Title:               extractionFirstNonEmpty(req.Title, req.OwnerEntityName+" private recollection capsule"),
		Mode:                extractionFirstNonEmpty(req.Mode, subjectiveEntityCapsuleMode(req)),
		Summary:             extractionFirstNonEmpty(req.Summary, req.OwnerEntityName+" subjective recollections from "+req.SourceChatSessionID),
	}, entries)
	if err != nil {
		writeInternalError(w, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"status":               "ok",
		"capsule":              capsule,
		"entries_count":        len(entries),
		"source_memory_ids":    sourceMemoryIDs,
		"selection_mode":       map[bool]string{true: "all_owner_source_memories", false: "explicit_memory_ids"}[autoSelect],
		"complete_owner_scope": autoSelect,
		"policy":               subjectiveEntityCapsulePolicy(req),
	})
}

// setScope fills in what the request leaves open about the owner from the
// memories that go into the capsule. If one of them is private, all count as
// private: a capsule has one owner scope, and it must not give a secret away.
func (req *subjectiveEntityMemoryCapsuleRequest) setScope(memories []store.ProtagonistEntityMemory) {
	names, roles, visibilities := []string{req.OwnerEntityName}, []string{req.OwnerEntityRole}, []string{req.OwnerVisibility}
	for _, memory := range memories {
		names = append(names, memory.OwnerEntityName, memory.PersonaEntityName)
		roles = append(roles, memory.OwnerEntityRole)
		visibilities = append(visibilities, memory.OwnerVisibility)
	}
	if req.OwnerEntityRole == "" && slices.Contains(roles, "npc") {
		req.OwnerEntityRole = "npc"
	}
	if req.OwnerVisibility == "" && slices.Contains(visibilities, "owner_private") {
		req.OwnerVisibility = "owner_private"
	}
	req.OwnerEntityName = extractionFirstNonEmpty(append(names, req.OwnerEntityKey)...)
	req.OwnerEntityRole = extractionFirstNonEmpty(append([]string{req.OwnerEntityRole}, append(roles, "protagonist")...)...)
	req.OwnerVisibility = extractionFirstNonEmpty(append([]string{req.OwnerVisibility}, append(visibilities, "player_known")...)...)
}

func (s *Server) handleRepairSubjectiveEntityMemoryAliases(w http.ResponseWriter, r *http.Request) {
	st, ok := s.protagonistEntityMemoryStore(w)
	if !ok {
		return
	}
	var req subjectiveEntityAliasRepairRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeBadRequest(w, err.Error())
		return
	}
	req.SourceChatSessionID = extractionFirstNonEmpty(req.SourceChatSessionID, r.URL.Query().Get("source_chat_session_id"))
	if !personaParam(w, "source_chat_session_id", req.SourceChatSessionID) {
		return
	}
	if v := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("apply"))); v == "true" || v == "1" || v == "yes" {
		req.Apply = true
	}
	memories, err := st.ListProtagonistEntityMemories(r.Context(), store.ProtagonistEntityMemoryFilter{
		SourceChatSessionID: req.SourceChatSessionID,
		Limit:               req.Limit,
	})
	if err != nil {
		writeInternalError(w, err.Error())
		return
	}
	plan := s.buildSubjectiveEntityAliasRepairPlan(r.Context(), req.SourceChatSessionID, memories)
	var done entityMemoryUpdates
	if req.Apply && len(plan.Changes) > 0 {
		repairStore, ok := s.Store.(store.ProtagonistEntityMemoryRepairStore)
		if !ok {
			writeError(w, http.StatusNotImplemented, "subjective_entity_alias_repair_store_not_enabled", "subjective entity alias repair store is not enabled")
			return
		}
		for _, change := range plan.Changes {
			done.add(change.ID, repairStore.UpdateProtagonistEntityMemoryOwner(r.Context(), store.ProtagonistEntityMemoryOwnerUpdate{
				ID:                change.ID,
				PersonaEntityKey:  change.ToOwnerKey,
				PersonaEntityName: change.ToOwnerName,
				OwnerEntityKey:    change.ToOwnerKey,
				OwnerEntityName:   change.ToOwnerName,
				TagsJSON:          change.TargetTagsJSON,
			}))
		}
	}
	done.write(w, map[string]any{
		"source_chat_session_id": req.SourceChatSessionID,
		"dry_run_only":           !req.Apply,
		"apply":                  req.Apply,
		"scanned":                plan.Scanned,
		"alias_group_count":      len(plan.Groups),
		"repairable_count":       len(plan.Changes),
		"review_required_count":  plan.ReviewRequiredCount,
		"groups":                 plan.Groups,
		"policy":                 subjectiveEntityAliasRepairPolicy(),
	})
}

// entityMemoryUpdates collects how the changes of several memories went. Each
// is made on its own, so some can be done while others are not.
type entityMemoryUpdates struct {
	ids      []int64
	failures []string
}

func (done *entityMemoryUpdates) add(id int64, err error) {
	if err != nil {
		done.failures = append(done.failures, err.Error())
		return
	}
	done.ids = append(done.ids, id)
}

func (done *entityMemoryUpdates) write(w http.ResponseWriter, answer map[string]any) {
	answer["status"] = "ok"
	answer["updated_count"] = len(done.ids)
	answer["errors"] = append([]string{}, done.failures...)
	if failed := len(done.failures); failed > 0 {
		answer["status"] = "partial_error"
		answer["error"] = fmt.Sprintf("%d of %d memories could not be changed: %s", failed, failed+len(done.ids), done.failures[0])
	}
	writeJSON(w, http.StatusOK, answer)
}

func (s *Server) handleForceMergeSubjectiveEntityMemories(w http.ResponseWriter, r *http.Request) {
	st, ok := s.protagonistEntityMemoryStore(w)
	if !ok {
		return
	}
	repairStore, ok := s.Store.(store.ProtagonistEntityMemoryRepairStore)
	if !ok {
		writeError(w, http.StatusNotImplemented, "subjective_entity_force_merge_store_not_enabled", "subjective entity force merge store is not enabled")
		return
	}
	var req subjectiveEntityForceMergeRequest
	if !readPersonaRequest(w, r, &req) {
		return
	}
	req.SourceChatSessionID = strings.TrimSpace(req.SourceChatSessionID)
	req.TargetOwnerKey = strings.TrimSpace(req.TargetOwnerKey)
	req.TargetOwnerName = strings.TrimSpace(req.TargetOwnerName)
	req.TargetOwnerRole = normalizeSubjectiveEntityRole(req.TargetOwnerRole)
	req.TargetVisibility = normalizeSubjectiveEntityVisibility(req.TargetVisibility)
	if !personaParam(w, "source_chat_session_id", req.SourceChatSessionID) || !personaParam(w, "target_owner_key", req.TargetOwnerKey) {
		return
	}
	sourceKeys, sourceIDs := map[string]bool{}, map[int64]bool{}
	for _, key := range req.SourceOwnerKeys {
		if key = strings.TrimSpace(key); key != "" {
			sourceKeys[key] = true
		}
	}
	for _, id := range req.MemoryIDs {
		if id > 0 {
			sourceIDs[id] = true
		}
	}
	if len(sourceKeys)+len(sourceIDs) == 0 {
		writeError(w, http.StatusBadRequest, CodeMissingParam, "source_owner_keys or memory_ids is required")
		return
	}
	canonicalTarget := s.canonicalSubjectiveEntityOwner(r.Context(), req.SourceChatSessionID, req.TargetOwnerKey, req.TargetOwnerName)
	req.TargetOwnerKey = canonicalTarget.Key
	if req.TargetOwnerName == "" || canonicalTarget.Changed {
		req.TargetOwnerName = canonicalTarget.Name
	}
	memories, err := st.ListProtagonistEntityMemories(r.Context(), store.ProtagonistEntityMemoryFilter{
		SourceChatSessionID: req.SourceChatSessionID,
		Limit:               req.Limit,
	})
	if err != nil {
		writeInternalError(w, err.Error())
		return
	}
	var done entityMemoryUpdates
	for _, memory := range memories {
		if !sourceIDs[memory.ID] && !sourceKeys[entityMemoryOwnerKey(memory)] {
			continue
		}
		done.add(memory.ID, repairStore.UpdateProtagonistEntityMemoryOwner(r.Context(), store.ProtagonistEntityMemoryOwnerUpdate{
			ID:                memory.ID,
			PersonaEntityKey:  req.TargetOwnerKey,
			PersonaEntityName: req.TargetOwnerName,
			OwnerEntityKey:    req.TargetOwnerKey,
			OwnerEntityName:   req.TargetOwnerName,
			OwnerEntityRole:   req.TargetOwnerRole,
			OwnerVisibility:   req.TargetVisibility,
			TagsJSON:          subjectiveEntityForceMergeTags(memory, req),
		}))
	}
	done.write(w, map[string]any{
		"source_chat_session_id": req.SourceChatSessionID,
		"target_owner_key":       req.TargetOwnerKey,
		"target_owner_name":      req.TargetOwnerName,
		"target_owner_role":      req.TargetOwnerRole,
		"target_visibility":      req.TargetVisibility,
		"matched_count":          len(done.ids) + len(done.failures),
		"updated_ids":            append([]int64{}, done.ids...),
		"policy":                 subjectiveEntityForceMergePolicy(),
	})
}
