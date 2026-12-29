package store

import (
	"reflect"
	"strings"
	"testing"
)

func TestMigrationVectorRules(t *testing.T) {
	row := sessionMigrationTestRow
	turns := &SessionMigrationVectorPlan{ContextTurnColumns: []string{"a", "b"}}
	zero := &SessionMigrationVectorPlan{ContextTurnColumns: []string{"a", "b"}, ContextTurnZeroValid: true}
	for _, c := range []struct {
		plan  *SessionMigrationVectorPlan
		row   map[string]string
		turn  int
		known bool
	}{
		{nil, map[string]string{"a": "3"}, 0, false}, {&SessionMigrationVectorPlan{}, map[string]string{"a": "3"}, 0, false},
		{turns, nil, 0, false}, {turns, map[string]string{"a": "0"}, 0, false}, {zero, map[string]string{"a": "0"}, 0, true}, {zero, map[string]string{"a": "-1"}, 0, false},
		{turns, map[string]string{"a": "3", "b": "5"}, 5, true}, {turns, map[string]string{"a": "5", "b": "3"}, 5, true}, {turns, map[string]string{"b": "3"}, 3, true},
	} {
		if turn, known := sessionMigrationVectorContextTurn(c.plan, row(c.row)); turn != c.turn || known != c.known {
			t.Errorf("%+v with %v: %d, %v", c.plan, c.row, turn, known)
		}
	}

	for text, want := range map[string]bool{"1": true, " TRUE ": true, "yes": true, "on": true, "0": false, "": false, "false": false, "2": false} {
		if got := sessionMigrationCellBool(sessionMigrationCell{Valid: true, Text: text}); got != want {
			t.Errorf("%q is %v", text, got)
		}
	}
	if sessionMigrationCellBool(sessionMigrationCell{Text: "1"}) || sessionMigrationCellInt(sessionMigrationCell{Text: "4"}) != 0 || !sessionMigrationCellNonPositive(sessionMigrationCell{Text: "4"}) {
		t.Error("a cell without a value counted")
	}

	evidence := map[string]string{"evidence_text": "x"}
	with := func(base map[string]string, column, value string) map[string]string {
		out := map[string]string{column: value}
		for k, v := range base {
			if k != column {
				out[k] = v
			}
		}
		return out
	}
	precise := map[string]string{"lifecycle_state": " Active ", "admission_state": "admitted", "review_state": "accepted", "visibility": "public"}
	for _, c := range []struct {
		kind string
		row  map[string]string
		want bool
	}{
		{"", nil, true}, {"unknown", nil, false},
		{"active_direct_evidence", evidence, true}, {"active_direct_evidence", nil, false}, {"active_direct_evidence", with(evidence, "tombstoned", "1"), false},
		{"active_direct_evidence", with(evidence, "repair_needed", "1"), false}, {"active_direct_evidence", with(evidence, "superseded_by_id", "3"), false}, {"active_direct_evidence", with(evidence, "superseded_by_id", "0"), true},
		{"active_direct_evidence", with(evidence, "evidence_kind", "perspective_scoped_turn_excerpt"), false},
		{"active_world_rule", map[string]string{"k": "v"}, true}, {"active_world_rule", map[string]string{"k": " "}, false}, {"active_world_rule", map[string]string{"k": "v", "suppressed": "1"}, false},
		{"active_precise_memory", with(precise, "lifecycle_state", "invalidated"), false}, {"active_precise_memory", with(precise, "visibility", "private"), false},
	} {
		if got := sessionMigrationVectorRowEligible(&SessionMigrationVectorPlan{Eligibility: c.kind, TextFormat: "plain", TextColumns: []string{"k"}}, row(c.row)); got != c.want {
			t.Errorf("%q with %v: %v", c.kind, c.row, got)
		}
	}

	for _, c := range []struct {
		format string
		row    map[string]string
		want   string
	}{
		{"unknown", map[string]string{"a": "x"}, ""}, {"plain", map[string]string{"a": " x ", "b": "y"}, "x\ny"}, {"world_rule", map[string]string{"b": "y"}, "y"}, {"kg_triple", nil, ""},
		{"direct_evidence", nil, ""}, {"direct_evidence", map[string]string{"evidence_kind": "k", "evidence_text": "x", "source_turn_end": "4"}, "kind: k\nx\nturns: 0-4 anchor:0"},
		{"direct_evidence", map[string]string{"turn_anchor": "2"}, "turns: 0-0 anchor:2"},
	} {
		if got := sessionMigrationVectorDocumentText(&SessionMigrationVectorPlan{TextFormat: c.format, TextColumns: []string{"a", "b"}}, row(c.row)); got != c.want {
			t.Errorf("%s with %v: %q, want %q", c.format, c.row, got, c.want)
		}
	}

	plan := SessionMigrationExecutionPlan{Vector: &SessionMigrationVectorPlan{Tier: "tier", IDColumn: "id", EmbeddingColumn: "e", TextFormat: "plain", TextColumns: []string{"a"}, SchemaVersion: "v1", ContextTurnColumns: []string{"turn"}}}
	source, target := map[string]string{"id": "1"}, map[string]string{"id": "9", "a": "x", "e": " [1] ", "turn": "4"}
	want := SessionMigrationVectorDocument{ID: "tier:t:9", MigrationID: 6, Tier: "tier", ChatSessionID: "t", ContextTurnIndex: 4, ContextTurnKnown: true, SourceTable: "zz", SourceRowID: "1", SchemaVersion: "v1", DocumentText: "x", EmbeddingJSON: "[1]", MigratedFromSessionID: "s"}
	if got, ok := sessionMigrationExpectedVectorDocument(6, "zz", plan, row(source), row(target), "s", "t"); !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, ok)
	}
	unsearched, ineligible := plan, plan
	unsearched.Vector, ineligible.Vector = &SessionMigrationVectorPlan{Unsearched: true}, &SessionMigrationVectorPlan{Eligibility: "x"}
	for name, c := range map[string]struct {
		plan           SessionMigrationExecutionPlan
		source, target map[string]string
	}{
		"no vectors": {SessionMigrationExecutionPlan{}, source, target}, "never searched": {unsearched, source, target}, "not eligible": {ineligible, source, target},
		"no text": {plan, source, with(target, "a", " ")}, "no key": {plan, source, with(target, "id", " ")}, "no source key": {plan, nil, target},
	} {
		if got, ok := sessionMigrationExpectedVectorDocument(6, "zz", c.plan, row(c.source), row(c.target), "s", "t"); ok || !reflect.DeepEqual(got, SessionMigrationVectorDocument{}) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// migrationMaps knows memories 1→11 and 2→12 and revision r→R.
func migrationMaps(t *testing.T) *sessionMigrationKeyMaps {
	t.Helper()
	maps := newSessionMigrationKeyMaps()
	for _, pair := range [][4]string{{"memories", "id", "1", "11"}, {"memories", "id", "2", "12"}, {"memories", "id", "3", "x"}, {"memory_source_revisions", "source_revision", "r", "R"},
		{"entity_identities", "stable_entity_id", "e", "E"}, {"pending_threads", "id", "5", "15"}, {"zz", "id", "1", "91"}, {"zz", "gen", "g", "G"}} {
		if err := maps.put(pair[0], pair[1], pair[2], pair[3]); err != nil {
			t.Fatal(err)
		}
	}
	return maps
}

func TestMigrationKeyMaps(t *testing.T) {
	maps := migrationMaps(t)
	if err := maps.put("memories", "id", "1", "11"); err != nil {
		t.Errorf("the same pair again: %v", err)
	}
	if err := maps.put("memories", "id", "1", "99"); errorText(err) != `session migration row-map mismatch for memories.id source "1"` {
		t.Errorf("another copy of a row: %v", err)
	}
	if err := maps.put("memories", "id", "9", "11"); errorText(err) != `session migration row-map target collision for memories.id target "11"` {
		t.Errorf("a copy of two rows: %v", err)
	}
	if got, ok := maps.target("memories", "id", "9"); ok || got != "" {
		t.Errorf("a refused pair was kept: %q", got)
	}
	ids := SessionMigrationArtifactReference{"memories", "id"}
	for _, c := range []struct {
		raw       string
		inverse   bool
		want, err string
	}{
		{"[1, 2]", false, "[11,12]", ""}, {"[11]", true, "[1]", ""}, {"[]", false, "[]", ""}, {" null ", false, "[]", ""},
		{"{}", false, "", "invalid numeric ID array"}, {"[0]", false, "", "invalid referenced ID 0"}, {"[7]", false, "", `no row map for memories.id="7"`}, {"[3]", false, "", `mapped ID "x" is not positive numeric`},
	} {
		got, err := sessionMigrationRemapJSONIDArray(c.raw, ids, maps, c.inverse)
		if got != c.want || !strings.HasPrefix(errorText(err), c.err) || (err == nil) != (c.err == "") {
			t.Errorf("%s: %q, %v", c.raw, got, err)
		}
	}
	revision := SessionMigrationArtifactReference{"memory_source_revisions", "source_revision"}
	for _, c := range []struct {
		raw     string
		maps    *sessionMigrationKeyMaps
		inverse bool
		want    string
	}{
		{`{"source_revision":"r","n":9007199254740993}`, maps, false, `{"n":9007199254740993,"source_revision":"R"}`}, {`{"source_revision":"R"}`, maps, true, `{"source_revision":"r"}`},
		{`{"source_revision":"q"}`, maps, false, `{"source_revision":"q"}`}, {`{"source_revision":"r"}`, nil, false, `{"source_revision":"r"}`}, {`{"source_revision":7}`, maps, false, `{"source_revision":7}`},
		{`{}`, maps, false, `{}`}, {"null", maps, false, "null"}, {"[1]", maps, false, "[1]"}, {"broken", maps, false, "broken"},
	} {
		if got := sessionMigrationRemapSourceRevisionJSON(c.raw, revision, c.maps, c.inverse); got != c.want {
			t.Errorf("%s: %s, want %s", c.raw, got, c.want)
		}
	}
}

func TestMigrationSemanticReferences(t *testing.T) {
	maps := migrationMaps(t)
	kinds := map[string]SessionMigrationSemanticReferencePlan{
		"ids":      {Kind: SessionMigrationSemanticJSONIDArray, References: map[string]SessionMigrationArtifactReference{"default": {"memories", "id"}}},
		"typed":    {Kind: SessionMigrationSemanticTypedArtifactID, TypeColumn: "type", References: map[string]SessionMigrationArtifactReference{"m": {"memories", "id"}}},
		"prefixed": {Kind: SessionMigrationSemanticPrefixedID, ReferenceType: "m", References: map[string]SessionMigrationArtifactReference{"m": {"memories", "id"}}},
		"revision": {Kind: SessionMigrationSemanticSourceRevisionJSON, References: map[string]SessionMigrationArtifactReference{"default": {"memory_source_revisions", "source_revision"}}},
		"entity":   {Kind: SessionMigrationSemanticBodyTrackingEntity},
		"body":     {Kind: SessionMigrationSemanticBodyTrackingJSON},
		"other":    {Kind: "other"},
	}
	const repaired = `{"repair_artifacts":[1,{"table":"x"},{"id":"5","table":"pending_threads"},{"id":5,"table":"pending_threads"}],"repair_before":{"value_json":"{\"subject_entity_id\":\"%s\"}"},"source_revision":"%s","subject_entity_id":"%s"}`
	fill := func(ids ...string) string {
		out := repaired
		for _, id := range ids {
			out = strings.Replace(out, "%s", id, 1)
		}
		return out
	}
	for _, c := range []struct {
		kind, value, more string // more is the type or the status key.
		want, err         string
		count             int
	}{
		{"ids", "[1,2]", "", "[11,12]", "", 2}, {"ids", "null", "", "[]", "", 0}, {"ids", "[7]", "", "", `semantic reference c: no row map for memories.id="7"`, 0}, {"ids", " ", "", " ", "", 0},
		{"typed", "1", " m ", "11", "", 1}, {"typed", "1", "x", "", `semantic reference c has unsupported type "x"`, 0}, {"typed", "7", "m", "", `semantic reference c has no row map for memories.id="7"`, 0},
		{"prefixed", "m:1", "", "m:11", "", 1}, {"prefixed", "x:1", "", "", "semantic reference c must use m: prefix", 0}, {"prefixed", "m:7", "", "", `semantic reference c has no row map for memories.id="7"`, 0},
		{"revision", `{"source_revision":"r"}`, "", `{"source_revision":"R"}`, "", 1}, {"revision", `{}`, "", `{}`, "", 0},
		{"entity", "e", "body_tracking", "E", "", 1}, {"entity", "e", "mood", "e", "", 0}, {"entity", "unknown", "body_tracking", "unknown", "", 1},
		{"body", `{"subject_entity_id":"e"}`, "body_tracking", `{"subject_entity_id":"E"}`, "", 1}, {"body", `{"subject_entity_id":"e"}`, "mood", `{"subject_entity_id":"e"}`, "", 0}, {"body", "null", "body_tracking", "null", "", 0},
		{"other", "1", "", "", `unsupported semantic reference kind "other"`, 0},
	} {
		plan := kinds[c.kind]
		plan.Column = "c"
		all := SessionMigrationExecutionPlan{SemanticReferences: []SessionMigrationSemanticReferencePlan{{Column: "nothing", Kind: "other"}, plan}}
		source := sessionMigrationTestRow(map[string]string{"c": c.value, "type": c.more, "status_key": c.more})
		target := sessionMigrationTestRow(map[string]string{"c": c.value, "type": c.more, "status_key": c.more})
		err := sessionMigrationRemapSemanticReferences(all, source, &target, maps)
		if errorText(err) != c.err {
			t.Errorf("%s %s: %v, want %q", c.kind, c.value, err, c.err)
		}
		if err != nil || strings.TrimSpace(c.value) == "" {
			continue
		}
		if got := target.Values["c"].Text; got != c.want {
			t.Errorf("%s %s became %s, want %s", c.kind, c.value, got, c.want)
		}
		// The copy, taken back, is what the source says.
		back, ok := sessionMigrationNormalizeSemanticReference(all, target, "c", target.Values["c"].Text, maps)
		if canonical := sessionMigrationCanonicalSemanticSourceValue(all, "c", c.value, source); !ok || back != canonical {
			t.Errorf("%s %s: taken back %s (%v), the source is %s", c.kind, c.value, back, ok, canonical)
		}
		if got := sessionMigrationVerifiedSemanticReferenceCount(source, target, plan, maps); got != c.count {
			t.Errorf("%s %s: %d references, want %d", c.kind, c.value, got, c.count)
		}
	}
	for _, c := range []struct{ kind, value, more string }{{"ids", "[99]", ""}, {"typed", "11", "x"}, {"typed", "99", "m"}, {"prefixed", "x:11", ""}, {"prefixed", "m:99", ""}, {"other", "1", ""}} {
		plan := kinds[c.kind]
		plan.Column = "c"
		all := SessionMigrationExecutionPlan{SemanticReferences: []SessionMigrationSemanticReferencePlan{plan}}
		if got, ok := sessionMigrationNormalizeSemanticReference(all, sessionMigrationTestRow(map[string]string{"type": c.more}), "c", c.value, maps); ok {
			t.Errorf("%s %s was taken back as %q", c.kind, c.value, got)
		}
	}
	all := SessionMigrationExecutionPlan{SemanticReferences: []SessionMigrationSemanticReferencePlan{{Column: "c", Kind: SessionMigrationSemanticJSONIDArray}}}
	for column, want := range map[string]string{"c": "broken", "d": "broken"} {
		if got := sessionMigrationCanonicalSemanticSourceValue(all, column, "broken"); got != want {
			t.Errorf("%s: %q", column, got)
		}
	}

	// Repairs of the body state name rows of other tables.
	mapped, count := sessionMigrationRemapBodyTrackingJSON(fill("e", "r", "e"), maps, false, true)
	if want := strings.Replace(fill("E", "r", "E"), `"id":5,`, `"id":15,`, 1); mapped != want || count != 3 {
		t.Errorf("%d references: %s, want %s", count, mapped, want)
	}
	if back, count := sessionMigrationRemapBodyTrackingJSON(mapped, maps, true, true); back != fill("e", "r", "e") || count != 3 {
		t.Errorf("taken back, %d references: %s", count, back)
	}
	if same, count := sessionMigrationRemapBodyTrackingJSON(fill("e", "r", "e"), nil, false, true); same != fill("e", "r", "e") || count != 3 {
		t.Errorf("without a copy, %d references: %s", count, same)
	}
}

func TestMigrationPreparedRows(t *testing.T) {
	direct := SessionMigrationManifestEntry{Table: "zz", SessionColumn: "s", Direct: true, Policy: SessionMigrationPolicyCopy}
	plan := SessionMigrationExecutionPlan{Table: "zz", Columns: []string{"id", "s", "gen", "fk"}, PrimaryKey: []string{"id"}, PrimaryKeyMode: SessionMigrationKeyUUID,
		GeneratedKeys: []SessionMigrationGeneratedKeyPlan{{"gen", "uuid"}}, ForeignKeys: []SessionMigrationForeignKeyPlan{{Column: "fk", ReferenceTable: "memories", ReferenceColumn: "id"}, {Column: "later", ReferenceTable: "zz", ReferenceColumn: "id", Deferred: true}}}
	source := map[string]string{"id": "1", "s": "old", "gen": "g", "fk": "1", "later": "8", "text": "x"}
	got, err := sessionMigrationPrepareRow(direct, plan, sessionMigrationTestRow(source), "new", migrationMaps(t))
	want := sessionMigrationTestRow(map[string]string{"id": "91", "s": "new", "gen": "G", "fk": "11", "text": "x"})
	want.Values["later"] = sessionMigrationCell{}
	if err != nil || !reflect.DeepEqual(got.target, want) || !reflect.DeepEqual(got.source, sessionMigrationTestRow(source)) ||
		!reflect.DeepEqual(got.deferred, []sessionMigrationDeferredFK{{Table: "zz", PrimaryKey: "id", Column: "later", SourceValue: "8", Reference: plan.ForeignKeys[1]}}) {
		t.Errorf("got %+v, %v", got, err)
	}
	two := plan
	two.PrimaryKey = []string{"id", "s"}
	scopes := direct
	scopes.Table = "lorebook_reference_scopes"
	revisions := direct
	revisions.Table = "memory_source_revisions"
	auto := SessionMigrationExecutionPlan{PrimaryKey: []string{"id"}, PrimaryKeyMode: SessionMigrationKeyAutoIncrement}
	broken := auto
	broken.SemanticReferences = []SessionMigrationSemanticReferencePlan{{Column: "s", Kind: "x"}}
	for want, c := range map[string]struct {
		entry SessionMigrationManifestEntry
		plan  SessionMigrationExecutionPlan
		row   map[string]string
	}{
		"copy table zz has unsupported composite primary key":                                {direct, two, source},
		"source primary key id is empty":                                                     {direct, plan, map[string]string{"id": " "}},
		"precomputed primary key map missing":                                                {direct, plan, map[string]string{"id": "7"}},
		"generated key map missing for gen":                                                  {direct, plan, map[string]string{"id": "1", "gen": "x"}},
		`FK fk has no row map for memories.id="7"`:                                           {direct, plan, map[string]string{"id": "1", "fk": "7"}},
		`unsupported semantic reference kind "x"`:                                            {direct, broken, map[string]string{"id": "1", "s": "a"}},
		"lorebook_reference_scopes scope_identity_json is empty":                             {scopes, auto, map[string]string{"id": "1"}},
		"lorebook_reference_scopes scope_identity_json: unexpected end of JSON input":        {scopes, auto, map[string]string{"id": "1", "scope_identity_json": "{"}},
		"session migration committed derived result is invalid":                              {revisions, auto, map[string]string{"id": "1", "derived_result_hash": "h", "derived_result_json": "null"}},
		"session migration committed derived result contract is incomplete":                  {revisions, auto, map[string]string{"id": "1", "derived_admission_state": "committed"}},
		"session migration committed derived result hash does not match its source revision": {revisions, auto, map[string]string{"id": "1", "derived_result_hash": "h", "derived_result_json": "{}", "source_revision": "r", "derived_admission_version": "d", "derived_extractor_version": "e", "derived_index_version": "i"}},
	} {
		if got, err := sessionMigrationPrepareRow(c.entry, c.plan, sessionMigrationTestRow(c.row), "new", migrationMaps(t)); errorText(err) != want || !reflect.DeepEqual(got, sessionMigrationPreparedRow{}) {
			t.Errorf("got %+v, %v; want %q", got, err, want)
		}
	}

	// Links are counted when the copy points to the copy of the same row.
	entry := direct
	rows := func(rows ...map[string]string) (out []sessionMigrationRow) {
		for _, row := range rows {
			out = append(out, sessionMigrationTestRow(row))
		}
		return out
	}
	maps := migrationMaps(t)
	sources := rows(map[string]string{"id": "1", "fk": "1"}, map[string]string{"id": "7", "fk": "2"})
	for _, c := range []struct {
		target map[string]string
		want   int
	}{{map[string]string{"id": "91", "fk": "11"}, 1}, {map[string]string{"id": "91", "fk": "12"}, 0}, {map[string]string{"id": "91"}, 0}, {map[string]string{"id": "92", "fk": "11"}, 0}, {map[string]string{"id": "91", "fk": "99"}, 0}} {
		if got := sessionMigrationVerifiedFKValueCount(sources, rows(c.target), entry, plan, maps); got != c.want {
			t.Errorf("%v: %d links", c.target, got)
		}
	}
	if got := sessionMigrationVerifiedFKValueCount(sources[1:], rows(map[string]string{"id": "91", "fk": "11"}), entry, plan, maps); got != 0 {
		t.Errorf("a copy of an unknown row has %d links", got)
	}
	if sessionMigrationVerifiedFKValueCount(sources, sources, entry, two, maps) != 0 || sessionMigrationMappedRowCount(sources, "zz", two, maps) != 0 || sessionMigrationMappedRowCount(sources, "zz", plan, maps) != 1 {
		t.Error("counted rows wrongly")
	}
}

func TestMigrationDeterministicKeys(t *testing.T) {
	kept := sessionMigrationExecutionPlansV1
	defer func() { sessionMigrationExecutionPlansV1 = kept }()
	entry := SessionMigrationManifestEntry{Table: "zz", SessionColumn: "s", Direct: true, Policy: SessionMigrationPolicyCopy}
	other := entry
	other.Policy = SessionMigrationPolicyRegenerate
	run := func(plan SessionMigrationExecutionPlan, entry SessionMigrationManifestEntry, rows ...map[string]string) (*sessionMigrationKeyMaps, error) {
		sessionMigrationExecutionPlansV1 = map[string]SessionMigrationExecutionPlan{"zz": plan}
		source := []sessionMigrationRow{}
		for _, row := range rows {
			source = append(source, sessionMigrationTestRow(row))
		}
		maps := newSessionMigrationKeyMaps()
		return maps, sessionMigrationPrecomputeDeterministicKeys([]SessionMigrationManifestEntry{entry}, map[string][]sessionMigrationRow{"zz": source}, "new", maps)
	}
	bySession := SessionMigrationExecutionPlan{PrimaryKey: []string{"s"}}
	byID := SessionMigrationExecutionPlan{PrimaryKey: []string{"id"}, PrimaryKeyMode: SessionMigrationKeyUUID, GeneratedKeys: []SessionMigrationGeneratedKeyPlan{{"gen", "uuid"}}}
	if maps, err := run(bySession, entry, map[string]string{"s": "old"}); err != nil || maps.forward["zz.s"]["old"] != "new" {
		t.Errorf("a key that is the session: %v, %v", maps.forward, err)
	}
	maps, err := run(byID, entry, map[string]string{"id": "1", "gen": "g"}, map[string]string{"id": "2", "gen": " "})
	want := map[string]map[string]string{"zz.id": {"1": sessionMigrationDeterministicKey(SessionMigrationKeyUUID, SessionMigrationManifestVersion, "new", "zz", "id", "1"), "2": sessionMigrationDeterministicKey(SessionMigrationKeyUUID, SessionMigrationManifestVersion, "new", "zz", "id", "2")},
		"zz.gen": {"g": sessionMigrationDeterministicUUID(SessionMigrationManifestVersion, "new", "zz", "gen", "g")}}
	if err != nil || !reflect.DeepEqual(maps.forward, want) {
		t.Errorf("got %v, %v; want %v", maps.forward, err, want)
	}
	if maps, err := run(byID, other, map[string]string{"id": "1"}); err != nil || len(maps.forward) != 0 {
		t.Errorf("a table that is not copied: %v, %v", maps.forward, err)
	}
	for want, c := range map[string]struct {
		plan SessionMigrationExecutionPlan
		rows []map[string]string
	}{
		"zz primary key s is empty":                                        {bySession, []map[string]string{{}}},
		"zz primary key id is empty":                                       {byID, []map[string]string{{"id": " "}}},
		`session migration row-map target collision for zz.s target "new"`: {bySession, []map[string]string{{"s": "a"}, {"s": "b"}}},
	} {
		if _, err := run(c.plan, entry, c.rows...); errorText(err) != want {
			t.Errorf("got %v, want %q", err, want)
		}
	}
}

func TestMigrationProjections(t *testing.T) {
	revisions := []sessionMigrationRow{sessionMigrationTestRow(map[string]string{"source_revision": "r", "lifecycle_state": "active", "derived_admission_state": "committed", "derived_index_version": MemoryPublicProjectionIndex, "turn_index": "4"}),
		sessionMigrationTestRow(map[string]string{"source_revision": " ", "lifecycle_state": "active", "derived_admission_state": "committed", "derived_index_version": MemoryPublicProjectionIndex})}
	document := func(change func(map[string]any)) string {
		value := map[string]any{"ID": "memory:s:1", "Tier": "memory", "ChatSessionID": "s", "SourceTable": "memories", "SourceRowID": "1", "SchemaVersion": "memory.v2", "DocumentText": " x ", "Metadata": map[string]any{"index_identity": MemoryPublicProjectionIndex}}
		if change != nil {
			change(value)
		}
		return jsonOf(t, value)
	}
	outbox := func(changes ...string) sessionMigrationRow {
		row := map[string]string{"id": "7", "document_id": "memory:s:1", "source_revision": "r", "contract_version": MemoryVectorOutboxContract, "status": "completed", "operation": "upsert", "document_json": document(nil)}
		for i := 0; i < len(changes); i += 2 {
			row[changes[i]] = changes[i+1]
		}
		return sessionMigrationTestRow(row)
	}
	upsert := sessionMigrationMemoryProjectionOperation{OutboxID: 7, Operation: "upsert", DocumentText: "x", SourceTurn: 4, SourceRevision: "r"}
	remove := sessionMigrationMemoryProjectionOperation{OutboxID: 9, Operation: "delete", SourceTurn: 4, SourceRevision: "r"}
	for _, c := range []struct {
		rows []sessionMigrationRow
		want map[string]sessionMigrationMemoryProjectionOperation
	}{
		{nil, map[string]sessionMigrationMemoryProjectionOperation{}},
		{[]sessionMigrationRow{outbox(), outbox("id", "6", "operation", "delete"), outbox("document_id", "evidence:s:1"), outbox("id", "99", "source_revision", "old")}, map[string]sessionMigrationMemoryProjectionOperation{"memory:s:1": upsert}},
		{[]sessionMigrationRow{outbox(), outbox("id", "9", "operation", " DELETE ")}, map[string]sessionMigrationMemoryProjectionOperation{"memory:s:1": remove}},
	} {
		if got, err := sessionMigrationMemoryProjectionOperations(c.rows, revisions, " s "); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("got %+v, %v; want %+v", got, err, c.want)
		}
	}
	const start = "session migration memory public projection "
	bad := map[string][]string{
		start + "has invalid outbox id for memory:s:1":                                           {"id", "0"},
		start + "contract mismatch for memory:s:1":                                               {"contract_version", "x"},
		start + "is stale for memory:s:1; run canonical force reindex before retrying migration": {"status", "stale_rejected"},
		start + `operation "x" is unsupported for memory:s:1`:                                    {"operation", "x"},
		start + "document is invalid for memory:s:1: unexpected end of JSON input":               {"document_json", ""},
	}
	for want, change := range bad {
		if got, err := sessionMigrationMemoryProjectionOperations([]sessionMigrationRow{outbox(change...)}, revisions, "s"); got != nil || errorText(err) != want {
			t.Errorf("got %v, %v; want %q", got, err, want)
		}
	}
	for _, field := range []string{"ID", "Tier", "ChatSessionID", "SourceTable", "SourceRowID", "SchemaVersion", "DocumentText", "Metadata"} {
		row := outbox("document_json", document(func(value map[string]any) { delete(value, field) }))
		if got, err := sessionMigrationMemoryProjectionOperations([]sessionMigrationRow{row}, revisions, "s"); got != nil || errorText(err) != start+"document contract mismatch for memory:s:1" {
			t.Errorf("without %s: %v, %v", field, got, err)
		}
	}

	// A copied memory needs the decision of its own turn.
	memories := SessionMigrationManifestEntry{Table: "memories", SessionColumn: "chat_session_id", Direct: true}
	plan, _ := SessionMigrationExecutionPlanFor("memories")
	row := sessionMigrationPreparedRow{source: sessionMigrationTestRow(map[string]string{"id": "1", "turn_index": "4"}), target: sessionMigrationTestRow(map[string]string{"id": "11", "turn_index": "4", "summary_json": `{"turn_summary":"x"}`})}
	snapshot := func(projections map[string]sessionMigrationMemoryProjectionOperation) *sessionMigrationSnapshot {
		return &sessionMigrationSnapshot{req: SessionMigrationCompleteRequest{SourceSessionID: "s", TargetSessionID: "t"}, migrationID: 6, projections: projections, vectorExpected: map[string]SessionMigrationVectorDocument{}}
	}
	m := snapshot(map[string]sessionMigrationMemoryProjectionOperation{"memory:s:1": upsert})
	if err := m.rowCopied(memories, plan, row); err != nil || m.rowMapCount != 1 || m.vectorExpected["memory:t:11"].SourceTable != "memories" {
		t.Errorf("a public memory: %+v, %v", m.vectorExpected, err)
	}
	m.vectorExpected["memory:t:11"] = SessionMigrationVectorDocument{SourceTable: "other"}
	if err := m.rowCopied(memories, plan, row); errorText(err) != `session migration vector expected ID collision "memory:t:11"` {
		t.Errorf("one vector of two tables: %v", err)
	}
	m = snapshot(map[string]sessionMigrationMemoryProjectionOperation{"memory:s:1": remove})
	if err := m.rowCopied(memories, plan, row); err != nil || len(m.vectorExpected) != 0 {
		t.Errorf("a private memory: %+v, %v", m.vectorExpected, err)
	}
	late := upsert
	late.SourceTurn = 5
	for want, projections := range map[string]map[string]sessionMigrationMemoryProjectionOperation{
		start + "authority is missing for memory:s:1; run canonical force reindex before retrying migration": nil,
		start + "turn mismatch for memory:s:1; run canonical force reindex before retrying migration":        {"memory:s:1": late},
	} {
		if err := snapshot(projections).rowCopied(memories, plan, row); errorText(err) != want {
			t.Errorf("got %v, want %q", err, want)
		}
	}
}
