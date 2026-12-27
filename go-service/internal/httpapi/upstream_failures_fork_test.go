package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/dto"
)

func resetUpstreamFailuresForTest(t *testing.T) {
	t.Helper()
	old := upstreamFailures
	upstreamFailures = &upstreamFailureTracker{}
	t.Cleanup(func() { upstreamFailures = old })
}

func TestUpstreamFailuresCountOnlyFailuresInARow(t *testing.T) {
	tracker := &upstreamFailureTracker{}
	ctx, now := context.Background(), time.Now()
	fail := func(ctx context.Context, model string, times int) {
		for range times {
			tracker.record(ctx, "llm", "OpenAI", model, "sk-secret", "critic", errors.New("bad key sk-secret"), now)
		}
	}
	fail(ctx, "a", 2)
	if got := tracker.failing(now); len(got) != 0 {
		t.Fatalf("two failures already alert: %+v", got)
	}
	tracker.record(ctx, "llm", "openai", "a", "", "critic", nil, now)
	fail(ctx, "a", 2)
	if got := tracker.failing(now); len(got) != 0 {
		t.Fatalf("a success did not restart the count: %+v", got)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	fail(canceled, "a", 5)
	fail(withoutUpstreamFailureTracking(ctx), "a", 5)
	tracker.record(ctx, "llm", "openai", "a", "", "critic", &proxyLocalRequestError{Stage: "configuration"}, now)
	if got := tracker.failing(now); len(got) != 0 {
		t.Fatalf("calls that say nothing about the model were counted: %+v", got)
	}
	fail(ctx, "a", 1)
	got := tracker.failing(now)
	if len(got) != 1 || got[0].Count != 3 || got[0].Model != "a" || strings.Contains(got[0].Error, "sk-secret") {
		t.Fatalf("failing = %+v", got)
	}
	tracker.record(ctx, "llm", "openai", "b", "", "publisher", nil, now)
	if len(tracker.failing(now)) != 1 {
		t.Fatal("other work with another model ended the count")
	}
	tracker.record(ctx, "llm", "openai", "b", "", "critic", nil, now)
	if len(tracker.failing(now)) != 0 {
		t.Fatal("the replaced model still alerts")
	}
	fail(ctx, "a", 3)
	if got := tracker.failing(now.Add(upstreamFailureStale + time.Second)); len(got) != 0 {
		t.Fatalf("a stale count still alerts: %+v", got)
	}
}

func TestUpstreamFailuresSeeRealCalls(t *testing.T) {
	resetUpstreamFailuresForTest(t)
	list := func() string {
		rec := httptest.NewRecorder()
		NewServer(config.Default()).handleUpstreamFailures(rec, httptest.NewRequest(http.MethodGet, "/upstream-failures", nil))
		return rec.Body.String()
	}
	if got := list(); !strings.Contains(got, `"failing":[]`) {
		t.Fatalf("empty list = %s", got)
	}
	answerEmbeddingsForTest(t, http.StatusNotFound, `{"error":{"message":"No endpoints found for m."}}`)
	embedder := completeTurnEmbeddingConfig{Provider: "custom", APIKey: "sk-secret", Endpoint: "https://e.example.com/v1/embeddings", Model: "m", TimeoutMs: 5000}
	provider, key, endpoint, model := "openai", "sk-secret", "https://api.example.com/v1", "critic-model"
	req := dto.ProxyPluginMainRequest{Provider: &provider, APIKey: &key, Endpoint: &endpoint, Model: &model, Messages: []any{map[string]any{"role": "user", "content": "hi"}}}
	for range 3 {
		if _, _, err := callQueryEmbedding(context.Background(), embedder, "text"); err == nil {
			t.Fatal("embedding should fail")
		}
		if _, _, err := performProxyPluginMain(context.Background(), req); err == nil {
			t.Fatal("LLM call should fail")
		}
	}
	got := list()
	if !strings.Contains(got, `"kind":"embedding"`) || !strings.Contains(got, `"kind":"llm"`) || !strings.Contains(got, "No endpoints found for m.") || strings.Contains(got, "sk-secret") {
		t.Fatalf("failing = %s", got)
	}
	answerEmbeddingsForTest(t, http.StatusOK, `{"data":[{"embedding":[0.1]}]}`)
	if _, _, err := callQueryEmbedding(context.Background(), embedder, "text"); err != nil {
		t.Fatal(err)
	}
	if got := list(); strings.Contains(got, `"kind":"embedding"`) || !strings.Contains(got, `"kind":"llm"`) {
		t.Fatalf("after an embedding worked = %s", got)
	}
}
