package httpapi

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/dto"
)

// providerIs replaces the providers by a function that answers like answerWith.
func providerIs(t *testing.T, answer func(*http.Request) string) {
	t.Helper()
	old := proxyHTTPClient
	t.Cleanup(func() { proxyHTTPClient = old })
	proxyHTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		text := answer(r)
		if text == "lost" {
			return nil, errors.New("connection lost")
		}
		status, body := 0, io.Reader(iotestBroken{})
		if code, rest, _ := strings.Cut(text, " "); rest != "cut off" {
			body = strings.NewReader(rest)
			fmt.Sscan(code, &status)
		} else {
			fmt.Sscan(code, &status)
		}
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(body)}, nil
	})}
}

type iotestBroken struct{}

func (iotestBroken) Read([]byte) (int, error) { return 0, errBroken }

func proxyRequest(provider, endpoint, model string) dto.ProxyPluginMainRequest {
	return dto.ProxyPluginMainRequest{Provider: &provider, Endpoint: &endpoint, Model: &model, APIKey: strPtr("k-123"),
		Messages: []any{map[string]any{"role": "system", "content": "be kind"}, map[string]any{"role": "user", "content": "hello"}}}
}

func askOnce(req dto.ProxyPluginMainRequest, policy proxyRequestPolicy) (map[string]any, int, error) {
	return callProxyProviderOnce(context.Background(), req, policy, nil)
}

var publisherPolicy = proxyRequestPolicy{Purpose: "publisher"}

func TestProviderAddresses(t *testing.T) {
	for _, tc := range []struct{ provider, endpoint, model, want string }{
		{"opencode", "", "gpt-5", "https://opencode.ai/zen/v1/responses"},
		{"opencode", "", "Grok-4", "https://opencode.ai/zen/v1/responses"},
		{"opencode", "", "muse-spark-1", "https://opencode.ai/zen/v1/responses"},
		{"opencode", "", "claude-opus-5", "https://opencode.ai/zen/v1/messages"},
		{"opencode", "", "qwen3.6", "https://opencode.ai/zen/v1/messages"},
		{"opencode", "", "minimax-m2", "https://opencode.ai/zen/v1/chat/completions"},
		{" OpenCode-Go ", "", "minimax-m2", "https://opencode.ai/zen/go/v1/messages"},
		{"opencode", "", "gemini-3-pro", "https://opencode.ai/zen/v1/models/gemini-3-pro:generateContent"},
		{"opencode", "", "kimi", "https://opencode.ai/zen/v1/chat/completions"},
		{"opencode", "https://x.example/v1/chat/completions/", "claude-opus-5", "https://x.example/v1/chat/completions"},
		{"opencode", "https://x.example/v1/responses", "claude-opus-5", "https://x.example/v1/responses"},
		{"opencode", "https://x.example/v1/messages", "gpt-5", "https://x.example/v1/messages"},
		{"opencode", "https://x.example/v1/models/a", "gpt-5", "https://x.example/v1/models/a:generateContent"},
		{"opencode", "https://x.example/v1/models/a:generateContent", "gpt-5", "https://x.example/v1/models/a:generateContent"},
		{"claude", "", "claude-opus-5", "https://api.anthropic.com/v1/messages"},
		{"claude", " https://a.example/ ", "claude-opus-5", "https://a.example/v1/messages"},
		{"claude", "https://a.example/v1", "claude-opus-5", "https://a.example/v1/messages"},
		{"claude", "https://a.example/v1/messages/", "claude-opus-5", "https://a.example/v1/messages"},
		{"gemini", "", "gemini-3-pro", "https://generativelanguage.googleapis.com/v1beta/models/gemini-3-pro:generateContent"},
		{"ollama", "", "qwen3", "http://127.0.0.1:11434/v1/chat/completions"},
		{"custom", "https://b.example/api/RESPONSES", "m", "https://b.example/api/RESPONSES"},
	} {
		asked := answerWith(t, "200 {}")
		if _, status, err := askOnce(proxyRequest(tc.provider, tc.endpoint, tc.model), publisherPolicy); err != nil || status != 200 || (*asked)[0].url != tc.want {
			t.Errorf("%s %s %s: %d %v %+v", tc.provider, tc.endpoint, tc.model, status, err, *asked)
		}
	}
	for want, tc := range map[string]struct{ endpoint, model, action string }{
		"https://generativelanguage.googleapis.com/v1beta/models/m:embedContent":    {"", " m ", "embedContent"},
		"https://generativelanguage.googleapis.com/v1/models/m:generateContent":     {"https://generativelanguage.googleapis.com/v1/", "m", "other"},
		"https://generativelanguage.googleapis.com/v1beta/models/a:generateContent": {"https://generativelanguage.googleapis.com/v1beta/models/a", "m", ""},
		"https://GenerativeLanguage.googleapis.com/v1beta/models/a:generateContent": {"https://GenerativeLanguage.googleapis.com/v1beta/models/a:generateContent", "m", ""},
		"https://generativelanguage.googleapis.com/v1/models/a:countTokens":         {"https://generativelanguage.googleapis.com/v1/models/a:countTokens", "m", ""},
		"https://x.example/models/m:generateContent":                                {"https://x.example", "m", ""},
		"https://x.example/a:embed":                                                 {"https://x.example/a:embed", "m", ""},
	} {
		if got := proxyNormalizeGeminiEndpoint(tc.endpoint, tc.model, tc.action); got != want {
			t.Errorf("%+v: %s", tc, got)
		}
	}
	for base, want := range map[string]string{"https://v.example/m": "https://v.example/m/g:generateContent", "https://v.example/m/a:generateContent": "https://v.example/m/a:generateContent", "https://v.example/m/a:streamGenerateContent": "https://v.example/m/a:generateContent"} {
		if got := proxyNormalizeVertexEndpoint(base, " g "); got != want {
			t.Errorf("%s: %s", base, got)
		}
	}
	for args, want := range map[[2]string]string{{"https://a.example", "x"}: "https://a.example/v1/chat/completions", {"https://a.example/v1/", "x"}: "https://a.example/v1/chat/completions", {"https://a.example", "copilot"}: "https://a.example/chat/completions", {"https://a.example/chat/completions", "x"}: "https://a.example/chat/completions"} {
		if got := proxyOpenAIChatEndpoint(args[0], args[1], false); got != want {
			t.Errorf("%v: %s", args, got)
		}
	}
	if got := proxyOpenAIChatEndpoint("https://a.example/api", "custom", true); got != "https://a.example/api/chat/completions" {
		t.Errorf("GLM: %s", got)
	}
	if got := proxyNormalizeGeminiEndpoint("https://generativelanguage.googleapis.com", "m", ""); got != "https://generativelanguage.googleapis.com/v1beta/models/m:generateContent" {
		t.Errorf("without a version: %s", got)
	}
	if proxyProviderBaseURL(" RISU ", "https://a") != risuBridgeEndpoint || proxyProviderBaseURL("unknown", " ") != "" || proxyProviderBaseURL("unknown", " https://a/ ") != "https://a" {
		t.Error("base of an unknown provider")
	}
	if proxyEndpointUsesResponses("http://[::1") || proxyEndpointUsesResponses("https://a/responses/x") || !proxyEndpointUsesResponses(" https://a/Responses/ ") {
		t.Error("Responses endpoint")
	}
}

// What cannot be sent is refused before anything is asked.
func TestProviderRequestsThatAreNotRight(t *testing.T) {
	answerWith(t)
	var said strings.Builder
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&said, nil)))
	defer slog.SetDefault(old)
	const missing = "provider / endpoint / api_key / model is required"
	for name, tc := range map[string]struct {
		change      func(*dto.ProxyPluginMainRequest)
		stage, want string
	}{
		"no provider": {func(r *dto.ProxyPluginMainRequest) { r.Provider = nil }, "configuration", missing},
		"no address":  {func(r *dto.ProxyPluginMainRequest) { r.Provider, r.Endpoint = strPtr("custom"), nil }, "configuration", missing},
		"no model":    {func(r *dto.ProxyPluginMainRequest) { r.Model = strPtr(" ") }, "configuration", missing},
		"no key":      {func(r *dto.ProxyPluginMainRequest) { r.APIKey = strPtr(" ") }, "configuration", missing},
		"unknown": {func(r *dto.ProxyPluginMainRequest) {
			r.Provider, r.Endpoint = strPtr("abc"), strPtr("https://a.example")
		}, "configuration", `unsupported provider "abc"`},
		"time -1":   {func(r *dto.ProxyPluginMainRequest) { r.TimeoutMs = int64Ptr(-1) }, "configuration", "timeout_ms must not be negative"},
		"time max":  {func(r *dto.ProxyPluginMainRequest) { r.TimeoutMs = int64Ptr(math.MaxInt64) }, "configuration", "timeout_ms is outside the supported duration range"},
		"time 2^62": {func(r *dto.ProxyPluginMainRequest) { r.TimeoutMs = int64Ptr(1 << 62) }, "configuration", "timeout_ms is outside the supported duration range"},
		"address":   {func(r *dto.ProxyPluginMainRequest) { r.Endpoint = strPtr("http://[::1/responses") }, "", "missing ']' in host"},
		"responses body": {func(r *dto.ProxyPluginMainRequest) {
			r.Endpoint, r.ExtraBodyJSON = strPtr("https://a.example/responses"), strPtr("[]")
		}, "request_build", "extra_body_json must be a JSON object"},
		"responses reasoning": {func(r *dto.ProxyPluginMainRequest) {
			r.Endpoint, r.ExtraBodyJSON, r.ReasoningEffort = strPtr("https://a.example/responses"), strPtr(`{"reasoning": {"effort": "low"}}`), strPtr("High")
		}, "request_build", "extra_body_json conflicts with backend-managed reasoning"},
		"claude body":  {func(r *dto.ProxyPluginMainRequest) { r.Provider, r.ExtraBodyJSON = strPtr("claude"), strPtr("{") }, "request_build", "extra_body_json must be valid JSON object: unexpected EOF"},
		"gemini heads": {func(r *dto.ProxyPluginMainRequest) { r.Provider, r.ExtraHeadersJSON = strPtr("gemini"), strPtr("1") }, "request_build", "extra_headers_json must be a JSON object"},
		"vertex key":   {func(r *dto.ProxyPluginMainRequest) { r.Provider = strPtr("vertex") }, "request_build", "Vertex endpoint contains PROJECT_ID but the service account JSON could not be parsed"},
	} {
		req := proxyRequest("openai", "", "gpt-5")
		tc.change(&req)
		_, status, err := askOnce(req, proxyRequestPolicy{})
		var local *proxyLocalRequestError
		if errors.As(err, &local) != (tc.stage != "") || local != nil && local.Stage != tc.stage || err == nil || !strings.Contains(err.Error(), tc.want) || tc.stage != "" && status != 400 {
			t.Errorf("%s: %d %v", name, status, err)
		}
	}
	if !strings.Contains(said.String(), "AI provider call failed") || strings.Contains(said.String(), "k-123") {
		t.Errorf("%s", said.String())
	}
	if _, status, err := proxyCallOpenAIResponses(context.Background(), proxyRequest("openai", "", "m"), "http://[::1", "k", "m", "openai", proxyRequestPolicy{}); status != 400 || err == nil || err.Error() != "invalid Responses endpoint" {
		t.Errorf("%d %v", status, err)
	}
	for _, err := range []error{&proxyLocalRequestError{Stage: " x "}, &proxyEmptyContentError{}, &proxyFinalOutputExhaustedError{Provider: " "}} {
		if !slices.Contains([]string{"x failed", "provider returned no text content", "provider exhausted its output token budget before returning final text"}, err.Error()) {
			t.Errorf("%v", err)
		}
	}
}

func TestProviderTimeLimit(t *testing.T) {
	for ms, limited := range map[int64]bool{0: false, 60000: true} {
		providerIs(t, func(r *http.Request) string {
			until, ok := r.Context().Deadline()
			if left := time.Until(until); ok != limited || limited && (left > time.Minute || left < 50*time.Second) {
				t.Errorf("%d ms: %v %v", ms, ok, left)
			}
			return `200 {"choices": [{"message": {"content": "hi"}}]}`
		})
		req := proxyRequest("openai", "", "m")
		req.TimeoutMs = &ms
		if _, status, err := askOnce(req, proxyRequestPolicy{}); status != 200 || err != nil {
			t.Errorf("%d %v", status, err)
		}
	}
}

// Each kind of provider tells what went wrong, without the key.
func TestProviderFailures(t *testing.T) {
	vertexKey := testVertexServiceAccountJSON(t)
	kinds := map[string]dto.ProxyPluginMainRequest{"openai": proxyRequest("openai", "", "m"), "responses": proxyRequest("custom", "https://a.example/responses", "m"), "claude": proxyRequest("claude", "", "claude-opus-5"), "gemini": proxyRequest("gemini", "", "gemini-3-pro"), "vertex": proxyRequest("vertex", "", "gemini-3-pro")}
	for kind, req := range kinds {
		for answer, want := range map[string]string{
			"lost":           `502 Post "ADDRESS": connection lost`,
			"200 cut off":    "502 disk full",
			"401 cut off":    "502 disk full",
			"500 ":           "500 Internal Server Error",
			"429 slow k-123": "429 slow [redacted]",
			`400 {"error": {"message": " no k-123 ", "type": "invalid"}}`:                "400 no [redacted] (invalid)",
			`400 {"error": {"message": "is bad", "code": "bad", "type": "t"}}`:           "400 is bad",
			`400 {"error": {"message": "x", "code": 400, "status": "INVALID_ARGUMENT"}}`: "400 x (INVALID_ARGUMENT)",
			`400 {"error": "plain", "message": "other"}`:                                 "400 plain",
			`400 {"message": "other"}`:                                                   "400 other",
			`400 {"error": {"reason": "r"}}`:                                             `400 {"reason":"r"}`,
			`400 {"detail": "d"}`:                                                        `400 {"detail": "d"}`,
			`299 {`:                                                                      "",
		} {
			var address string
			providerIs(t, func(r *http.Request) string {
				if strings.Contains(r.URL.Host, "oauth2") {
					return `200 {"access_token": "token"}`
				}
				address = r.URL.String()
				return answer
			})
			if kind == "vertex" {
				req.APIKey = &vertexKey
				answer = strings.ReplaceAll(answer, "k-123", "it")
				want = strings.ReplaceAll(want, "[redacted]", "it")
			}
			_, status, err := askOnce(req, proxyRequestPolicy{})
			if want == "" { // an answer that cannot be read is no success
				if err == nil {
					t.Errorf("%s %s: %d", kind, answer, status)
				}
				continue
			}
			if got := fmt.Sprint(status, " ", err); got != strings.ReplaceAll(want, "ADDRESS", address) {
				t.Errorf("%s %s: %s", kind, answer, got)
			}
		}
	}
	if _, _, _, err := proxyDoJSON(context.Background(), "https://a.example", nil, map[string]any{"x": math.NaN()}); err == nil {
		t.Error("a body that is no JSON was sent")
	}
	if status, _, _, err := proxyDoJSON(context.Background(), ":", nil, nil); err == nil || status != 502 {
		t.Errorf("%d %v", status, err)
	}
	if status, _, _, err := proxyDoNeuralWattFlex(context.Background(), ":", nil, nil); err == nil || status != 502 {
		t.Errorf("%d %v", status, err)
	}
	if got := proxyErrorDetail(400, nil, strings.Repeat("가", 2000)); len([]rune(got)) != 1000 || !strings.HasSuffix(got, "가...") {
		t.Errorf("%d letters", len([]rune(got)))
	}
}

func TestProviderEmptyAnswers(t *testing.T) {
	vertexKey := testVertexServiceAccountJSON(t)
	ask := func(req dto.ProxyPluginMainRequest, answer string, policy proxyRequestPolicy) (map[string]any, int, error) {
		providerIs(t, func(r *http.Request) string {
			if strings.Contains(r.URL.Host, "oauth2") {
				return `200 {"access_token": "token"}`
			}
			return answer
		})
		return askOnce(req, policy)
	}
	vertex := proxyRequest("vertex", "", "gemini-3-pro")
	vertex.APIKey = &vertexKey
	for name, tc := range map[string]struct {
		req          dto.ProxyPluginMainRequest
		full, silent string
		status       int
	}{
		"responses": {proxyRequest("custom", "https://a.example/responses", "m"), `{"status": "incomplete", "incomplete_details": {"reason": "max_output_tokens"}}`, `{"status": "completed", "output_text": " "}`, 502},
		"openai":    {proxyRequest("custom", "https://a.example", "m"), `{"choices": [{"finish_reason": "length"}]}`, `{"choices": [{"message": {"content": " "}}]}`, 502},
		"claude":    {proxyRequest("claude", "", "claude-opus-5"), `{"stop_reason": "max_tokens"}`, `{"stop_reason": "end_turn", "content": [{"type": "thinking", "text": "x"}]}`, 200},
		"gemini":    {proxyRequest("gemini", "", "gemini-3-pro"), `{"candidates": [{"finishReason": "MAX_TOKENS"}]}`, `{"candidates": [{"content": {"parts": [{"text": "x", "thought": true}]}}]}`, 200},
		"vertex":    {vertex, `{"candidates": [{"finishReason": "MAX_TOKENS"}]}`, `{"promptFeedback": {"blockReason": "SAFETY"}}`, 200},
	} {
		provider := stringPtrValue(tc.req.Provider, "")
		answer, status, err := ask(tc.req, "200 "+tc.full, proxyRequestPolicy{})
		var exhausted *proxyFinalOutputExhaustedError
		if !errors.As(err, &exhausted) || exhausted.Provider != provider || status != 200 || mapFromAny(answer[proxyResponseMetadataKey])["termination_kind"] != "length" {
			t.Errorf("%s: %d %v %v", name, status, err, answer)
		}
		answer, status, err = ask(tc.req, "200 "+tc.silent, proxyRequestPolicy{})
		var empty *proxyEmptyContentError
		if !errors.As(err, &empty) || empty.Provider != provider || status != tc.status || answer == nil {
			t.Errorf("%s: %d %v", name, status, err)
		}
		if name == "vertex" && mapFromAny(answer[proxyResponseMetadataKey])["termination_kind"] != "safety" {
			t.Errorf("a blocked question: %v", answer)
		}
		// The Publisher looks at an empty answer itself.
		if _, status, err = ask(tc.req, "200 "+tc.silent, publisherPolicy); status != 200 || err != nil {
			t.Errorf("%s: %d %v", name, status, err)
		}
	}
}

func TestProviderResponsesRequest(t *testing.T) {
	const answer = `200 {"model": "m-2", "status": "completed", "usage": {"input_tokens": 3, "output_tokens": 4, "output_tokens_details": {"reasoning_tokens": 2}},
		"output": [{"type": "reasoning", "content": [{"type": "output_text", "text": "no"}]}, {"type": " Message ", "content": [{"type": "output_text", "text": "Hello "}, {"type": "image", "text": "no"}, {"type": "TEXT", "text": "there"}]}]}`
	asked := answerWith(t, answer, answer, answer, answer)
	req := proxyRequest("openrouter", "https://openrouter.ai/api/v1/responses/", "m")
	req.MaxTokens, req.MaxCompletionTokens, req.Temperature, req.ReasoningEffort = int64Ptr(100), int64Ptr(300), new(float64), strPtr(" LOW ")
	got, status, err := askOnce(req, proxyRequestPolicy{JSONResponse: true, Purpose: " critic "})
	if err != nil || status != 200 {
		t.Fatalf("%d %v", status, err)
	}
	if want := (fields{"model": "m", "input": jsonValue(t, jsonText(t, req.Messages)), "max_output_tokens": 300.0, "stream": false, "temperature": 0.0, "reasoning": fields{"effort": "low"}}); jsonText(t, (*asked)[0].body) != jsonText(t, want) {
		t.Errorf("%v", (*asked)[0].body)
	}
	if head := (*asked)[0].head; head.Get("Authorization") != "Bearer k-123" || head.Get("X-Title") != "Archive Center" || head.Get("HTTP-Referer") != "https://risuai.xyz" || (*asked)[0].url != "https://openrouter.ai/api/v1/responses" {
		t.Errorf("%+v", (*asked)[0])
	}
	meta := mapFromAny(got[proxyResponseMetadataKey])
	if chatCompletionText(got) != "Hello there" || got["model"] != "m-2" || jsonText(t, got["usage"]) != `{"input_tokens":3,"output_tokens":4,"output_tokens_details":{"reasoning_tokens":2}}` || meta["reasoning_observed"] != true || meta["response_status"] != "completed" || meta["total_tokens"] != 7 {
		t.Errorf("%v", got)
	}
	if want := `{"json_response_applied":false,"json_response_purpose":"critic","json_response_requested":true,"json_response_skip_reason":"responses_endpoint_uses_prompt_contract"}`; jsonText(t, got["_proxy_request_overrides"]) != want {
		t.Errorf("%s", jsonText(t, got["_proxy_request_overrides"]))
	}
	// A GPT that reasons takes no temperature from OpenCode; less than was asked for is never sent.
	for i, tc := range []struct{ model, effort, want string }{{"GPT-5", "high", "none"}, {"gpt-5", "none", "0"}, {"grok", "high", "0"}} {
		req := proxyRequest("opencode", "https://a.example/responses", tc.model)
		req.MaxTokens, req.MaxCompletionTokens, req.Temperature, req.ReasoningEffort = int64Ptr(-5), int64Ptr(-7), new(float64), &tc.effort
		if _, _, err := askOnce(req, proxyRequestPolicy{}); err != nil {
			t.Fatal(err)
		}
		body := (*asked)[i+1].body
		temperature, sent := body["temperature"]
		if sent != (tc.want == "0") || sent && temperature != 0.0 || body["max_output_tokens"] != 1.0 {
			t.Errorf("%+v: %v", tc, body)
		}
	}
	for text, want := range map[string]string{`{}`: "|", `{"output_text": "a", "output": [{"type": "message", "content": []}], "status": " done "}`: "a|done", `{"incomplete_details": {"reason": " r "}, "status": "s"}`: "|r", `{"output": [null, 3], "status": null}`: "|"} {
		data := mapFromAny(jsonValue(t, text))
		if got := proxyExtractResponsesText(data) + "|" + proxyResponsesFinishReason(data); got != want {
			t.Errorf("%s: %s", text, got)
		}
	}
}

func TestProviderReasoningIsSeen(t *testing.T) {
	for text, want := range map[string]bool{
		`{}`: false, `{"choices": [{}]}`: false, `{"choices": [{"message": {"reasoning": " ", "content": "text"}}]}`: false,
		`{"usage": {"completion_tokens_details": {"reasoning_tokens": 1}}}`: true, `{"usage": {"output_tokens_details": {"reasoning_tokens": 1}}}`: true, `{"usage": {"output_tokens_details": {"reasoning_tokens": 0}}}`: false,
		`{"choices": [{"reasoning": "x"}]}`: true, `{"choices": [{"reasoning_content": "x"}]}`: true, `{"choices": [{"message": {"reasoning": "x"}}]}`: true, `{"choices": [{"message": {"reasoning_content": ["x"]}}]}`: true,
		`{"choices": [{"message": {"reasoning": {"a": 1}}}]}`: true, `{"choices": [{"message": {"content": [{"type": "text"}, {"type": " Reasoning_text"}]}}]}`: true, `{"choices": [{"message": {"content": [{"type": "thinking"}]}}]}`: true, `{"choices": [{"message": {"content": [{"type": "text"}]}}]}`: false,
	} {
		if got := proxyChatReasoningObserved(mapFromAny(jsonValue(t, text))); got != want {
			t.Errorf("%s: %v", text, got)
		}
	}
	for text, want := range map[string]bool{
		`{}`: false, `{"usage": {"output_tokens_details": {"reasoning_tokens": 1}}}`: true, `{"output": [{"type": " Reasoning "}]}`: true, `{"output": [{"type": "message", "content": [{"type": "text"}]}]}`: false,
		`{"output": [{"type": "message", "content": [{"type": "reasoning_text"}]}]}`: true, `{"output": [{"type": "message", "content": [{"type": "summary_text"}]}]}`: true,
	} {
		if got := proxyResponsesReasoningObserved(mapFromAny(jsonValue(t, text))); got != want {
			t.Errorf("%s: %v", text, got)
		}
	}
}

func TestProviderReasoningTransport(t *testing.T) {
	for args, want := range map[[2]string]string{
		{"openai", "https://API.openai.com./v1"}: "openai", {"openrouter", "https://openrouter.ai/x"}: "openrouter", {"llmgateway", "https://api.llmgateway.io"}: "llmgateway", {"neuralwatt", "https://api.neuralwatt.com"}: "neuralwatt", {"vercel", "https://ai-gateway.vercel.sh"}: "vercel",
		{"ollama", "http://localhost:11434"}: "ollama", {"openai", "http://127.0.0.1:11434"}: "conflict ollama", {"openai", "http://[::1]:11434"}: "conflict ollama", {"openai", "http://localhost:80"}: "openai",
		{"custom", "https://api.deepseek.com"}: "deepseek", {"openai", "https://api.deepseek.com"}: "deepseek", {"custom", "https://api.openai.com"}: "custom", {"openrouter", "https://api.deepseek.com"}: "conflict deepseek", {" OpenAI ", "http://[::1"}: "openai", {"x", ""}: "x",
	} {
		got, err := proxyReasoningTransport(args[0], args[1])
		if err != nil {
			got = "conflict " + strings.Split(err.Error(), `"`)[3]
		}
		if got != want {
			t.Errorf("%v: %s", args, got)
		}
	}
}

// Every contract that may be asked for JSON notes what was sent and why not.
func TestProviderJSONPolicies(t *testing.T) {
	publisher := proxyRequestPolicy{JSONResponse: true, Purpose: "Publisher"}
	critic := proxyRequestPolicy{JSONResponse: true, Purpose: "critic"}
	schema := jsonText(t, proxyPublisherTopLevelJSONSchema())
	type apply = func(body, trace map[string]any, policy proxyRequestPolicy) error
	openai := func(provider string) apply {
		return func(body, trace map[string]any, policy proxyRequestPolicy) error {
			return proxyApplyOpenAIJSONResponsePolicy(body, trace, provider, policy)
		}
	}
	for name, tc := range map[string]struct {
		do     apply
		policy proxyRequestPolicy
		body   string
		err    string
		trace  string // without requested, purpose and the texts of the conflict
	}{
		"gemini":            {proxyApplyJSONResponsePolicy, critic, `{"generationConfig": {}}`, "", `{"json_response_applied":true,"json_response_mime_type":"application/json","json_response_source":"backend_policy"}`},
		"gemini nothing":    {proxyApplyJSONResponsePolicy, critic, `{}`, "json_response_generation_config_conflict: generationConfig must be a JSON object", `{"json_response_existing_type":"\u003cnil\u003e"}`},
		"gemini own":        {proxyApplyJSONResponsePolicy, critic, `{"generationConfig": {"responseMimeType": " Application/JSON"}}`, "", `{"json_response_applied":true,"json_response_mime_type":" Application/JSON","json_response_source":"extra_body_json"}`},
		"gemini text":       {proxyApplyJSONResponsePolicy, critic, `{"generationConfig": {"responseMimeType": " text "}}`, "json_response_mime_conflict: generationConfig.responseMimeType must be application/json", `{"json_response_existing_type":"string","json_response_existing_value":"text"}`},
		"gemini number":     {proxyApplyJSONResponsePolicy, critic, `{"generationConfig": {"responseMimeType": 5}}`, "json_response_mime_conflict: generationConfig.responseMimeType must be application/json", `{"json_response_existing_type":"float64"}`},
		"gemini publisher":  {proxyApplyJSONResponsePolicy, publisher, `{"generationConfig": {}}`, "", `{"json_response_applied":true,"json_response_mime_type":"application/json","json_response_schema_contract":"publisher_output.v3","json_response_schema_source":"backend_policy","json_response_source":"backend_policy"}`},
		"gemini own schema": {proxyApplyJSONResponsePolicy, publisher, `{"generationConfig": {"responseJsonSchema": ` + schema + `}}`, "", `{"json_response_applied":true,"json_response_mime_type":"application/json","json_response_schema_contract":"publisher_output.v3","json_response_schema_source":"extra_body_json","json_response_source":"backend_policy"}`},
		"gemini other":      {proxyApplyJSONResponsePolicy, publisher, `{"generationConfig": {"responseJsonSchema": {}}}`, "json_response_schema_conflict: generationConfig.responseJsonSchema must match publisher_output.v3", `{"json_response_mime_type":"application/json","json_response_schema_source":"extra_body_json"}`},

		"claude":            {proxyApplyClaudeJSONResponsePolicy, critic, `{}`, "", `{"json_response_applied":true,"json_response_format":"json_schema","json_response_source":"backend_policy"}`},
		"claude publisher":  {proxyApplyClaudeJSONResponsePolicy, publisher, `{"output_config": {"effort": "low"}}`, "", `{"json_response_applied":true,"json_response_format":"json_schema","json_response_schema_contract":"publisher_output.v3","json_response_schema_source":"backend_policy","json_response_source":"backend_policy"}`},
		"claude list":       {proxyApplyClaudeJSONResponsePolicy, critic, `{"output_config": []}`, "json_response_format_conflict: output_config must be a JSON object", `{}`},
		"claude format":     {proxyApplyClaudeJSONResponsePolicy, critic, `{"output_config": {"format": 1}}`, "json_response_format_conflict: output_config.format must be a JSON object", `{}`},
		"claude type":       {proxyApplyClaudeJSONResponsePolicy, critic, `{"output_config": {"format": {"type": "x", "schema": {}}}}`, "json_response_format_conflict: output_config.format requires type json_schema and object schema", `{}`},
		"claude no schema":  {proxyApplyClaudeJSONResponsePolicy, critic, `{"output_config": {"format": {"type": "json_schema"}}}`, "json_response_format_conflict: output_config.format requires type json_schema and object schema", `{}`},
		"claude own":        {proxyApplyClaudeJSONResponsePolicy, critic, `{"output_config": {"format": {"type": " JSON_schema", "schema": {}}}}`, "", `{"json_response_applied":true,"json_response_format":"json_schema","json_response_source":"extra_body_json"}`},
		"claude own schema": {proxyApplyClaudeJSONResponsePolicy, publisher, `{"output_config": {"format": {"type": "json_schema", "schema": ` + schema + `}}}`, "", `{"json_response_applied":true,"json_response_format":"json_schema","json_response_schema_contract":"publisher_output.v3","json_response_schema_source":"extra_body_json","json_response_source":"extra_body_json"}`},
		"claude other":      {proxyApplyClaudeJSONResponsePolicy, publisher, `{"output_config": {"format": {"type": "json_schema", "schema": {}}}}`, "json_response_schema_conflict: output_config.format.schema must match publisher_output.v3", `{"json_response_schema_source":"extra_body_json"}`},

		"openai list":        {openai("openai"), critic, `{"response_format": "json"}`, "json_response_format_conflict: response_format must be a JSON object", `{"json_response_existing_type":"string"}`},
		"openai text":        {openai("openai"), critic, `{"response_format": {"type": " Text "}}`, "json_response_format_conflict: response_format.type must be json_object or json_schema", `{"json_response_existing_type":"string","json_response_existing_value":"text"}`},
		"openai no type":     {openai("openai"), critic, `{"response_format": {}}`, "json_response_format_conflict: response_format.type must be json_object or json_schema", `{"json_response_existing_type":"\u003cnil\u003e"}`},
		"vercel text":        {openai(" Vercel "), critic, `{"response_format": {"type": "text"}}`, "json_response_format_conflict: response_format.type must be json_object, json_schema, or json", `{"json_response_existing_type":"string","json_response_existing_value":"text"}`},
		"vercel json":        {openai("vercel"), critic, `{"response_format": {"type": "json"}}`, "", `{"json_response_applied":true,"json_response_format":"json","json_response_source":"extra_body_json"}`},
		"openai json":        {openai("openai"), critic, `{"response_format": {"type": "json"}}`, "json_response_format_conflict: response_format.type must be json_object or json_schema", `{"json_response_existing_type":"string","json_response_existing_value":"json"}`},
		"openai weaker":      {openai("openai"), publisher, `{"response_format": {"type": "json_object"}}`, "json_response_schema_conflict: publisher response_format.type=json_object would replace the required publisher_output.v3 schema", `{}`},
		"openai other":       {openai("custom"), publisher, `{"response_format": {"type": "json_schema"}}`, "json_response_schema_conflict: response_format.json_schema.schema must match publisher_output.v3", `{}`},
		"openai other 2":     {openai("custom"), publisher, `{"response_format": {"type": "json_schema", "json_schema": {"schema": {}}}}`, "json_response_schema_conflict: response_format.json_schema.schema must match publisher_output.v3", `{}`},
		"openai own schema":  {openai("openai"), publisher, `{"response_format": {"type": "json_schema", "json_schema": {"schema": ` + schema + `}}}`, "", `{"json_response_applied":true,"json_response_format":"json_schema","json_response_schema_contract":"publisher_output.v3","json_response_schema_source":"extra_body_json","json_response_source":"extra_body_json"}`},
		"custom object":      {openai("custom"), publisher, `{"response_format": {"type": "json_object"}}`, "", `{"json_response_applied":true,"json_response_format":"json_object","json_response_schema_contract":"publisher_output.v3_prompt_validated","json_response_schema_source":"system_prompt","json_response_source":"extra_body_json"}`},
		"custom critic":      {openai("custom"), critic, `{"response_format": {"type": "json_object"}}`, "", `{"json_response_applied":true,"json_response_format":"json_object","json_response_source":"extra_body_json"}`},
		"custom unverified":  {openai("custom"), critic, `{}`, "", `{"json_response_applied":false,"json_response_skip_reason":"provider_native_contract_not_verified","json_response_source":"backend_policy"}`},
		"openai critic":      {openai("openai"), critic, `{}`, "", `{"json_response_applied":true,"json_response_format":"json_object","json_response_source":"backend_policy"}`},
		"vercel critic":      {openai("vercel"), critic, `{}`, "", `{"json_response_applied":true,"json_response_format":"json_schema","json_response_source":"backend_policy"}`},
		"openai publisher":   {openai("openai"), publisher, `{}`, "", `{"json_response_applied":true,"json_response_format":"json_schema","json_response_schema_contract":"publisher_output.v3","json_response_schema_source":"backend_policy","json_response_source":"backend_policy"}`},
		"gateways publisher": {openai("openrouter"), publisher, `{}`, "", `{"json_response_applied":true,"json_response_format":"json_object","json_response_schema_contract":"publisher_output.v3_prompt_validated","json_response_schema_source":"system_prompt","json_response_source":"backend_policy"}`},
	} {
		body, trace := mapFromAny(jsonValue(t, tc.body)), map[string]any{}
		err := tc.do(body, trace, tc.policy)
		if errorString(err) != tc.err {
			t.Errorf("%s: %v", name, err)
		}
		if trace["json_response_requested"] != true || trace["json_response_purpose"] != tc.policy.Purpose {
			t.Errorf("%s: %v", name, trace)
		}
		if tc.err != "" {
			if _, reason, _ := strings.Cut(tc.err, ": "); trace["json_response_conflict_reason"] != reason || trace["json_response_conflict"] != true || trace["json_response_applied"] != false || trace["json_response_source"] != "extra_body_json" {
				t.Errorf("%s: %v", name, trace)
			}
			for _, key := range []string{"json_response_conflict_reason", "json_response_conflict", "json_response_applied", "json_response_source"} {
				delete(trace, key)
			}
			if jsonText(t, body) != jsonText(t, jsonValue(t, tc.body)) && name != "gemini other" {
				t.Errorf("%s: the refused body was changed: %v", name, body)
			}
		}
		delete(trace, "json_response_requested")
		delete(trace, "json_response_purpose")
		if got := jsonText(t, trace); got != tc.trace {
			t.Errorf("%s: %s", name, got)
		}
		// Without the wish for JSON nothing is changed.
		untouched, silent := mapFromAny(jsonValue(t, tc.body)), map[string]any{}
		if err := tc.do(untouched, silent, proxyRequestPolicy{}); err != nil || len(silent) > 0 || jsonText(t, untouched) != jsonText(t, jsonValue(t, tc.body)) {
			t.Errorf("%s: %v %v", name, err, silent)
		}
		unnamed := map[string]any{}
		if _ = tc.do(mapFromAny(jsonValue(t, tc.body)), unnamed, proxyRequestPolicy{JSONResponse: true}); unnamed["json_response_purpose"] != nil {
			t.Errorf("%s: %v", name, unnamed)
		}
	}
	// What is sent.
	body := map[string]any{"output_config": map[string]any{"effort": "low"}}
	if err := proxyApplyClaudeJSONResponsePolicy(body, map[string]any{}, publisher); err != nil || jsonText(t, body) != `{"output_config":{"effort":"low","format":{"schema":`+schema+`,"type":"json_schema"}}}` {
		t.Errorf("%v %s", err, jsonText(t, body))
	}
	body = map[string]any{}
	if err := proxyApplyOpenAIJSONResponsePolicy(body, map[string]any{}, "vercel", critic); err != nil || jsonText(t, body) != `{"response_format":{"json_schema":{"name":"archive_center_critic_output_v1","schema":`+jsonText(t, proxyCriticTopLevelJSONSchema())+`},"type":"json_schema"}}` {
		t.Errorf("%v %s", err, jsonText(t, body))
	}
	body = map[string]any{}
	if err := proxyApplyOpenAIJSONResponsePolicy(body, map[string]any{}, "openai", publisher); err != nil || jsonText(t, body) != `{"response_format":{"json_schema":{"name":"archive_center_publisher_output_v3","schema":`+schema+`,"strict":true},"type":"json_schema"}}` {
		t.Errorf("%v %s", err, jsonText(t, body))
	}
	body = map[string]any{"generationConfig": map[string]any{"a": 1}}
	if err := proxyApplyJSONResponsePolicy(body, map[string]any{}, publisher); err != nil || jsonText(t, body) != `{"generationConfig":{"a":1,"responseJsonSchema":`+schema+`,"responseMimeType":"application/json"}}` {
		t.Errorf("%v %s", err, jsonText(t, body))
	}
	// OpenCode's other models get no field that only Claude knows.
	for model, want := range map[string]string{"qwen3.6": "prompt_contract", "claude-opus-5": "backend_policy"} {
		asked := answerWith(t, `200 {"content": [{"text": "{}"}]}`)
		got, _, err := askOnce(proxyRequest("OpenCode", "", model), critic)
		trace := mapFromAny(got["_proxy_request_overrides"])
		if _, sent := (*asked)[0].body["output_config"]; err != nil || sent != (want == "backend_policy") || trace["json_response_source"] != want || trace["json_response_requested"] != true {
			t.Errorf("%s: %v %v %v", model, err, trace, (*asked)[0].body)
		}
	}
}

func TestCopilotToken(t *testing.T) {
	for answer, want := range map[string]string{`200 {"token": " short "}`: "short", `200 {"token": ""}`: "k-1", "200 {": "k-1", "403 {}": "k-1", "200 cut off": "k-1", "lost": "502 connection lost"} {
		providerIs(t, func(r *http.Request) string {
			if r.Method != "GET" || r.URL.String() != copilotTokenURL || r.Header.Get("Authorization") != "Bearer k-1" || r.Header.Get("Editor-Version") != "vscode/1.85.0" || r.Header.Get("User-Agent") != "GitHubCopilotChat/0.22.0" {
				t.Errorf("%s %s %v", r.Method, r.URL, r.Header)
			}
			return answer
		})
		token, status, err := proxyGetCopilotToken(context.Background(), " k-1\n가 ")
		if err != nil {
			token = fmt.Sprint(status, " ", err)
		}
		if !strings.HasSuffix(token, strings.TrimPrefix(want, "502 ")) || (err != nil) != (answer == "lost") || err == nil && status != 200 || err != nil && status != 502 {
			t.Errorf("%s: %s %d", answer, token, status)
		}
	}
	if token, status, err := proxyGetCopilotToken(context.Background(), " 가 "); token != "" || status != 400 || err == nil {
		t.Errorf("%s %d %v", token, status, err)
	}
	// Both ways of asking Copilot use the short token, and tell when there is none.
	for _, endpoint := range []string{"", "https://api.githubcopilot.com/responses"} {
		sent := ""
		providerIs(t, func(r *http.Request) string {
			if r.URL.String() == copilotTokenURL {
				return `200 {"token": "short"}`
			}
			sent = r.Header.Get("Authorization") + " " + r.Header.Get("X-Initiator") + " " + r.Header.Get("Editor-Plugin-Version")
			return "200 {}"
		})
		if _, _, err := askOnce(proxyRequest("copilot", endpoint, "m"), publisherPolicy); err != nil || sent != "Bearer short user copilot-chat/0.22.0" {
			t.Errorf("%s: %s %v", endpoint, sent, err)
		}
		providerIs(t, func(*http.Request) string { return "lost" })
		if _, status, err := askOnce(proxyRequest("copilot", endpoint, "m"), publisherPolicy); status != 502 || err == nil || !strings.Contains(err.Error(), copilotTokenURL) {
			t.Errorf("%s: %d %v", endpoint, status, err)
		}
	}
}

func TestVertexToken(t *testing.T) {
	encoded := func(kind string, der []byte, err error) string {
		if err != nil {
			t.Fatal(err)
		}
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
	}
	key, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	curve, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GODEBUG", "rsa1024min=0")
	weak, err := rsa.GenerateKey(rand.Reader, 512)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GODEBUG", "")
	curveDER, curveErr := x509.MarshalPKCS8PrivateKey(curve)
	good := encoded("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(key), nil)
	account := func(email, key, uri string) string {
		return string(mustJSON(map[string]string{"client_email": email, "private_key": key, "token_uri": uri}))
	}
	for name, tc := range map[string]struct{ account, answer, want string }{
		"token":        {account("a@b", good, ""), `200 {"access_token": " t "}`, "200 t"},
		"own address":  {account("a@b", good, " https://token.example/x "), `200 {"access_token": "t"}`, "200 t"},
		"no token":     {account("a@b", good, ""), "200 {}", "502 Vertex token response missing access_token"},
		"refused":      {account("a@b", good, ""), `400 {"error": "invalid_grant", "error_description": "d"}`, "400 invalid_grant"},
		"lost":         {account("a@b", good, ""), "lost", "502 Post \"https://oauth2.googleapis.com/token\": connection lost"},
		"cut off":      {account("a@b", good, ""), "200 cut off", "502 disk full"},
		"bad address":  {account("a@b", good, ":"), "", "400 parse \":\": missing protocol scheme"},
		"no JSON":      {"key", "", "400 Vertex AI Key must be a JSON service account credential"},
		"no email":     {account(" ", good, ""), "", "400 Vertex AI credentials missing client_email or private_key"},
		"no key":       {account("a@b", " ", ""), "", "400 Vertex AI credentials missing client_email or private_key"},
		"no PEM":       {account("a@b", "x", ""), "", "400 Vertex private_key is not PEM"},
		"another kind": {account("a@b", encoded("PRIVATE KEY", curveDER, curveErr), ""), "", "400 Vertex private_key is not RSA"},
		"weak key":     {account("a@b", encoded("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(weak), nil), ""), "", "400 crypto/rsa: 512-bit keys are insecure (see https://go.dev/pkg/crypto/rsa#hdr-Minimum_key_size)"},
	} {
		providerIs(t, func(r *http.Request) string {
			if tc.answer == "" {
				t.Errorf("%s: asked %s", name, r.URL)
			}
			if want := map[bool]string{true: "https://token.example/x", false: "https://oauth2.googleapis.com/token"}[name == "own address"]; r.URL.String() != want || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
				t.Errorf("%s: %s %v", name, r.URL, r.Header)
			}
			raw, _ := io.ReadAll(r.Body)
			form, _ := url.ParseQuery(string(raw))
			parts := strings.Split(form.Get("assertion"), ".")
			if len(parts) != 3 || form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
				t.Fatalf("%s: %v", name, form)
			}
			signature, _ := base64.RawURLEncoding.DecodeString(parts[2])
			digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
			if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, digest[:], signature); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			raw, _ = base64.RawURLEncoding.DecodeString(parts[1])
			claim := map[string]any{}
			_ = json.Unmarshal(raw, &claim)
			issued := int64(floatFromAny(claim["iat"]))
			if claim["iss"] != "a@b" || floatFromAny(claim["exp"]) != float64(issued+3600) || time.Since(time.Unix(issued, 0)).Abs() > time.Minute || claim["scope"] != "https://www.googleapis.com/auth/cloud-platform" {
				t.Errorf("%s: %v", name, claim)
			}
			return tc.answer
		})
		token, status, err := proxyGetVertexAccessToken(context.Background(), tc.account)
		if err != nil {
			token = err.Error()
		}
		if got := fmt.Sprint(status, " ", token); got != tc.want {
			t.Errorf("%s: %s", name, got)
		}
	}
	// Without a token the model is not asked.
	vertexKey := testVertexServiceAccountJSON(t)
	req := proxyRequest("vertex", "", "gemini-3-pro")
	req.APIKey = &vertexKey
	providerIs(t, func(r *http.Request) string {
		if !strings.Contains(r.URL.Host, "oauth2") {
			t.Errorf("asked %s", r.URL)
		}
		return "403 {}"
	})
	if _, status, err := askOnce(req, proxyRequestPolicy{}); status != 403 || err == nil {
		t.Errorf("%d %v", status, err)
	}
	for account, want := range map[string]string{`{"project_id": " a b "}`: "/a%20b/x", `{}`: "Vertex endpoint contains PROJECT_ID but the service account JSON is missing project_id"} {
		got, err := proxyResolveVertexProjectID("/PROJECT_ID/x", account)
		if err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("%s: %s", account, got)
		}
	}
}

// A stream is one answer, or a failure: never a part of an answer.
func TestNeuralWattStream(t *testing.T) {
	const chunk = `data: {"id": "1", "object": "chat.completion.chunk", "created": 5, "model": "m", "choices": [{"delta": {"content": "Hel"}}, {"delta": {"content": "other"}}]}` + "\n\n"
	for name, tc := range map[string]struct{ stream, want string }{
		"whole": {": energy {\"wh\": 1}\n: COST 0.5\n: cost x\n: hello\nevent: x\n" + chunk + "data: {\"service_tier\": \"flex\", \"usage\": {\"total_tokens\": 3}, \"choices\": [{\"delta\": {\"content\": \"lo\", \"reasoning\": \"r1\"}, \"finish_reason\": \"stop\"}]}\r\n\r\ndata: {\"choices\": [{\"delta\": {\"reasoning_content\": \"r2\", \"reasoning\": \"x\"}}]}\n\ndata: [DONE]",
			`{"choices":[{"finish_reason":"stop","index":0,"message":{"content":"Hello","reasoning":"r1r2","reasoning_content":"r1r2","role":"assistant"}}],"cost":0.5,"created":5,"energy":{"wh":1},"id":"1","model":"m","object":"chat.completion","service_tier":"flex","usage":{"total_tokens":3}}`},
		"in two lines":  {"data: {\"choices\":\ndata: [{\"finish_reason\": \"stop\"}], \"object\": \"own\"}\n", `{"choices":[{"finish_reason":"stop","index":0,"message":{"content":"","role":"assistant"}}],"created":null,"id":"","model":"","object":"own","service_tier":"header"}`},
		"only done":     {"data: [DONE]\n\n", "NeuralWatt Flex stream returned no completion chunks"},
		"no end":        {chunk, "NeuralWatt Flex stream ended before final completion marker"},
		"broken":        {"data: {\n\n", "NeuralWatt Flex stream returned invalid JSON chunk: unexpected end of JSON input"},
		"broken at end": {chunk + "data: {", "NeuralWatt Flex stream returned invalid JSON chunk: unexpected end of JSON input"},
		"failed":        {chunk + "data: {\"error\": {\"message\": \"no power\", \"code\": \"p1\"}}\n\ndata: [DONE]\n\n", "NeuralWatt Flex stream failed: no power (p1)"},
		"cut off":       {"cut off", "disk full"},
		"long line":     {"data: " + strings.Repeat("x", 9<<20), "bufio.Scanner: token too long"},
	} {
		providerIs(t, func(*http.Request) string { return "200 " + tc.stream })
		if name == "in two lines" {
			inner := proxyHTTPClient.Transport
			proxyHTTPClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				resp, err := inner.RoundTrip(r)
				resp.Header.Set("X-NW-Service-Tier", " header ")
				return resp, err
			})
		}
		status, data, _, err := proxyDoNeuralWattFlex(context.Background(), "https://a.example", map[string]string{"A": " "}, nil)
		got := jsonText(t, data)
		if err != nil {
			got = err.Error()
		}
		if got != tc.want || (status == 200) != (err == nil) || err != nil && (status != 502 || data != nil) {
			t.Errorf("%s: %d %s", name, status, got)
		}
	}
	providerIs(t, func(*http.Request) string { return `503 {"error": "full"}` })
	if status, data, raw, err := proxyDoNeuralWattFlex(context.Background(), "https://a.example", nil, nil); err != nil || status != 503 || raw != `{"error": "full"}` || mapFromAny(data[proxyResponseMetadataKey])["http_status"] != 503 {
		t.Errorf("%d %v %s %v", status, data, raw, err)
	}
}

func TestProviderExtraSettings(t *testing.T) {
	apply := func(provider string, vertex bool, change func(*dto.ProxyPluginMainRequest)) (map[string]string, map[string]any, map[string]any, error) {
		headers, body := map[string]string{"X-Title": "ours", "Content-Type": "json"}, map[string]any{"model": "m", "nested": map[string]any{"a": 1, "b": 2}}
		req := dto.ProxyPluginMainRequest{Provider: &provider}
		change(&req)
		trace, err := proxyApplyRequestOverrides(headers, body, req, provider, vertex, proxyRequestPolicy{})
		return headers, body, trace, err
	}
	headers, body, trace, err := apply("custom", false, func(r *dto.ProxyPluginMainRequest) {
		r.ExtraHeadersJSON = strPtr(`{"x-title": "mine", " Number ": 5, "yes": true, "list": [1], "blank": " ", " ": "x", "Authorization": "no", "x-api-KEY": "no"}`)
		r.ExtraBodyJSON = strPtr(`{" top_p ": 0.5, "nested": {"b": 3, "c": {"d": 1}, " ": 1}, "Model": "no", "messages": [], " ": 1, "new": {"stream": true}}`)
	})
	if err != nil || !reflect.DeepEqual(headers, map[string]string{"x-title": "mine", "Number": "5", "yes": "true", "Content-Type": "json"}) {
		t.Errorf("%v %v", headers, err)
	}
	if got := jsonText(t, body); got != `{"model":"m","nested":{"a":1,"b":3,"c":{"d":1}},"new":{"stream":true},"top_p":0.5}` {
		t.Errorf("%s", got)
	}
	if got := jsonText(t, trace); got != `{"extra_body_applied":true,"extra_body_blocked":["Model","messages"],"extra_body_keys":["nested.b","nested.c","new","top_p"],"extra_header_blocked":["Authorization","x-api-KEY"],"extra_header_keys":["Number","x-title","yes"],"extra_headers_applied":true,"provider":"custom"}` {
		t.Errorf("%s", got)
	}
	if value, ok := proxyHeaderValue(1.5); value != "1.5" || !ok {
		t.Errorf("%s", value)
	}
	if _, _, trace, err = apply("custom", false, func(r *dto.ProxyPluginMainRequest) {}); err != nil || len(trace) > 0 {
		t.Errorf("%v %v", trace, err)
	}
	if _, _, trace, err = apply("custom", false, func(r *dto.ProxyPluginMainRequest) { r.ExtraHeadersJSON, r.ExtraBodyJSON = strPtr("{}"), strPtr("{}") }); err != nil || jsonText(t, trace) != `{"extra_body_applied":false,"extra_body_keys":[],"extra_header_keys":[],"extra_headers_applied":false,"provider":"custom"}` {
		t.Errorf("%v %v", trace, err)
	}
	// Vertex takes its cheaper processing by headers.
	for mode, want := range map[string]string{"": "  ", "off": "  ", "something": "  ", " Provisioned-then flex ": "flex  provisioned_then_flex", "provisioned_flex": "flex  provisioned_then_flex", "FLEX-ONLY": "flex shared flex_only", "shared": "flex shared flex_only"} {
		headers, _, trace, err := apply("vertex", true, func(r *dto.ProxyPluginMainRequest) { r.VertexFlexMode = &mode })
		applied, _ := trace["vertex_flex_mode"].(string)
		if got := headers["X-Vertex-AI-LLM-Shared-Request-Type"] + " " + headers["X-Vertex-AI-LLM-Request-Type"] + " " + applied; got != want || err != nil || (trace["vertex_flex_applied"] == true) != (want != "  ") {
			t.Errorf("%q: %q %v %v", mode, got, trace, err)
		}
		if headers, _, trace, _ := apply("gemini", false, func(r *dto.ProxyPluginMainRequest) { r.VertexFlexMode = &mode }); len(headers) != 2 || want != "  " && (trace["vertex_flex_applied"] != false || trace["vertex_flex_skip_reason"] != "provider_not_vertex") {
			t.Errorf("%q: %v %v", mode, headers, trace)
		}
	}
}

func TestProviderServiceTier(t *testing.T) {
	for _, tc := range []struct{ provider, tier, body, wantBody, wantErr, source string }{
		{"openai", " Standard ", `{}`, `{"service_tier":"default"}`, "", "typed_setting"},
		{"openai", "auto", `{"service_tier": "default"}`, `{"service_tier":"default"}`, "", "typed_and_extra_body_json"},
		{"vercel", "FLEX", `{}`, `{"service_tier":"flex"}`, "", "typed_setting"},
		{"gemini", "default", `{}`, `{"serviceTier":"standard"}`, "", "typed_setting"},
		{"gemini", "priority", `{}`, `{"serviceTier":"priority"}`, "", "typed_setting"},
		{"openai", "gold", `{}`, `{}`, "llm_gateway_service_tier must be standard, flex, or priority", ""},
		{"openai", "flex", `{"service_tier": "priority"}`, `{"service_tier":"priority"}`, "llm_gateway_service_tier conflicts with extra_body_json service_tier", ""},
		{"openai", "flex", `{"service_tier": 5}`, `{"service_tier":5}`, "llm_gateway_service_tier conflicts with extra_body_json service_tier", ""},
		{"openai", "flex", `{"service_tier": ""}`, `{"service_tier":""}`, "llm_gateway_service_tier conflicts with extra_body_json service_tier", ""},
		{"claude", "flex", `{}`, `{}`, "llm_gateway_service_tier requires provider openai, llmgateway, vercel, neuralwatt, custom, or gemini", ""},
		{"vertex", "flex", `{}`, `{}`, "", ""},
		{"openai", " ", `{}`, `{}`, "", ""},
	} {
		body, trace := mapFromAny(jsonValue(t, tc.body)), map[string]any{}
		err := proxyApplyLLMGatewayServiceTier(body, dto.ProxyPluginMainRequest{LLMGatewayServiceTier: &tc.tier}, tc.provider, trace)
		if errorString(err) != tc.wantErr || jsonText(t, body) != tc.wantBody || (trace["llm_gateway_service_tier_applied"] == true) != (tc.source != "") || tc.source != "" && trace["llm_gateway_service_tier_source"] != tc.source {
			t.Errorf("%+v: %v %v %v", tc, err, body, trace)
		}
		if strings.Contains(tc.wantErr, "conflicts") && trace["llm_gateway_service_tier_conflict"] != true {
			t.Errorf("%+v: %v", tc, trace)
		}
	}
	for served, want := range map[string]string{"": "not_reported", " flex ": "flex"} {
		trace := map[string]any{"llm_gateway_service_tier_applied": true}
		if proxyAttachLLMGatewayServiceTierTrace(map[string]any{"service_tier": served}, trace); trace["llm_gateway_service_tier_served"] != want {
			t.Errorf("%q: %v", served, trace)
		}
	}
	trace := map[string]any{}
	if proxyAttachLLMGatewayServiceTierTrace(map[string]any{"service_tier": "x"}, trace); len(trace) > 0 {
		t.Errorf("%v", trace)
	}
}

func TestClaudePromptCache(t *testing.T) {
	const conflict = "claude_prompt_cache_mode conflicts with extra_body_json cache_control"
	for _, tc := range []struct{ provider, mode, body, wantBody, wantErr string }{
		{"claude", "", `{}`, `{}`, ""}, {"claude", "off", `{"cache_control": 1}`, `{"cache_control":1}`, ""}, {"claude", "1h", `{}`, `{}`, "claude_prompt_cache_mode must be off, ephemeral_5m, or ephemeral_1h"},
		{"openai", "ephemeral_5m", `{}`, `{}`, "claude_prompt_cache_mode requires provider claude"},
		{" Claude ", " ephemeral_5m ", `{}`, `{"cache_control":{"type":"ephemeral"}}`, ""},
		{"claude", "ephemeral_1h", `{}`, `{"cache_control":{"ttl":"1h","type":"ephemeral"}}`, ""},
		{"claude", "ephemeral_5m", `{"cache_control": {"type": "ephemeral", "ttl": "5m"}}`, `{"cache_control":{"type":"ephemeral"}}`, ""},
		{"claude", "ephemeral_5m", `{"cache_control": {"type": "ephemeral"}}`, `{"cache_control":{"type":"ephemeral"}}`, ""},
		{"claude", "ephemeral_1h", `{"cache_control": {"type": "ephemeral", "ttl": "1h"}}`, `{"cache_control":{"ttl":"1h","type":"ephemeral"}}`, ""},
		{"claude", "ephemeral_1h", `{"cache_control": {"type": "ephemeral"}}`, `{"cache_control":{"type":"ephemeral"}}`, conflict},
		{"claude", "ephemeral_1h", `{"cache_control": {"type": "ephemeral", "ttl": "5m"}}`, `{"cache_control":{"ttl":"5m","type":"ephemeral"}}`, conflict},
		{"claude", "ephemeral_5m", `{"cache_control": {"type": "ephemeral", "x": "5m"}}`, `{"cache_control":{"type":"ephemeral","x":"5m"}}`, conflict},
		{"claude", "ephemeral_5m", `{"cache_control": {"type": "ephemeral", "ttl": "5m", "x": 1}}`, `{"cache_control":{"ttl":"5m","type":"ephemeral","x":1}}`, conflict},
		{"claude", "ephemeral_5m", `{"cache_control": {"type": "x"}}`, `{"cache_control":{"type":"x"}}`, conflict}, {"claude", "ephemeral_5m", `{"cache_control": null}`, `{"cache_control":null}`, conflict},
	} {
		body, trace := mapFromAny(jsonValue(t, tc.body)), map[string]any{}
		err := proxyApplyClaudePromptCacheMode(body, dto.ProxyPluginMainRequest{ClaudePromptCacheMode: &tc.mode}, tc.provider, trace)
		if errorString(err) != tc.wantErr || jsonText(t, body) != tc.wantBody {
			t.Errorf("%+v: %v %v", tc, err, body)
		}
		if asks := strings.Contains(tc.mode, "ephemeral"); asks != (trace["claude_prompt_cache_mode_applied"] != nil && tc.mode != "off") || asks && (trace["claude_prompt_cache_mode_applied"] == true) != (tc.wantErr == "") {
			t.Errorf("%+v: %v", tc, trace)
		}
	}
}

func TestProviderUsage(t *testing.T) {
	for text, want := range map[string]string{`{}`: `{} {}`, `{"usage": 5}`: `{} {}`, `{"usage": {"a": 1}}`: `{"usage":{"a":1}} {}`,
		`{"usage": {"a": 1, "cache_read_input_tokens": 0, "cache_creation_input_tokens": 2, "service_tier": "s"}}`: `{"usage":{"a":1,"cache_creation_input_tokens":2,"cache_read_input_tokens":0,"service_tier":"s"}} {"anthropic_usage":{"cache_creation_input_tokens":2,"cache_read_input_tokens":0,"service_tier":"s"}}`} {
		resp, trace := map[string]any{}, map[string]any{}
		if proxyAttachClaudeUsage(resp, mapFromAny(jsonValue(t, text)), trace); jsonText(t, resp)+" "+jsonText(t, trace) != want {
			t.Errorf("%s: %v %v", text, resp, trace)
		}
	}
	const counts = `{"cachedContentTokenCount":3,"candidatesTokenCount":2,"promptTokenCount":1,"totalTokenCount":4,"trafficType":"T"}`
	for text, want := range map[string]string{`{}`: `{} {}`, `{"usageMetadata": {"a": 1}}`: `{"usageMetadata":{"a":1}} {}`, `{"usageMetadata": ` + counts + `}`: `{"usageMetadata":` + counts + `} {"gemini_usage":` + counts + `}`} {
		resp, trace := map[string]any{}, map[string]any{}
		if proxyAttachGeminiUsage(resp, mapFromAny(jsonValue(t, text)), trace); jsonText(t, resp)+" "+jsonText(t, trace) != want {
			t.Errorf("%s: %v %v", text, resp, trace)
		}
	}
	// input, output, reasoning, total, cached
	for text, want := range map[string]string{
		`{"prompt_tokens": 1, "completion_tokens": 2, "completion_tokens_details": {"reasoning_tokens": 3}, "total_tokens": 9, "prompt_tokens_details": {"cached_tokens": 5}}`: "1 2 3 9 5 true",
		`{"input_tokens": 1, "output_tokens": 2, "output_tokens_details": {"reasoning_tokens": 3}, "input_tokens_details": {"cached_tokens": 5}}`:                              "1 2 3 3 5 true",
		`{"input_tokens": 1, "cache_read_input_tokens": 5}`: "1 0 0 1 5 true",
		`{"promptTokenCount": 1, "candidatesTokenCount": 2, "thoughtsTokenCount": 3, "totalTokenCount": 8, "cachedContentTokenCount": 5}`: "1 2 3 8 5 true",
		`{}`: "0 0 0 0 0 false",
	} {
		meta := buildProxyResponseMetadata(" x ", " STOP ", mapFromAny(jsonValue(t, text)))
		if got := fmt.Sprint(meta["input_tokens"], " ", meta["output_tokens"], " ", meta["reasoning_tokens"], " ", meta["total_tokens"], " ", meta["cached_input_tokens"], " ", meta["usage_reported"]); got != want || meta["adapter"] != "x" || meta["native_finish_reason"] != "STOP" || meta["termination_kind"] != "complete" {
			t.Errorf("%s: %s %v", text, got, meta)
		}
	}
	for kind, reasons := range map[string]string{"complete": "stop END_TURN stop_sequence completed", "length": "length MAX_TOKENS max_output_tokens model_context_window_exceeded",
		"safety": "content_filter SAFETY recitation prohibited_content blocked blocklist spii image_safety language refusal", "tool": "tool_calls function_call tool_use", "unknown": "x other"} {
		for _, reason := range strings.Fields(reasons) {
			if got := proxyTerminationKind(" " + reason + " "); got != kind {
				t.Errorf("%s: %s", reason, got)
			}
		}
	}
}

func TestProviderSaysWhenToRetry(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		header, body string
		want         int
	}{
		{"", `{}`, 0}, {"7", `{}`, 7}, {" 1.2 ", `{}`, 2}, {"-3", `{}`, 0}, {"soon", `{}`, 0}, {"NaN", `{}`, 0}, {"Inf", `{}`, math.MaxInt32}, {"1e300", `{}`, math.MaxInt32},
		{"Thu, 01 Jan 2026 00:00:30 GMT", `{}`, 30}, {"Wed, 31 Dec 2025 00:00:30 GMT", `{}`, 0},
		{"5", `{"retry_after": 9}`, 9}, {"5", `{"retry_after": 2, "error": {"retry_after": "8"}}`, 8}, {"5", `{"retry_after": true}`, 5}, {"Thu, 01 Jan 2026 00:00:30 GMT", `{"retry_after": 40}`, 40},
	} {
		data := proxyAttachHTTPFailureMetadata(mapFromAny(jsonValue(t, tc.body)), 429, http.Header{"Retry-After": {tc.header}}, now)
		meta := mapFromAny(data[proxyResponseMetadataKey])
		if intFromAny(meta["retry_after_seconds"], 0) != tc.want || (meta["retry_after_seconds"] == nil) != (tc.want == 0) || meta["http_status"] != 429 || meta["adapter"] != "http_error" {
			t.Errorf("%+v: %v", tc, meta)
		}
	}
	data := proxyAttachHTTPFailureMetadata(map[string]any{proxyResponseMetadataKey: map[string]any{"adapter": "own"}}, 500, nil, now)
	if got := jsonText(t, data); got != `{"_archive_center_response_meta":{"adapter":"own","http_status":500}}` {
		t.Errorf("%s", got)
	}
	if got := jsonText(t, proxyAttachHTTPFailureMetadata(nil, 500, nil, now)); !strings.Contains(got, `"usage_reported":false`) {
		t.Errorf("%s", got)
	}
}

func TestProviderComplaints(t *testing.T) {
	for text, want := range map[string]string{
		`{"error": {"message": "Unsupported parameter: x"}}`: "true false", `{"error": {"message": "unknown parameter"}}`: "true false", `{"message": "Unrecognized parameter"}`: "true false", `{"error": "extra fields not permitted"}`: "true false",
		`{"error": "Additional properties are not allowed"}`: "true false", `{"error": {"message": "bad parameter x", "type": "invalid_request_error"}}`: "true false", `{"error": {"type": "invalid_request_error", "message": "too long"}}`: "false false",
		`{"error": {"message": "bad parameter"}}`: "false false", `{"error": {"message": "unsupported parameter", "param": "service_tier"}}`: "true true", `{"error": "no such Service tier"}`: "false true", `{}`: "false false",
	} {
		data := mapFromAny(jsonValue(t, text))
		if got := fmt.Sprint(proxyUnsupportedParameter(text, data), " ", proxyServiceTierError(text, data)); got != want {
			t.Errorf("%s: %s", text, got)
		}
	}
	if !proxyUnsupportedParameter("unknown parameter", nil) {
		t.Error("parameters")
	}
	const page = "<!DOCTYPE html> Error 404"
	for _, tc := range []struct {
		status    int
		target    string
		raw       string
		explained bool
	}{{404, "https://aiplatform.googleapis.com/x", page, true}, {404, "https://x-AIplatform.googleapis.com", "error 404", true}, {500, "https://aiplatform.googleapis.com/x", page, false}, {404, "https://a.example", page, false}, {404, "https://aiplatform.googleapis.com/x", "no", false}} {
		if got := proxyVertexEndpointErrorDetail(tc.status, tc.target, nil, tc.raw); strings.HasPrefix(got, "Vertex endpoint returned Google HTML 404.") != tc.explained || tc.explained != strings.HasSuffix(got, tc.target) {
			t.Errorf("%+v: %s", tc, got)
		}
	}
}

func TestProviderTexts(t *testing.T) {
	system, user := proxySplitSystemUser([]any{map[string]any{"role": " System ", "content": " a "}, map[string]any{"role": "system", "content": "b"}, map[string]any{"content": "c"}, nil, map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "d"}, map[string]any{"type": "image_url", "image_url": "x"}, "e"}}, map[string]any{"role": "user", "content": " "}})
	if system != "a\n\nb" || user != "c\n\nde" {
		t.Errorf("%q %q", system, user)
	}
	for text, want := range map[string]string{`{}`: "", `{"content": [{"type": "text", "text": " a "}, {"type": "redacted_thinking", "text": "x"}, {"type": "reasoning", "text": "x"}, {"text": " "}, {"text": "b"}, 5]}`: "a\n\nb"} {
		if got := proxyExtractClaudeText(mapFromAny(jsonValue(t, text))); got != want {
			t.Errorf("%s: %q", text, got)
		}
	}
	for text, want := range map[string]string{`{}`: "", `{"candidates": [null, {"content": {"parts": [{"text": "x"}]}}]}`: "", `{"candidates": [{"content": {"parts": [{"text": " a "}, {"text": "x", "thought": true}, {"text": " "}, {"text": "b", "thought": false}]}}]}`: "a\n\nb"} {
		if got := proxyExtractGeminiText(mapFromAny(jsonValue(t, text))); got != want {
			t.Errorf("%s: %q", text, got)
		}
	}
	for text, want := range map[string]string{`{}`: "", `{"choices": [{"text": "old"}]}`: "old", `{"choices": [{"text": "old", "message": {"content": ""}}]}`: "old", `{"choices": [{"message": {"content": "new"}, "text": "old"}]}`: "new", `{"choices": [{"message": {"content": [{"type": "reasoning", "text": "x"}, {"type": " Output_Text ", "text": "a"}, {"text": "b"}, 5]}}]}`: "ab", `{"choices": [{"message": {"content": 5}}]}`: ""} {
		if got := chatCompletionText(mapFromAny(jsonValue(t, text))); got != want {
			t.Errorf("%s: %q", text, got)
		}
	}
	if firstPositiveInt64(-1, 0, 3, 4) != 3 || firstPositiveInt64(0) != 0 || max(1, 2) != 2 || max(3, 2) != 3 {
		t.Error("numbers")
	}
}

func TestProviderReasoningFamilies(t *testing.T) {
	for args, want := range map[[4]string]string{
		{"openai", "", "deepseek-v4", ""}: "deepseek_v4", {"openai", "", "a/DeepSeek_v4.1-x", ""}: "deepseek_v4", {"openai", "", "deepseek-flash", ""}: "deepseek_v4", {"openai", "", "deepseek-v3", ""}: "none",
		{"x", "", "kimi-k2.5", ""}: "kimi_toggle", {"x", "", "kimi_k2-6:free", ""}: "kimi_toggle", {"x", "", "kimi-k2.7-code", ""}: "kimi_always", {"x", "", "kimi-k3", ""}: "kimi_effort", {"x", "", "kimi-k1", ""}: "none",
		{"x", "", "google/gemini-3", ""}: "gemini", {"x", "", "glm-5", ""}: "glm", {"x", "", "anthropic/claude-x", ""}: "claude", {"x", "", "gpt-5", ""}: "gpt", {"x", "", "o3", ""}: "gpt", {"x", "", "gpt-4", ""}: "none",
		{"custom", "", "glmx", ""}: "glm", {"x", "", "glmx", ""}: "none", {"x", "", "glm5", ""}: "glm", {"x", "", "m", "https://open.bigmodel.cn/x"}: "glm", {"x", "", "m", "https://ZHIPU.example"}: "glm",
		{" Claude ", "", "m", ""}: "claude", {"gemini", "", "m", ""}: "gemini", {"vertex", "", "m", ""}: "gemini", {"ollama", "", "qwen3", ""}: "ollama_thinking", {"openai", "", "qwen3", ""}: "none", {"ollama", "", "llama", ""}: "none",
		{"x", " GPT ", "m", ""}: "gpt", {"x", "gemini", "m", ""}: "gemini", {"x", "claude", "m", ""}: "claude", {"x", "glm", "m", ""}: "glm", {"x", "auto", "m", ""}: "none",
	} {
		if got := proxyReasoningFamily(args[0], args[1], args[2], args[3]); got != want {
			t.Errorf("%v: %s", args, got)
		}
	}
	for model, want := range map[string]string{"glm-5.2": "true false", "z-ai/GLM_5-3": "true true", "glm5.2": "true false", "glm-5": "false false", "glm-5.1": "false false", "glm-6": "true false", "glm-4.9": "false false", "gpt": "false false", " glm-5.3:free ": "true true", "glm-5.30": "true false"} {
		if got := fmt.Sprint(proxyGLMSupportsReasoningEffort(model), " ", proxyGLMRequiresThinking(model)); got != want {
			t.Errorf("%s: %s", model, got)
		}
	}
	for model, want := range map[string]string{" Gemini-2.5-pro ": "budget", "gemini-3-pro": "level", "gemini-3": "level", "gemini-3.5-flash": "level", "gemini-30": "none", "gemini-2.0": "none"} {
		if got := proxyGeminiThinkingMode(model); got != want {
			t.Errorf("%s: %s", model, got)
		}
	}
}

// The strength of thinking is translated into what each model knows.
func TestProviderReasoningEfforts(t *testing.T) {
	check := func(name, pairs string, translate func(string) string) {
		t.Helper()
		for _, pair := range strings.Fields(pairs) {
			from, want, _ := strings.Cut(pair, "=")
			if got := translate(" " + strings.ToUpper(from) + " "); got != want {
				t.Errorf("%s: %s becomes %q, want %q", name, from, got, want)
			}
		}
	}
	check("GLM that must think", "none=low minimal=low disable=low disabled=low off=low false=low low=low medium=high high=high enable=high enabled=high on=high true=high xhigh=max max=max = x=", proxyGLMRequiredEffort)
	check("Kimi", "none=low minimal=low disable=low disabled=low low=low medium=high high=high enable=high enabled=high xhigh=max max=max = x=", proxyKimiEffort)
	for model, pairs := range map[string]string{
		"gemini-3.1-flash-lite-image": "minimal=minimal low= medium= high=high =", "gemini-3-pro-preview": "minimal= low=low medium= high=high", "gemini-3.1-pro": "minimal= low=low medium=medium high=high",
		"gemini-3.7-flash": "minimal= medium=medium", "gemini-3.8-flash": "minimal= medium=medium", "gemini-3-flash": "minimal=minimal medium=medium low=low high=high", "gemini-3.5-flash-lite": "minimal=minimal", "gemini-3.6-flash": "minimal=minimal", "gemini-3.9-x": "minimal= medium= low=low",
	} {
		check(model, pairs, func(effort string) string { return proxyGeminiThinkingLevel(" "+strings.ToUpper(model)+" ", effort) })
	}
	for model, pairs := range map[string]string{
		"openai/gpt-5.6": "none=none minimal= low=low medium=medium high=high xhigh=xhigh max=max =", "gpt_5.5-x": "none=none minimal= low=low medium=medium high=high xhigh=xhigh max=", "gpt-5.2": "xhigh=xhigh", "gpt5": "none= minimal=minimal low=low medium=medium high=high xhigh=",
		"o3-mini": "none= minimal=low low=low medium=medium high=high xhigh=", "o1": "low=low", "o4": "low=low", "o2": "low=", "gpt-4": "low=",
	} {
		check(model, pairs, func(effort string) string { return proxyOpenAICompatibleReasoningEffort(model, effort) })
	}
	for _, tc := range []struct{ family, model, thinking, pairs string }{
		{"glm", "glm-5.3", "", "low=low medium=high max=high ="}, {"glm", "glm-5.2", "", "none=none =high low=high"}, {"glm", "glm-5.2", " Off ", "high=none"}, {"glm", "glm-5.2", "on", "none=high"},
		{"kimi_toggle", "", "", "= none=none low=high"}, {"kimi_effort", "", "", "= low=low max=high high=high"},
		{"deepseek_v4", "", "", "= none=none minimal=low low=low medium=medium high=high xhigh=high max=high x=none"},
		{"gpt", "gpt-5.6", "", "none=none low=low medium=medium high=high xhigh=high max=high minimal="}, {"gpt", "gpt-5", "", "minimal=low none="},
		{"gemini", "gemini-2.0", "", "high="}, {"gemini", "gemini-3-pro", "", "none=none minimal=low medium=medium xhigh=high x="}, {"claude", "claude-2", "", "high="}, {"claude", "claude-opus-5", "", "low=low max=high"},
		{"ollama_thinking", "", "", "none=none minimal=low low=low medium=medium high=high xhigh=high max=high x="}, {"none", "", "", "high="},
	} {
		check("Ollama "+tc.family+" "+tc.model+tc.thinking, tc.pairs, func(effort string) string {
			return proxyOllamaReasoningEffort(tc.family, tc.model, effort, tc.thinking)
		})
	}
	for _, tc := range []struct{ transport, family, model, thinking, pairs string }{
		{"", "glm", "glm-5.3", "", "= low=low medium=high max=max"}, {"", "glm", "glm-5.2", "", "= none=none low=high max=max xhigh=max"}, {"", "glm", "glm-5.1", "", "max=high"}, {"", "glm", "glm-5.2", "on", "=high"}, {"", "glm", "glm-5.2", "disabled", "high=none"},
		{"", "kimi_toggle", "", "", "= none=none low=high"}, {"", "kimi_always", "", "", "high="}, {"", "kimi_effort", "", "", "max=max low=low"},
		{"openrouter", "deepseek_v4", "deepseek-flash", "", "= none=none minimal=low low=low medium=high high=high xhigh=high max=max ultra=max x="}, {"neuralwatt", "deepseek_v4", "DeepSeek-Flash", "", "minimal=high low=high"}, {"neuralwatt", "deepseek_v4", "deepseek-v4", "", "low=low"},
		{"", "gpt", "gpt-5", "", "low=low none="}, {"", "gemini", "gemini-2.0", "", "high= none="}, {"", "gemini", "gemini-3-pro-preview", "", "none=none medium= high=high"}, {"", "claude", "claude-2", "", "high= none="}, {"", "claude", "claude-opus-5", "", "none=none minimal=low xhigh=xhigh x="},
		{"", "ollama_thinking", "", "", "none=none minimal=minimal low=low medium=medium high=high xhigh=xhigh max=max x= ="}, {"", "none", "", "", "high="},
	} {
		check("gateway "+tc.transport+tc.family+" "+tc.model+tc.thinking, tc.pairs, func(effort string) string {
			return proxyGatewayReasoningEffort(tc.transport, tc.family, tc.model, effort, tc.thinking)
		})
	}
	check("GLM thinking", "enabled=enabled enable=enabled on=enabled true=enabled disabled=disabled disable=disabled off=disabled false=disabled x=enabled =enabled", func(value string) string { return proxyGLMThinkingTypeFromRequest(value, "") })
	check("GLM thinking by strength", "none=disabled disable=disabled disabled=disabled off=disabled false=disabled low=enabled =enabled", func(effort string) string { return proxyGLMThinkingTypeFromRequest("", effort) })
}

// Gemini gets the strength of thinking in the way its version knows.
func TestGeminiRequest(t *testing.T) {
	for _, tc := range []struct{ model, effort, want string }{
		{"gemini-3-pro-preview", "high", `{"maxOutputTokens":300,"temperature":0.7,"thinkingConfig":{"includeThoughts":false,"thinkingLevel":"high"}}`},
		{"gemini-3-pro-preview", "medium", `{"maxOutputTokens":300,"temperature":0.7}`},
		{"gemini-2.5-pro", "high", `{"maxOutputTokens":300,"temperature":0.7,"thinkingConfig":{"includeThoughts":false,"thinkingBudget":50}}`},
		{"gemini-2.0", "high", `{"maxOutputTokens":100,"temperature":0.7}`},
	} {
		asked := answerWith(t, `200 {"candidates": [{"content": {"parts": [{"text": "hi"}]}, "finishReason": " STOP "}], "usageMetadata": {"promptTokenCount": 2}}`)
		req := proxyRequest("gemini", "", tc.model)
		req.MaxTokens, req.MaxCompletionTokens, req.BudgetTokens, req.ReasoningEffort = int64Ptr(100), int64Ptr(300), int64Ptr(50), &tc.effort
		got, status, err := askOnce(req, proxyRequestPolicy{})
		if err != nil || status != 200 || chatCompletionText(got) != "hi" || got["model"] != tc.model || mapFromAny(got[proxyResponseMetadataKey])["input_tokens"] != 2 {
			t.Fatalf("%v %d %v", got, status, err)
		}
		want := `{"contents":[{"parts":[{"text":"hello"}],"role":"user"}],"generationConfig":` + tc.want + `,"systemInstruction":{"parts":[{"text":"be kind"}]}}`
		if one := (*asked)[0]; jsonText(t, one.body) != want || one.head.Get("x-goog-api-key") != "k-123" || one.head.Get("Authorization") != "" {
			t.Errorf("%s: %s", tc.model, jsonText(t, one.body))
		}
	}
}

func TestProviderThatDoesNotKnowTheNewerLimit(t *testing.T) {
	req := proxyRequest("custom", "https://b.example/v1", "m")
	req.MaxTokens, req.ExtraBodyJSON = int64Ptr(300), strPtr(`{"max_completion_tokens":900}`)
	const refused = `400 {"error":{"message":"Unsupported parameter: max_completion_tokens"}}`
	ask := func(retries int, answers ...string) (int, error, []askedOf) {
		asked := answerWith(t, answers...)
		_, status, err := callProxyProviderOnce(context.Background(), req, publisherPolicy, newLLMRetryBudget(retries))
		return status, err, *asked
	}
	status, err, asked := ask(1, refused, `200 {"choices":[{"message":{"content":"ok"}}]}`)
	if status != 200 || err != nil || asked[0].body["max_completion_tokens"] != 900.0 || asked[1].body["max_completion_tokens"] != nil || asked[1].body["max_tokens"] != 300.0 {
		t.Errorf("asked again: %d %v %+v", status, err, asked)
	}
	if status, err, _ := ask(1, refused, "lost"); status != 502 || err == nil {
		t.Errorf("the second call is lost: %d %v", status, err)
	}
	if status, err, _ := ask(0, refused); status != 400 || err == nil {
		t.Errorf("no call left: %d %v", status, err)
	}
	if status, err, _ := ask(1, `400 {"error":{"message":"too long"}}`); status != 400 || err == nil {
		t.Errorf("another reason: %d %v", status, err)
	}
}

func TestDeepSeekEfforts(t *testing.T) {
	for effort, want := range map[string]any{"minimal": "low", "low": "low", "medium": "high", "high": "high", "xhigh": "high", "max": "max", "ultra": "max", "none": nil, "": nil} {
		req := proxyRequest("custom", "https://api.deepseek.com", "deepseek-v4")
		req.ReasoningEffort = &effort
		asked := answerWith(t, "200 {}")
		if _, _, err := askOnce(req, publisherPolicy); err != nil || (*asked)[0].body["reasoning_effort"] != want {
			t.Errorf("%q: %v %v", effort, err, (*asked)[0].body)
		}
	}
}

func TestRisuModelIsAskedThroughItsTab(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, status, err := callProxyProviderOnce(ctx, proxyRequest(risuProvider, "", "m"), publisherPolicy, nil); status != 502 || err == nil || !strings.Contains(err.Error(), "RisuAI tab") {
		t.Errorf("no tab: %d %v", status, err)
	}
}
