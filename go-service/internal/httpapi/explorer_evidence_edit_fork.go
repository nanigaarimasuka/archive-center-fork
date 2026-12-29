package httpapi

import (
	"encoding/json"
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
	rows, id, edit, ok := s.explorerEditTarget(w, r, endpoint, "record_id")
	if !ok {
		return
	}
	evidence, ok := s.explorerEvidence(w, r, edit.sid, id)
	if !ok {
		return
	}
	change := &evidenceEdit{explorerEdit: edit}
	if !change.read(action) {
		return
	}
	changedAt := time.Now().UTC()
	if err := rows.UpdateDirectEvidenceExplorerFields(r.Context(), edit.sid, id, change.patch); err != nil {
		writeExplorerEditError(w, endpoint, err)
		return
	}
	updated := change.apply(evidence)
	vectorSync := vectorTextUnchanged()
	if updated.EvidenceText != evidence.EvidenceText || adminEvidenceVectorEligible(updated) != adminEvidenceVectorEligible(evidence) {
		vectorSync = s.enqueueEditedDirectEvidenceVector(r.Context(), edit.sid, updated, changedAt)
	}
	s.answerExplorerChange(w, r, explorerChange{
		sid: edit.sid, eventType: "manual_edit", targetType: "direct_evidence", targetID: id,
		summary: "Explorer manual direct evidence " + action, at: changedAt, vectorField: "vector_sync", vector: vectorSync,
	}, map[string]any{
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
		"review_note": stringFromRawField(edit.fields["review_note"]),
	}, map[string]any{"action": action, "updated_fields": edit.updatedFields})
}

// explorerEdit gathers what a request changes in a row of session sid. A
// method that returns false has answered the request with what is wrong.
type explorerEdit struct {
	w             http.ResponseWriter
	sid           string
	fields        map[string]json.RawMessage
	updatedFields []string
	updatedValues map[string]any
}

type evidenceEdit struct {
	*explorerEdit
	patch store.DirectEvidenceExplorerPatch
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
		return e.readNumber("superseded_by_id", &e.patch.SupersededByID)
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
		e.readNumber("superseded_by_id", &e.patch.SupersededByID)
	if ok && len(e.updatedFields) == 0 {
		return e.refuse("at least one editable direct evidence field is required")
	}
	return ok
}

func (e *explorerEdit) refuse(reason string) bool {
	writeBadRequest(e.w, reason)
	return false
}

// given tells whether the request has a value for the field.
func (e *explorerEdit) given(name string) bool {
	raw, exists := e.fields[name]
	return exists && !isJSONNull(raw)
}

func (e *explorerEdit) changed(name string, value any) {
	e.updatedFields = append(e.updatedFields, name)
	e.updatedValues[name] = value
}

func (e *explorerEdit) setText(name string, into **string, value string) {
	*into = &value
	e.changed(name, value)
}

func (e *explorerEdit) setFlag(name string, into **bool, value bool) {
	*into = &value
	e.changed(name, value)
}

func (e *explorerEdit) readText(name string, into **string) bool {
	if !e.given(name) {
		return true
	}
	value, ok := rawStringField(e.w, e.fields[name], name)
	if ok {
		e.setText(name, into, value)
	}
	return ok
}

func (e *explorerEdit) readFlag(name string, into **bool) bool {
	if !e.given(name) {
		return true
	}
	value, ok := rawBoolField(e.w, e.fields[name], name)
	if ok {
		e.setFlag(name, into, value)
	}
	return ok
}

// readNumber reads a whole number; null takes away the one there is.
func (e *explorerEdit) readNumber(name string, into *store.OptionalIntPatch) bool {
	raw, exists := e.fields[name]
	if !exists {
		return true
	}
	value, ok := rawOptionalIntField(e.w, raw, name)
	if ok {
		*into = value
		e.changed(name, optionalIntValueForJSON(value))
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
