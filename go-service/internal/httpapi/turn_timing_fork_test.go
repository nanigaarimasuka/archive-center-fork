package httpapi

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

func TestTurnSaveTimingLogsEveryStage(t *testing.T) {
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(previous)
	timing := newBackendTimingTrace("test")
	timing.addMilliseconds("critic_llm", 1500.7)
	timing.addMilliseconds("embedding", 20)
	timing.logTurnSave(context.Background())
	if line := log.String(); !strings.Contains(line, "critic_llm_ms=1500 embedding_ms=20") || !strings.Contains(line, "total_ms=") {
		t.Fatalf("log line = %q", line)
	}
}
