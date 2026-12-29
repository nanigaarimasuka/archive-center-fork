package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/dto"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

// askedOf is one request a provider got.
type askedOf struct {
	url  string
	head http.Header
	body map[string]any
}

// answerWith replaces the providers by a list of answers, "status body" each.
// "lost" breaks the connection. Every answer must be fetched, and no more.
func answerWith(t testing.TB, answers ...string) *[]askedOf {
	t.Helper()
	asked := &[]askedOf{}
	old := proxyHTTPClient
	var lock sync.Mutex
	t.Cleanup(func() {
		proxyHTTPClient = old
		if len(*asked) < len(answers) {
			t.Errorf("only %d of %d answers were fetched", len(*asked), len(answers))
		}
	})
	proxyHTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		lock.Lock()
		defer lock.Unlock()
		raw, _ := io.ReadAll(r.Body)
		one := askedOf{url: r.URL.String(), head: r.Header, body: map[string]any{}}
		if err := json.Unmarshal(raw, &one.body); err != nil {
			t.Errorf("request is no JSON: %v", err)
		}
		*asked = append(*asked, one)
		if len(*asked) > len(answers) {
			t.Errorf("request %d was not expected: %s", len(*asked), one.url)
			return nil, errors.New("unexpected")
		}
		answer := answers[len(*asked)-1]
		if answer == "lost" {
			return nil, errors.New("connection lost")
		}
		var status int
		if _, err := fmt.Sscanf(answer, "%d", &status); err != nil {
			t.Errorf("answer without a status: %s", answer)
		}
		_, text, _ := strings.Cut(answer, " ")
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(text))}, nil
	})}
	return asked
}

// complainingTB keeps what a test complains of, and cleans up when told to.
type complainingTB struct {
	testing.TB
	said    []string
	cleanup func()
}

func (c *complainingTB) Helper()           {}
func (c *complainingTB) Cleanup(do func()) { c.cleanup = do }
func (c *complainingTB) Errorf(format string, args ...any) {
	c.said = append(c.said, fmt.Sprintf(format, args...))
}

func TestAnswerWith(t *testing.T) {
	before := proxyHTTPClient
	run := func(bodies []string, answers ...string) (string, []string, []askedOf) {
		c := &complainingTB{TB: t}
		asked := answerWith(c, answers...)
		got := ""
		for _, body := range bodies {
			resp, err := proxyHTTPClient.Post("https://x.test/a", "text", strings.NewReader(body))
			if err != nil {
				got += "[" + errors.Unwrap(err).Error() + "]"
				continue
			}
			text, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			got += fmt.Sprintf("[%d %s]", resp.StatusCode, text)
		}
		c.cleanup()
		return got, c.said, *asked
	}
	got, said, asked := run([]string{`{"n":1}`, "{}", "{}"}, `200 {"a": "b c"}`, "lost", "503")
	if got != `[200 {"a": "b c"}][connection lost][503 ]` || len(said) != 0 || len(asked) != 3 || asked[0].url != "https://x.test/a" || asked[0].head.Get("Content-Type") != "text" || asked[0].body["n"] != 1.0 {
		t.Errorf("%s %q %+v", got, said, asked)
	}
	for want, tc := range map[string]struct{ bodies, answers []string }{
		"request is no JSON":               {[]string{"x"}, []string{"200 {}"}},
		"request 2 was not expected":       {[]string{"{}", "{}"}, []string{"200 {}"}},
		"only 1 of 2 answers were fetched": {[]string{"{}"}, []string{"200 {}", "200 {}"}},
		"answer without a status: {}":      {[]string{"{}"}, []string{"{}"}},
	} {
		if _, said, _ := run(tc.bodies, tc.answers...); len(said) != 1 || !strings.Contains(said[0], want) {
			t.Errorf("want %q, said %q", want, said)
		}
	}
	if proxyHTTPClient != before {
		t.Error("the client is not put back")
	}
}

func foundURLs(results []sourceSearchProviderResult) string {
	return strings.Join(sourceSearchResultURLs(results), " ")
}

func TestNativeSearchRequests(t *testing.T) {
	openAI := `200 {"output":[{"type":"web_search_call","action":{"sources":[{"url":"https://a.wiki/1","title":" One "},{"url":"https://a.wiki/1#part"},{}]}},{"content":[{"annotations":[{"url":"https://namu.wiki/w/x?uuid=7","title":"N"}]}]},3]}`
	gemini := `200 {"candidates":[{"groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://b.wiki/1","title":"B"}},{"web":null},4]}},{}]}`
	refused := `400 {"error":{"message":"Unsupported parameter: 'temperature' SECRETKEY"}}`
	for name, tc := range map[string]struct {
		provider, endpoint, effort string
		budget                     int64
		retries                    int
		answers                    []string
		urls                       []string
		found, wrong               string
	}{
		"openai":                     {provider: " OpenAI ", answers: []string{openAI}, urls: []string{"https://api.openai.com/v1/responses"}, found: "https://a.wiki/1 https://namu.moe/w/x"},
		"openai v1":                  {provider: "openai", endpoint: "https://x.test/v1/", effort: "high", answers: []string{openAI}, urls: []string{"https://x.test/v1/responses"}, found: "https://a.wiki/1 https://namu.moe/w/x"},
		"openai full address":        {provider: "openai", endpoint: "https://x.test/v1/responses", answers: []string{`200 {}`}, urls: []string{"https://x.test/v1/responses"}},
		"openai without temperature": {provider: "openai", effort: "high", retries: 1, answers: []string{refused, openAI}, urls: []string{"https://api.openai.com/v1/responses", "https://api.openai.com/v1/responses"}, found: "https://a.wiki/1 https://namu.moe/w/x"},
		"openai no second try left":  {provider: "openai", answers: []string{refused}, urls: []string{"https://api.openai.com/v1/responses"}, wrong: "HTTP 400"},
		"openai lost on the second":  {provider: "openai", retries: 1, answers: []string{refused, "lost"}, urls: []string{"https://api.openai.com/v1/responses", "https://api.openai.com/v1/responses"}, wrong: "connection lost"},
		"openai lost":                {provider: "openai", answers: []string{"lost"}, urls: []string{"https://api.openai.com/v1/responses"}, wrong: "connection lost"},
		"openai key refused":         {provider: "openai", answers: []string{`401 {"error":{"message":"bad key SECRETKEY"}}`}, urls: []string{"https://api.openai.com/v1/responses"}, wrong: "HTTP 401"},
		"openai no JSON":             {provider: "openai", answers: []string{`200 <html>`}, urls: []string{"https://api.openai.com/v1/responses"}, wrong: "HTTP 200"},
		"gemini":                     {provider: "gemini", budget: 64, answers: []string{gemini}, urls: []string{"https://generativelanguage.googleapis.com/v1beta/models/m:generateContent"}, found: "https://b.wiki/1"},
		"gemini lost":                {provider: "gemini", answers: []string{"lost"}, urls: []string{"https://generativelanguage.googleapis.com/v1beta/models/m:generateContent"}, wrong: "connection lost"},
		"gemini busy":                {provider: "gemini", answers: []string{`400 {"error":{"message":"no SECRETKEY"}}`}, urls: []string{"https://generativelanguage.googleapis.com/v1beta/models/m:generateContent"}, wrong: "Gemini grounded search returned HTTP 400"},
		"claude lost":                {provider: "claude", answers: []string{"lost"}, urls: []string{"https://api.anthropic.com/v1/messages"}, wrong: "connection lost"},
		"claude refuses":             {provider: "claude", endpoint: "https://c.test/v1/messages", answers: []string{`400 {"error":{"message":"SECRETKEY"}}`}, urls: []string{"https://c.test/v1/messages"}, wrong: "Claude web search returned HTTP 400"},
		"unknown":                    {provider: "mistral", wrong: `provider "mistral" has no supported`},
		"no https":                   {provider: "openai", endpoint: "http://x.test", wrong: "public HTTPS"},
		"no host":                    {provider: "openai", endpoint: "https:///v1", wrong: "public HTTPS"},
		"no address":                 {provider: "openai", endpoint: "https://x.test/%zz", wrong: "public HTTPS"},
		"chat address":               {provider: "openai", endpoint: "https://x.test/v1/chat/completions/", wrong: "not a chat/completions endpoint"},
		"ollama chat address":        {provider: "ollama", endpoint: "https://x.test/API/chat", wrong: "requires the API base endpoint"},
		"ollama generate address":    {provider: "ollama", endpoint: "https://x.test/api/generate/", wrong: "requires the API base endpoint"},
	} {
		t.Run(name, func(t *testing.T) {
			asked := answerWith(t, tc.answers...)
			cfg := completeTurnLLMConfig{Provider: tc.provider, Endpoint: tc.endpoint, APIKey: " SECRETKEY ", Model: "m", Temperature: 0.1, MaxTokens: 50, ReasoningEffort: tc.effort, ReasoningBudgetTokens: tc.budget, RetryBudget: newLLMRetryBudget(tc.retries), TimeoutMs: 5000}
			results, err := executeNativeSourceSearchLLM(context.Background(), cfg, "find", "q")
			if (err == nil) != (tc.wrong == "") || !strings.Contains(errorString(err), tc.wrong) || strings.Contains(errorString(err), "SECRETKEY") {
				t.Fatalf("error %v, want %q", err, tc.wrong)
			}
			if got := foundURLs(results); got != tc.found {
				t.Errorf("found %q", got)
			}
			urls := []string(nil)
			for _, one := range *asked {
				urls = append(urls, one.url)
				if key := one.head.Get("Authorization") + one.head.Get("x-api-key") + one.head.Get("x-goog-api-key"); !strings.HasSuffix(key, "SECRETKEY") {
					t.Errorf("key %q", key)
				}
			}
			if !reflect.DeepEqual(urls, tc.urls) {
				t.Errorf("asked %q", urls)
			}
			switch name {
			case "openai v1":
				if body := (*asked)[0].body; body["temperature"] != 0.1 || body["store"] != false || body["max_output_tokens"] != 50.0 || mapFromAny(body["reasoning"])["effort"] != "high" {
					t.Errorf("sent %v", body)
				}
			case "openai without temperature":
				second := (*asked)[1].body
				if _, still := second["temperature"]; still || second["reasoning"] != nil || second["input"] != "find" || (*asked)[0].body["temperature"] != 0.1 {
					t.Errorf("second try %v", second)
				}
			case "gemini":
				if got := mapFromAny((*asked)[0].body["generationConfig"]); got["maxOutputTokens"] != 50.0 || mapFromAny(got["thinkingConfig"])["thinkingBudget"] != 64.0 {
					t.Errorf("sent %v", got)
				}
			}
		})
	}
	for ms, wrong := range map[int64]bool{-1: true, 0: false, 1500: false, 1 << 62: true} {
		got, err := sourceDiscoveryLLMTimeout(ms)
		if (err != nil) != wrong || !wrong && got.Milliseconds() != ms {
			t.Errorf("%d ms: %v %v", ms, got, err)
		}
	}
	if _, err := executeNativeSourceSearchLLM(context.Background(), completeTurnLLMConfig{Provider: "openai", TimeoutMs: -1}, "", ""); err == nil {
		t.Error("a negative time was taken")
	}
}

func TestOllamaSearchAgent(t *testing.T) {
	call := func(name, arguments string) string {
		return `{"function":{"name":"` + name + `","arguments":` + arguments + `}}`
	}
	chat := func(calls ...string) string {
		return `200 {"message":{"role":"assistant","tool_calls":[` + strings.Join(calls, ",") + `]}}`
	}
	page := func(url string) string { return `200 {"results":[{"url":"` + url + `","title":"T"},{"url":""}]}` }
	for name, tc := range map[string]struct {
		endpoint    string
		answers     []string
		queries     string // of the searches, in order
		found, want string
	}{
		"searches until it is done": {answers: []string{chat(call("web_search", `{"query":" one ","max_results":3}`)), page("https://a.wiki/1"), chat(call("Web_Search", `"{\"query\":\"two\"}"`), call("web_search", `{"query":"ONE"}`)), page("https://a.wiki/2"), chat()}, queries: "one two", found: "https://a.wiki/1 https://a.wiki/2"},
		"no words: the first query": {answers: []string{chat(call("web_search", `"broken"`)), page("https://a.wiki/1"), chat(call("web_search", `null`))}, queries: "start", found: "https://a.wiki/1"},
		"the same page twice":       {endpoint: "https://o.test/api/", answers: []string{chat(call("web_search", `{"query":"a"}`), call("web_search", `{"query":"b"}`)), page("https://a.wiki/1"), page("https://a.wiki/1"), chat()}, queries: "a b", found: "https://a.wiki/1"},
		"answers without searching": {answers: []string{chat()}, want: "no web_search tool call"},
		"another tool":              {answers: []string{chat(call("shell", `{"query":"x"}`))}, want: "did not execute web_search"},
		"the model is lost":         {answers: []string{"lost"}, want: "connection lost"},
		"the model is refused":      {answers: []string{`403 {"error":"SECRETKEY"}`}, want: "search agent returned HTTP 403"},
		"the search is lost":        {answers: []string{chat(call("web_search", `{"query":"a"}`)), "lost"}, queries: "a", want: "connection lost"},
		"the search is refused":     {answers: []string{chat(call("web_search", `{"query":"a"}`)), `402 {"error":"SECRETKEY"}`}, queries: "a", want: "web search returned HTTP 402"},
	} {
		t.Run(name, func(t *testing.T) {
			asked := answerWith(t, tc.answers...)
			results, err := executeNativeSourceSearchLLM(context.Background(), completeTurnLLMConfig{Provider: "ollama", Endpoint: tc.endpoint, APIKey: "SECRETKEY", Model: "m", ReasoningEffort: "max"}, "find", " start ")
			if (err == nil) != (tc.want == "") || !strings.Contains(errorString(err), tc.want) || strings.Contains(errorString(err), "SECRETKEY") {
				t.Fatalf("error %v, want %q", err, tc.want)
			}
			if got := foundURLs(results); got != tc.found {
				t.Errorf("found %q", got)
			}
			base := "https://ollama.com/api/"
			if tc.endpoint != "" {
				base = "https://o.test/api/"
			}
			queries := []string{}
			for _, one := range *asked {
				if one.url == base+"web_search" {
					queries = append(queries, one.body["query"].(string))
				} else if one.url != base+"chat" || one.body["think"] != "high" {
					t.Errorf("asked %s with %v", one.url, one.body["think"])
				}
			}
			if got := strings.Join(queries, " "); got != tc.queries {
				t.Errorf("searched %q", got)
			}
			if len(*asked) != len(tc.answers) {
				t.Errorf("%d requests", len(*asked))
			}
		})
	}
	// It stops by itself, even if the model never does.
	answers := []string{}
	for i := range ollamaSourceSearchMaxToolCalls {
		answers = append(answers, chat(call("web_search", fmt.Sprintf(`{"query":"q%d"}`, i))), page(fmt.Sprintf("https://a.wiki/%d", i)))
	}
	asked := answerWith(t, answers...)
	if results, err := executeNativeSourceSearchLLM(context.Background(), completeTurnLLMConfig{Provider: "ollama", APIKey: "k", Model: "m"}, "p", "q"); err != nil || len(results) != ollamaSourceSearchMaxToolCalls {
		t.Errorf("%d results, %v", len(results), err)
	}
	// The model gets the pages of a search in the next question.
	messages := anySlice((*asked)[2].body["messages"])
	if last := mapFromAny(messages[len(messages)-1]); last["role"] != "tool" || !strings.Contains(fmt.Sprint(last["content"]), "https://a.wiki/0") {
		t.Errorf("last message %v", last)
	}
	for effort, want := range map[string]any{"minimal": "low", " LOW": "low", "medium": "medium", "high": "high", "xhigh": "high", "max": "high", "enable": true, "none": false, "": false, "x": false} {
		if got := ollamaSourceSearchThink(effort); got != want {
			t.Errorf("%q: %v", effort, got)
		}
	}
	for endpoint, want := range map[string]string{"https://o.test": "https://o.test/api/web_search", "https://o.test/api/web_search/": "https://o.test/api/web_search"} {
		asked := answerWith(t, `200 {}`)
		if results, err := executeOllamaWebSearch(context.Background(), completeTurnLLMConfig{Endpoint: endpoint}, strings.Repeat("가", 600), 99); err != nil || len(results) != 0 {
			t.Errorf("%v %v", results, err)
		}
		if one := (*asked)[0]; one.url != want || one.body["max_results"] != 10.0 || len([]rune(one.body["query"].(string))) > 503 {
			t.Errorf("asked %s %v", one.url, one.body["max_results"])
		}
	}
}

func TestCandidateExtractionRequests(t *testing.T) {
	limit := int64(77)
	request := dto.ProxyPluginMainRequest{APIKey: strPtr("SECRETKEY"), Endpoint: strPtr("https://api.openai.com/v1"), Model: strPtr("m"), Provider: strPtr("openai"), Messages: []any{map[string]any{"role": "user", "content": "x"}}, MaxCompletionTokens: &limit}
	for name, tc := range map[string]struct {
		provider, endpoint, answer, text, wrong string
	}{
		"ollama":         {"Ollama", "https://o.test", `200 {"message":{"content":"{}"}}`, "{}", ""},
		"ollama empty":   {"ollama", "https://o.test", `200 {"message":{}}`, "", "empty structured content"},
		"ollama lost":    {"ollama", "https://o.test", "lost", "", "connection lost"},
		"ollama refused": {"ollama", "https://o.test", `500 {"error":"SECRETKEY"}`, "", "returned HTTP 500"},
		"ollama address": {"ollama", "://", "", "", "endpoint is invalid"},
		"openai":         {"openai", "", `200 {"choices":[{"message":{"content":"[1]"}}]}`, "[1]", ""},
		"openai empty":   {"openai", "", `200 {"choices":[{"message":{"content":" "}}]}`, "", "returned no text content"},
		"claude blank":   {"claude", "https://c.test", `200 {"content":[{"type":"text","text":" \n"}]}`, "", "claude returned no text content"},
		"ollama default": {"ollama", " ", `200 {"message":{"content":"{}"}}`, "{}", ""},
		"openai refused": {"openai", "", `401 {"error":{"message":"SECRETKEY"}}`, "", "[redacted]"},
	} {
		t.Run(name, func(t *testing.T) {
			answers := []string{tc.answer}
			if tc.answer == "" {
				answers = nil
			}
			asked := answerWith(t, answers...)
			request := request
			if tc.provider == "claude" {
				request.Provider, request.Endpoint = &tc.provider, &tc.endpoint
			}
			got, err := callSourceCandidateExtractionLLM(context.Background(), completeTurnLLMConfig{Provider: tc.provider, Endpoint: tc.endpoint, APIKey: "SECRETKEY", Model: "m"}, request)
			if got != tc.text || (err == nil) != (tc.wrong == "") || !strings.Contains(errorString(err), tc.wrong) || strings.Contains(errorString(err), "SECRETKEY") {
				t.Fatalf("%q %v, want %q %q", got, err, tc.text, tc.wrong)
			}
			if name == "ollama default" && (*asked)[0].url != "https://ollama.com/api/chat" {
				t.Errorf("asked %s", (*asked)[0].url)
			}
			if name == "ollama" {
				if one := (*asked)[0]; one.url != "https://o.test/api/chat" || mapFromAny(one.body["options"])["num_predict"] != 77.0 || mapFromAny(one.body["format"])["type"] != "object" {
					t.Errorf("asked %s %v", one.url, one.body["options"])
				}
			}
		})
	}
}

func TestSearchLocaleOrder(t *testing.T) {
	page := func(url, title string) sourceSearchProviderResult {
		return sourceSearchProviderResult{URL: url, Title: title}
	}
	for _, tc := range []struct {
		result sourceSearchProviderResult
		want   string
	}{
		{page("https://ko.a.wiki/1", ""), "ko"}, {page("https://a.co.kr/1", ""), "ko"}, {page("https://a.jp/", ""), "ja"}, {page("https://a.wiki/1", "이름"), "ko"},
		{page("https://a.wiki/1", "なまえ"), "ja"}, {page("https://a.wiki/1", "이름 なまえ"), ""}, {page("https://a.wiki/1", "Name"), ""}, {page("://", "이름"), "ko"},
	} {
		if got := sourceSearchResultLocale(tc.result); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.result, got, tc.want)
		}
	}
	japanese, neutral, korean := page("https://ja.a.wiki/1", ""), page("https://a.wiki/2", "Name"), page("https://ko.a.wiki/3", "")
	all := []sourceSearchProviderResult{japanese, neutral, korean}
	if got := prioritizeSourceSearchResultsByLocale(all, " KO "); !reflect.DeepEqual(got, []sourceSearchProviderResult{korean, neutral, japanese}) || all[0] != japanese {
		t.Errorf("order %v, input %v", got, all)
	}
	if got := prioritizeSourceSearchResultsByLocale(all, ""); !reflect.DeepEqual(got, all) {
		t.Errorf("no language: %v", got)
	}
	active, later := deferExplicitFallbackLocaleResults(all, "ko")
	if !reflect.DeepEqual(active, []sourceSearchProviderResult{neutral, korean}) || !reflect.DeepEqual(later, []sourceSearchProviderResult{japanese}) {
		t.Errorf("active %v, later %v", active, later)
	}
	for _, preferred := range []string{"ko", ""} {
		if active, later = deferExplicitFallbackLocaleResults(all[:1], preferred); len(active) != 1 || len(later) != 0 {
			t.Errorf("only another language (%q): %v %v", preferred, active, later)
		}
	}
	for want, input := range map[string]store.SourceDiscoveryInput{
		"T wiki": {WorkTitle: " T ", WorkQuery: "t", OriginalTitle: "T", WorkType: "Other"}, "Q O game wiki": {WorkQuery: "Q", OriginalTitle: "O", WorkType: "game"}, "T Q wiki": {WorkTitle: "T", WorkQuery: "Q", WorkType: "custom"},
	} {
		if got := sourceDiscoverySearchQuery(input); got != want {
			t.Errorf("query %q, want %q", got, want)
		}
	}
}
