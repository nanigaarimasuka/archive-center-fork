package httpapi

import (
	"context"
	"testing"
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
