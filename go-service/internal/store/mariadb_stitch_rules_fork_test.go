package store

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// The names below are written by the code that saves corrections, field
// origins, relations and voice evidence.
func TestJoinedChatsMoveEveryTurnInJSON(t *testing.T) {
	for _, tc := range []struct{ name, raw, want string }{
		{"a correction", `{"repair_recorded_turn":7,"repair_before":{"source_turn":2,"value":7}}`, `{"repair_before":{"source_turn":12,"value":7},"repair_recorded_turn":17}`},
		{"a restored value", `{"restored_source_turn":4,"evidence_source_turn":3}`, `{"evidence_source_turn":13,"restored_source_turn":14}`},
		{"a field origin", `{"fields":{"/status/coins":{"recorded_turn":3,"source_turn":2}}}`, `{"fields":{"/status/coins":{"recorded_turn":13,"source_turn":12}}}`},
		{"a story clock", `{"anchor_source_turn":5,"previous_source_turn":6}`, `{"anchor_source_turn":15,"previous_source_turn":16}`},
		{"a relation", `{"kg_triples":[{"subject":"a","predicate":"p","valid_from":2,"valid_to":3}]}`, `{"kg_triples":[{"predicate":"p","subject":"a","valid_from":12,"valid_to":13}]}`},
		{"a story date of someone", `{"subject":"a","valid_from":1400}`, `{"subject":"a","valid_from":1400}`},
		{"a year is not a turn", `{"validity":{"valid_from":1400,"valid_to":1410}}`, `{"validity":{"valid_from":1400,"valid_to":1410}}`},
		{"lists of turns", `{"source_turns":[1,0,"2",null,3.5],"source_evidence_turns":[4],"numbers":[1]}`, `{"numbers":[1],"source_evidence_turns":[14],"source_turns":[11,0,"2",null,3.5]}`},
		{"no turn", `{"source_turn":0,"turn_index":-1,"from_turn":"4","to_turn":null,"last_turn":1.5,"first_turn":99999999999999999999}`, `{"first_turn":99999999999999999999,"from_turn":"4","last_turn":1.5,"source_turn":0,"to_turn":null,"turn_index":-1}`},
		{"a new id", `{"source_revision":"old","entity_id":"other","title":"old","list":[{"logical_turn_id":"old"}]}`, `{"entity_id":"other","list":[{"logical_turn_id":"new"}],"source_revision":"new","title":"old"}`},
		{"a large number", `{"id":9007199254740993}`, `{"id":9007199254740993}`},
		{"null", `null`, `null`}, {"a list", `[{"turn_index":1}]`, `[{"turn_index":11}]`}, {"a text", `"turn_index"`, `"turn_index"`},
		{"broken", `{"turn_index":1`, `{"turn_index":1`}, {"empty", ``, ``},
	} {
		if got := sessionStitchJSON(tc.raw, 10, map[string]string{"old": "new"}); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, tc.want)
		}
	}
}

func TestJoinedChatsMoveRelations(t *testing.T) {
	relation := func(id, turn, from, to string) sessionMigrationRow {
		return stitchTestRow(map[string]string{"id": id, "subject": "a", "predicate": "p", "object": "b", "source_turn": turn, "valid_from": from, "valid_to": to})
	}
	open := relation("2", "2", "2", "")
	open.Values["valid_to"] = sessionMigrationCell{}
	rows, segments, err := sessionStitchSnapshot([]string{"old", "now"}, []map[string][]sessionMigrationRow{
		// The end of a relation says nothing about how long the chat is.
		{"chat_logs": {stitchTestRow(map[string]string{"id": "1", "turn_index": "3"})}, "kg_triples": {relation("1", "1", "1", "90")}},
		{"chat_logs": {stitchTestRow(map[string]string{"id": "2", "turn_index": "2"})}, "kg_triples": {open, relation("3", "2", "0", "4")}},
	}, "now", nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []SessionStitchSegment{{SessionID: "old", Ordinal: 1, Offset: 0, ThroughTurn: 3}, {SessionID: "now", Ordinal: 2, Offset: 3, ThroughTurn: 5}}; !reflect.DeepEqual(segments, want) {
		t.Errorf("segments %+v, want %+v", segments, want)
	}
	var got []string
	for _, row := range rows["kg_triples"] {
		got = append(got, row.Values["source_turn"].Text+" "+row.Values["valid_from"].Text+"-"+row.Values["valid_to"].Text)
		if row.Values["chat_session_id"].Text != "now" {
			t.Errorf("a relation stayed in %q", row.Values["chat_session_id"].Text)
		}
	}
	if want := []string{"1 1-90", "5 5-", "5 0-7"}; !reflect.DeepEqual(got, want) {
		t.Errorf("relations %q, want %q", got, want)
	}
	if rows["kg_triples"][1].Values["valid_to"].Valid {
		t.Error("an open relation got an end")
	}
}

// A broken row of any chat stops the join; nothing is joined in part.
func TestJoinedChatsRefuseBrokenRows(t *testing.T) {
	revision := func(values map[string]string) map[string][]sessionMigrationRow {
		all := map[string]string{"id": "1", "turn_index": "1", "source_revision": "r", "lifecycle_state": "active"}
		for key, value := range values {
			all[key] = value
		}
		return map[string][]sessionMigrationRow{"memory_source_revisions": {stitchTestRow(all)}}
	}
	withMemory := func(rows map[string][]sessionMigrationRow) map[string][]sessionMigrationRow {
		rows["memories"] = []sessionMigrationRow{stitchTestRow(map[string]string{"id": "5", "turn_index": "1", "evidence": "seen"})}
		return rows
	}
	committed := map[string]string{"derived_admission_state": "committed", "derived_index_version": MemoryPublicProjectionIndex}
	badOutbox := withMemory(revision(committed))
	badOutbox["memory_vector_outbox"] = []sessionMigrationRow{stitchTestRow(map[string]string{"id": "x", "document_id": "memory:one:5", "source_revision": "r"})}
	rebuilt := 0
	rebuild := func(string, string) string { rebuilt++; return "text" }
	for name, tc := range map[string]struct {
		rows map[string][]sessionMigrationRow
		want string
	}{
		"a queued vector without an id":    {badOutbox, "invalid outbox id"},
		"a result without a hash":          {revision(committed), "contract is incomplete"},
		"the same, with a memory to build": {withMemory(revision(committed)), "contract is incomplete"},
	} {
		rows, segments, err := sessionStitchSnapshot([]string{"one"}, []map[string][]sessionMigrationRow{tc.rows}, "one", rebuild)
		if err == nil || !strings.Contains(err.Error(), tc.want) || rows != nil || segments != nil {
			t.Errorf("%s: %v %v %v", name, rows, segments, err)
		}
	}
	if rebuilt != 0 {
		t.Errorf("%d texts were built from broken results", rebuilt)
	}
}

// A memory without a queued vector gets one from its result, or a delete when
// it has no public text. Without a source or a builder it gets none.
func TestJoinedChatsBuildMissingVectors(t *testing.T) {
	rows := func() map[string][]sessionMigrationRow {
		return map[string][]sessionMigrationRow{
			"memory_source_revisions": {stitchTestRow(map[string]string{"id": "1", "turn_index": "1", "source_revision": "r", "lifecycle_state": "active"})},
			"memories":                {stitchTestRow(map[string]string{"id": "5", "turn_index": "1", "evidence": "seen"}), stitchTestRow(map[string]string{"id": "6", "turn_index": "2"})},
		}
	}
	for name, tc := range map[string]struct {
		rebuild func(string, string) string
		want    []string
	}{
		"a text":     {func(_, evidence string) string { return evidence }, []string{"upsert"}},
		"no text":    {func(string, string) string { return " \n" }, []string{"delete"}},
		"no builder": {nil, nil},
	} {
		got, _, err := sessionStitchSnapshot([]string{"one"}, []map[string][]sessionMigrationRow{rows()}, "now", tc.rebuild)
		if err != nil {
			t.Fatal(name, err)
		}
		var operations []string
		for _, row := range got["memory_vector_outbox"] {
			operations = append(operations, row.Values["operation"].Text)
			if row.Values["document_id"].Text != "memory:now:5" || row.Values["source_revision"].Text != "r" || row.Values["status"].Text != "completed" {
				t.Errorf("%s: %+v", name, row.Values)
			}
		}
		if !reflect.DeepEqual(operations, tc.want) {
			t.Errorf("%s: %q, want %q", name, operations, tc.want)
		}
	}
}

func TestJoinedRowsKeepTheLatestValue(t *testing.T) {
	row := func(id, name string) sessionMigrationRow {
		return stitchTestRow(map[string]string{"id": id, "entity_type": "person", "name": name})
	}
	out := sessionStitchRows{rows: map[string][]sessionMigrationRow{"entities": {row("1", "a"), row("2", "b"), row("3", "a")}}, aliases: map[string]map[string]string{}}
	out.keepLatest("entities", "entity_type", "name")
	if len(out.rows["entities"]) != 2 || out.rows["entities"][0].Values["id"].Text != "2" || out.rows["entities"][1].Values["id"].Text != "3" {
		t.Errorf("kept %+v", out.rows["entities"])
	}
	if want := map[string]string{"1": "3", "2": "2", "3": "3"}; !reflect.DeepEqual(out.aliases["entities"], want) {
		t.Errorf("aliases %v, want %v", out.aliases["entities"], want)
	}
	// A table nobody knows is left as it is.
	out.rows["unknown"] = []sessionMigrationRow{row("1", "a"), row("2", "a")}
	out.keepLatest("unknown", "name")
	if len(out.rows["unknown"]) != 2 || out.aliases["unknown"] != nil {
		t.Errorf("changed an unknown table: %+v %v", out.rows["unknown"], out.aliases["unknown"])
	}
}

func TestJoinedInputGroups(t *testing.T) {
	row := func(details string) sessionMigrationRow {
		return stitchTestRow(map[string]string{"event_type": "source_acceptance_transition", "details_json": details})
	}
	got := sessionStitchInputGroupAliases([]sessionMigrationRow{
		row(`{"logical_turn_id":"g","user_logical_turn_ids":["a","","a","b"]}`), row(`{"logical_turn_id":"","user_logical_turn_ids":["x"]}`), row(`{broken`), row(``),
	}, nil)
	if want := map[string][]string{"g": {"a", "b"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	if got := sessionStitchInputGroupAliases(nil, nil); got == nil || len(got) != 0 {
		t.Errorf("no rows: %v", got)
	}
}

func TestJoinedOffsetOfANote(t *testing.T) {
	for note, want := range map[string]int{
		`{"current_offset":4,"segments":[{"session_id":"a"}]}`: 4, `{"current_offset":4}`: -1, `{"current_offset":4,"segments":[]}`: -1, `x`: -1, ``: -1, `null`: -1,
	} {
		got, ok := sessionStitchCurrentOffset(note)
		if !ok {
			got = -1
		}
		if got != want {
			t.Errorf("%q: %d, want %d", note, got, want)
		}
	}
}

var ruleTestTime = time.Date(2026, 12, 29, 1, 0, 0, 0, time.UTC)
