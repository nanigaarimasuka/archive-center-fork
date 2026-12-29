package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// Explorer write: R2 guards

// explorerEditTarget reads which row of which session a request edits and the
// fields it gives. If ok is false it has answered with what is wrong.
func (s *Server) explorerEditTarget(w http.ResponseWriter, r *http.Request, endpoint, idName string) (rows store.ExplorerMutationStore, id int64, edit *explorerEdit, ok bool) {
	rows, ok = s.Store.(store.ExplorerMutationStore)
	if !ok || !s.usesShadowWriteStore() {
		writeShadowGuard(w, endpoint)
		return nil, 0, nil, false
	}
	if id, ok = parseExplorerPathID(w, r, idName); !ok {
		return nil, 0, nil, false
	}
	fields, sid, ok := decodeExplorerPatchRequest(w, r)
	return rows, id, &explorerEdit{w: w, sid: sid, fields: fields, updatedFields: []string{}, updatedValues: map[string]any{}}, ok
}

// explorerRow returns the row of the session with that id. If ok is false it
// has answered why there is none.
func explorerRow[T any](w http.ResponseWriter, r *http.Request, id int64, list func(context.Context) ([]T, error), is func(T) bool) (row T, ok bool) {
	rows, err := list(store.WithRowIDs(r.Context(), []int64{id}))
	if err != nil {
		writeInternalError(w, err.Error())
		return row, false
	}
	if at := slices.IndexFunc(rows, is); at >= 0 {
		return rows[at], true
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"detail": "Not Found"})
	return row, false
}

func (s *Server) explorerMemory(w http.ResponseWriter, r *http.Request, sid string, id int64) (store.Memory, bool) {
	return explorerRow(w, r, id, func(ctx context.Context) ([]store.Memory, error) {
		return s.Store.ListMemories(ctx, sid, 0, 0)
	}, func(m store.Memory) bool { return m.ID == id && m.ChatSessionID == sid })
}

func (s *Server) explorerKGTriple(w http.ResponseWriter, r *http.Request, sid string, id int64) (store.KGTriple, bool) {
	return explorerRow(w, r, id, func(ctx context.Context) ([]store.KGTriple, error) {
		return s.Store.ListKGTriples(ctx, sid)
	}, func(t store.KGTriple) bool { return t.ID == id && t.ChatSessionID == sid })
}

func (s *Server) explorerEvidence(w http.ResponseWriter, r *http.Request, sid string, id int64) (store.DirectEvidence, bool) {
	return explorerRow(w, r, id, func(ctx context.Context) ([]store.DirectEvidence, error) {
		return s.Store.ListEvidence(ctx, sid)
	}, func(e store.DirectEvidence) bool { return e.ID == id && e.ChatSessionID == sid })
}

// explorerChange is a change by hand that was saved.
type explorerChange struct {
	sid, eventType, targetType string
	targetID                   int64
	summary                    string
	at                         time.Time
	// vector tells what became of the search document under the name
	// vectorField; nil if the row has none.
	vectorField string
	vector      map[string]any
}

// answerExplorerChange notes the change in the audit log and answers it.
// details are for the log, answer is for the caller.
func (s *Server) answerExplorerChange(w http.ResponseWriter, r *http.Request, change explorerChange, details, answer map[string]any) {
	details["changed_at"] = change.at
	status := "ok"
	if change.vector != nil {
		details[change.vectorField] = change.vector
		answer[change.vectorField] = change.vector
		if change.vector["ok"] != true {
			status = "partial_error"
		}
	}
	answer["audit_written"] = s.saveAuditLogBestEffort(r.Context(), &store.AuditLog{
		ChatSessionID: change.sid,
		EventType:     change.eventType,
		TargetType:    change.targetType,
		TargetID:      change.targetID,
		Summary:       change.summary,
		DetailsJSON:   mustCompactJSON(details),
		Source:        "explorer_" + change.eventType,
		CreatedAt:     change.at,
	})
	answer["status"] = status
	answer["source"] = s.storeWriteSource()
	answer["mutation_enabled"] = true
	answer["chat_session_id"] = change.sid
	answer["target_type"] = change.targetType
	answer["target_id"] = change.targetID
	answer["changed_at"] = change.at
	writeJSON(w, http.StatusOK, answer)
}

func vectorTextUnchanged() map[string]any {
	return map[string]any{"attempted": false, "ok": true, "reason": "search_text_unchanged"}
}

func (s *Server) handlePatchMemory(w http.ResponseWriter, r *http.Request) {
	const endpoint = "PATCH /explorer/memories/{memory_id}"
	rows, id, edit, ok := s.explorerEditTarget(w, r, endpoint, "memory_id")
	if !ok {
		return
	}
	mem, ok := s.explorerMemory(w, r, edit.sid, id)
	if !ok {
		return
	}
	patch := store.MemoryExplorerPatch{}
	if !edit.readText("summary_json", &patch.SummaryJSON) {
		return
	}
	if text := valueOr(patch.SummaryJSON, ""); strings.TrimSpace(text) != "" && !json.Valid([]byte(text)) {
		writeBadRequest(w, "summary_json must be valid JSON")
		return
	}
	if edit.given("importance") {
		value, ok := rawFloatField(w, edit.fields["importance"], "importance")
		if !ok {
			return
		}
		patch.Importance = &value
		edit.changed("importance", value)
	}
	if !edit.readText("archive_wing", &patch.PlaceWing) || !edit.readText("archive_room", &patch.PlaceRoom) {
		return
	}
	if len(edit.updatedFields) == 0 {
		writeBadRequest(w, "no supported memory fields to update")
		return
	}
	changedAt := time.Now().UTC()
	if err := rows.UpdateMemoryExplorerFields(r.Context(), edit.sid, id, patch); err != nil {
		writeExplorerEditError(w, endpoint, err)
		return
	}
	updated := mem
	updated.SummaryJSON = valueOr(patch.SummaryJSON, mem.SummaryJSON)
	updated.Importance = valueOr(patch.Importance, mem.Importance)
	updated.PlaceWing = valueOr(patch.PlaceWing, mem.PlaceWing)
	updated.PlaceRoom = valueOr(patch.PlaceRoom, mem.PlaceRoom)
	vectorSync := vectorTextUnchanged()
	if updated.SummaryJSON != mem.SummaryJSON {
		vectorSync = s.enqueueEditedMemoryVector(r.Context(), edit.sid, updated, changedAt)
	}
	s.answerExplorerChange(w, r, explorerChange{
		sid: edit.sid, eventType: "manual_edit", targetType: "memory", targetID: id,
		summary: "Explorer manual memory edit", at: changedAt, vectorField: "vector_sync", vector: vectorSync,
	}, map[string]any{
		"updated_fields": edit.updatedFields,
		"updated_values": edit.updatedValues,
		"previous": map[string]any{
			"summary_json": mem.SummaryJSON,
			"importance":   mem.Importance,
			"archive_wing": mem.PlaceWing,
			"archive_room": mem.PlaceRoom,
			"created_at":   mem.CreatedAt,
		},
	}, map[string]any{"updated_fields": edit.updatedFields})
}

func (s *Server) enqueueEditedMemoryVector(ctx context.Context, sid string, mem store.Memory, changedAt time.Time) map[string]any {
	search := memorySearchTextFromMemory(mem)
	text := strings.TrimSpace(search.Text)
	language := memoryVectorLanguageMetadata(mem)
	return s.enqueueEditedVector(ctx, "explorer_manual_edit", mem.TurnIndex, changedAt, text != "", vector.VectorDocument{
		ID:                    memoryVectorDocumentID(sid, mem),
		Tier:                  "memory",
		ChatSessionID:         sid,
		SourceTable:           "memories",
		SourceRowID:           strconv.FormatInt(mem.ID, 10),
		SchemaVersion:         "memory.v2",
		DocumentText:          text,
		SearchTextPolicy:      extractionFirstNonEmpty(language["search_text_policy"], languageMemorySearchPolicy),
		RawLanguage:           language["raw_language"],
		SummaryLanguage:       language["summary_language"],
		SessionOutputLanguage: language["session_output_language"],
		AliasCount:            search.AliasCount,
		Metadata: map[string]any{
			"index_identity":                  store.MemoryPublicProjectionIndex,
			"content_fingerprint":             fmt.Sprintf("%x", sha256.Sum256([]byte(text))),
			"contextualized_embedding_inputs": []string{text},
			"contextualized_embedding_index":  0,
		},
	})
}

// enqueueEditedVector has the search document of an edited row rewritten, or
// deleted if the row is not to be found any more, and tells how that went.
func (s *Server) enqueueEditedVector(ctx context.Context, reason string, turn int, changedAt time.Time, searchable bool, document vector.VectorDocument) map[string]any {
	result := map[string]any{"attempted": false, "ok": false, "document_id": document.ID}
	lister, listOK := s.Store.(store.ActiveSourceRevisionLister)
	outbox, outboxOK := s.Store.(store.MemoryVectorOutboxStore)
	if !listOK || !outboxOK {
		result["reason"] = "durable_vector_sync_unavailable"
		return result
	}
	sources, err := lister.ListActiveSourceRevisions(ctx, document.ChatSessionID, turn, turn)
	if err != nil {
		result["reason"] = "active_source_revision_read_failed"
		result["error"] = err.Error()
		return result
	}
	if len(sources) != 1 {
		result["reason"] = "active_source_revision_not_unique"
		result["source_revision_count"] = len(sources)
		return result
	}
	source := sources[0]
	if source.LifecycleState != "active" || source.DerivedAdmissionState != "committed" {
		result["reason"] = "active_source_revision_not_committed"
		return result
	}
	item := &store.MemoryVectorOutboxItem{
		ContractVersion:     store.MemoryVectorOutboxContract,
		Operation:           "delete",
		ChatSessionID:       document.ChatSessionID,
		SourceRevision:      source.SourceRevision,
		DocumentID:          document.ID,
		EmbeddingReady:      true,
		RequiredSourceState: "active",
		Status:              "pending",
		CreatedAt:           changedAt,
		UpdatedAt:           changedAt,
	}
	if searchable {
		document.Metadata["source_revision"] = source.SourceRevision
		document.Metadata["source_contract"] = store.MemorySourceRevisionContract
		item.Operation = "upsert"
		item.EmbeddingReady = false
		item.Status = "needs_embedding"
		item.DocumentJSON = string(mustJSON(document))
	}
	item.OperationKey = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{
		reason, item.Operation, document.ChatSessionID, source.SourceRevision, document.ID,
		changedAt.UTC().Format(time.RFC3339Nano),
	}, "\n"))))
	result["attempted"] = true
	queued, err := outbox.EnqueueMemoryVectorOperation(ctx, item)
	if err != nil {
		result["reason"] = "vector_sync_enqueue_failed"
		result["error"] = err.Error()
		return result
	}
	result["ok"] = true
	result["queued"] = queued
	result["operation"] = item.Operation
	result["source_revision"] = source.SourceRevision
	return result
}

func (s *Server) handlePatchKGTriple(w http.ResponseWriter, r *http.Request) {
	const endpoint = "PATCH /explorer/kg_triples/{triple_id}"
	rows, id, edit, ok := s.explorerEditTarget(w, r, endpoint, "triple_id")
	if !ok {
		return
	}
	triple, ok := s.explorerKGTriple(w, r, edit.sid, id)
	if !ok {
		return
	}
	patch := store.KGTripleExplorerPatch{}
	if !edit.readText("subject", &patch.Subject) || !edit.readText("predicate", &patch.Predicate) || !edit.readText("object", &patch.Object) ||
		!edit.readNumber("valid_from", &patch.ValidFrom) || !edit.readNumber("valid_to", &patch.ValidTo) {
		return
	}
	if len(edit.updatedFields) == 0 {
		writeBadRequest(w, "no supported KG fields to update")
		return
	}
	changedAt := time.Now().UTC()
	if err := rows.UpdateKGTripleExplorerFields(r.Context(), edit.sid, id, patch); err != nil {
		writeExplorerEditError(w, endpoint, err)
		return
	}
	s.answerExplorerChange(w, r, explorerChange{
		sid: edit.sid, eventType: "manual_edit", targetType: "kg_triple", targetID: id,
		summary: "Explorer manual KG triple edit", at: changedAt,
	}, map[string]any{
		"updated_fields": edit.updatedFields,
		"updated_values": edit.updatedValues,
		"previous": map[string]any{
			"subject":    triple.Subject,
			"predicate":  triple.Predicate,
			"object":     triple.Object,
			"valid_from": triple.ValidFrom,
			"valid_to":   triple.ValidTo,
		},
	}, map[string]any{"updated_fields": edit.updatedFields})
}

func (s *Server) handlePatchEvidenceEdit(w http.ResponseWriter, r *http.Request) {
	s.handlePatchEvidenceTransition(w, r, "edit")
}

func (s *Server) handlePatchEvidenceReview(w http.ResponseWriter, r *http.Request) {
	s.handlePatchEvidenceTransition(w, r, "review")
}

func (s *Server) handlePatchEvidenceRevalidate(w http.ResponseWriter, r *http.Request) {
	s.handlePatchEvidenceTransition(w, r, "revalidate")
}

func (s *Server) handlePatchEvidenceTombstone(w http.ResponseWriter, r *http.Request) {
	s.handlePatchEvidenceTransition(w, r, "tombstone")
}

func (s *Server) handlePatchEvidenceSupersede(w http.ResponseWriter, r *http.Request) {
	s.handlePatchEvidenceTransition(w, r, "supersede")
}

func (s *Server) enqueueEditedDirectEvidenceVector(ctx context.Context, sid string, evidence store.DirectEvidence, changedAt time.Time) map[string]any {
	documentID := derivedArtifactVectorDocumentID("evidence", sid, evidence.ID)
	turn := max(evidence.TurnAnchor, evidence.SourceTurnEnd)
	if turn <= 0 {
		return map[string]any{"attempted": false, "ok": false, "document_id": documentID, "reason": "missing_vector_document_identity"}
	}
	text := directEvidenceVectorDocumentText(evidence)
	return s.enqueueEditedVector(ctx, "explorer_manual_evidence_edit", turn, changedAt, text != "" && adminEvidenceVectorEligible(evidence), vector.VectorDocument{
		ID:               documentID,
		Tier:             "evidence",
		ChatSessionID:    sid,
		SourceTable:      "direct_evidence_records",
		SourceRowID:      strconv.FormatInt(evidence.ID, 10),
		SchemaVersion:    "direct_evidence.v1",
		DocumentText:     text,
		SearchTextPolicy: "derived_artifact_search_text.v1",
		Metadata:         map[string]any{},
	})
}

func parseExplorerPathID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue(name)), 10, 64)
	if err != nil || id <= 0 {
		writeBadRequest(w, name+" must be a positive integer")
		return 0, false
	}
	return id, true
}

func decodeExplorerPatchRequest(w http.ResponseWriter, r *http.Request) (map[string]json.RawMessage, string, bool) {
	var fields map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
		writeBadRequest(w, err.Error())
		return nil, "", false
	}
	sid := ""
	if raw, given := fields["chat_session_id"]; given {
		var ok bool
		if sid, ok = rawStringField(w, raw, "chat_session_id"); !ok {
			return nil, "", false
		}
	}
	if sid = strings.TrimSpace(sid); sid == "" {
		writeBadRequest(w, "chat_session_id is required")
		return nil, "", false
	}
	return fields, sid, true
}

func rawStringField(w http.ResponseWriter, raw json.RawMessage, field string) (string, bool) {
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		writeBadRequest(w, field+" must be a string")
		return "", false
	}
	return value, true
}

func rawBoolField(w http.ResponseWriter, raw json.RawMessage, field string) (bool, bool) {
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		writeBadRequest(w, field+" must be a boolean")
		return false, false
	}
	return value, true
}

func rawFloatField(w http.ResponseWriter, raw json.RawMessage, field string) (float64, bool) {
	var value float64
	if err := json.Unmarshal(raw, &value); err != nil {
		writeBadRequest(w, field+" must be a finite number")
		return 0, false
	}
	return value, true
}

func rawOptionalIntField(w http.ResponseWriter, raw json.RawMessage, field string) (store.OptionalIntPatch, bool) {
	out := store.OptionalIntPatch{Set: true}
	if isJSONNull(raw) {
		return out, true
	}
	var value int
	if err := json.Unmarshal(raw, &value); err != nil {
		writeBadRequest(w, field+" must be an integer or null")
		return out, false
	}
	out.Value = &value
	return out, true
}

func optionalIntValueForJSON(value store.OptionalIntPatch) any {
	if value.Value == nil {
		return nil
	}
	return *value.Value
}

func isJSONNull(raw json.RawMessage) bool {
	return string(raw) == "null"
}

// stringFromRawField is the text of a field, "" if it is missing or no text.
func stringFromRawField(raw json.RawMessage) string {
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return value
}

type explorerRegenerateMemoryRequest struct {
	ChatSessionID string         `json:"chat_session_id"`
	TurnIndex     int            `json:"turn_index"`
	ClientMeta    map[string]any `json:"client_meta"`
	DryRun        bool           `json:"dry_run"`
}

func (s *Server) handleDeleteMemory(w http.ResponseWriter, r *http.Request) {
	s.handleDeleteMemoryMutation(w, r, "DELETE /explorer/memories/{memory_id}")
}

func (s *Server) handleDeleteMemoryPost(w http.ResponseWriter, r *http.Request) {
	s.handleDeleteMemoryMutation(w, r, "POST /explorer/memories/{memory_id}/delete")
}

func (s *Server) handleDeleteDirectEvidence(w http.ResponseWriter, r *http.Request) {
	s.handleDeleteDirectEvidenceMutation(w, r, "DELETE /explorer/direct-evidence/{record_id}")
}

func (s *Server) handleDeleteDirectEvidencePost(w http.ResponseWriter, r *http.Request) {
	s.handleDeleteDirectEvidenceMutation(w, r, "POST /explorer/direct-evidence/{record_id}/delete")
}

func (s *Server) handleDeleteKGTriple(w http.ResponseWriter, r *http.Request) {
	s.handleDeleteKGTripleMutation(w, r, "DELETE /explorer/kg_triples/{triple_id}")
}

func (s *Server) handleDeleteKGTriplePost(w http.ResponseWriter, r *http.Request) {
	s.handleDeleteKGTripleMutation(w, r, "POST /explorer/kg_triples/{triple_id}/delete")
}

// explorerDeleteTarget reads which row of which session a request deletes. If
// ok is false it has answered with what is wrong.
func (s *Server) explorerDeleteTarget(w http.ResponseWriter, r *http.Request, endpoint, idName string) (rows store.ExplorerMutationStore, id int64, sid string, ok bool) {
	rows, ok = s.Store.(store.ExplorerMutationStore)
	if !ok || !s.usesShadowWriteStore() {
		writeShadowGuard(w, endpoint)
		return nil, 0, "", false
	}
	if id, ok = parseExplorerPathID(w, r, idName); !ok {
		return nil, 0, "", false
	}
	if sid = strings.TrimSpace(r.URL.Query().Get("chat_session_id")); sid == "" {
		writeBadRequest(w, "chat_session_id is required")
		return nil, 0, "", false
	}
	return rows, id, sid, true
}

func (s *Server) handleDeleteMemoryMutation(w http.ResponseWriter, r *http.Request, endpoint string) {
	rows, id, sid, ok := s.explorerDeleteTarget(w, r, endpoint, "memory_id")
	if !ok {
		return
	}
	mem, ok := s.explorerMemory(w, r, sid, id)
	if !ok {
		return
	}
	changedAt := time.Now().UTC()
	if err := rows.DeleteMemoryByID(r.Context(), sid, id); err != nil {
		writeExplorerEditError(w, endpoint, err)
		return
	}
	s.answerExplorerChange(w, r, explorerChange{
		sid: sid, eventType: "manual_delete", targetType: "memory", targetID: id,
		summary: "Explorer manual memory delete", at: changedAt,
		vectorField: "vector_cleanup", vector: s.deleteMemoryVectorDocument(r.Context(), sid, mem),
	}, map[string]any{
		"previous": map[string]any{
			"turn_index":    mem.TurnIndex,
			"summary_json":  mem.SummaryJSON,
			"importance":    mem.Importance,
			"archive_wing":  mem.PlaceWing,
			"archive_room":  mem.PlaceRoom,
			"created_at":    mem.CreatedAt,
			"evidence":      mem.Evidence,
			"embedding_set": strings.TrimSpace(mem.Embedding) != "",
		},
	}, map[string]any{"deleted": true})
}

func (s *Server) deleteMemoryVectorDocument(ctx context.Context, sid string, mem store.Memory) map[string]any {
	id := memoryVectorDocumentID(sid, mem)
	cleanup := s.deleteVectorDocumentsBestEffort(ctx, []string{id})
	delete(cleanup, "document_ids")
	cleanup["document_id"] = id
	return cleanup
}

func (s *Server) handleDeleteDirectEvidenceMutation(w http.ResponseWriter, r *http.Request, endpoint string) {
	rows, id, sid, ok := s.explorerDeleteTarget(w, r, endpoint, "record_id")
	if !ok {
		return
	}
	evidence, ok := s.explorerEvidence(w, r, sid, id)
	if !ok {
		return
	}
	changedAt := time.Now().UTC()
	if err := rows.DeleteDirectEvidenceByID(r.Context(), sid, id); err != nil {
		writeExplorerEditError(w, endpoint, err)
		return
	}
	s.answerExplorerChange(w, r, explorerChange{
		sid: sid, eventType: "manual_delete", targetType: "direct_evidence", targetID: id,
		summary: "Explorer manual direct evidence delete", at: changedAt,
		vectorField: "vector_cleanup", vector: s.deleteDerivedArtifactVectorDocuments(r.Context(), sid, "evidence", id),
	}, map[string]any{
		"previous": map[string]any{
			"evidence_kind":        evidence.EvidenceKind,
			"evidence_text":        evidence.EvidenceText,
			"archive_state":        evidence.ArchiveState,
			"capture_verification": evidence.CaptureVerification,
			"committed_gate":       evidence.CommittedGate,
			"tombstoned":           evidence.Tombstoned,
			"turn_anchor":          evidence.TurnAnchor,
			"source_turn_start":    evidence.SourceTurnStart,
			"source_turn_end":      evidence.SourceTurnEnd,
			"created_at":           evidence.CreatedAt,
		},
	}, map[string]any{"deleted": true})
}

func (s *Server) handleDeleteKGTripleMutation(w http.ResponseWriter, r *http.Request, endpoint string) {
	rows, id, sid, ok := s.explorerDeleteTarget(w, r, endpoint, "triple_id")
	if !ok {
		return
	}
	triple, ok := s.explorerKGTriple(w, r, sid, id)
	if !ok {
		return
	}
	changedAt := time.Now().UTC()
	if err := rows.DeleteKGTripleByID(r.Context(), sid, id); err != nil {
		writeExplorerEditError(w, endpoint, err)
		return
	}
	s.answerExplorerChange(w, r, explorerChange{
		sid: sid, eventType: "manual_delete", targetType: "kg_triple", targetID: id,
		summary: "Explorer manual KG triple delete", at: changedAt,
	}, map[string]any{
		"previous": map[string]any{
			"subject":     triple.Subject,
			"predicate":   triple.Predicate,
			"object":      triple.Object,
			"valid_from":  triple.ValidFrom,
			"valid_to":    triple.ValidTo,
			"source_turn": triple.SourceTurn,
			"created_at":  triple.CreatedAt,
		},
	}, map[string]any{"deleted": true})
}
