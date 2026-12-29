package store

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestReplaceCoverageSnapshot(t *testing.T) {
	snapshot := func() *SessionReferenceCoverageSnapshot {
		return &SessionReferenceCoverageSnapshot{BindingID: "b", ContractVersion: "v", ContextHash: "c", InventoryHash: "i", SnapshotHash: " new ", FieldCount: 1}
	}
	field := SessionReferenceCoverageField{FieldKey: "k", WorkID: "w", ContinuityID: "c", ReferenceKind: "entity", SourceID: "e", FieldName: "name", FieldValue: "x"}
	for name, tc := range map[string]struct {
		hash     string // of the snapshot that is there
		snapshot *SessionReferenceCoverageSnapshot
		field    SessionReferenceCoverageField
		changed  bool
		wrong    bool
	}{
		"the first": {"", snapshot(), field, true, false}, "changed": {"old", snapshot(), field, true, false}, "the same": {"new", snapshot(), field, false, false},
		"a field without a key": {"old", snapshot(), SessionReferenceCoverageField{}, false, true},
	} {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		rows := sqlmock.NewRows([]string{"h", "r"})
		if tc.hash != "" {
			rows.AddRow(tc.hash, 3)
		}
		mock.ExpectBegin()
		mock.ExpectQuery("FROM session_reference_coverage_snapshots").WithArgs("b").WillReturnRows(rows)
		if tc.hash != "new" {
			if tc.hash == "" {
				mock.ExpectExec("INSERT INTO session_reference_coverage_snapshots").WithArgs("b", "v", "c", "i", "new", 0, 1, 0, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
			} else {
				mock.ExpectExec("UPDATE session_reference_coverage_snapshots").WithArgs("v", "c", "i", "new", 0, 1, 0, sqlmock.AnyArg(), "b", 3).WillReturnResult(sqlmock.NewResult(0, 1))
			}
			mock.ExpectExec("DELETE FROM session_reference_coverage_fields").WithArgs("b").WillReturnResult(sqlmock.NewResult(0, 1))
			insert := mock.ExpectPrepare("INSERT INTO session_reference_coverage_fields")
			if !tc.wrong {
				insert.ExpectExec().WithArgs("b", "k", "w", "c", "entity", "e", "name", "x", "", sqlmock.AnyArg(), false, sqlmock.AnyArg(), false, "eligible").WillReturnResult(sqlmock.NewResult(0, 1))
			}
		}
		if tc.changed {
			mock.ExpectCommit()
		} else {
			mock.ExpectRollback()
		}
		changed, err := (&mariadbStore{db: db}).ReplaceSessionReferenceCoverageSnapshot(t.Context(), tc.snapshot, []SessionReferenceCoverageField{tc.field})
		if changed != tc.changed || errors.Is(err, ErrInvalidReference) != tc.wrong || !tc.wrong && err != nil {
			t.Errorf("%s: %v %v", name, changed, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		db.Close()
	}
	for _, bad := range []*SessionReferenceCoverageSnapshot{nil, {}, {BindingID: "b", ContractVersion: "v", ContextHash: "c", InventoryHash: "i", SnapshotHash: " "}} {
		if changed, err := (&mariadbStore{}).ReplaceSessionReferenceCoverageSnapshot(t.Context(), bad, nil); changed || !errors.Is(err, ErrInvalidReference) {
			t.Errorf("%+v: %v %v", bad, changed, err)
		}
	}
}

func TestPreciseMemorySearchText(t *testing.T) {
	for _, tc := range []struct {
		item *PreciseMemoryUnit
		want string
	}{
		{nil, ""}, {&PreciseMemoryUnit{}, ""}, {&PreciseMemoryUnit{PayloadJSON: "{", Kind: " fact "}, "kind: fact"},
		{&PreciseMemoryUnit{Kind: "fact", Subtype: "x", EvidenceExcerpt: " said ", PayloadJSON: `{"value":["a",1],"claim":true,"target":null,"subject":"Mira","unknown":"no","domain":3,"event":" "}`},
			"kind: fact\nsubtype: x\nsubject: Mira\nclaim: true\ndomain: 3\nvalue: [\"a\",1]\nsource: said"},
	} {
		if got := PreciseMemorySemanticText(tc.item); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

func TestCharacterFieldOrigins(t *testing.T) {
	fields := map[string]map[string]any{"/a": {"x": 1}, "/a/b": {"x": 2}}
	for pointer, want := range map[string]map[string]any{"/a/b": {"x": 2}, "/a/b/c/d": {"x": 2}, "/a/z": {"x": 1}, "/z": nil, "": nil, "plain": nil} {
		if got := CharacterFieldProvenanceForPath(fields, pointer); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %v, want %v", pointer, got, want)
		}
	}
	if got := CharacterStateFieldValues(CharacterState{StatusJSON: "calm", AppearanceJSON: `{"a/b":{"c~d":1},"e":{},"f":[1]}`}); !reflect.DeepEqual(got, map[string]any{"/status": "calm", "/appearance/a~1b/c~0d": 1.0, "/appearance/e": map[string]any{}, "/appearance/f": []any{1.0}}) {
		t.Errorf("values %v", got)
	}
	if got := BuildCharacterFieldProvenanceFromHistory(nil); got != "" {
		t.Errorf("no history: %q", got)
	}
	built := DecodeCharacterFieldProvenance(BuildCharacterFieldProvenanceFromHistory([]CharacterState{
		{ID: 1, TurnIndex: 2, ChatSessionID: "s", StatusJSON: `{"mood":"sad","coins":1}`}, {ID: 2, TurnIndex: 2, ChatSessionID: "s", StatusJSON: `{"mood":"calm","coins":1}`},
		{ID: 3, TurnIndex: 5, ChatSessionID: "s", StatusJSON: `{"mood":"calm","coins":2}`, FieldProvenanceJSON: `{"fields":{"/status/coins":{"source_turn":4,"claim_scope":"belief"}}}`},
	}))
	if mood := built["/status/mood"]; mood["source_turn"] != 2.0 || mood["recorded_turn"] != 2.0 || mood["source_session_id"] != "s" {
		t.Errorf("mood %v", mood)
	}
	if coins := built["/status/coins"]; coins["source_turn"] != 4.0 || coins["recorded_turn"] != 5.0 || coins["claim_scope"] != "belief" {
		t.Errorf("coins %v", coins)
	}
}

func TestSmallMigrationRules(t *testing.T) {
	for status, fine := range map[string]bool{"copied": true, "alternate_key": true, "": false, "Copied": false} {
		if err := sessionMigrationCheckRowStatus(status); (err == nil) != fine {
			t.Errorf("status %q: %v", status, err)
		}
	}
	for operation, want := range map[string]string{SessionMigrationProofOperationResume: "current_state_revalidation_" + SessionMigrationProofOperationResume, "": "", "other": ""} {
		if got, ok := sessionMigrationCurrentProofPhase(operation); got != want || ok != (want != "") {
			t.Errorf("%q: %q %v", operation, got, ok)
		}
	}
	if _, ok := sessionMigrationCanonicalLorebookScopeIdentity("{"); ok {
		t.Error("a broken scope has an identity")
	}
	one, _ := sessionMigrationCanonicalLorebookScopeIdentity(`{"chat_session_id":"a"}`)
	if two, ok := sessionMigrationCanonicalLorebookScopeIdentity(` {"chat_session_id":"b"} `); !ok || one != two {
		t.Errorf("the session changes the identity: %q %q", one, two)
	}
	for name, unsafe := range map[string]bool{"chat_logs2": false, "Chat": true, "a b": true, "a`": true, "한": true} {
		func() {
			defer func() {
				if got := recover() != nil; got != unsafe {
					t.Errorf("%q: refused %v, want %v", name, got, unsafe)
				}
			}()
			if got := sessionMigrationQuoteIdentifier(name); got != "`"+name+"`" {
				t.Errorf("%q became %q", name, got)
			}
		}()
	}
	if got := sessionMigrationUniqueSortedIDs([]string{"b", "", "a", "b"}); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("ids %q", got)
	}
	rows := []sessionMigrationRow{stitchTestRow(map[string]string{"id": "1"})}
	for _, tc := range []struct {
		table  string
		policy string
		rows   []sessionMigrationRow
		want   string
		state  string
	}{
		{"x", SessionMigrationPolicyRetainAudit, rows, "is not empty", ""}, {"x", SessionMigrationPolicyRetainAudit, nil, "", "verified_retain_audit"},
		{"x", SessionMigrationPolicyRegenerate, rows, "was mutated", ""}, {"x", SessionMigrationPolicyRegenerate, nil, "", "verified_regenerate"},
		{"x", SessionMigrationPolicyDeleteAfterVerified, rows, "was mutated", ""}, {"memory_vector_outbox", SessionMigrationPolicyDeleteAfterVerified, rows, "", "verified_delete_pending"},
		{"x", "forget", nil, "unsupported policy", ""},
	} {
		got, err := sessionMigrationEvaluateArtifactParity(SessionMigrationManifestEntry{Table: tc.table, Policy: tc.policy}, SessionMigrationExecutionPlan{}, nil, tc.rows, "", "", newSessionMigrationKeyMaps())
		if (err == nil) != (tc.want == "") || !strings.Contains(errorText(err), tc.want) || got.ParityState != tc.state {
			t.Errorf("%s %s with %d rows: %+v %v", tc.table, tc.policy, len(tc.rows), got, err)
		}
	}
	ids := SessionMigrationSemanticReferencePlan{Column: "ids", Kind: SessionMigrationSemanticJSONIDArray}
	empty := sessionMigrationRow{Values: map[string]sessionMigrationCell{}}
	for text, want := range map[string]int{"[1,2]": 2, "[]": 0, " ": 0, "{": 1} {
		if got := sessionMigrationSemanticReferenceValueCount(stitchTestRow(map[string]string{"ids": text}), ids); got != want {
			t.Errorf("%q refers to %d rows, want %d", text, got, want)
		}
	}
	filled := stitchTestRow(map[string]string{"ids": "[1]"})
	for name, pair := range map[string][2]sessionMigrationRow{"no source": {empty, filled}, "no target": {filled, empty}, "not copied": {filled, filled}} {
		if got := sessionMigrationVerifiedSemanticReferenceCount(pair[0], pair[1], ids, newSessionMigrationKeyMaps()); got != 0 {
			t.Errorf("%s: %d references count as verified", name, got)
		}
	}
}

func TestMigrationMemoryAliases(t *testing.T) {
	var extraction map[string]any
	if err := json.Unmarshal([]byte(`{
		"characters":["Mira"," mira ","",3], "places":"Harbor",
		"archive_hint":{"wing":"East","room":4},
		"entities":[{"name":"Mira","role":"guard","aliases":["The Wall"]},{},7],
		"storylines":{"name":"Storm","ignored":"x"},
		"protected_secrets":[{"owner":"Ann","subject":["Key"],"knowledge_scope":{"known_by":["Bob"],"nobody":["Eve"]}}],
		"character_identity_accuracy":[{"alias_name":"Fox","knowledge_scope":{"revealed_to":"Cid"}}],
		"kg_triples":[{"subject":"Mira","predicate":"guards","object":"Harbor","knowledge_scope":{"known_by":["Dan"]}}],
		"world_rules":"broken"
	}`), &extraction); err != nil {
		t.Fatal(err)
	}
	want := []string{"Mira", "Harbor", "East", "guard", "The Wall", "guards", "Storm", "Ann", "Key", "Bob", "Fox", "Cid"}
	if got := sessionMigrationMemoryAliases(extraction); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if got := sessionMigrationMemoryAliases(nil); len(got) != 0 {
		t.Errorf("of nothing: %q", got)
	}
}
