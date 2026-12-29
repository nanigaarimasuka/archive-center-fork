package store

import (
	"reflect"
	"testing"
)

func TestManualEditsOfACharacter(t *testing.T) {
	type edit = CharacterManualFieldEdit
	principles := []string{"speech_style", "principles"}
	principle := func(key string) map[string]any { return map[string]any{"principle_key": key} }
	voice := func(list string) CharacterState {
		return CharacterState{SpeechStyleJSON: `{"principles":` + list + `}`}
	}
	for name, test := range map[string]struct {
		before, after CharacterState
		want          []edit
		merged        CharacterState // before with the edits
	}{
		"nothing changed": {CharacterState{StatusJSON: `{"a":1, "b":[]}`}, CharacterState{StatusJSON: `{"b":[],"a":1}`}, nil, CharacterState{StatusJSON: `{"a":1, "b":[]}`}},
		"a field added, one changed, one removed": {CharacterState{StatusJSON: `{"a":1,"b":2}`}, CharacterState{StatusJSON: `{"b":3,"c":null}`},
			[]edit{{Path: []string{"status", "a"}, Remove: true}, {Path: []string{"status", "b"}, Value: 3.0}, {Path: []string{"status", "c"}}}, CharacterState{StatusJSON: `{"b":3,"c":null}`}},
		"a new group": {CharacterState{}, CharacterState{AppearanceJSON: `{"face":{"eyes":"blue","none":{}}}`},
			[]edit{{Path: []string{"appearance", "face", "eyes"}, Value: "blue"}, {Path: []string{"appearance", "face", "none"}, Value: map[string]any{}}}, CharacterState{AppearanceJSON: `{"face":{"eyes":"blue","none":{}}}`}},
		"a text that is no JSON": {CharacterState{PersonalityJSON: "kind"}, CharacterState{PersonalityJSON: "cold"}, []edit{{Path: []string{"personality"}, Value: "cold"}}, CharacterState{PersonalityJSON: `"cold"`}},
		"a principle added":      {voice(`[]`), voice(`[{"principle_key":"a"}]`), []edit{{Path: principles, Principle: "a", Value: principle("a")}}, voice(`[{"principle_key":"a"}]`)},
		"a principle removed":    {voice(`[{"principle_key":"a"},{"principle_key":"b"}]`), voice(`[{"principle_key":"b"}]`), []edit{{Path: principles, Principle: "a", Remove: true}}, voice(`[{"principle_key":"b"}]`)},
		"a principle renamed":    {voice(`[{"principle_key":"a"}]`), voice(`[{"principle_key":"b"}]`), []edit{{Path: principles, Principle: "a", Value: principle("b")}}, voice(`[{"principle_key":"b"}]`)},
		"the first principles":   {CharacterState{SpeechStyleJSON: `{}`}, voice(`[{"principle_key":"a"}]`), []edit{{Path: principles, Principle: "a", Value: principle("a")}}, voice(`[{"principle_key":"a"}]`)},
		"a principle without a key": {voice(`[{"principle_key":"a"}]`), voice(`[{"principle_key":"a"},{"x":1}]`),
			[]edit{{Path: principles, Value: []any{principle("a"), map[string]any{"x": 1.0}}}}, voice(`[{"principle_key":"a"},{"x":1}]`)},
		"principles that are no list": {voice(`[{"principle_key":"a"}]`), voice(`7`), []edit{{Path: principles, Value: 7.0}}, voice(`7`)},
	} {
		t.Run(name, func(t *testing.T) {
			got := CharacterManualPatch(test.before, test.after)
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("got %+v, want %+v", got, test.want)
			}
			merged := test.before
			applyCharacterManualEdits(&merged, got)
			if merged.HasManualEdits() != (len(got) > 0) {
				t.Error("whether there are edits is wrong")
			}
			edited, want := characterEditableValues(merged), characterEditableValues(test.merged)
			if style, ok := edited["speech_style"].(map[string]any); ok {
				delete(style, "manual_overrides") // Made next to the principles.
			}
			if !reflect.DeepEqual(edited, want) {
				t.Errorf("merged %v, want %v", edited, want)
			}
		})
	}

	// Later edits replace those of the same field and below it.
	a := edit{Path: []string{"status", "a"}, Value: 1}
	ab := edit{Path: []string{"status", "a", "b"}, Value: 2}
	c := edit{Path: []string{"status", "c"}, Value: 3}
	p, q := edit{Path: principles, Principle: "p"}, edit{Path: principles, Principle: "q"}
	p2, list := edit{Path: principles, Principle: "p", Remove: true}, edit{Path: principles, Value: []any{}}
	for _, test := range []struct{ prior, patch, want []edit }{
		{nil, nil, nil}, {[]edit{ab, c}, []edit{a}, []edit{c, a}}, {[]edit{a}, []edit{ab}, []edit{a, ab}},
		{[]edit{p, q}, []edit{p2}, []edit{q, p2}}, {[]edit{p, q}, []edit{list}, []edit{list}},
	} {
		if got := mergeCharacterManualEdits(test.prior, test.patch); !reflect.DeepEqual(got, append([]edit{}, test.want...)) {
			t.Errorf("%v with %v: %v, want %v", test.prior, test.patch, got, test.want)
		}
	}

	// Paths that lead through something else, or nowhere.
	state := CharacterState{StatusJSON: `{"a":1}`}
	applyCharacterManualEdits(&state, []edit{{Value: "nowhere"}, {Path: []string{"status", "a", "b/c~"}, Value: 2}})
	if state.StatusJSON != `{"a":{"b/c~":2}}` || state.AppearanceJSON != "" || DecodeCharacterFieldProvenance(state.FieldProvenanceJSON)["/status/a/b~1c~0"]["authority"] != "manual_edit" {
		t.Errorf("%+v", state)
	}
}
