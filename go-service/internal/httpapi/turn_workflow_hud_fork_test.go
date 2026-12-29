package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func TestNextRequestDropsStepsOfEndedOnes(t *testing.T) {
	ledger := newTurnWorkflowHUDLedger()
	ledger.begin("ended", "sess-a", 1)
	ledger.startStage("ended", turnWorkflowStageRecall)
	ledger.fail("ended", "CODE", "message", turnWorkflowStageRecall, false)
	ledger.begin("running", "sess-b", 1)
	ledger.startStage("running", turnWorkflowStageRecall)
	running := len(ledger.entries["running"].history)

	ledger.begin("next", "sess-c", 1)

	if got := len(ledger.entries["ended"].history); got != 1 {
		t.Fatalf("ended request keeps %d snapshots, want the last one", got)
	}
	if got := len(ledger.entries["running"].history); got != running {
		t.Fatalf("running request keeps %d snapshots, want %d", got, running)
	}
	var seen []turnWorkflowHUDViewModel
	if _, err := ledger.streamSnapshots(context.Background(), "ended", 0, func(view turnWorkflowHUDViewModel) error {
		seen = append(seen, view)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if want, _ := ledger.snapshot("ended"); len(seen) != 1 || seen[0].Revision != want.Revision || seen[0].Status != want.Status {
		t.Fatalf("stream after the end = %+v, want the outcome", seen)
	}
}

func hudFact(view turnWorkflowHUDViewModel, key string) string {
	for _, fact := range view.Facts {
		if fact.Key == key {
			return strings.Join([]string{fact.Status, fact.Disposition, fact.ReasonCode, fact.Severity}, " ")
		}
	}
	return "none"
}

func hudStage(view turnWorkflowHUDViewModel, key string) turnWorkflowHUDStage {
	return view.Stages[turnWorkflowHUDStageIndex(view.Stages, key)]
}

func hudView(t *testing.T, ledger *turnWorkflowHUDLedger, id string) turnWorkflowHUDViewModel {
	t.Helper()
	view, ok := ledger.snapshot(id)
	if !ok {
		t.Fatalf("%s is not known", id)
	}
	return view
}

var hudQueued = []turnWorkflowHUDDetail{{Key: " reprocessing ", Value: " queued "}, {Key: "", Value: "more"}, {Key: "empty", Value: " "}}

// hudRecovering is a ledger with request "r" of turn 3 waiting to be repeated.
func hudRecovering() *turnWorkflowHUDLedger {
	ledger := newTurnWorkflowHUDLedger()
	ledger.begin("r", "s", 3)
	ledger.bindRecoveryTarget("r", "s", 3, "v1")
	ledger.failWithDetails("r", " LOST ", " told ", " "+turnWorkflowStageCriticLLM+" ", true, hudQueued)
	return ledger
}

func TestWithoutALedgerNothingIsShown(t *testing.T) {
	var none *turnWorkflowHUDLedger
	none.startStage("r", turnWorkflowStageRecall)
	none.addBackupLLMWarning("r", nil, "")
	_, shown := none.snapshot("r")
	_, latest := none.latestSnapshotForSession("s")
	_, waited := none.waitSnapshot(t.Context(), "r", 0, 0)
	_, target := none.recoveryTarget("r")
	_, action := none.setRecoveryActionStatus("r", "a", "running", "")
	if none.begin("r", "s", 1) != nil || shown || latest || waited || target || action ||
		none.bindRecoveryTarget("r", "s", 1, "v") || none.updateRecoveryResult("s", 1, "v", "completed", "", artifactSaveResult{}) {
		t.Error("something was shown")
	}
	view := turnWorkflowHUDViewModel{RequestID: "r", ChatSessionID: "s", Status: "completed"}
	if got := none.recordOperation(view); !reflect.DeepEqual(got, view) {
		t.Errorf("%+v", got)
	}
	if got := (&Server{}).completeTurnWorkflowHUDDuplicate("r", "s", 1, "", "", "", ""); got != nil {
		t.Errorf("%v", got)
	}
}

func TestUnknownRequestsAreLeftAlone(t *testing.T) {
	ledger := newTurnWorkflowHUDLedger()
	ledger.begin("known", "s", 1)
	before := hudView(t, ledger, "known")
	for _, id := range []string{"", "other"} {
		ledger.setEstimatedLogicalTurn(id, 2)
		ledger.setLogicalTurn(id, 2)
		ledger.setHostTurn(id, 2, true)
		ledger.setFact(id, turnWorkflowHUDFact{Key: "finality", Status: "x"})
		ledger.setPersistenceFailureDetail(id, "finality", "x", "x", 1)
		ledger.addNotice(id, "x", "x", "")
		ledger.addWarning(id, "x", "x", "")
		ledger.addBackupLLMWarning(id, nil, "x")
		ledger.finishStage(id, turnWorkflowStageRecall, "failed", "")
		ledger.awaitFinal(id)
		ledger.fail(id, "x", "x", "", true)
		ledger.invalidate(id, "x")
		ledger.setCounts(id, map[string]int{"raw_user": 1})
		ledger.setMemorySelection(id, turnWorkflowHUDMemorySelection{})
		ledger.recordPreprocessingCall(id, "x", turnWorkflowHUDPreprocessingCall{})
		ledger.recordPreprocessingSearch(id, turnWorkflowHUDPreprocessingSearch{})
		ledger.complete(id)
		if _, found := ledger.snapshot(id); found || ledger.bindRecoveryTarget(id, "s", 1, "v") {
			t.Errorf("%q is known", id)
		}
	}
	if ledger.begin(" ", "s", 1) != nil || ledger.begin("r", " ", 1) != nil || ledger.recordOperation(turnWorkflowHUDViewModel{RequestID: "r"}).Revision != 0 {
		t.Error("a request without a name was taken")
	}
	// Nor does what says nothing change a known one.
	ledger.setEstimatedLogicalTurn("known", 0)
	ledger.setEstimatedLogicalTurn("known", 9)
	ledger.setLogicalTurn("known", 0)
	ledger.setLogicalTurn("known", 1)
	ledger.setFact("known", turnWorkflowHUDFact{Key: " ", Status: "x"})
	ledger.setPersistenceFailureDetail("known", "no such fact", "x", "x", 1)
	ledger.startStage("known", "no such stage")
	ledger.finishStage("known", "no such stage", "failed", "x")
	ledger.setCounts("known", nil)
	if after := hudView(t, ledger, "known"); !reflect.DeepEqual(after, before) {
		t.Errorf("%+v\nwas %+v", after, before)
	}
}

func TestStagesFollowOneAnother(t *testing.T) {
	ledger := newTurnWorkflowHUDLedger()
	ledger.begin(" r ", " s ", 0)
	ledger.startStage(" r ", " "+turnWorkflowStageRecall+" ")
	view := hudView(t, ledger, "r")
	if first, now := hudStage(view, turnWorkflowStagePrepareSource), hudStage(view, turnWorkflowStageRecall); first.Status != "succeeded" || first.EndedAt == nil || now.Status != "running" || now.StartedAt == nil || view.CurrentStage.Key != now.Key || view.Status != "running" {
		t.Errorf("%+v %+v", first, now)
	}
	for status, want := range map[string]string{"succeeded": "succeeded", "skipped": "skipped", "failed": "failed", "invalidated": "invalidated", "odd": "succeeded", "": "succeeded"} {
		ledger.finishStage("r", turnWorkflowStageContext, status, " why ")
		got := hudStage(hudView(t, ledger, "r"), turnWorkflowStageContext)
		if got.Status != want || got.ReasonCode != "why" || got.StartedAt == nil || got.EndedAt == nil || got.DurationMS < 0 {
			t.Errorf("%q: %+v", status, got)
		}
	}
	// A stage that has ended is not begun anew.
	ledger.startStage("r", turnWorkflowStageContext)
	if view := hudView(t, ledger, "r"); view.CurrentStage.Status != "succeeded" && view.CurrentStage.Status != "invalidated" && view.CurrentStage.Status != "failed" && view.CurrentStage.Status != "skipped" {
		t.Errorf("%+v", view.CurrentStage)
	}
	// The turn is learned later, once.
	if view := ledger.begin("r", "s", 7); view.LogicalTurn != 7 || view.BackendTurn != 7 {
		t.Errorf("turn %d", view.LogicalTurn)
	}
	if view := ledger.begin("r", "s", 8); view.LogicalTurn != 7 {
		t.Errorf("turn %d", view.LogicalTurn)
	}

	stage := turnWorkflowHUDStage{StartedAt: timePtr(time.Unix(100, 0))}
	stage.end("failed", "", time.Unix(102, 5e8))
	if stage.DurationMS != 2500 {
		t.Errorf("lasted %d", stage.DurationMS)
	}
	if stage.end("failed", "", time.Unix(99, 0)); stage.DurationMS != 0 {
		t.Errorf("lasted %d", stage.DurationMS)
	}
}

func TestARequestThatHasEndedStaysAsItIs(t *testing.T) {
	for name, end := range map[string]func(*turnWorkflowHUDLedger){
		"failed":      func(l *turnWorkflowHUDLedger) { l.fail("r", "x", "x", turnWorkflowStageRecall, false) },
		"invalidated": func(l *turnWorkflowHUDLedger) { l.invalidate("r", " old ") },
		"recovering": func(l *turnWorkflowHUDLedger) {
			l.failWithDetails("r", "x", "x", turnWorkflowStageCriticLLM, true, hudQueued)
		},
	} {
		ledger := newTurnWorkflowHUDLedger()
		ledger.begin("r", "s", 1)
		end(ledger)
		before := hudView(t, ledger, "r")
		ledger.startStage("r", turnWorkflowStagePayload)
		ledger.awaitFinal("r")
		ledger.completeWithNotice("r", "a", "b", "C")
		if name != "recovering" {
			ledger.finishStage("r", turnWorkflowStagePayload, "failed", "x")
			ledger.addNotice("r", "N", "n", "")
			ledger.addWarning("r", "N", "n", "")
			ledger.addBackupLLMWarning("r", nil, "x")
			ledger.fail("r", "again", "x", turnWorkflowStageRecall, true)
			ledger.invalidate("r", "again")
		}
		after := hudView(t, ledger, "r")
		if before.Status != name || !reflect.DeepEqual(after, before) {
			t.Errorf("%s: %+v\nwas %+v", name, after, before)
		}
		if active := ledger.activeBySession["s"]; (active == "r") != (name == "recovering") {
			t.Errorf("%s: active is %q", name, active)
		}
	}
}

func TestFailureTellsWhatItKnows(t *testing.T) {
	ledger := hudRecovering()
	view := hudView(t, ledger, "r")
	if view.Status != "recovering" || view.EndedAt != nil || view.Severity != "warning" || view.DismissalPolicy != turnWorkflowHUDDismissXOnly ||
		view.Error.Code != "LOST" || view.Error.MessageKey != "told" || view.Error.StageKey != turnWorkflowStageCriticLLM || !view.Error.Retryable || len(view.Error.RecoveryActions) != 1 ||
		hudFact(view, "finality") != "recovering deferred LOST warning" || hudFact(view, "backend_processing") != "recovering deferred LOST warning" || hudStage(view, turnWorkflowStageCriticLLM).ReasonCode != "LOST" {
		t.Errorf("%+v %+v", view, view.Error)
	}
	for _, fact := range view.Facts {
		if fact.Key == "finality" && fact.Detail != "reprocessing=queued / detail=more" {
			t.Errorf("detail %q", fact.Detail)
		}
	}
	ledger.begin("q", "s2", 1)
	ledger.fail("q", "BAD", "m", "no such stage", false)
	if view := hudView(t, ledger, "q"); view.Status != "failed" || view.EndedAt == nil || view.Severity != "error" || view.Error.RecoveryActions != nil || view.Error.Retryable || hudFact(view, "finality") != "failed dropped BAD error" || view.CurrentStage.Key != turnWorkflowStagePrepareSource {
		t.Errorf("%+v", view)
	}
	for _, test := range []struct {
		code, session string
		turn          int
		details       []turnWorkflowHUDDetail
	}{{"", "s", 1, hudQueued}, {"X", "", 1, hudQueued}, {"X", "s", 0, hudQueued}, {"X", "s", 1, nil}, {"X", "s", 1, []turnWorkflowHUDDetail{{Key: "reprocessing", Value: "failed"}, {Key: "x", Value: "queued"}}}} {
		if got := turnWorkflowHUDRecoveryActions(test.code, test.session, test.turn, test.details); got != nil {
			t.Errorf("%+v: %+v", test, got)
		}
	}
}

func TestRecoveryEndsInOneWay(t *testing.T) {
	const reached = criticRetryLimitReached
	for _, test := range []struct{ state, failure, want string }{
		{" retryable ", " SLOW ", "recovering warning SLOW true running turn_hud.recovery.running scheduled"},
		{"terminal", "GONE", "failed error GONE true available  "},
		{"terminal", "", "failed error LOST true available  "},
		{"terminal", reached + ": 3", "failed error " + reached + ": 3 true available  exhausted"},
		{"terminal", criticRetryLimitUnconfigured, "failed error " + criticRetryLimitUnconfigured + " true available  exhausted"},
		{"stale_rejected", "OLD", "failed error OLD false failed turn_hud.recovery.request_failed "},
		{"completed", "", "completed notice"},
		{"skipped_ooc", "", "completed notice"},
	} {
		ledger := hudRecovering()
		at := time.Date(2027, 1, 2, 3, 4, 5, 0, time.FixedZone("KST", 9*3600))
		if !ledger.updateRecoveryResultWithAttempt(" s ", 3, " v1 ", test.state, test.failure, artifactSaveResult{Memories: 2, WorldRules: -1}, 2, 5, at, []turnWorkflowHUDDetail{{Key: "model", Value: "m"}, {Key: "model", Value: "n"}, {Key: " ", Value: "x"}, {Key: "x", Value: " "}}) {
			t.Errorf("%+v was not taken", test)
			continue
		}
		view := hudView(t, ledger, "r")
		got := view.Status + " " + view.Severity
		if view.Error != nil {
			details := map[string]string{}
			for _, detail := range view.Error.Details {
				details[strings.TrimSpace(detail.Key)] = detail.Value
			}
			got = strings.Join([]string{got, view.Error.Code, fmt.Sprint(view.Error.Retryable), view.Error.RecoveryActions[0].Status, view.Error.RecoveryActions[0].StatusMessageKey, details["retry_state"]}, " ")
			delete(details, "retry_state")
			if want := map[string]string{"reprocessing": " queued ", "": "more", "empty": " ", "retry_attempt": "2", "retry_max_attempts": "5", "next_retry_at": "2027-01-01T18:04:05Z", "model": "n"}; !reflect.DeepEqual(details, want) {
				t.Errorf("%+v: details %v", test, details)
			}
		} else if view.NoticeCode != "CRITIC_REPROCESSING_COMPLETED" || view.Counts[turnWorkflowHUDCount0(view, "turn_summary")].Value != 2 || view.Counts[0].Value != 2 || hudFact(view, "finality") != "accepted delivered critic_reprocessing_completed notice" || hudFact(view, "backend_processing") != "completed delivered critic_reprocessing_completed notice" || view.CurrentStage.Key != turnWorkflowStageComplete {
			t.Errorf("%+v: %+v", test, view)
		}
		if got != test.want {
			t.Errorf("%+v:\n%s\nwant\n%s", test, got, test.want)
		}
		if goesOn := test.state == " retryable "; (view.EndedAt == nil) != goesOn || (ledger.activeBySession["s"] == "r") != goesOn {
			t.Errorf("%+v: ended %v, active %q", test, view.EndedAt, ledger.activeBySession["s"])
		}
	}
	ledger := hudRecovering()
	before := hudView(t, ledger, "r")
	for _, test := range []struct {
		session string
		turn    int
		source  string
		state   string
	}{{"other", 3, "v1", "completed"}, {"s", 4, "v1", "completed"}, {"s", 3, "v2", "completed"}, {"s", 3, "v1", "odd"}, {"", 0, "", "completed"}} {
		if ledger.updateRecoveryResult(test.session, test.turn, test.source, test.state, "x", artifactSaveResult{}) || !reflect.DeepEqual(hudView(t, ledger, "r"), before) {
			t.Errorf("%+v changed something", test)
		}
	}
	// Without numbers none are shown.
	if !ledger.updateRecoveryResult("s", 3, "v1", "retryable", "x", artifactSaveResult{}) || len(hudView(t, ledger, "r").Error.Details) != len(hudQueued)+1 {
		t.Errorf("%+v", hudView(t, ledger, "r").Error.Details)
	}
	// Only the last request of a turn is told.
	ledger.begin("later", "s", 3)
	ledger.bindRecoveryTarget("later", "s", 3, "v1")
	if ledger.updateRecoveryResult("s", 3, "v1", "completed", "", artifactSaveResult{}) {
		t.Error("a request that is not recovering was told")
	}
}

func turnWorkflowHUDCount0(view turnWorkflowHUDViewModel, key string) int {
	return slices.IndexFunc(view.Counts, func(count turnWorkflowHUDCount) bool { return count.Key == key })
}

func TestRecoveryIsAskedForByAction(t *testing.T) {
	ledger := newTurnWorkflowHUDLedger()
	ledger.begin("r", "s", 3)
	if _, found := ledger.recoveryTarget("r"); found {
		t.Error("a target before one was set")
	}
	if _, found := ledger.recoveryTarget("other"); found {
		t.Error("a target of an unknown request")
	}
	if _, found := ledger.setRecoveryActionStatus("r", turnWorkflowHUDRecoveryRetryDerivedTurn, "running", ""); found {
		t.Error("an action without a failure")
	}
	for _, wrong := range [][3]string{{" ", "s", "v"}, {"r", " ", "v"}, {"r", "s", " "}} {
		if ledger.bindRecoveryTarget(wrong[0], wrong[1], 1, wrong[2]) || ledger.bindRecoveryTarget("r", "s", 0, "v") {
			t.Errorf("%q was taken", wrong)
		}
	}
	ledger = hudRecovering()
	if target, found := ledger.recoveryTarget(" r "); !found || target != (turnWorkflowHUDRecoveryTarget{"s", 3, "v1"}) {
		t.Errorf("%+v", target)
	}
	ledger.updateRecoveryResult("s", 3, "v1", "terminal", "x", artifactSaveResult{})
	if _, found := ledger.setRecoveryActionStatus("r", "other", "running", ""); found {
		t.Error("an unknown action")
	}
	for _, status := range []string{"requested", " running "} {
		view, found := ledger.setRecoveryActionStatus("r", " "+turnWorkflowHUDRecoveryRetryDerivedTurn+" ", status, " told ")
		stage := hudStage(view, turnWorkflowStageCriticLLM)
		if !found || view.Status != "recovering" || view.EndedAt != nil || view.Severity != "warning" || view.Error.RecoveryActions[0].Status != strings.TrimSpace(status) || view.Error.RecoveryActions[0].StatusMessageKey != "told" ||
			stage.Status != "running" || stage.EndedAt != nil || stage.DurationMS != 0 || view.CurrentStage.Key != stage.Key || hudFact(view, "finality") != "recovering deferred critic_reprocessing_running warning" || ledger.activeBySession["s"] != "r" {
			t.Errorf("%s: %+v", status, view)
		}
		ledger.updateRecoveryResult("s", 3, "v1", "terminal", "x", artifactSaveResult{})
	}
	if view, found := ledger.setRecoveryActionStatus("r", turnWorkflowHUDRecoveryRetryDerivedTurn, "failed", ""); !found || view.Status != "failed" || view.Error.RecoveryActions[0].Status != "failed" || ledger.activeBySession["s"] != "" {
		t.Errorf("%+v", view)
	}
	// A failure outside of the known stages can be repeated too.
	ledger.begin("q", "s2", 1)
	ledger.failWithDetails("q", "X", "m", "elsewhere", true, hudQueued)
	if view, found := ledger.setRecoveryActionStatus("q", turnWorkflowHUDRecoveryRetryDerivedTurn, "running", ""); !found || view.Status != "recovering" || view.CurrentStage.Key != turnWorkflowStagePrepareSource {
		t.Errorf("%+v", view)
	}
}

func TestWarningsAreToldOnce(t *testing.T) {
	ledger := newTurnWorkflowHUDLedger()
	ledger.begin("r", "s", 1)
	for range 2 {
		ledger.addNotice("r", " A ", " a ", " x ")
	}
	if view := hudView(t, ledger, "r"); view.Severity != "normal" || !reflect.DeepEqual(view.Warnings, []turnWorkflowHUDNotice{{Code: "A", MessageKey: "a", StageKey: "x"}}) {
		t.Errorf("%+v", view.Warnings)
	}
	ledger.addWarning("r", "A", "a", "x")
	if view := hudView(t, ledger, "r"); view.Severity != "normal" {
		t.Errorf("a repeated one: %s", view.Severity)
	}
	ledger.addWarning("r", "A", "a", "y")
	ledger.addWarning("r", "B", "b", "y")
	if view := hudView(t, ledger, "r"); view.Severity != "warning" || len(view.Warnings) != 3 {
		t.Errorf("%s %+v", view.Severity, view.Warnings)
	}
}

func TestCompletionTellsHowItEnded(t *testing.T) {
	for _, test := range []struct{ code, before, want string }{
		{"", "normal", "completed normal   accepted delivered active_final_accepted normal"},
		{"", "awaiting", "completed normal   accepted delivered active_final_accepted normal"},
		{"", "warning", "completed_with_warning warning   accepted delivered active_final_accepted normal"},
		{"", "error fact", "completed error   accepted delivered active_final_accepted normal"},
		{" OOC_TURN_SKIPPED ", "normal", "completed notice ooc attention cancelled dropped ooc_input_cancelled notice"},
		{"LOGICAL_TURN_REPLACED", "normal", "completed notice reroll  accepted delivered active_final_accepted normal"},
		{"DUPLICATE_X", "normal", "completed notice duplicate  existing_preserved dropped duplicate_x notice"},
		{"DUPLICATE_X", "warning", "completed_with_warning warning duplicate  existing_preserved dropped duplicate_x warning"},
	} {
		ledger := newTurnWorkflowHUDLedger()
		ledger.begin("r", "s", 1)
		switch test.before {
		case "awaiting":
			ledger.awaitFinal("r")
			if view := hudView(t, ledger, "r"); view.Status != "awaiting_final_output" || view.Severity != "notice" || view.DismissalPolicy != turnWorkflowHUDDismissNone || hudFact(view, "backend_processing") != "waiting deferred awaiting_risu_host_final notice" || hudFact(view, "finality") != "awaiting_final_output deferred awaiting_risu_host_final notice" {
				t.Errorf("%+v", view)
			}
		case "warning":
			ledger.addWarning("r", "A", "a", "x")
		case "error fact":
			ledger.setPersistenceFailureDetail("r", "vector_index", " LOST ", " why ", -1)
			if view := hudView(t, ledger, "r"); hudFact(view, "vector_index") != "failed dropped LOST error" {
				t.Errorf("%s", hudFact(view, "vector_index"))
			}
		}
		ledger.completeWithNotice("r", "", "", test.code)
		view := hudView(t, ledger, "r")
		if got := strings.Join([]string{view.Status, view.Severity, view.NoticeKind, view.PresentationTone, hudFact(view, "finality")}, " "); got != test.want {
			t.Errorf("%+v:\n%q, want\n%q", test, got, test.want)
		}
		if view.EndedAt == nil || view.CurrentStage.Key != turnWorkflowStageComplete || view.CurrentStage.Status != "succeeded" || hudStage(view, turnWorkflowStagePrepareSource).Status != "succeeded" || (view.DisplayMode == "notice") != (test.code != "") || ledger.activeBySession["s"] != "" {
			t.Errorf("%+v: %+v", test, view)
		}
		dismiss := turnWorkflowHUDDismissCardOrX
		if view.Severity == "warning" || view.Severity == "error" {
			dismiss = turnWorkflowHUDDismissXOnly
		}
		if view.DismissalPolicy != dismiss {
			t.Errorf("%+v: %s", test, view.DismissalPolicy)
		}
	}
	for code, want := range map[string]string{"ooc_input_cancelled": "ooc", " ASSISTANT_OUTPUT_DELETE_DETECTED": "delete", "ASSISTANT_OUTPUT_DELETE_CONFIRMED": "delete", "ASSISTANT_OUTPUT_DELETE_SYNC_PARTIAL": "delete", "DUPLICATE_PAIR_REPLAY": "duplicate", "": "operation", "NOT_DUPLICATE_": "operation"} {
		if got := turnWorkflowHUDNoticeKind(code); got != want {
			t.Errorf("%q: %s", code, got)
		}
	}
}

func TestAnotherAttemptReplacesTheLast(t *testing.T) {
	ledger := newTurnWorkflowHUDLedger()
	ledger.begin("first", "s", 4)
	ledger.fail("first", "x", "x", turnWorkflowStageRecall, true)
	if view := ledger.begin("second", "s", 4); view.Attempt != 2 {
		t.Errorf("begins as attempt %d", view.Attempt)
	}
	if first, second := hudView(t, ledger, "first"), hudView(t, ledger, "second"); second.Attempt != 2 || first.Status != "invalidated" || first.Error != nil || first.EndedAt == nil || first.CurrentStage.ReasonCode != "superseded_by_new_attempt" || hudFact(first, "finality") != "invalidated dropped superseded_by_new_attempt warning" {
		t.Errorf("%+v, attempt %d", first, second.Attempt)
	}
	// Moved to another turn, it no longer counts for the first one.
	ledger.setLogicalTurn("second", 5)
	ledger.begin("third", "s", 4)
	if second, third := hudView(t, ledger, "second"), hudView(t, ledger, "third"); second.LogicalTurn != 5 || second.Attempt != 1 || third.Attempt != 2 {
		t.Errorf("attempts %d and %d", second.Attempt, third.Attempt)
	}
	// A mere notice shows no stage.
	ledger.recordOperation(newTurnWorkflowHUDOperationNotice("notice", "s", 9, "failed", "error", "", "", "X"))
	ledger.setLogicalTurn("notice", 9)
	ledger.begin("fourth", "s", 9)
	if notice := hudView(t, ledger, "notice"); notice.Status != "invalidated" || notice.CurrentStage != nil {
		t.Errorf("%+v", notice)
	}
}

func TestRoomIsMadeForTheNewest(t *testing.T) {
	ledger := newTurnWorkflowHUDLedger()
	ledger.maxEntries = 3
	for _, id := range []string{"a", "b", "c"} {
		ledger.begin(id, "s-"+id, 1)
	}
	ledger.complete("c")
	ledger.complete("b")
	left := func() string {
		return strings.Join(slices.Sorted(maps.Keys(ledger.entries)), "")
	}
	for _, step := range [][2]string{{"d", "abd"}, {"e", "ade"}, {"f", "def"}} {
		ledger.begin(step[0], "s-"+step[0], 1)
		if left() != step[1] {
			t.Errorf("after %s: %s", step[0], left())
		}
	}
	// A notice makes room as well and is not the one that goes.
	ledger.recordOperation(turnWorkflowHUDViewModel{RequestID: "n", ChatSessionID: "s-n", Status: "completed"})
	if left() != "efn" {
		t.Error(left())
	}
	if ledger.activeBySession["s-a"] != "" || len(ledger.latestByTurn) != 2 || len(ledger.attemptByTurn) != 2 {
		t.Errorf("still known: %v %v %v", ledger.activeBySession, ledger.latestByTurn, ledger.attemptByTurn)
	}
}

// hudStream follows request "r" and gives what it was told when it ends.
func hudStream(t *testing.T, ledger *turnWorkflowHUDLedger) (told chan string, ended chan error) {
	told, ended = make(chan string, 100), make(chan error, 1)
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(stop)
	go func() {
		_, err := ledger.streamSnapshots(ctx, " r ", 0, func(view turnWorkflowHUDViewModel) error {
			told <- view.Status
			return nil
		})
		ended <- err
	}()
	return told, ended
}

func TestStreamEndsWithItsEntry(t *testing.T) {
	for name, end := range map[string]func(*turnWorkflowHUDLedger){
		"made room": func(l *turnWorkflowHUDLedger) { l.maxEntries = 1; l.begin("other", "s2", 1) },
		"replaced": func(l *turnWorkflowHUDLedger) {
			l.recordOperation(turnWorkflowHUDViewModel{RequestID: "r", ChatSessionID: "s", NoticeCode: "X"})
		},
		"superseded": func(l *turnWorkflowHUDLedger) { l.begin("other", "s", 1) },
	} {
		ledger := newTurnWorkflowHUDLedger()
		ledger.begin("r", "s", 0)
		told, ended := hudStream(t, ledger)
		if first := <-told; first != "running" {
			t.Errorf("%s: first %s", name, first)
		}
		end(ledger)
		if err := <-ended; err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	ledger := newTurnWorkflowHUDLedger()
	ledger.begin("r", "s", 0)
	if known, err := ledger.streamSnapshots(t.Context(), "r", 0, func(turnWorkflowHUDViewModel) error { return errBroken }); !known || err != errBroken {
		t.Errorf("%v %v", known, err)
	}
	gone, stop := context.WithCancel(t.Context())
	stop()
	if known, err := ledger.streamSnapshots(gone, "other", 0, nil); known || err != context.Canceled {
		t.Errorf("%v %v", known, err)
	}
	// Who has seen the end already is told nothing more.
	ledger.complete("r")
	if known, err := ledger.streamSnapshots(t.Context(), "r", 1000, nil); !known || err != nil {
		t.Errorf("%v %v", known, err)
	}
}

func TestWaitingForAChange(t *testing.T) {
	ledger := newTurnWorkflowHUDLedger()
	ledger.begin("r", "s", 0)
	revision := hudView(t, ledger, "r").Revision
	if view, found := ledger.waitSnapshot(t.Context(), " r ", revision, time.Millisecond); !found || view.Revision != revision {
		t.Errorf("after the time: %v %d", found, view.Revision)
	}
	if view, found := ledger.waitSnapshot(t.Context(), "r", revision, -time.Hour); !found || view.Revision != revision {
		t.Errorf("without time: %v", found)
	}
	gone, stop := context.WithCancel(t.Context())
	stop()
	if _, found := ledger.waitSnapshot(gone, "r", revision, time.Hour); found {
		t.Error("who has gone was answered")
	}
	ledger.complete("r")
	last := hudView(t, ledger, "r").Revision
	if view, found := ledger.waitSnapshot(t.Context(), "r", last, time.Hour); !found || view.Status != "completed" {
		t.Errorf("after the end: %v", found)
	}
}

func TestOperationsAreRecordedOnce(t *testing.T) {
	ledger := newTurnWorkflowHUDLedger()
	view := turnWorkflowHUDViewModel{RequestID: "r", ChatSessionID: "s", NoticeCode: "A", TitleKey: "first"}
	if got := ledger.recordOperation(view); got.TitleKey != "first" || got.UpdatedAt.IsZero() {
		t.Errorf("%+v", got)
	}
	view.TitleKey = "second"
	if got := ledger.recordOperation(view); got.TitleKey != "first" {
		t.Errorf("the same again: %+v", got)
	}
	for _, change := range []func(){func() { view.NoticeCode = "B" }, func() { view.ChatSessionID = "s2" }} {
		change()
		if got := ledger.recordOperation(view); got.TitleKey != "second" || got.NoticeCode != view.NoticeCode {
			t.Errorf("another: %+v", got)
		}
		ledger.entries["r"].view.TitleKey = "changed"
	}
	ledger.begin("later", "s2", 1)
	if latest, found := ledger.latestSnapshotForSession(" s2 "); !found || latest.RequestID != "later" {
		t.Errorf("%+v", latest)
	}
	ledger.setHostTurn("r", 1, true)
	if latest, _ := ledger.latestSnapshotForSession("s2"); latest.RequestID != "r" {
		t.Errorf("%+v", latest)
	}
	for _, unknown := range []string{"", "s", "x"} {
		if _, found := ledger.latestSnapshotForSession(unknown); found {
			t.Errorf("%q is known", unknown)
		}
	}
}

func TestTurnsOfHostAndBackend(t *testing.T) {
	for _, test := range []struct {
		host, backend int
		observed      bool
		want          string
	}{
		{0, 0, true, "unobserved host_turn_unobserved 0"}, {5, 5, false, "unobserved host_turn_unobserved 0"}, {-1, 5, true, "unobserved host_turn_unobserved 0"},
		{5, 0, true, "unobserved backend_turn_unobserved 5"}, {5, 5, true, "aligned host_backend_turn_aligned 5"},
		{6, 5, true, "host_ahead host_turn_ahead_of_backend 6"}, {4, 5, true, "backend_ahead backend_turn_ahead_of_host 4"},
	} {
		ledger := newTurnWorkflowHUDLedger()
		ledger.begin("r", "s", test.backend)
		ledger.setHostTurn("r", test.host, test.observed)
		view := hudView(t, ledger, "r")
		if got := fmt.Sprint(view.TurnAlignment.State, " ", view.TurnAlignment.ReasonCode, " ", view.HostTurn); got != test.want || view.TurnAlignment.HostTurn != view.HostTurn || view.TurnAlignment.BackendTurn != test.backend {
			t.Errorf("%+v: %s", test, got)
		}
	}
}

func TestFactsAreMadeWhole(t *testing.T) {
	ledger := newTurnWorkflowHUDLedger()
	ledger.begin("r", "s", 0)
	ledger.setFact("r", turnWorkflowHUDFact{Key: " new ", Disposition: "odd", Severity: " WARN ", Count: intValuePtr(3)})
	view := hudView(t, ledger, "r")
	if got, want := view.Facts[len(view.Facts)-1], (turnWorkflowHUDFact{Key: "new", Owner: "go_backend", Scope: "current_request", Status: "unobserved", Disposition: "deferred", ReasonCode: "invalid_disposition_normalized", Severity: "warning", Count: intValuePtr(3)}); !reflect.DeepEqual(got, want) || view.Severity != "warning" {
		t.Errorf("%+v", got)
	}
	// What was handed out does not change with the ledger.
	*view.Facts[len(view.Facts)-1].Count = 9
	if got := hudView(t, ledger, "r"); *got.Facts[len(got.Facts)-1].Count != 3 {
		t.Error("the count is shared")
	}
	for value, want := range map[string]string{"error": "error", "FAILED": "error", "fail": "error", "warn": "warning", "info": "notice", "informational": "notice", "notice": "notice", "": "normal", "odd": "normal"} {
		if got := normalizeTurnWorkflowHUDSeverity(value); got != want {
			t.Errorf("%q: %s", value, got)
		}
	}
	for status, want := range map[string]string{
		"": "unobserved deferred persistence_status_unobserved notice", " OK ": "ok delivered ok normal", "saved": "saved delivered saved normal", "upserted": "upserted delivered upserted normal", "empty": "empty delivered empty normal", "existing": "existing delivered existing normal",
		"delayed": "delayed deferred delayed notice", "queued": "queued deferred queued notice", "pending": "pending deferred pending notice", "not_requested": "not_requested deferred not_requested notice", "skipped": "skipped dropped skipped notice", "odd": "odd deferred odd notice",
		"vector_not_configured": "vector_not_configured dropped vector_not_configured warning", "missing_embedding_config": "missing_embedding_config dropped missing_embedding_config warning", "missing_config": "missing_config dropped missing_config warning", "missing_embedding": "missing_embedding dropped missing_embedding warning", "empty_embedding": "empty_embedding dropped empty_embedding warning", "missing_source_row_id": "missing_source_row_id dropped missing_source_row_id warning", "not_checked_no_raw": "not_checked_no_raw dropped not_checked_no_raw warning",
		"error": "error dropped error error", "error: x": "error: x dropped error: x error", "failed": "failed dropped failed error",
	} {
		fact := turnWorkflowHUDPersistenceFact("k", "o", status, -2)
		if got := hudFact(turnWorkflowHUDViewModel{Facts: []turnWorkflowHUDFact{fact}}, "k"); got != want || *fact.Count != 0 || fact.Scope != "current_turn" {
			t.Errorf("%q: %s", status, got)
		}
	}
}

func TestPreprocessingCallsKeepTheirPlace(t *testing.T) {
	ledger := newTurnWorkflowHUDLedger()
	ledger.begin("r", "s", 0)
	call := func(role string, round int, ms int64, shared string, status string, source ...string) {
		ledger.recordPreprocessingCall("r", role, turnWorkflowHUDPreprocessingCall{Round: round, DurationMS: ms, SharedRequestID: shared, Status: status, Dispatched: status != ""}, source...)
	}
	last := len(multiAgentRoles) - 1
	call("guest", 1, 1, "", "")
	call(multiAgentRoles[last], 1, 10, "both", "failed")
	call(multiAgentRoles[0], 1, 30, "both", "succeeded", "chosen")
	call("visitor", 1, 1, "", "")
	call(multiAgentRoles[0], 2, 5, "", "repaired")
	call(multiAgentRoles[0], 2, 7, "", "failed")
	view := hudView(t, ledger, "r")
	var got []string
	for _, role := range view.Preprocessing {
		got = append(got, fmt.Sprint(role.Role, " ", role.DurationMS, " ", len(role.Calls), " ", role.SelectionSource))
	}
	if want := []string{multiAgentRoles[0] + " 37 2 chosen", multiAgentRoles[last] + " 10 1 ", "guest 1 1 ", "visitor 1 1 "}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	got = nil
	for _, request := range view.PreprocessingRequests {
		got = append(got, fmt.Sprint(request.ID, " ", request.Status, " ", request.DurationMS, " ", request.TimerRole, " ", request.DisplayRow))
	}
	if want := []string{"both partial 30 " + multiAgentRoles[0] + " 1", "round:2:" + multiAgentRoles[0] + " failed 7 " + multiAgentRoles[0] + " 1"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

func TestMemorySelectionCountsWhatWasLeftOut(t *testing.T) {
	got := buildTurnWorkflowHUDMemorySelection(map[string]any{
		"items": []any{
			map[string]any{"delivered": true, "source_row_id": 7, "turn_index": 2, "final_text": " a  text ", "selection_lane": "l"},
			map[string]any{"delivered": true, "protected_guard": true, "final_text": "private", "delivery_status": "kept"},
			map[string]any{"final_text": "unused"}, map[string]any{"reason_code": " full ", "delivery_status": "x"},
		},
		"pre_render_protected_duplicates": []any{map[string]any{"reason": "twice"}, map[string]any{"reason_code": "full"}, "nonsense"},
		"protected_relevance_dropped":     []any{map[string]any{}},
	}, map[string]any{"classes": []any{map[string]any{"key": "l", "eligible_count": 4, "selected_count": 3, "deferred_count": 2, "deduplicated_count": 1}}, "core_objective_memory": map[string]any{"status": "ok", "secret": "x"}})
	if want := map[string]int{"not_selected": 3, "full": 2, "twice": 1}; !reflect.DeepEqual(got.ExclusionReasons, want) || got.DeliveredCount != 2 || got.DeferredCount != 2 || got.Status != "empty" || got.PrivateTextExposed {
		t.Errorf("%+v", got)
	}
	if want := []turnWorkflowHUDMemoryItem{{"7", 2, "l", "delivered", "selected_within_final_delivery_plan", false, "a text"}, {"", 0, "", "delivered", "kept", true, ""}, {"", 0, "", "deferred", "not_selected", false, ""}, {"", 0, "", "deferred", "full", false, ""}}; !reflect.DeepEqual(got.Items, want) {
		t.Errorf("%+v", got.Items)
	}
	if !reflect.DeepEqual(got.Lanes, []turnWorkflowHUDMemoryLane{{"l", 4, 3, 2, 1}}) || !reflect.DeepEqual(got.CoreObjective, map[string]any{"status": "ok"}) {
		t.Errorf("%+v %+v", got.Lanes, got.CoreObjective)
	}
}

func TestWorkflowRoutesRefuseNonsense(t *testing.T) {
	s := &Server{TurnWorkflows: newTurnWorkflowHUDLedger()}
	s.TurnWorkflows.begin("r", "s", 0)
	call := func(s *Server, method, path, body string) string {
		mux := http.NewServeMux()
		s.registerTurnRoutes(mux)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, "/turn-workflow/"+path, strings.NewReader(body)))
		var answer map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &answer)
		return fmt.Sprint(rec.Code, " ", answer["code"], " ", answer["status"])
	}
	const contract = `"contract_version": "` + turnWorkflowHUDNoticeObservationContractVersion + `"`
	for _, test := range [][4]string{
		{"GET", "status?request_id=+", "", "400 missing_param error"},
		{"GET", "status?request_id=r", "", "200 <nil> running"},
		{"GET", "status?request_id=r&after_revision=99&wait_ms=-5", "", "200 <nil> running"},
		{"GET", "events", "", "400 missing_param error"},
		{"POST", "notice", "{", "400 bad_request error"},
		{"POST", "notice", "{}", "400 unsupported_contract error"},
		{"POST", "notice", "{" + contract + `, "request_id": "a"}`, "400 missing_param error"},
		{"POST", "notice", "{" + contract + `, "chat_session_id": "a"}`, "400 missing_param error"},
		{"POST", "notice", "{" + contract + `, "request_id": "a", "chat_session_id": "a", "kind": "x"}`, "400 unsupported_notice_kind error"},
		{"POST", "notice", "{" + contract + `, "request_id": "a", "chat_session_id": "a", "kind": "ooc_input_cancelled", "host_turn": -3}`, "200 <nil> completed"},
	} {
		if got := call(s, test[0], test[1], test[2]); got != test[3] {
			t.Errorf("%s %s %s: %s", test[0], test[1], test[2], got)
		}
	}
	if got := call(&Server{}, "GET", "events?request_id=r", ""); got != "404 unknown_workflow error" {
		t.Error(got)
	}
	if got := call(&Server{}, "GET", "status?request_id=r", ""); got != "200 <nil> unknown" {
		t.Error(got)
	}
	rec := httptest.NewRecorder()
	if s.handleTurnWorkflowHUDEvents(plainWriter{rec}, httptest.NewRequest("GET", "/?request_id=r", nil)); rec.Code != 500 || !strings.Contains(rec.Body.String(), "stream_transport_unavailable") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	// The time to follow it is over, and the reader is gone.
	rec = httptest.NewRecorder()
	s.handleTurnWorkflowHUDEvents(rec, httptest.NewRequest("GET", "/?request_id=r&wait_ms=20", nil))
	if strings.Count(rec.Body.String(), "\n") != 1 || rec.Header().Get("Content-Type") != "application/x-ndjson" {
		t.Errorf("%q", rec.Body)
	}
	s.handleTurnWorkflowHUDEvents(goneWriter{httptest.NewRecorder()}, httptest.NewRequest("GET", "/?request_id=r", nil))
}

type goneWriter struct{ *httptest.ResponseRecorder }

func (goneWriter) Write([]byte) (int, error) { return 0, errBroken }

func TestTurnIsFoundFromTheChat(t *testing.T) {
	user, answer := "user", "assistant"
	seen := func(roles ...string) []turnWorkflowHUDObservedMessage {
		var out []turnWorkflowHUDObservedMessage
		for i, role := range roles {
			out = append(out, turnWorkflowHUDObservedMessage{index: i, role: role})
		}
		return out
	}
	stored := []store.ChatLog{{TurnIndex: 1, Role: user, Content: "one"}, {TurnIndex: 2, Role: " User ", Content: " two "}, {TurnIndex: 2, Role: answer, Content: "a"}, {TurnIndex: 1, Role: answer}}
	for _, test := range []struct {
		name    string
		input   string
		seen    []turnWorkflowHUDObservedMessage
		current int
		stored  []store.ChatLog
		want    int
	}{
		{"nothing known", "", nil, 0, nil, 1},
		{"first of an unsaved chat", "x", seen(user, answer, user, answer, user), 4, nil, 3},
		{"next one", "two", seen(user, answer, user, answer, user), 4, stored, 3},
		{"the last again", "x", seen(user, answer, user), 2, stored, 2},
		{"far ahead", "x", seen(user, answer, user, answer, user, answer, user, answer, user), 8, stored, 5},
		{"behind, same text", " two", seen(user), 0, stored, 2},
		{"behind, other text", "x", seen(user), 0, stored, 3},
		{"no text", "", seen(user), 0, stored, 3},
		{"not a user message", "two", seen(user, answer), 1, stored, 2},
		{"other roles, two in a row", "x", seen("system", user, user, answer, answer, user), 5, stored, 2},
	} {
		request, decision := turnWorkflowHUDPrepareFixture(test.input, test.seen, test.current)
		if got := resolvePrepareTurnWorkflowLogicalTurn(request, decision, test.stored); got != test.want {
			t.Errorf("%s: turn %d, want %d", test.name, got, test.want)
		}
	}
	request, decision := turnWorkflowHUDPrepareFixture("two", seen(user, answer, user, answer, user), 4)
	turn := 8
	request.PrepareTurnRequest.TurnIndex = &turn
	if got := resolvePrepareTurnWorkflowLogicalTurn(request, decision, stored); got != 8 {
		t.Errorf("given: %d", got)
	}
	turn = 0
	if got := resolvePrepareTurnWorkflowLogicalTurn(request, decision, stored); got != 3 {
		t.Errorf("given as 0: %d", got)
	}
	request.HostObservations.ActiveChat[4].Role = nil
	request.HostObservations.ActiveChat[3].MessageIndex = nil
	if _, found := prepareTurnWorkflowHostOrdinal(request, decision); found {
		t.Error("a message without a role is the user's")
	}
	for _, change := range []func(){func() { decision.Envelope.Identity.MessageIndex = nil }, func() { decision.Envelope = nil }, func() { request.HostObservations = nil }} {
		change()
		if _, found := prepareTurnWorkflowHostOrdinal(request, decision); found {
			t.Error("a place without an observation")
		}
	}
	if got := resolvePrepareTurnWorkflowLogicalTurn(request, decision, []store.ChatLog{{TurnIndex: 2, Role: answer, Content: "two"}}); got != 3 {
		t.Errorf("no user text: %d", got)
	}
}

func TestOnlyOfferedActionsAreFound(t *testing.T) {
	failure := &turnWorkflowHUDError{RecoveryActions: []turnWorkflowHUDRecoveryAction{{ID: "a", Status: "available"}, {ID: "b", Status: "running"}}}
	for id, want := range map[string]string{" b ": "running", "a": "available", "": "", "c": ""} {
		if action, found := turnWorkflowHUDRecoveryActionByID(failure, id); action.Status != want || found != (want != "") {
			t.Errorf("%q: %+v %v", id, action, found)
		}
	}
	if _, found := turnWorkflowHUDRecoveryActionByID(nil, "a"); found {
		t.Error("an action without a failure")
	}
}
