package store

import "testing"

func TestBodyRepairPruneJSON(t *testing.T) {
	const entity, name = "e1", "Mina"
	for test, c := range map[string]struct {
		raw   string
		bound bool
		want  string
	}{
		"nothing about a body":        {`{"job":"maid"}`, true, `{"job":"maid"}`},
		"the row belongs to them":     {`{"job":"maid","pregnancy":"yes"}`, true, `{"job":"maid"}`},
		"the row belongs to no one":   {`{"job":"maid","pregnancy":"yes"}`, false, `{"job":"maid","pregnancy":"yes"}`},
		"under their id":              {`{"e1":{"pregnancy":"yes","job":"maid"}}`, false, `{"e1":{"job":"maid"}}`},
		"nothing is left":             {`{"pregnancy":"yes"}`, true, `{}`},
		"a text names them":           {`{"notes":["Mina is pregnant","rain"]}`, false, `{"notes":["rain"]}`},
		"a text names them otherwise": {`{"notes":["MINA is pregnant","e1 is pregnant","Vera is pregnant"]}`, false, `{"notes":["Vera is pregnant"]}`},
		"Korean":                      {`{"notes":["Mina 임신","비"]}`, false, `{"notes":["비"]}`},
		"someone else inside":         {`{"job":"maid","friend":{"name":"Vera","pregnancy":"yes"}}`, true, `{"job":"maid","friend":{"name":"Vera","pregnancy":"yes"}}`},
		"a manual edit of the body":   {`{"edits":[{"path":["status","pregnancy"],"value":1},{"path":["job"],"value":2}]}`, true, `{"edits":[{"path":["job"],"value":2}]}`},
		"other empty fields stay":     {`{"bag":[],"home":{},"pregnancy":"yes"}`, true, `{"bag":[],"home":{}}`},
		"long numbers stay":           {`{"id":9007199254740993,"pregnancy":"yes"}`, true, `{"id":9007199254740993}`},
		"other kinds of values":       {`{"a":null,"b":true,"c":1.5,"pregnancy":null}`, true, `{"a":null,"b":true,"c":1.5}`},
		"broken, theirs":              {`{"pregnancy`, true, `{}`},
		"broken, names them":          {`Mina, pregnant`, false, `{}`},
		"broken, of no one":           {`{"pregnancy`, false, `{"pregnancy`},
		"empty":                       {``, false, ``},
		"two values":                  {`{"pregnancy":1} {}`, true, `{}`},
		"null":                        {`null`, true, `null`},
		"only a text":                 {`"Mina is pregnant"`, false, `{}`},
	} {
		if got := bodyRepairPruneJSON(c.raw, entity, name, c.bound); got != c.want {
			t.Errorf("%s: %s, want %s", test, got, c.want)
		}
	}
	// An unknown id or name matches nobody, not everybody without one.
	for _, who := range [][2]string{{"", "Mina"}, {"e1", ""}, {"", ""}} {
		raw := `{"":{"pregnancy":"yes"},"notes":["Vera is pregnant"]}`
		if got := bodyRepairPruneJSON(raw, who[0], who[1], false); got != raw {
			t.Errorf("%q: %s", who, got)
		}
	}
}

func TestBodyRepairApplyJSONDelta(t *testing.T) {
	for test, c := range map[string]struct{ current, before, after, want string }{
		"unchanged since":                {`{"a":1,"b":2}`, `{"b":2,"a":1}`, `{"a":1}`, `{"a":1}`},
		"nothing recorded":               {`{"a":3}`, `{"a":1}`, `{"a":1}`, `{"a":3}`},
		"a field is removed":             {`{"a":3,"b":2}`, `{"a":1,"b":2}`, `{"a":1}`, `{"a":3}`},
		"a field comes back":             {`{"a":3}`, `{"a":1}`, `{"a":1,"b":2}`, `{"a":3,"b":2}`},
		"a field changes":                {`{"a":3,"b":2}`, `{"a":1,"b":2}`, `{"a":1,"b":5}`, `{"a":3,"b":5}`},
		"an object comes back":           {`{"a":3}`, `{"a":1}`, `{"a":1,"o":{"x":1}}`, `{"a":3,"o":{"x":1}}`},
		"a removed object has new parts": {`{"o":{"x":1,"y":2}}`, `{"o":{"x":1}}`, `{}`, `{"o":{"y":2}}`},
		"a removed object has none":      {`{"a":1,"o":{"x":1}}`, `{"o":{"x":1}}`, `{}`, `{"a":1}`},
		"a list loses one":               {`{"l":["c","b","a"]}`, `{"l":["a","b"]}`, `{"l":["b"]}`, `{"l":["c","b"]}`},
		"a list gets one":                {`{"l":["c","b"]}`, `{"l":["b"]}`, `{"l":["b","a"]}`, `{"l":["c","b","a"]}`},
		"already gone from the list":     {`{"l":["c"]}`, `{"l":["a","b"]}`, `{"l":["b"]}`, `{"l":["c"]}`},
		"named, moved":                   {`[{"id":2,"v":9},{"id":1,"v":7,"n":1}]`, `[{"id":1,"v":7}]`, `[{"id":1,"v":8}]`, `[{"id":2,"v":9},{"id":1,"n":1,"v":8}]`},
		"named, gone since":              {`[]`, `[{"id":1,"v":7}]`, `[{"id":1,"v":8}]`, `[{"id":1,"v":8}]`},
		"without names, by place":        {`[{"v":1,"n":1},{"v":2}]`, `[{"v":1},{"v":2}]`, `[{"v":5},{"v":2}]`, `[{"n":1,"v":5},{"v":2}]`},
		"edits by their path": {`[{"path":["b"],"value":4},{"path":["a"],"value":3}]`, `[{"path":["a"],"value":3}]`,
			`[{"path":["a"],"value":6}]`, `[{"path":["b"],"value":4},{"path":["a"],"value":6}]`},
		"another kind now":     {`{"o":"text"}`, `{"o":{"x":1}}`, `{"o":{"x":2}}`, `{"o":{"x":2}}`},
		"a list is a text now": {`{"l":"text"}`, `{"l":["a"]}`, `{"l":["b"]}`, `{"l":["b"]}`},
		"long numbers stay":    {`{"a":3,"id":9007199254740993}`, `{"a":1}`, `{"a":1,"b":9007199254740995}`, `{"a":3,"b":9007199254740995,"id":9007199254740993}`},
		"current is broken":    {`{`, `{"a":1}`, `{"a":2}`, `{"a":2}`},
		"before is broken":     {`{"a":1}`, ``, `{"a":2}`, `{"a":2}`},
		"after is broken":      {`{"a":1}`, `{"a":1}`, `x`, `x`},
	} {
		if got := bodyRepairApplyJSONDelta(c.current, c.before, c.after); got != c.want {
			t.Errorf("%s: %s, want %s", test, got, c.want)
		}
	}
}

func TestStateRepairArtifactsEvidence(t *testing.T) {
	changes := []StateRepairArtifactChange{{Table: "memories", ID: 9007199254740993}}
	artifacts := stateRepairArtifactsEvidence("", changes)
	for raw, want := range map[string]string{
		"null": artifacts, "{": artifacts, "[]": artifacts, `{"repair_artifacts":"old"}`: artifacts,
		`{"a":9007199254740993}`: `{"a":9007199254740993,` + artifacts[1:],
	} {
		if got := stateRepairArtifactsEvidence(raw, changes); got != want {
			t.Errorf("%s: %s, want %s", raw, got, want)
		}
	}
	if _, err := bodyRepairSpec("chat_logs"); errorText(err) != `unsupported repair artifact "chat_logs"` {
		t.Errorf("another table: %v", err)
	}
}
