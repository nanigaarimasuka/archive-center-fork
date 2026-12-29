package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// handlePatchEvidenceTransition changes an evidence record by hand: single
// fields (edit, review, supersede) or its state (revalidate, tombstone).
func (s *Server) handlePatchEvidenceTransition(w http.ResponseWriter, r *http.Request, action string) {
	endpoint := "PATCH /explorer/direct-evidence/{record_id}/" + action
	if action == "edit" {
		endpoint = "PATCH /explorer/direct-evidence/{record_id}"
	}
	mutationStore, ok := s.Store.(store.ExplorerMutationStore)
	if !ok || !s.usesShadowWriteStore() {
		writeShadowGuard(w, endpoint)
		return
	}
	recordID, ok := parseExplorerPathID(w, r, "record_id")
	if !ok {
		return
	}
	fields, sid, ok := decodeExplorerPatchRequest(w, r)
	if !ok {
		return
	}
	evidence, found, err := s.findEvidenceForExplorerPatch(r.Context(), sid, recordID)
	if err != nil {
		writeInternalError(w, err.Error())
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"detail": "Not Found"})
		return
	}
	edit := &evidenceEdit{w: w, fields: fields, updatedFields: []string{}, updatedValues: map[string]any{}}
	if !edit.read(action) {
		return
	}
	changedAt := time.Now().UTC()
	if err := mutationStore.UpdateDirectEvidenceExplorerFields(r.Context(), sid, recordID, edit.patch); err != nil {
		if errors.Is(err, store.ErrNotEnabled) {
			writeShadowGuard(w, endpoint)
			return
		}
		writeInternalError(w, err.Error())
		return
	}
	updated := edit.apply(evidence)
	vectorSync := map[string]any{
		"attempted": false,
		"ok":        true,
		"reason":    "search_text_unchanged",
	}
	if updated.EvidenceText != evidence.EvidenceText || adminEvidenceVectorEligible(updated) != adminEvidenceVectorEligible(evidence) {
		vectorSync = s.enqueueEditedDirectEvidenceVector(r.Context(), sid, updated, changedAt)
	}
	s.saveAuditLogBestEffort(r.Context(), &store.AuditLog{
		ChatSessionID: sid,
		EventType:     "manual_edit",
		TargetType:    "direct_evidence",
		TargetID:      recordID,
		Summary:       "Explorer manual direct evidence " + action,
		DetailsJSON: mustCompactJSON(map[string]any{
			"action":         action,
			"updated_fields": edit.updatedFields,
			"updated_values": edit.updatedValues,
			"previous": map[string]any{
				"evidence_text":        evidence.EvidenceText,
				"archive_state":        evidence.ArchiveState,
				"capture_verification": evidence.CaptureVerification,
				"committed_gate":       evidence.CommittedGate,
				"repair_needed":        evidence.RepairNeeded,
				"tombstoned":           evidence.Tombstoned,
				"superseded_by_id":     evidence.SupersededByID,
			},
			"review_note": stringFromRawField(fields["review_note"]),
			"changed_at":  changedAt,
			"vector_sync": vectorSync,
		}),
		Source:    "explorer_manual_edit",
		CreatedAt: changedAt,
	})
	status := "ok"
	if synced, _ := vectorSync["ok"].(bool); !synced {
		status = "partial_error"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":           status,
		"source":           s.storeWriteSource(),
		"mutation_enabled": true,
		"chat_session_id":  sid,
		"target_type":      "direct_evidence",
		"target_id":        recordID,
		"action":           action,
		"updated_fields":   edit.updatedFields,
		"changed_at":       changedAt,
		"audit_written":    true,
		"vector_sync":      vectorSync,
	})
}

// evidenceEdit gathers what a request changes in an evidence record. A method
// that returns false has answered the request with what is wrong.
type evidenceEdit struct {
	w             http.ResponseWriter
	fields        map[string]json.RawMessage
	patch         store.DirectEvidenceExplorerPatch
	updatedFields []string
	updatedValues map[string]any
}

func (e *evidenceEdit) read(action string) bool {
	switch action {
	case "edit":
		return e.readEdit()
	case "review":
		if !e.given("capture_verification") {
			return e.refuse("capture_verification is required")
		}
		return e.readText("capture_verification", &e.patch.CaptureVerification)
	case "revalidate":
		e.setText("capture_verification", &e.patch.CaptureVerification, "verified")
		e.setText("archive_state", &e.patch.ArchiveState, "committed")
		e.setText("committed_gate", &e.patch.CommittedGate, "manual_revalidate")
		e.setFlag("repair_needed", &e.patch.RepairNeeded, false)
	case "tombstone":
		e.setFlag("tombstoned", &e.patch.Tombstoned, true)
		e.setText("archive_state", &e.patch.ArchiveState, "tombstoned")
	case "supersede":
		if _, exists := e.fields["superseded_by_id"]; !exists {
			return e.refuse("superseded_by_id is required")
		}
		return e.readSupersededBy()
	default:
		return e.refuse("unsupported evidence action")
	}
	return true
}

func (e *evidenceEdit) readEdit() bool {
	if e.given("evidence_text") {
		text, ok := rawStringField(e.w, e.fields["evidence_text"], "evidence_text")
		if !ok {
			return false
		}
		if text = strings.TrimSpace(text); text == "" {
			return e.refuse("evidence_text must not be empty")
		}
		e.setText("evidence_text", &e.patch.EvidenceText, text)
	}
	ok := e.readText("archive_state", &e.patch.ArchiveState) &&
		e.readText("capture_verification", &e.patch.CaptureVerification) &&
		e.readText("committed_gate", &e.patch.CommittedGate) &&
		e.readFlag("repair_needed", &e.patch.RepairNeeded) &&
		e.readFlag("tombstoned", &e.patch.Tombstoned) &&
		e.readSupersededBy()
	if ok && len(e.updatedFields) == 0 {
		return e.refuse("at least one editable direct evidence field is required")
	}
	return ok
}

func (e *evidenceEdit) refuse(reason string) bool {
	writeBadRequest(e.w, reason)
	return false
}

// given tells whether the request has a value for the field.
func (e *evidenceEdit) given(name string) bool {
	raw, exists := e.fields[name]
	return exists && !isJSONNull(raw)
}

func (e *evidenceEdit) changed(name string, value any) {
	e.updatedFields = append(e.updatedFields, name)
	e.updatedValues[name] = value
}

func (e *evidenceEdit) setText(name string, into **string, value string) {
	*into = &value
	e.changed(name, value)
}

func (e *evidenceEdit) setFlag(name string, into **bool, value bool) {
	*into = &value
	e.changed(name, value)
}

func (e *evidenceEdit) readText(name string, into **string) bool {
	if !e.given(name) {
		return true
	}
	value, ok := rawStringField(e.w, e.fields[name], name)
	if ok {
		e.setText(name, into, value)
	}
	return ok
}

func (e *evidenceEdit) readFlag(name string, into **bool) bool {
	if !e.given(name) {
		return true
	}
	value, ok := rawBoolField(e.w, e.fields[name], name)
	if ok {
		e.setFlag(name, into, value)
	}
	return ok
}

// readSupersededBy reads the record that replaces this one; null says that
// none does.
func (e *evidenceEdit) readSupersededBy() bool {
	raw, exists := e.fields["superseded_by_id"]
	if !exists {
		return true
	}
	value, ok := rawOptionalIntField(e.w, raw, "superseded_by_id")
	if ok {
		e.patch.SupersededByID = value
		e.changed("superseded_by_id", optionalIntValueForJSON(value))
	}
	return ok
}

// apply returns the evidence as it is after the edit.
func (e *evidenceEdit) apply(evidence store.DirectEvidence) store.DirectEvidence {
	patch := e.patch
	evidence.EvidenceText = valueOr(patch.EvidenceText, evidence.EvidenceText)
	evidence.ArchiveState = valueOr(patch.ArchiveState, evidence.ArchiveState)
	evidence.CaptureVerification = valueOr(patch.CaptureVerification, evidence.CaptureVerification)
	evidence.CommittedGate = valueOr(patch.CommittedGate, evidence.CommittedGate)
	evidence.RepairNeeded = valueOr(patch.RepairNeeded, evidence.RepairNeeded)
	evidence.Tombstoned = valueOr(patch.Tombstoned, evidence.Tombstoned)
	if patch.SupersededByID.Set {
		evidence.SupersededByID = int64(valueOr(patch.SupersededByID.Value, 0))
	}
	return evidence
}

func valueOr[T any](value *T, otherwise T) T {
	if value == nil {
		return otherwise
	}
	return *value
}
