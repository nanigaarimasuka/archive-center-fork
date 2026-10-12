package httpapi

import (
	"context"
	"log/slog"
	"sort"
	"time"
)

// logTurnSave writes how long each stage of a turn save took. The response
// carries the same numbers but is not kept, so the log is where the waiting
// for the critic can be told from the server's own work afterwards.
func (t *backendTimingTrace) logTurnSave(ctx context.Context) {
	stages := make([]string, 0, len(t.stagesMS))
	for stage := range t.stagesMS {
		stages = append(stages, stage)
	}
	sort.Strings(stages)
	attrs := []any{"total_ms", time.Since(t.startedAt).Milliseconds()}
	for _, stage := range stages {
		attrs = append(attrs, stage+"_ms", int64(t.stagesMS[stage]))
	}
	slog.InfoContext(ctx, "turn save timing", attrs...)
}
