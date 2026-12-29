package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func openFixture(t *testing.T, tables map[string]string) *fixtureStore {
	t.Helper()
	dir := t.TempDir()
	for name, rows := range tables {
		if err := os.WriteFile(filepath.Join(dir, name+".ndjson"), []byte(rows), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	st, err := NewFixtureStoreFromExportDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return st.(*fixtureStore)
}

// columnOf is the name of the column of a field: SourceMessageIDsJSON is
// source_message_ids_json.
func columnOf(field string) string {
	field = strings.NewReplacer("IDs", "Ids", "JSON", "Json", "ID", "Id", "KG", "Kg").Replace(field)
	return strings.ToLower(regexp.MustCompile(`(.)([A-Z])`).ReplaceAllString(field, "${1}_$2"))
}

// exportedRow is a row with a different value in every column of a type, and
// the value that has to come out of it.
func exportedRow(row reflect.Value) map[string]any {
	columns := map[string]any{"_row_checksum": "x", "a_newer_column": "ignored"}
	for i := range row.NumField() {
		if !row.Type().Field(i).IsExported() {
			continue
		}
		field, column := row.Field(i), columnOf(row.Type().Field(i).Name)
		switch value := field.Interface().(type) {
		case string:
			field.SetString("text of " + column)
			columns[column] = field.String()
		case int, int64:
			field.SetInt(9007199254740993 + int64(i)) // More than a float64 can hold.
			columns[column] = field.Int()
		case float64:
			field.SetFloat(float64(i) + 0.25)
			columns[column] = field.Float()
		case bool:
			field.SetBool(true)
			columns[column] = true
		case time.Time:
			value = time.Date(2026, 1, 2, 3, 4, i, 123456000, time.UTC)
			field.Set(reflect.ValueOf(value))
			columns[column] = value.Format(time.RFC3339Nano)
		}
	}
	return columns
}

func checkFixtureTable[T any](t *testing.T, table string, loaded func(*fixtureStore) []T, notExported ...string) {
	t.Helper()
	var want T
	columns := exportedRow(reflect.ValueOf(&want).Elem())
	for _, name := range notExported {
		reflect.ValueOf(&want).Elem().FieldByName(name).SetZero()
		delete(columns, columnOf(name))
	}
	line, err := json.Marshal(columns)
	if err != nil {
		t.Fatal(err)
	}
	got := loaded(openFixture(t, map[string]string{table: "{\"_export_meta\":{}}\n\n" + string(line) + "\n"}))
	if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Errorf("%s:\n got %+v\nwant %+v", table, got, want)
	}
}

func TestFixtureStoreLoadsEveryColumn(t *testing.T) {
	checkFixtureTable(t, "chat_logs", func(f *fixtureStore) []ChatLog { return f.chatLogs })
	checkFixtureTable(t, "effective_input_logs", func(f *fixtureStore) []EffectiveInput { return f.effectiveInputs })
	checkFixtureTable(t, "memories", func(f *fixtureStore) []Memory { return f.memories }, "Similarity")
	checkFixtureTable(t, "direct_evidence_records", func(f *fixtureStore) []DirectEvidence { return f.evidence })
	checkFixtureTable(t, "kg_triples", func(f *fixtureStore) []KGTriple { return f.kgTriples })
	checkFixtureTable(t, "audit_logs", func(f *fixtureStore) []AuditLog { return f.auditLogs })
	checkFixtureTable(t, "critic_feedback", func(f *fixtureStore) []CriticFeedback { return f.criticFeedback })
	checkFixtureTable(t, "character_events", func(f *fixtureStore) []CharacterEvent { return f.characterEvents })
	checkFixtureTable(t, "storylines", func(f *fixtureStore) []Storyline { return f.storylines })
	checkFixtureTable(t, "world_rules", func(f *fixtureStore) []WorldRule { return f.worldRules })
	checkFixtureTable(t, "session_active_scopes", func(f *fixtureStore) []SessionActiveScope { return f.sessionActiveScopes })
	checkFixtureTable(t, "character_states", func(f *fixtureStore) []CharacterState { return f.characterStates })
	checkFixtureTable(t, "active_states", func(f *fixtureStore) []ActiveState { return f.activeStates })
	checkFixtureTable(t, "canonical_state_layers", func(f *fixtureStore) []CanonicalStateLayer { return f.canonicalStateLayers })
	checkFixtureTable(t, "episode_summaries", func(f *fixtureStore) []EpisodeSummary { return f.episodeSummaries })
	checkFixtureTable(t, "guidance_plan_states", func(f *fixtureStore) []GuidancePlanState { return f.guidancePlanStates })

	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	threads := openFixture(t, map[string]string{"pending_threads": `{"id":1,"chat_session_id":"s","title":"promise","thread_type":"vow","details_json":"{}","confidence":0.7,"last_seen_turn":9,"source_turn":4,"status":"open","owner":"a","target":"b","resolution_note":"n","pinned":true,"suppressed":true,"user_corrected":true,"created_at":"2026-01-02T03:04:05Z","updated_at":"2026-01-02T03:04:05Z"}`}).pendingThreads
	want := PendingThread{ID: 1, ChatSessionID: "s", ThreadKey: "promise", Description: "promise", Title: "promise", Status: "open", CreatedTurn: 4, SourceTurn: 4,
		ResolvedTurn: 9, LastSeenTurn: 9, Priority: 70, Confidence: 0.7, HookType: "vow", ThreadType: "vow", HookMetadataJSON: "{}", DetailsJSON: "{}",
		Owner: "a", Target: "b", ResolutionNote: "n", Pinned: true, Suppressed: true, UserCorrected: true, CreatedAt: at, UpdatedAt: at}
	if len(threads) != 1 || !reflect.DeepEqual(threads[0], want) {
		t.Errorf("pending_threads:\n got %+v\nwant %+v", threads, want)
	}
}

func TestFixtureStoreReadsUnexpectedValues(t *testing.T) {
	field := func(value string) map[string]any {
		var row map[string]any
		decoder := json.NewDecoder(strings.NewReader(`{"f":` + value + `}`))
		decoder.UseNumber()
		if err := decoder.Decode(&row); err != nil {
			t.Fatal(err)
		}
		return row
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, tc := range []struct {
		value  string
		text   string
		number int64
		float  float64
		yes    bool
		time   time.Time
	}{
		{value: `null`},
		{value: `""`},
		{value: `"abc"`, text: "abc"},
		{value: `"7"`, text: "7", number: 7, float: 7},
		{value: `"1"`, text: "1", number: 1, float: 1, yes: true},
		{value: `"TRUE"`, text: "TRUE", yes: true},
		{value: `"-2.5"`, text: "-2.5", number: -2, float: -2.5},
		{value: `1`, text: "1", number: 1, float: 1, yes: true},
		{value: `0`, text: "0"},
		{value: `-3`, text: "-3", number: -3, float: -3, yes: true},
		{value: `3.0`, text: "3.0", number: 3, float: 3, yes: true},
		{value: `1000000`, text: "1000000", number: 1000000, float: 1000000, yes: true},
		{value: `9223372036854775807`, text: "9223372036854775807", number: math.MaxInt64, float: math.MaxInt64, yes: true},
		{value: `1e30`, text: "1e30", float: 1e30, yes: true}, // Fits no int64.
		{value: `"NaN"`, text: "NaN"},
		{value: `true`, text: "true", yes: true},
		{value: `false`, text: "false"},
		{value: `{"b":[1,"x"],"a":null}`, text: `{"a":null,"b":[1,"x"]}`},
		{value: `[]`, text: `[]`},
		{value: `"2026-01-02T03:04:05Z"`, text: "2026-01-02T03:04:05Z", time: at},
		{value: `"2026-01-02 12:04:05"`, text: "2026-01-02 12:04:05", time: at}, // Without a zone it is Korean time.
		{value: `"2026-01-02 12:04:05.500000"`, text: "2026-01-02 12:04:05.500000", time: at.Add(500 * time.Millisecond)},
		{value: `"2026-13-02"`, text: "2026-13-02"},
	} {
		row := field(tc.value)
		if got := stringField(row, "f"); got != tc.text {
			t.Errorf("text of %s = %q, want %q", tc.value, got, tc.text)
		}
		if got := int64Field(row, "f"); got != tc.number {
			t.Errorf("number of %s = %d, want %d", tc.value, got, tc.number)
		}
		if got := floatField(row, "f"); got != tc.float {
			t.Errorf("float of %s = %v, want %v", tc.value, got, tc.float)
		}
		if got := boolField(row, "f"); got != tc.yes {
			t.Errorf("bool of %s = %v, want %v", tc.value, got, tc.yes)
		}
		if got := timeField(row, "f"); !got.Equal(tc.time) {
			t.Errorf("time of %s = %v, want %v", tc.value, got, tc.time)
		}
	}
	if stringField(nil, "f") != "" || intField(nil, "f") != 0 || floatField(nil, "f") != 0 || boolField(nil, "f") || !timeField(nil, "f").IsZero() {
		t.Error("a row without the column is not empty")
	}
}

func TestFixtureStoreRefusesWhatItCannotRead(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "chat_logs.ndjson")
	write := func(text string) {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("")
	for path, want := range map[string]string{"": "requires export dir", "  ": "requires export dir", file: "is not a directory", filepath.Join(dir, "none"): "stat export dir"} {
		if st, err := NewFixtureStoreFromExportDir(path); st != nil || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v %v", path, st, err)
		}
	}
	for text, want := range map[string]string{
		"{\"id\":1}\n{\"id\":2":             "parse chat_logs.ndjson line 2", // Cut off.
		"[1]":                               "parse chat_logs.ndjson line 1",
		"null":                              "parse chat_logs.ndjson line 1",
		"{\"id\":1} {\"id\":2}":             "parse chat_logs.ndjson line 1",
		strings.Repeat("x", 16*1024*1024+1): "scan chat_logs.ndjson",
	} {
		write(text)
		if st, err := NewFixtureStoreFromExportDir(dir); st != nil || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.30q: %v %v", text, st, err)
		}
	}
	if err := loadNDJSONTable("no\x00name", nil); err == nil || !strings.Contains(err.Error(), "fixture store open") {
		t.Errorf("a file that cannot be opened: %v", err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(file, 0o700); err != nil {
		t.Fatal(err)
	}
	if st, err := NewFixtureStoreFromExportDir(dir); st != nil || err == nil {
		t.Errorf("a folder in place of a file: %v %v", st, err)
	}
}

func TestFixtureStoreWritesNothing(t *testing.T) {
	f := &fixtureStore{}
	for i := range reflect.TypeOf(f).NumMethod() {
		name := reflect.TypeOf(f).Method(i).Name
		if !regexp.MustCompile("^(Save|Delete|Upsert)").MatchString(name) {
			continue
		}
		method := reflect.ValueOf(f).Method(i)
		in := []reflect.Value{reflect.ValueOf(context.Background())}
		for i := 1; i < method.Type().NumIn(); i++ {
			in = append(in, reflect.Zero(method.Type().In(i))) // Also nil is refused.
		}
		if err := method.Call(in)[0].Interface(); err != ErrNotEnabled {
			t.Errorf("%s: %v", name, err)
		}
	}
	if !reflect.DeepEqual(f, &fixtureStore{}) {
		t.Errorf("something was written: %+v", f)
	}
}

func idsOf[T any](rows []T) string {
	ids := []string{}
	for _, row := range rows {
		ids = append(ids, strconv.FormatInt(reflect.ValueOf(row).FieldByName("ID").Int(), 10))
	}
	return strings.Join(ids, " ")
}

// Every list keeps to its filters, limit and order.
func TestFixtureStoreLists(t *testing.T) {
	ctx := context.Background()
	f := openFixture(t, map[string]string{
		"chat_logs": `{"id":3,"chat_session_id":"b","turn_index":1,"created_at":"2026-01-01T00:00:00Z"}
{"id":2,"chat_session_id":"a","turn_index":2,"created_at":"2026-01-03T00:00:00Z"}
{"id":4,"chat_session_id":"a","turn_index":1,"created_at":"2026-01-02T00:00:00Z"}
{"id":1,"chat_session_id":"a","turn_index":1}`,
		"memories": `{"id":3,"chat_session_id":"b","turn_index":1,"created_at":"2026-01-05T00:00:00Z"}
{"id":2,"chat_session_id":"a","turn_index":2}
{"id":4,"chat_session_id":"a","turn_index":1}
{"id":1,"chat_session_id":"a","turn_index":1}`,
		"kg_triples": `{"id":2,"chat_session_id":"c","created_at":"2026-01-05T00:00:00Z"}
{"id":1,"chat_session_id":"a"}`,
		"direct_evidence_records": `{"id":2,"chat_session_id":"a"}
{"id":1,"chat_session_id":"a"}
{"id":3,"chat_session_id":"b"}`,
		"audit_logs": `{"id":1,"chat_session_id":"a","event_type":"x"}
{"id":2,"chat_session_id":"a","event_type":"y"}
{"id":3,"chat_session_id":"a","event_type":"x"}
{"id":4,"chat_session_id":"b","event_type":"x"}`,
		"critic_feedback": `{"id":1,"chat_session_id":"a","target_type":"memory","target_id":5}
{"id":2,"chat_session_id":"a","target_type":"memory","target_id":6}
{"id":3,"chat_session_id":"a","target_type":"turn","target_id":5}
{"id":4,"chat_session_id":"b","target_type":"memory","target_id":5}`,
		"character_events": `{"id":1,"chat_session_id":"a","character_name":"Ann"}
{"id":2,"chat_session_id":"a","character_name":"Bo"}
{"id":3,"chat_session_id":"b","character_name":"Ann"}`,
		"storylines": `{"id":2,"chat_session_id":"a"}
{"id":1,"chat_session_id":"a"}
{"id":3,"chat_session_id":"b"}`,
		"character_states": `{"id":1,"chat_session_id":"a","character_name":"Ann","turn_index":1}
{"id":2,"chat_session_id":"a","character_name":"Ann","turn_index":4}
{"id":3,"chat_session_id":"a","character_name":"Ann","turn_index":4}
{"id":4,"chat_session_id":"b","character_name":"Bo","turn_index":9}`,
		"pending_threads": `{"id":1,"chat_session_id":"a","status":"open","source_turn":1}
{"id":2,"chat_session_id":"a","status":"paused","source_turn":3}
{"id":3,"chat_session_id":"a","status":"resolved","source_turn":3}
{"id":4,"chat_session_id":"a","status":"open","source_turn":0,"pinned":1}
{"id":5,"chat_session_id":"b","status":"open","source_turn":9}
{"id":6,"chat_session_id":"a","status":"open","source_turn":3}`,
		"active_states": `{"id":2,"chat_session_id":"a","state_type":"scene"}
{"id":1,"chat_session_id":"a","state_type":"mood"}
{"id":3,"chat_session_id":"b","state_type":"scene"}`,
		"canonical_state_layers": `{"id":2,"chat_session_id":"a","layer_type":"scene"}
{"id":1,"chat_session_id":"a","layer_type":"mood"}
{"id":3,"chat_session_id":"b","layer_type":"scene"}`,
		"episode_summaries": `{"id":1,"chat_session_id":"a","from_turn":1,"to_turn":5}
{"id":2,"chat_session_id":"a","from_turn":6,"to_turn":10}
{"id":3,"chat_session_id":"a","from_turn":11,"to_turn":15}
{"id":4,"chat_session_id":"a","from_turn":12,"to_turn":15}
{"id":5,"chat_session_id":"b","from_turn":1,"to_turn":99}`,
		"effective_input_logs":  `{"id":7,"chat_session_id":"a","turn_index":2}`,
		"guidance_plan_states":  `{"id":8,"chat_session_id":"a"}`,
		"session_active_scopes": `{"id":9,"chat_session_id":"a","active_scope":"root"}`,
	})
	check := func(what, got string, err error, want string) {
		t.Helper()
		if err != nil || got != want {
			t.Errorf("%s = %q %v, want %q", what, got, err, want)
		}
	}
	turns := func(from, to int) string {
		logs, _ := f.ListChatLogs(ctx, "a", from, to)
		memories, _ := f.ListMemories(ctx, "a", from, to)
		return idsOf(logs) + "/" + idsOf(memories)
	}
	check("turns: all", turns(0, 0), nil, "1 4 2/1 4 2")
	check("turns: from 2", turns(2, 0), nil, "2/2")
	check("turns: to 1", turns(0, 1), nil, "1 4/1 4")
	check("turns: backwards", turns(2, 1), nil, "/")
	check("turns: negative", turns(-5, -1), nil, "1 4 2/1 4 2")
	all, err := f.ListChatLogs(ctx, "", 0, 0)
	check("logs of all sessions", idsOf(all), err, "1 4 2 3")
	unknown, err := f.ListChatLogs(ctx, "nobody", 0, 0)
	if unknown == nil {
		t.Error("an unknown session gives nil, not an empty list")
	}
	check("logs of an unknown session", idsOf(unknown), err, "")
	evidence, err := f.ListEvidence(ctx, "a")
	check("evidence", idsOf(evidence), err, "1 2")
	triples, err := f.ListKGTriples(ctx, "")
	check("triples", idsOf(triples), err, "1 2")
	storylines, err := f.ListStorylines(ctx, "a")
	check("storylines", idsOf(storylines), err, "1 2")
	states, err := f.ListCharacterStates(ctx, "a")
	check("character states", idsOf(states), err, "3 2 1")

	for _, tc := range []struct {
		event string
		limit int
		ids   string
		count int
	}{{"", 0, "3 2 1", 3}, {" ", -1, "3 2 1", 3}, {"x", 0, "3 1", 2}, {"x", 1, "3", 2}, {"none", 5, "", 0}} {
		logs, err := f.ListAuditLogs(ctx, "a", tc.event, tc.limit)
		check("audit logs "+tc.event, idsOf(logs), err, tc.ids)
		if count, err := f.CountAuditLogs(ctx, "a", tc.event); err != nil || count != tc.count {
			t.Errorf("audit logs %q counted %d %v, want %d", tc.event, count, err, tc.count)
		}
	}
	for _, tc := range []struct {
		target string
		id     int64
		ids    string
	}{{"", 0, "1 2 3"}, {"memory", 0, "1 2"}, {"memory", 5, "1"}, {"", 5, "1 3"}, {"memory", -1, "1 2"}, {"none", 0, ""}} {
		feedback, err := f.ListCriticFeedback(ctx, "a", tc.target, tc.id)
		check("feedback "+tc.target, idsOf(feedback), err, tc.ids)
	}
	for name, want := range map[string]string{"": "1 2", "Bo": "2", "ann": ""} {
		events, err := f.ListCharacterEvents(ctx, "a", name)
		check("events of "+name, idsOf(events), err, want)
	}
	for status, want := range map[string]string{"": "4 6 2 1", "open": "4 6 1", "resolved": "3", "all": "4 6 3 2 1", "none": ""} {
		threads, err := f.ListPendingThreads(ctx, "a", status)
		check("threads "+status, idsOf(threads), err, want)
	}
	for kind, want := range map[string]string{"": "1 2", "scene": "2", "none": ""} {
		active, err := f.ListActiveStates(ctx, "a", kind)
		check("active states "+kind, idsOf(active), err, want)
		layers, err := f.ListCanonicalStateLayers(ctx, "a", kind)
		check("layers "+kind, idsOf(layers), err, want)
	}
	for _, tc := range []struct {
		limit, from, to int
		ids             string
	}{{0, 0, 0, "4 3 2 1"}, {1, 0, 0, "4"}, {-1, 0, 0, "4 3 2 1"}, {0, 6, 0, "4 3 2"}, {0, 0, 5, "1"}, {0, 5, 6, "2 1"}, {0, 16, 0, ""}} {
		episodes, err := f.ListEpisodeSummaries(ctx, "a", tc.limit, tc.from, tc.to)
		check(fmt.Sprintf("episodes %+v", tc), idsOf(episodes), err, tc.ids)
	}

	input, err := f.GetEffectiveInput(ctx, "a", 2)
	state, stateErr := f.GetCharacterState(ctx, "a", "Ann")
	plan, planErr := f.GetGuidancePlanState(ctx, "a")
	scope, scopeErr := f.GetActiveScope(ctx, "a")
	episode, episodeErr := f.GetEpisodeSummary(ctx, 2)
	if err := errors.Join(err, stateErr, planErr, scopeErr, episodeErr); err != nil {
		t.Fatal(err)
	}
	if input.ID != 7 || state.ID != 3 || plan.ID != 8 || scope.ID != 9 || episode.ID != 2 {
		t.Errorf("found %d %d %d %d %d", input.ID, state.ID, plan.ID, scope.ID, episode.ID)
	}
	_, err = f.GetEffectiveInput(ctx, "a", 3)
	_, stateErr = f.GetCharacterState(ctx, "b", "Ann")
	_, planErr = f.GetGuidancePlanState(ctx, "b")
	_, scopeErr = f.GetActiveScope(ctx, "b")
	_, episodeErr = f.GetEpisodeSummary(ctx, 0)
	for i, err := range []error{err, stateErr, planErr, scopeErr, episodeErr} {
		if err != ErrNotFound {
			t.Errorf("missing %d: %v", i, err)
		}
	}

	stats, err := f.Stats(ctx)
	if err != nil || stats != (StatsResult{ChatLogs: 4, Memories: 4, KgTriples: 2}) {
		t.Errorf("stats %+v %v", stats, err)
	}
	day := func(n int) time.Time { return time.Date(2026, 1, n, 0, 0, 0, 0, time.UTC) }
	sessions, err := f.ListSessions(ctx)
	if want := []SessionSummary{ // The latest first, then by name.
		{ChatSessionID: "b", ChatLogsCount: 1, MemoriesCount: 1, LastActivity: day(5)},
		{ChatSessionID: "c", KGTriplesCount: 1, LastActivity: day(5)},
		{ChatSessionID: "a", ChatLogsCount: 3, MemoriesCount: 3, KGTriplesCount: 1, LastActivity: day(3)},
	}; err != nil || !reflect.DeepEqual(sessions, want) {
		t.Errorf("sessions %+v %v", sessions, err)
	}
	if pack, err := f.GetResumePack(ctx, "a", ""); pack != nil || err != nil {
		t.Errorf("resume pack %+v %v", pack, err)
	}
}

func TestFixtureStoreInheritedWorldRules(t *testing.T) {
	f := openFixture(t, map[string]string{
		"world_rules": `{"id":1,"chat_session_id":"a","scope":"root","category":"law","key":"b"}
{"id":2,"chat_session_id":"a","scope":"root","category":"law","key":"a"}
{"id":3,"chat_session_id":"a","scope":"root","category":"art","key":"z"}
{"id":4,"chat_session_id":"a","scope":"root","category":"zoo","key":"z","pinned":true}
{"id":5,"chat_session_id":"a","scope":"root","category":"law","key":"a"}
{"id":6,"chat_session_id":"a","scope":"root","category":"art","key":"a","suppressed":true}
{"id":7,"chat_session_id":"a","scope":"region","scope_name":" north ","category":"law","key":"a"}
{"id":8,"chat_session_id":"a","scope":"region","scope_name":"south","category":"law","key":"a"}
{"id":9,"chat_session_id":"a","scope":"region","category":"law","key":"a"}
{"id":10,"chat_session_id":"a","scope":"nonsense","category":"law","key":"a"}
{"id":11,"chat_session_id":"b","scope":"root","category":"law","key":"a"}`,
		"session_active_scopes": `{"id":1,"chat_session_id":"a","active_scope":"region","scope_name":"north"}`,
	})
	for _, tc := range []struct{ session, scope, name, want string }{
		{"a", "root", "", "4 3 2 5 1"},
		{"a", "region", "north", "7 4 3 2 5 1"},
		{"a", " region ", " north", "7 4 3 2 5 1"},
		{"a", "region", "", "9 4 3 2 5 1"},
		{"a", "", "", "7 4 3 2 5 1"},      // The saved scope.
		{"a", "", "south", "8 4 3 2 5 1"}, // The saved scope, another place.
		{"b", "", "", "11"},               // Nothing saved: root.
	} {
		rules, err := f.ListInheritedWorldRules(context.Background(), tc.session, tc.scope, tc.name)
		if got := idsOf(rules); err != nil || got != tc.want {
			t.Errorf("%+v: %q %v", tc, got, err)
		}
	}
}
