package store

import (
	"errors"

	"testing"
)

func TestLorebookScopeText(t *testing.T) {
	two, seven := int64(2), int64(7)
	modules, identity := lorebookScopeJSON(LorebookReferenceScope{ChatSessionID: " s ", CharacterIndex: &two, ChatIndex: &seven, EnabledModuleIDs: []string{"b", " ", "a ", "b"}, EnabledModulesObserved: true})
	if want := `{"chat_session_id":"s","character_index":2,"chat_index":7,"enabled_module_ids":["a","b"],"enabled_modules_observed":true}`; modules != `["a","b"]` || identity != want {
		t.Errorf("got %s, %s", modules, identity)
	}
	modules, identity = lorebookScopeJSON(LorebookReferenceScope{ChatSessionID: "s"})
	if modules != "[]" || identity != `{"chat_session_id":"s","enabled_module_ids":[],"enabled_modules_observed":false}` {
		t.Errorf("without indexes and modules: %s, %s", modules, identity)
	}
	percent := 0.0
	if got := nullableFloatPointer(&percent); got != 0.0 || nullableFloatPointer(nil) != nil {
		t.Errorf("zero became %v", got)
	}
}

func TestLorebookSnapshotRules(t *testing.T) {
	index := int64(0)
	valid := func() *LorebookReferenceSnapshot {
		return &LorebookReferenceSnapshot{SnapshotID: "n", ContractVersion: LorebookReferenceSnapshotContractV1, ConsentState: LorebookConsentActive, ObservationState: LorebookObservationObserved, CompleteSnapshot: true,
			Scope: LorebookReferenceScope{ChatSessionID: "s", CharacterIndex: &index, ChatIndex: &index}, Entries: make([]LorebookReferenceEntryObservation, 1)}
	}
	for name, test := range map[string]struct {
		ok     bool
		change func(*LorebookReferenceSnapshot)
	}{
		"complete":           {true, func(*LorebookReferenceSnapshot) {}},
		"complete and empty": {true, func(s *LorebookReferenceSnapshot) { s.Entries = nil }},
		"revoked, nothing seen": {true, func(s *LorebookReferenceSnapshot) {
			s.ConsentState, s.CompleteSnapshot, s.Scope.ChatIndex = LorebookConsentRevoked, false, nil
		}},
		"partial": {true, func(s *LorebookReferenceSnapshot) {
			s.ObservationState, s.CompleteSnapshot = LorebookObservationPartial, false
		}},
		"unavailable": {true, func(s *LorebookReferenceSnapshot) {
			s.ObservationState, s.CompleteSnapshot, s.Entries = LorebookObservationUnavailable, false, nil
		}},
		"no session":             {false, func(s *LorebookReferenceSnapshot) { s.Scope.ChatSessionID = " " }},
		"no id":                  {false, func(s *LorebookReferenceSnapshot) { s.SnapshotID = " " }},
		"another contract":       {false, func(s *LorebookReferenceSnapshot) { s.ContractVersion = "v2" }},
		"unknown consent":        {false, func(s *LorebookReferenceSnapshot) { s.ConsentState = "" }},
		"observed, not complete": {false, func(s *LorebookReferenceSnapshot) { s.CompleteSnapshot = false }},
		"no character":           {false, func(s *LorebookReferenceSnapshot) { s.Scope.CharacterIndex = nil }},
		"no chat":                {false, func(s *LorebookReferenceSnapshot) { s.Scope.ChatIndex = nil }},
		"partial and complete":   {false, func(s *LorebookReferenceSnapshot) { s.ObservationState = LorebookObservationPartial }},
		"unavailable and complete": {false, func(s *LorebookReferenceSnapshot) {
			s.ObservationState, s.Entries = LorebookObservationUnavailable, nil
		}},
		"unavailable with entries": {false, func(s *LorebookReferenceSnapshot) {
			s.ObservationState, s.CompleteSnapshot = LorebookObservationUnavailable, false
		}},
		"unknown observation": {false, func(s *LorebookReferenceSnapshot) { s.ObservationState = "x" }},
	} {
		item := valid()
		test.change(item)
		if err := ValidateLorebookReferenceSnapshot(item); (err == nil) != test.ok || err != nil && !errors.Is(err, ErrInvalidLorebookReference) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := ValidateLorebookReferenceSnapshot(nil); !errors.Is(err, ErrInvalidLorebookReference) {
		t.Errorf("nothing: %v", err)
	}
}
