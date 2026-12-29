package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/dto"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

func TestClaudeRequestTakesOnlyWhatTheModelAccepts(t *testing.T) {
	adaptive, budgeted := map[string]any{"type": "adaptive"}, map[string]any{"type": "enabled", "budget_tokens": 1024.0}
	for _, tc := range []struct {
		model, effort string
		budget, max   int64
		temperature   any // nil: not sent
		thinking      any
		sentEffort    any
		refused       bool
	}{
		// From 4.7 on a temperature other than 1 is refused, thinking or not.
		{model: "claude-opus-5-6", max: 2048}, {model: "claude-opus-4-7", max: 2048, effort: "none"}, {model: "claude-opus-5", max: 2048, budget: 1024},
		{model: "claude-opus-5-6", max: 2048, effort: " XHigh ", thinking: adaptive, sentEffort: "xhigh"},
		{model: "anthropic/claude-sonnet-4.8", max: 2048, effort: "max", thinking: adaptive, sentEffort: "max"},
		{model: "claude-haiku-5-5", max: 2048, effort: "minimal", thinking: adaptive, sentEffort: "low"},
		{model: "claude-opus-5-6", max: 2048, effort: "enormous"},
		{model: "claude-sonnet-4-6", max: 2048, temperature: 0.3},
		{model: "claude-sonnet-4-6", max: 2048, effort: "xhigh", thinking: adaptive, sentEffort: "max"},
		{model: "claude-haiku-4-5-20251001", max: 2048, effort: "high", temperature: 0.3},
		{model: "claude-haiku-4-5", max: 2048, budget: 1023, temperature: 0.3},
		{model: "claude-haiku-4-5", max: 1025, budget: 1024, thinking: budgeted},
		{model: "claude-haiku-4-5", max: 1024, budget: 1024, refused: true},
		{model: "claude-3-7-sonnet", max: 2048, budget: 1024, thinking: budgeted},
		{model: "claude-3-5-sonnet", max: 2048, budget: 1024, effort: "high", temperature: 0.3},
		{model: "kimi-k2", max: 2048, budget: 1024, effort: "high", temperature: 0.3},
	} {
		body := map[string]any{}
		sent := 0
		old := proxyHTTPClient
		proxyHTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			sent++
			raw, _ := io.ReadAll(r.Body)
			body = map[string]any{}
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Error(err)
			}
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"content":[{"type":"text","text":"ok"},{"type":"web_search_tool_result","content":[{"type":"web_search_result","url":"https://a.wiki/x","title":"X"}]}],"stop_reason":"end_turn"}`))}, nil
		})}
		check := func(way string, err error) {
			t.Helper()
			if tc.refused {
				if sent != 0 || !strings.Contains(errorString(err), "must be smaller than max_tokens") {
					t.Errorf("%s %+v: sent %d, %v", way, tc, sent, err)
				}
				return
			}
			if err != nil || sent != 1 || !reflect.DeepEqual(body["temperature"], tc.temperature) || !reflect.DeepEqual(body["thinking"], tc.thinking) ||
				mapFromAny(body["output_config"])["effort"] != tc.sentEffort || body["max_tokens"] != float64(tc.max) {
				t.Errorf("%s %+v: %v, sent %v", way, tc, err, body)
			}
			sent = 0
		}
		temperature := 0.3
		_, _, err := performProxyPluginMain(context.Background(), dto.ProxyPluginMainRequest{
			APIKey: strPtr("k"), Endpoint: strPtr("https://api.anthropic.com"), Model: &tc.model, Provider: strPtr("claude"), Messages: []any{map[string]any{"role": "user", "content": "x"}},
			Temperature: &temperature, MaxTokens: &tc.max, ReasoningEffort: &tc.effort, ReasoningBudgetTokens: &tc.budget,
		})
		check("call", err)
		found, err := executeClaudeNativeSourceSearch(context.Background(), completeTurnLLMConfig{APIKey: "k", Model: tc.model, Temperature: 0.3, MaxTokens: tc.max, ReasoningEffort: tc.effort, ReasoningBudgetTokens: tc.budget}, "find")
		check("search", err)
		if !tc.refused && !reflect.DeepEqual(found, []sourceSearchProviderResult{{URL: "https://a.wiki/x", Title: "X"}}) {
			t.Errorf("%s found %+v", tc.model, found)
		}
		proxyHTTPClient = old
	}
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// Rules for a domain and for one below it: the closer one counts, every time.
func TestSearchResultsFollowTheClosestDomainRule(t *testing.T) {
	rule := func(domain, kind string, confirmed bool) store.SourceDiscoveryDomainPolicy {
		return store.SourceDiscoveryDomainPolicy{Domain: domain, SourceType: kind, AccessClass: "public_web", PolicyConfirmed: confirmed}
	}
	input := store.SourceDiscoveryInput{DomainPolicies: []store.SourceDiscoveryDomainPolicy{rule(" A.com. ", "far", true), rule("wiki.a.com", "near", true), rule("shop.a.com", "shop", false), rule(" ", "all", true)}}
	results := []sourceSearchProviderResult{}
	for _, url := range []string{"https://a.com/1", "https://EN.wiki.a.com./2", "https://wiki.a.com/3", "https://x.a.com/4", "https://shop.a.com/5", "https://nota.com/6", "https://a.com/1", "://bad", "/relative"} {
		results = append(results, sourceSearchProviderResult{URL: url})
	}
	for range 30 {
		sources, unmatched := providerSourcesFromResults(input, results)
		got := []string{}
		for _, source := range sources {
			got = append(got, source.URL+" "+source.SourceType)
		}
		if want := []string{"https://a.com/1 far", "https://EN.wiki.a.com./2 near", "https://wiki.a.com/3 near", "https://x.a.com/4 far"}; !reflect.DeepEqual(got, want) || unmatched != 5 {
			t.Fatalf("got %q, %d left out", got, unmatched)
		}
	}
	sources, unmatched := providerSourcesFromResults(store.SourceDiscoveryInput{}, results[:2])
	if len(sources) != 2 || unmatched != 0 || sources[0] != (store.SourceDiscoverySource{URL: "https://a.com/1", SourceType: "community_wiki", AccessClass: "public_web", PolicyConfirmed: true}) {
		t.Errorf("without rules: %+v, %d", sources, unmatched)
	}
}
