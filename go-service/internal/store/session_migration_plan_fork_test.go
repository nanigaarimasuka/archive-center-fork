package store

import (
	"errors"
	"reflect"
	"slices"
	"strconv"
	"testing"
)

func TestMigrationBlockerText(t *testing.T) {
	var none *SessionMigrationBlockerError
	for want, err := range map[string]error{
		"":                             none,
		"session migration blocked: c": sessionMigrationBlocker("c", "", ""),
		"session migration blocked: c: phase=p: table=t":          sessionMigrationBlocker("c", "p", "t"),
		"session migration blocked: c: phase=p: table=t: count=2": &SessionMigrationBlockerError{Code: "c", Phase: "p", Table: "t", Count: 2},
	} {
		if got := err.Error(); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	var blocker *SessionMigrationBlockerError
	if !errors.As(sessionMigrationBlocker("c", "", ""), &blocker) || blocker.Code != "c" {
		t.Errorf("the code is lost: %+v", blocker)
	}
}

// A plan that is given out can be changed without changing the kept one.
func TestMigrationPlanIsACopy(t *testing.T) {
	if plan, ok := SessionMigrationExecutionPlanFor("nothing"); ok || !reflect.DeepEqual(plan, SessionMigrationExecutionPlan{}) {
		t.Errorf("a plan of an unknown table: %+v", plan)
	}
	for table := range sessionMigrationExecutionPlansV1 {
		given, ok := SessionMigrationExecutionPlanFor(" " + table + " ")
		if !ok {
			t.Fatalf("no plan of %s", table)
		}
		before := jsonOf(t, given) // A text shares nothing with the plan.
		clear(given.Columns)
		clear(given.PrimaryKey)
		clear(given.ForeignKeys)
		clear(given.GeneratedKeys)
		clear(given.DatabaseGenerated)
		for _, reference := range given.SemanticReferences {
			clear(reference.References)
		}
		clear(given.SemanticReferences)
		if given.Vector != nil {
			clear(given.Vector.TextColumns)
			clear(given.Vector.ContextTurnColumns)
			given.Vector.Tier = ""
		}
		if after, _ := SessionMigrationExecutionPlanFor(table); jsonOf(t, after) != before {
			t.Errorf("the plan of %s was changed from outside", table)
		}
	}
}

func TestMigrationPlanErrors(t *testing.T) {
	entry := SessionMigrationManifestEntry{Table: "zz", SessionColumn: "s", Direct: true, Policy: SessionMigrationPolicyCopy}
	child := SessionMigrationManifestEntry{Table: "zz", ParentTable: "memories", Policy: SessionMigrationPolicyCopy}
	memory := map[string]SessionMigrationArtifactReference{"m": {"memories", "id"}}
	for want, test := range map[string]struct {
		entry  SessionMigrationManifestEntry
		change func(*SessionMigrationExecutionPlan)
	}{
		"":                                 {entry, func(*SessionMigrationExecutionPlan) {}},
		"incomplete execution plan":        {entry, func(p *SessionMigrationExecutionPlan) { p.Table = "x" }},
		`invalid or duplicate column "id"`: {entry, func(p *SessionMigrationExecutionPlan) { p.Columns = append(p.Columns, "id") }},
		`invalid or duplicate column ""`:   {entry, func(p *SessionMigrationExecutionPlan) { p.Columns = append(p.Columns, "") }},
		`primary key column "x" is not allowlisted`: {entry, func(p *SessionMigrationExecutionPlan) { p.PrimaryKey = []string{"x"} }},
		`session column "s" is not allowlisted`:     {entry, func(p *SessionMigrationExecutionPlan) { p.Columns = []string{"id"} }},
		"indirect parent plan is incomplete":        {child, func(*SessionMigrationExecutionPlan) {}},
		`foreign-key plan for "x" is incomplete`: {entry, func(p *SessionMigrationExecutionPlan) {
			p.ForeignKeys = []SessionMigrationForeignKeyPlan{{Column: "x", ReferenceTable: "memories", ReferenceColumn: "id"}}
		}},
		`foreign-key plan for "o" is incomplete`: {entry, func(p *SessionMigrationExecutionPlan) {
			p.ForeignKeys = []SessionMigrationForeignKeyPlan{{Column: "o", ReferenceTable: "memories"}}
		}},
		`foreign-key reference table "x" is not allowlisted`: {entry, func(p *SessionMigrationExecutionPlan) {
			p.ForeignKeys = []SessionMigrationForeignKeyPlan{{Column: "o", ReferenceTable: "x", ReferenceColumn: "id"}}
		}},
		`generated-key plan for "x" is incomplete`: {entry, func(p *SessionMigrationExecutionPlan) {
			p.GeneratedKeys = []SessionMigrationGeneratedKeyPlan{{"x", "k"}}
		}},
		`generated-key plan for "o" is incomplete`: {entry, func(p *SessionMigrationExecutionPlan) {
			p.GeneratedKeys = []SessionMigrationGeneratedKeyPlan{{"o", ""}}
		}},
		`database-generated column "x" is not allowlisted`: {entry, func(p *SessionMigrationExecutionPlan) { p.DatabaseGenerated = []string{"x"} }},
		`semantic reference plan for "o" is incomplete`: {entry, func(p *SessionMigrationExecutionPlan) {
			p.SemanticReferences = []SessionMigrationSemanticReferencePlan{{Column: "o", Kind: "k"}}
		}},
		`semantic reference plan for "x" is incomplete`: {entry, func(p *SessionMigrationExecutionPlan) {
			p.SemanticReferences = []SessionMigrationSemanticReferencePlan{{Column: "x", Kind: "k", References: memory}}
		}},
		`semantic reference discriminator "x" is not allowlisted`: {entry, func(p *SessionMigrationExecutionPlan) {
			p.SemanticReferences = []SessionMigrationSemanticReferencePlan{{Column: "o", Kind: "k", TypeColumn: "x", References: memory}}
		}},
		`semantic reference "m" for "o" is invalid`: {entry, func(p *SessionMigrationExecutionPlan) {
			p.SemanticReferences = []SessionMigrationSemanticReferencePlan{{Column: "o", Kind: "k", References: map[string]SessionMigrationArtifactReference{"m": {"memories", "x"}}}}
		}},
		`semantic reference "n" for "o" is invalid`: {entry, func(p *SessionMigrationExecutionPlan) {
			p.SemanticReferences = []SessionMigrationSemanticReferencePlan{{Column: "o", Kind: "k", References: map[string]SessionMigrationArtifactReference{"n": {"x", "id"}}}}
		}},
		`semantic reference "" for "o" is invalid`: {entry, func(p *SessionMigrationExecutionPlan) {
			p.SemanticReferences = []SessionMigrationSemanticReferencePlan{{Column: "o", Kind: "k", References: map[string]SessionMigrationArtifactReference{"": {"memories", "id"}}}}
		}},
		`unsupported policy "x"`: {SessionMigrationManifestEntry{Table: "zz", SessionColumn: "s", Direct: true, Policy: "x"}, func(*SessionMigrationExecutionPlan) {}},
	} {
		plan := SessionMigrationExecutionPlan{Table: "zz", Columns: []string{"id", "s", "o"}, PrimaryKey: []string{"id"}}
		test.change(&plan)
		sessionMigrationExecutionPlansV1["zz"] = plan
		err := sessionMigrationExecutionPlanError(test.entry)
		delete(sessionMigrationExecutionPlansV1, "zz")
		if errorText(err) != want {
			t.Errorf("got %v, want %q", err, want)
		}
	}
	sessionMigrationExecutionPlansV1["zz"] = SessionMigrationExecutionPlan{Table: "zz", Columns: []string{"id", "s"}, PrimaryKey: []string{"id"}, ParentColumn: "s"}
	if err := sessionMigrationExecutionPlanError(child); err != nil {
		t.Errorf("a plan through its parent: %v", err)
	}
	delete(sessionMigrationExecutionPlansV1, "zz")
	if err := sessionMigrationExecutionPlanError(entry); errorText(err) != "missing execution plan" {
		t.Errorf("without a plan: %v", err)
	}

	// The whole list is refused when one table has no plan.
	if got := SessionMigrationManifestReleaseBlockers(); len(got) != 0 {
		t.Fatalf("the list has blockers: %v", got)
	}
	direct, indirect, implemented := SessionMigrationManifestSummary()
	kept := sessionMigrationManifestV1
	defer func() { sessionMigrationManifestV1 = kept }()
	sessionMigrationManifestV1 = append(slices.Clone(kept), entry)
	if d, i, n := SessionMigrationManifestSummary(); d != direct+1 || i != indirect || n != implemented {
		t.Errorf("counted %d, %d, %d", d, i, n)
	}
	want := []string{"manifest_executor_incomplete:" + strconv.Itoa(implemented) + "_of_" + strconv.Itoa(implemented+1) + "_entries", "manifest_plan_invalid:zz:missing execution plan"}
	if got := SessionMigrationManifestReleaseBlockers(); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	list := SessionMigrationManifest()
	if last := list[len(list)-1]; last.Table != "zz" || last.Implemented || !list[0].Implemented {
		t.Errorf("got %+v after %+v", last, list[0])
	}
}
