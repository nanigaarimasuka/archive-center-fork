package store

import (
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSessionMigrationEveryDatabaseValue(t *testing.T) {
	for _, c := range []struct {
		value any
		want  sessionMigrationCell
	}{
		{nil, sessionMigrationCell{}},
		{"", sessionMigrationCell{Valid: true}},
		{"가\x00", sessionMigrationCell{Valid: true, Text: "가\x00"}},
		{[]byte("ab"), sessionMigrationCell{Valid: true, Text: "ab"}},
		{time.Date(2026, 1, 2, 3, 4, 5, 6000, time.UTC), sessionMigrationCell{Valid: true, Text: "2026-01-02 03:04:05.000006"}},
		{time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), sessionMigrationCell{Valid: true, Text: "2026-01-02 03:04:05"}},
		{true, sessionMigrationCell{Valid: true, Text: "1"}},
		{false, sessionMigrationCell{Valid: true, Text: "0"}},
		{int64(math.MinInt64), sessionMigrationCell{Valid: true, Text: "-9223372036854775808"}},
		{int32(-7), sessionMigrationCell{Valid: true, Text: "-7"}},
		{int(8), sessionMigrationCell{Valid: true, Text: "8"}},
		{uint64(math.MaxUint64), sessionMigrationCell{Valid: true, Text: "18446744073709551615"}},
		{uint32(9), sessionMigrationCell{Valid: true, Text: "9"}},
		{uint(10), sessionMigrationCell{Valid: true, Text: "10"}},
		{0.1, sessionMigrationCell{Valid: true, Text: "0.1"}},
		{float32(0.1), sessionMigrationCell{Valid: true, Text: "0.1"}},
	} {
		if got, err := sessionMigrationNormalizeDatabaseValue(c.value); err != nil || got != c.want {
			t.Errorf("%T %v: %+v, %v; want %+v", c.value, c.value, got, err, c.want)
		}
	}
	for _, value := range []any{struct{}{}, []string{"a"}, map[string]any{}, complex(1, 2)} {
		if got, err := sessionMigrationNormalizeDatabaseValue(value); err == nil || got != (sessionMigrationCell{}) {
			t.Errorf("%T became %+v, %v", value, got, err)
		}
	}
}

func TestSessionMigrationColumnDifferences(t *testing.T) {
	for _, c := range []struct {
		name                       string
		actual, expected           []string
		missing, extra, duplicates []string
	}{
		{name: "nothing"},
		{name: "same in another order", actual: []string{"b", " a "}, expected: []string{"a", "b"}},
		{name: "missing", actual: []string{"a"}, expected: []string{"a", "b", "c"}, missing: []string{"b", "c"}},
		{name: "extra", actual: []string{"a", "x"}, expected: []string{"a"}, extra: []string{"x"}},
		{name: "twice in the table", actual: []string{"a", "a", "a"}, expected: []string{"a"}, duplicates: []string{"a"}},
		{name: "twice in the plan", actual: []string{"a"}, expected: []string{"a", "a"}, duplicates: []string{"a"}},
	} {
		missing, extra, duplicates := sessionMigrationColumnSetDiff(c.actual, c.expected)
		if !slices.Equal(missing, c.missing) || !slices.Equal(extra, c.extra) || !slices.Equal(duplicates, c.duplicates) {
			t.Errorf("%s: missing=%v extra=%v duplicates=%v", c.name, missing, extra, duplicates)
		}
	}
}

func TestSessionMigrationMayStart(t *testing.T) {
	manifest := SessionMigrationManifest()
	line := func(turn, role string) sessionMigrationRow {
		return sessionMigrationTestRow(map[string]string{"turn_index": turn, "role": role})
	}
	source := map[string][]sessionMigrationRow{"chat_logs": {line("1", "user")}}
	nulls := sessionMigrationRow{Values: map[string]sessionMigrationCell{}}
	for _, c := range []struct {
		name           string
		source, target map[string][]sessionMigrationRow
		starter        bool
		err            string
	}{
		{name: "no source", err: "source session has no archive data"},
		{name: "empty target", source: source},
		{name: "only the first message", source: source, target: map[string][]sessionMigrationRow{"chat_logs": {line(" 0 ", " Assistant ")}}, starter: true},
		{name: "a user's line", source: source, target: map[string][]sessionMigrationRow{"chat_logs": {line("0", "user")}}, err: "target_session_not_empty"},
		{name: "a later turn", source: source, target: map[string][]sessionMigrationRow{"chat_logs": {line("1", "assistant")}}, err: "target_session_not_empty"},
		{name: "a line without values", source: source, target: map[string][]sessionMigrationRow{"chat_logs": {nulls}}, err: "target_session_not_empty"},
		{name: "two lines", source: source, target: map[string][]sessionMigrationRow{"chat_logs": {line("0", "assistant"), line("0", "assistant")}}, err: "target_session_not_empty"},
		{name: "the first message and a memory", source: source, target: map[string][]sessionMigrationRow{"chat_logs": {line("0", "assistant")}, "memories": {nulls}}, err: "target_session_not_empty"},
	} {
		starter, err := sessionMigrationValidateManifestSnapshots(manifest, c.source, c.target)
		if starter != c.starter || (err == nil) != (c.err == "") || err != nil && !strings.Contains(err.Error(), c.err) {
			t.Errorf("%s: starter=%v err=%v", c.name, starter, err)
		}
	}
	// The error names the first table in the way, and how much is in it.
	_, err := sessionMigrationValidateManifestSnapshots(manifest, source, map[string][]sessionMigrationRow{"memories": {nulls, nulls}, "kg_triples": {nulls}})
	var blocker *SessionMigrationBlockerError
	if !errors.As(err, &blocker) || blocker.Table != "kg_triples" || blocker.Count != 1 || blocker.Phase != "copy_transaction" {
		t.Errorf("blocker=%+v", blocker)
	}
}

func TestSessionMigrationTextValues(t *testing.T) {
	for _, c := range []struct {
		value any
		want  []string
	}{
		{nil, nil}, {7, nil}, {map[string]any{}, nil}, {"  ", nil},
		{" a ", []string{"a"}},
		{[]any{" a ", 1, nil, "", "b"}, []string{"a", "b"}},
		{[]string{" a ", " ", "b"}, []string{"a", "b"}},
	} {
		if got := sessionMigrationStringValues(c.value); !slices.Equal(got, c.want) {
			t.Errorf("%#v: %q, want %q", c.value, got, c.want)
		}
	}
	for raw, want := range map[string]int{"": 0, "null": 0, "[1]": 0, `{"a":`: 0, `{"a":1}`: 1, ` {"a":1,"b":2} `: 2} {
		if got := sessionMigrationJSONMap(raw); len(got) != want {
			t.Errorf("%q: %v", raw, got)
		}
	}
	for text, want := range map[string]bool{
		"": false, "  ": false, "plain turn_summary": false, "{}": false, `{"a":1}`: false,
		`{"Turn_Summary":"x"}`: true, "map[turn_summary:x]": true, `[{"kg_triples":[]}]`: true,
	} {
		if got := sessionMigrationLooksStructuredCriticText(text); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}
