package httpapi

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/dto"
)

// A model that stops answering used to show only in the log and in what was
// missing days later. The backend counts failures in a row per model, and the
// plugin floats a card while a count is at the threshold.

const (
	upstreamFailureThreshold = 3
	// A count nobody has added to for this long is about a model no longer
	// in use, or an outage no call has met since.
	upstreamFailureStale = 30 * time.Minute
)

type upstreamFailureStreak struct {
	Kind        string    `json:"kind"`
	Provider    string    `json:"provider"`
	Model       string    `json:"model"`
	Count       int       `json:"count"`
	Error       string    `json:"error"`
	FirstFailed time.Time `json:"first_failed_at"`
	LastFailed  time.Time `json:"last_failed_at"`
	purpose     string
}

type upstreamFailureTracker struct {
	mu      sync.Mutex
	streaks map[string]*upstreamFailureStreak
}

// upstreamFailures is shared by every call: they are made by plain functions
// that do not know the server.
var upstreamFailures = &upstreamFailureTracker{}

type upstreamFailureUntrackedKey struct{}

// withoutUpstreamFailureTracking leaves a call out of the count: one made with
// settings the user is only trying out.
func withoutUpstreamFailureTracking(ctx context.Context) context.Context {
	return context.WithValue(ctx, upstreamFailureUntrackedKey{}, true)
}

// record counts err against the model, or ends its count when err is nil. A
// call the caller gave up on says nothing about the model.
func (t *upstreamFailureTracker) record(ctx context.Context, kind, provider, model, apiKey, purpose string, err error, now time.Time) {
	if ctx.Value(upstreamFailureUntrackedKey{}) != nil || errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	var local *proxyLocalRequestError
	if errors.As(err, &local) {
		return // never sent: the settings are incomplete
	}
	provider, model = strings.ToLower(strings.TrimSpace(provider)), strings.TrimSpace(model)
	key := kind + "\x1f" + provider + "\x1f" + model
	t.mu.Lock()
	defer t.mu.Unlock()
	if err == nil {
		delete(t.streaks, key)
		// The same work succeeding with another model means the failing one
		// was replaced.
		for other, streak := range t.streaks {
			if streak.Kind == kind && streak.purpose == purpose && purpose != "" {
				delete(t.streaks, other)
			}
		}
		return
	}
	streak := t.streaks[key]
	if streak == nil || now.Sub(streak.LastFailed) > upstreamFailureStale {
		if t.streaks == nil {
			t.streaks = map[string]*upstreamFailureStreak{}
		}
		streak = &upstreamFailureStreak{Kind: kind, Provider: provider, Model: model, FirstFailed: now}
		t.streaks[key] = streak
	}
	streak.Count++
	streak.LastFailed, streak.purpose = now, purpose
	detail := []rune(strings.TrimSpace(scrubProxySecret(err.Error(), normalizeConfigSecret(apiKey))))
	streak.Error = string(detail[:min(len(detail), 300)])
}

// failing lists the models at the threshold, the latest failure first.
func (t *upstreamFailureTracker) failing(now time.Time) []upstreamFailureStreak {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := []upstreamFailureStreak{}
	for key, streak := range t.streaks {
		if now.Sub(streak.LastFailed) > upstreamFailureStale {
			delete(t.streaks, key)
		} else if streak.Count >= upstreamFailureThreshold {
			out = append(out, *streak)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastFailed.Equal(out[j].LastFailed) {
			return out[i].LastFailed.After(out[j].LastFailed)
		}
		return out[i].Kind+out[i].Model < out[j].Kind+out[j].Model
	})
	return out
}

func recordLLMOutcome(ctx context.Context, req dto.ProxyPluginMainRequest, policy proxyRequestPolicy, err error) {
	upstreamFailures.record(ctx, "llm", stringPtrValue(req.Provider, ""), stringPtrValue(req.Model, ""), stringPtrValue(req.APIKey, ""), policy.Purpose, err, time.Now().UTC())
}

// All embeddings use one setting, so they share one purpose.
func recordEmbeddingOutcome(ctx context.Context, cfg completeTurnEmbeddingConfig, err error) {
	upstreamFailures.record(ctx, "embedding", cfg.Provider, cfg.Model, cfg.APIKey, "embedding", err, time.Now().UTC())
}

func (s *Server) handleUpstreamFailures(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "failing": upstreamFailures.failing(time.Now().UTC())})
}
