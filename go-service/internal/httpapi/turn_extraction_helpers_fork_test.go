package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func TestKeysMadeFromTexts(t *testing.T) {
	for text, want := range map[string]string{
		" Magic needs a Name! ": "rule_magic_needs_a_name",
		"마법에는 이름이 필요하다":         "rule_마법에는_이름이_필요하다",
		"魔法・Café 3":             "rule_魔法_café_3",
		"がぎ":                    "rule_がぎ",
		"":                      "rule_item",
		"?!":                    "rule_item",
		"__a__":                 "rule_a",
		strings.Repeat("가", 81): "rule_" + strings.Repeat("가", 80),
		strings.Repeat("a", 81): "rule_" + strings.Repeat("a", 80),
	} {
		if got := stableKey("rule", text); got != want {
			t.Errorf("%q: %s, want %s", text, got, want)
		}
	}
	long := strings.Repeat("a", 90)
	keys := map[string]bool{}
	for _, parts := range [][]string{{long, "1"}, {long, "2"}, {long + "1"}, {long, "1", ""}, {}} {
		key := operationKey("repair", parts...)
		if keys[key] || key != operationKey("repair", parts...) || !strings.HasPrefix(key, "repair_") || len(key) != 71 {
			t.Errorf("%d parts: %s", len(parts), key)
		}
		keys[key] = true
	}
}

func TestWorldRulesToSave(t *testing.T) {
	got := worldRuleItemsForSave(fields{
		"world_rules": []any{
			"마법에는 이름이 필요하다", "용은 밤에만 난다", " 용은 밤에만 난다 ", "", nil, fields{}, 7.0,
			fields{"name": "gate", "value": "open"}, fields{"key": "GATE", "value": "Open"}, fields{"key": "gate", "value": "shut"},
			fields{"scope": "room"}, fields{"key": "bare"},
			fields{"description": "It rains", "scope": "Town"}, fields{"summary": "It snows"}, fields{"value_json": "It hails"},
		},
		"world_state": fields{"rules": []any{"용은 밤에만 난다", fields{"key": "gate", "value": "open", "scope": "city"}}},
	})
	want := []any{
		fields{"key": "world_rule_마법에는_이름이_필요하다", "value": "마법에는 이름이 필요하다"},
		fields{"key": "world_rule_용은_밤에만_난다", "value": "용은 밤에만 난다"},
		fields{"key": "world_rule_7", "value": "7"},
		fields{"name": "gate", "value": "open"},
		fields{"key": "gate", "value": "shut"},
		fields{"key": "bare"},
		fields{"key": "world_rule_it_rains", "description": "It rains", "scope": "town"},
		fields{"key": "world_rule_it_snows", "summary": "It snows"},
		fields{"key": "world_rule_it_hails", "value_json": "It hails"},
		fields{"key": "gate", "value": "open", "scope": "region"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rules:\n%s\nwant\n%s", jsonText(t, got), jsonText(t, want))
	}
	for _, none := range []fields{nil, {}, {"world_rules": "x", "world_state": 3}} {
		if got := worldRuleItemsForSave(none); got == nil || len(got) != 0 {
			t.Errorf("%v: %v", none, got)
		}
	}
}

// turnLogs has the rows of a chat, or fails.
type turnLogs struct {
	store.Store
	logs []store.ChatLog
	err  error
}

func (s turnLogs) ListChatLogs(context.Context, string, int, int) ([]store.ChatLog, error) {
	return s.logs, s.err
}

func TestTurnAnAnswerIsSavedAs(t *testing.T) {
	st := turnLogs{logs: []store.ChatLog{{ChatSessionID: "s", TurnIndex: 5}, {ChatSessionID: "s", TurnIndex: 3}, {ChatSessionID: "t", TurnIndex: 9}}}
	for requested, want := range map[int]int{-1: 6, 0: 6, 5: 6, 6: 6, 8: 8} {
		if got := canonicalCompleteTurnIndex(context.Background(), st, "s", requested); got != want {
			t.Errorf("asked for %d: %d, want %d", requested, got, want)
		}
	}
	if got := canonicalCompleteTurnIndex(context.Background(), turnLogs{}, "s", 0); got != 1 {
		t.Errorf("first turn: %d", got)
	}
	var log bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(before)
	if got := canonicalCompleteTurnIndex(context.Background(), turnLogs{err: errBroken}, "s", 4); got != 4 || !strings.Contains(log.String(), "disk full") {
		t.Errorf("unreadable: %d, log %q", got, log.String())
	}
}

func TestLooseValues(t *testing.T) {
	for _, test := range []struct {
		value any
		want  []string
	}{
		{nil, []string{}}, {" ", []string{}}, {" a ", []string{"a"}}, {[]string{" a ", ""}, []string{"a"}}, {[]any{" b ", nil, "", 1000000.0}, []string{"b", "1000000"}}, {3, []string{}},
	} {
		if got := stringsFromAny(test.value); got == nil || !slices.Equal(got, test.want) {
			t.Errorf("texts of %#v: %#v", test.value, got)
		}
	}
	for _, test := range []struct {
		value any
		want  bool
	}{
		{true, true}, {false, false}, {" YES ", true}, {"y", true}, {"1", true}, {"on", true}, {"true", true}, {"no", false}, {"", false},
		{1, true}, {0, false}, {int64(1), true}, {int64(0), false}, {0.5, true}, {0.0, false},
		{json.Number("2"), true}, {json.Number("0"), false}, {json.Number("x"), false}, {nil, false}, {[]any{true}, false},
	} {
		if got := boolFromAny(test.value); got != test.want {
			t.Errorf("%#v is %v", test.value, got)
		}
	}
	for _, test := range []struct {
		value any
		want  int
	}{{3, 3}, {int64(4), 4}, {5.9, 5}, {json.Number("6"), 6}, {json.Number("6.5"), -1}, {" 7 ", 7}, {"x", -1}, {nil, -1}, {true, -1}} {
		if got := intFromAny(test.value, -1); got != test.want {
			t.Errorf("%#v as a whole number: %d", test.value, got)
		}
	}
	for _, test := range []struct {
		value any
		want  float64
	}{{0.5, 0.5}, {float32(0.5), 0.5}, {3, 3}, {int64(4), 4}, {json.Number("6.5"), 6.5}, {json.Number("x"), -1}, {" 7.5 ", 7.5}, {"x", -1}, {nil, -1}} {
		if got := extractionFloatFromAny(test.value, -1); got != test.want {
			t.Errorf("%#v as a number: %v", test.value, got)
		}
	}
	if int64FromMap(fields{"a": 2.0}, "a", 9) != 2 || int64FromMap(nil, "a", 9) != 9 || floatFromMap(fields{"a": 2.5}, "a", 9) != 2.5 || floatFromMap(nil, "a", 9) != 9 {
		t.Error("numbers of an object")
	}
	for _, test := range [][2]float64{{-1, 0}, {0.5, 0.5}, {2, 1}, {math.Inf(1), 1}} {
		if got := clampFloat(test[0], 0, 1); got != test[1] {
			t.Errorf("%v between 0 and 1: %v", test[0], got)
		}
	}
	if extractionFirstNonEmpty(" ", " a ", "b") != "a" || extractionFirstNonEmpty() != "" {
		t.Error("first text")
	}
	if sanitizeKGPart(" a ") != "a" || sanitizeKGPredicate(" b ") != "b" {
		t.Error("parts of a relation")
	}
}

func TestChatCompletionTexts(t *testing.T) {
	for raw, want := range map[string]string{
		`{}`: "", `{"choices":[]}`: "", `{"choices":[null]}`: "",
		`{"choices":[{"message":{"content":"a"},"text":"b"}]}`: "a",
		`{"choices":[{"message":{"content":""},"text":"b"}]}`:  "b",
		`{"choices":[{"message":{"content":["a",{"text":"b"},{"type":" Output_Text ","text":"c"},{"type":"reasoning","text":"d"},{"type":"text"}]}}]}`: "abc",
	} {
		if got := chatCompletionText(parseJSONMap(raw)); got != want {
			t.Errorf("%s: %q", raw, got)
		}
	}
}

func TestEvidenceExcerpts(t *testing.T) {
	const turn = "Mina  opened\nthe gate. Then she left."
	for _, test := range []struct{ excerpt, turn, want string }{
		{" opened the gate ", turn, "opened the gate"}, {"opened\nthe", turn, "opened\nthe"}, {"closed", turn, ""}, {"", turn, ""}, {"a", "", ""}, {"", "", ""},
		{"Mina opened the gate. Then she left.", turn, ""},
		{strings.Repeat("가", 501), strings.Repeat("가", 600), strings.Repeat("가", 500)},
	} {
		if got := sanitizeEvidenceExcerptForTurn(test.excerpt, test.turn); got != test.want {
			t.Errorf("%q: %q", test.excerpt, got)
		}
	}
	for text, want := range map[string]string{
		" a ": "a", "": "", "<thinking>x</analysis>b": "b", "a< Reasoning n=1>x": "a", "a<__filter_complete__>b": "ab", "a\nThinking: x\nb": "a\nb",
	} {
		if got := sanitizeCriticStorageText(text); got != want {
			t.Errorf("%q kept as %q", text, got)
		}
	}
}

func TestRelationshipParticipants(t *testing.T) {
	for value, want := range map[string][]string{"": {}, " Mina ": {"Mina"}, "Mina <-> Rook": {"Mina", "Rook"}, "Mina → ": {"Mina"}, "a/b/c": {"a", "b", "c"}, "a->b&c": {"a", "b&c"}} {
		if got := relationshipPairParts(value); !slices.Equal(got, want) {
			t.Errorf("%q: %q", value, got)
		}
	}
	for raw, want := range map[string][2]string{
		`{"from":"a","to":"b","pair":"c/d"}`:                  {"a", "b"},
		`{"source":"a","target":"b"}`:                         {"a", "b"},
		`{"identity":{"left_entity":"a","right_entity":"b"}}`: {"a", "b"},
		`{"identity":{"source":"a","target":"b"}}`:            {"a", "b"},
		`{"pair":"a/b/c"}`:                                    {"a", "b"},
		`{"identity":{"pair_key":"a|b"}}`:                     {"a", "b"},
		`{"pair":"a","pair_key":"b/c"}`:                       {"a", "b"},
		`{"from":"a","pair":"b"}`:                             {"a", "b"},
		`{"to":"b","pair":"a/c"}`:                             {"a", "b"},
		`{}`:                                                  {"", ""},
	} {
		if left, right := relationshipChangeActors(parseJSONMap(raw)); left != want[0] || right != want[1] {
			t.Errorf("%s: %q and %q", raw, left, right)
		}
	}
	raw := parseJSONMap(`{"mood":"calm","relationship_changes":[{"pair":"Mina/Rook","pair_key":"x","change":"trust","identity":{"pair":"y","pair_key":"z","id":1}},{"from":"{{user}}","to":"Rook"},{"from":"Mina"},null]}`)
	before := jsonText(t, raw)
	want := fields{"mood": "calm", "relationship_changes": []any{fields{"from": "Mina", "to": "Rook", "change": "trust", "identity": fields{"id": 1.0, "left_entity": "Mina", "right_entity": "Rook"}}}}
	if got := sanitizeStateDeltasForParticipant(raw); !reflect.DeepEqual(got, want) || jsonText(t, raw) != before {
		t.Errorf("changes: %s", jsonText(t, got))
	}
	for _, raw := range []any{nil, fields{}, "x", fields{"relationship_changes": []any{}}} {
		if got := sanitizeStateDeltasForParticipant(raw); got == nil || len(got) != 0 {
			t.Errorf("%v: %v", raw, got)
		}
	}
	for name, want := range map[string]string{" Mina ": "Mina", "": "", "<user>": "", "{{char}}": "", "turn_3": ""} {
		if got := sanitizeParticipantActorName(name); got != want {
			t.Errorf("name %q: %q", name, got)
		}
	}
}

func TestStateLayers(t *testing.T) {
	state := normalizeRelationshipStateV2(fields{"bond": "old", "extra": 1})
	if len(state) != 13 || state["bond"] != "old" || state["extra"] != 1 || !reflect.DeepEqual(state["fear"], fields{}) || len(normalizeRelationshipStateV2(nil)) != 12 {
		t.Errorf("relationship: %v", state)
	}
	if got, ok := extractWorldStatePayload(fields{"world_state": fields{"a": 1}, "world_rules": []any{"r"}}); !ok || !reflect.DeepEqual(got, fields{"a": 1}) {
		t.Errorf("own state: %v", got)
	}
	if got, ok := extractWorldStatePayload(fields{"world_rules": []any{"r"}, "region_pressure": 2, "other": 3}); !ok || !reflect.DeepEqual(got, fields{"rules": []any{"r"}, "version": "world_state.v1", "region_pressure": 2}) {
		t.Errorf("state of the rules: %v", got)
	}
	if got, ok := extractWorldStatePayload(nil); ok || got != nil {
		t.Errorf("no state: %v", got)
	}
	for key, want := range map[string]string{"relationship_memory": "relationship_state", "state_deltas": "scene_state", "entities": "entity_state", "world_rules": "world_state", "world_state": "world_state", "x": "x"} {
		if got := mapKeyToCanonicalLayerType(key); got != want {
			t.Errorf("layer of %s: %s", key, got)
		}
	}
	for _, test := range []struct {
		payload    any
		confidence float64
		want       bool
	}{
		{nil, 0.7, true}, {nil, 0.69, false}, {fields{"verification": " Pending "}, 1, false}, {fields{"status": "hold"}, 1, false}, {fields{"promotion_status": "rejected"}, 1, false},
		{fields{"capture_verification": "verified", "status": "hold"}, 1, true},
		{fields{"verified": false}, 1, false}, {fields{"verified": true}, 1, true}, {fields{"verified": " TRUE "}, 1, true}, {fields{"verified": "Verified"}, 1, true}, {fields{"verified": "no"}, 1, false}, {fields{"verified": 0}, 1, true},
	} {
		if got := canonicalStatePromotionAllowed(test.payload, test.confidence); got != test.want {
			t.Errorf("%v at %v: %v", test.payload, test.confidence, got)
		}
	}
	extraction := fields{"relationship_memory": fields{"confidence": 0.4}, "state_deltas": fields{"confidence": 4}, "world_state": fields{"confidence": -1}}
	for key, want := range map[string]float64{"relationship_memory": 0.4, "state_deltas": 1, "entities": 0.7, "world_rules": 0, "world_state": 0, "x": 0.7} {
		if got := extractConfidenceForStateKey(extraction, key); got != want {
			t.Errorf("confidence of %s: %v", key, got)
		}
	}
	for key, want := range map[string]float64{"relationship_memory": 0.7, "state_deltas": 0.7, "world_state": 0.75} {
		if got := extractConfidenceForStateKey(nil, key); got != want {
			t.Errorf("confidence of %s when none is given: %v", key, got)
		}
	}
}

func TestExtractionStringFromAny(t *testing.T) {
	for _, test := range []struct {
		value any
		want  string
	}{
		{nil, ""}, {" a ", " a "}, {true, "true"}, {7, "7"}, {int64(9007199254740993), "9007199254740993"}, {json.Number("1.50"), "1.50"},
		{0.0, "0"}, {-1.5, "-1.5"}, {999999.0, "999999"}, {1000000.0, "1000000"}, {1234567.0, "1234567"}, {0.000001, "0.000001"},
		{2 * time.Second, "2s"}, {[]any{"a", 1}, "[a 1]"},
	} {
		if got := extractionStringFromAny(test.value); got != test.want {
			t.Errorf("%#v: %q, want %q", test.value, got, test.want)
		}
	}
}
