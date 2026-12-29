package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/dto"
)

// proxyCallOpenAILike asks a provider that speaks OpenAI's chat completions.
func proxyCallOpenAILike(ctx context.Context, req dto.ProxyPluginMainRequest, endpoint, apiKey, model, provider string, policy proxyRequestPolicy, retryBudget *llmRetryBudget) (map[string]any, int, error) {
	if proxyEndpointUsesResponses(endpoint) {
		return proxyCallOpenAIResponses(ctx, req, endpoint, apiKey, model, provider, policy)
	}
	call := &proxyOpenAILikeCall{
		ctx: ctx, req: req, endpoint: endpoint, apiKey: apiKey, model: model, provider: provider, policy: policy,
		requestedTokens: maxInt64(1, int64Value(req.MaxTokens, 1024)),
	}
	if answer, status, err := call.buildRequest(); err != nil {
		return answer, status, err
	}
	data, status, err := call.send(retryBudget)
	if err != nil {
		return data, status, err
	}
	return call.answer(data)
}

type proxyOpenAILikeCall struct {
	ctx                               context.Context
	req                               dto.ProxyPluginMainRequest
	endpoint, apiKey, model, provider string
	policy                            proxyRequestPolicy
	requestedTokens                   int64

	target        string
	headers       map[string]string
	body          map[string]any
	overrideTrace map[string]any
	flex          bool // NeuralWatt's flex tier answers only as a stream
}

// buildRequest makes the headers and the body. The settings for reasoning are
// ours: the user's own additions may not change them.
func (call *proxyOpenAILikeCall) buildRequest() (answer map[string]any, status int, err error) {
	isGLM := call.provider != "ollama" && proxyIsGLMLike(call.model, call.endpoint, call.provider)
	call.target = proxyOpenAIChatEndpoint(proxyProviderBaseURL(call.provider, call.endpoint), call.provider, isGLM)
	transport, err := proxyReasoningTransport(call.provider, call.endpoint)
	if err != nil {
		return nil, http.StatusBadRequest, &proxyLocalRequestError{Stage: "configuration", Cause: err}
	}
	rejected := func(err error) *proxyLocalRequestError {
		return &proxyLocalRequestError{Stage: "request_build", Cause: err}
	}
	call.headers = proxyOpenAILikeHeaders(call.provider, call.apiKey)
	call.body = map[string]any{
		"model":       call.model,
		"messages":    call.req.Messages,
		"temperature": floatPtrValue(call.req.Temperature, 0.7),
		"max_tokens":  call.requestedTokens,
		"stream":      false,
	}
	call.setReasoning(transport)
	managed := map[string][]byte{}
	for _, key := range []string{"reasoning_effort", "reasoning", "thinking"} {
		if value, ok := call.body[key]; ok {
			managed[key], _ = json.Marshal(value)
		}
	}
	call.overrideTrace, err = proxyApplyRequestOverrides(call.headers, call.body, call.req, call.provider, false, call.policy)
	if err != nil {
		return nil, http.StatusBadRequest, rejected(err)
	}
	for key, expected := range managed {
		if actual, _ := json.Marshal(call.body[key]); !bytes.Equal(actual, expected) {
			return nil, http.StatusBadRequest, rejected(fmt.Errorf("extra_body_json conflicts with backend-managed %s", key))
		}
	}
	if err := proxyApplyOpenAIJSONResponsePolicy(call.body, call.overrideTrace, call.provider, call.policy); err != nil {
		return map[string]any{"_proxy_request_overrides": call.overrideTrace}, http.StatusBadRequest, rejected(err)
	}
	call.setFlexStream()
	if call.provider == "copilot" {
		token, status, err := proxyGetCopilotToken(call.ctx, call.apiKey)
		if err != nil {
			return nil, status, err
		}
		call.headers["Authorization"] = "Bearer " + token
	}
	return nil, 0, nil
}

func proxyOpenAILikeHeaders(provider, apiKey string) map[string]string {
	headers := map[string]string{
		"Content-Type": "application/json",
		"Accept":       "application/json",
	}
	if apiKey != "" && provider != "copilot" {
		headers["Authorization"] = "Bearer " + apiKey
	}
	switch provider {
	case "openrouter":
		headers["HTTP-Referer"] = "https://risuai.xyz"
		headers["X-Title"] = "Archive Center"
	case "copilot":
		headers["Editor-Version"] = "vscode/" + copilotCodeVersion
		headers["Editor-version"] = "vscode/" + copilotCodeVersion
		headers["Editor-Plugin-Version"] = "copilot-chat/" + copilotChatVersion
		headers["Editor-plugin-version"] = "copilot-chat/" + copilotChatVersion
		headers["Copilot-Integration-Id"] = "vscode-chat"
		headers["User-Agent"] = "GitHubCopilotChat/" + copilotChatVersion
		headers["X-Github-Api-Version"] = "2025-10-01"
		headers["X-Initiator"] = "user"
	}
	return headers
}

func (call *proxyOpenAILikeCall) setFlexStream() {
	tier := strings.TrimSpace(extractionStringFromAny(call.body["service_tier"]))
	call.flex = call.provider == "neuralwatt" && strings.EqualFold(tier, "flex")
	if !call.flex {
		return
	}
	call.body["stream"] = true
	streamOptions := mapFromAny(call.body["stream_options"])
	streamOptions["include_usage"] = true
	call.body["stream_options"] = streamOptions
	call.headers["Accept"] = "text/event-stream"
	call.overrideTrace["neuralwatt_streaming_applied"] = true
	call.overrideTrace["neuralwatt_usage_stream_requested"] = true
}

// setReasoning writes how much the model should think, in the words of the
// transport, or where that has none of its own, of the model's family.
func (call *proxyOpenAILikeCall) setReasoning(transport string) {
	family := proxyReasoningFamily(call.provider, stringPtrValue(call.req.ReasoningPreset, "auto"), call.model, call.endpoint)
	kimi := strings.HasPrefix(family, "kimi_")
	switch {
	case transport == "ollama":
		call.setOllamaReasoning(family)
		return
	case proxyTransportTakesEffort(transport, family, call.model):
		call.setGatewayReasoning(transport, family, func(effort string) { call.body["reasoning_effort"] = effort })
	case transport == "openrouter" || transport == "vercel":
		call.setGatewayReasoning(transport, family, func(effort string) { call.body["reasoning"] = map[string]any{"effort": effort} })
	case family == "glm":
		call.setGLMReasoning()
	case kimi:
		call.setKimiReasoning(family)
	case family == "deepseek_v4" && transport == "deepseek":
		call.setDeepSeekReasoning()
	case family == "gpt":
		if effort := proxyOpenAICompatibleReasoningEffort(call.model, stringPtrValue(call.req.ReasoningEffort, "")); effort != "" {
			call.body["reasoning_effort"] = effort
			call.body["max_completion_tokens"] = call.outputTokens()
			delete(call.body, "max_tokens")
			delete(call.body, "temperature")
		}
	}
	// Moonshot's documented K2.5/K2.6/K2.7/K3 sampling values are fixed by
	// thinking mode. Omit temperature so the provider selects its valid value.
	if kimi {
		delete(call.body, "temperature")
	}
}

// proxyTransportTakesEffort tells whether the transport takes a plain effort
// for this model. OpenCode Go's GLM 5.3 takes one, not native thinking.
func proxyTransportTakesEffort(transport, family, model string) bool {
	switch transport {
	case "llmgateway", "neuralwatt":
		return true
	case "custom", "opencode":
		return family == "deepseek_v4"
	case "opencode-go":
		return family == "deepseek_v4" || family == "glm" && proxyGLMRequiresThinking(model)
	}
	return false
}

// outputTokens is the output ceiling when the model thinks: the larger one of
// the two settings.
func (call *proxyOpenAILikeCall) outputTokens() int64 {
	return max(call.requestedTokens, int64Value(call.req.MaxCompletionTokens, 0))
}

func (call *proxyOpenAILikeCall) setOllamaReasoning(family string) {
	if family == "deepseek_v4" {
		// Omitting effort keeps the same configured output ceiling; it only
		// leaves thinking mode to Ollama instead of explicitly disabling it.
		call.body["max_tokens"] = call.outputTokens()
	}
	effort := proxyOllamaReasoningEffort(family, call.model, stringPtrValue(call.req.ReasoningEffort, ""), stringPtrValue(call.req.GlmThinkingType, ""))
	if effort == "" {
		return
	}
	call.body["reasoning_effort"] = effort
	call.body["max_tokens"] = call.outputTokens()
	if effort != "none" {
		thinkingTokens := firstPositiveInt64(int64Value(call.req.ReasoningBudgetTokens, 0), int64Value(call.req.BudgetTokens, 0))
		call.body["max_tokens"] = call.outputTokens() + max(thinkingTokens, 0)
	}
}

func (call *proxyOpenAILikeCall) setGatewayReasoning(transport, family string, set func(effort string)) {
	effort := proxyGatewayReasoningEffort(transport, family, call.model, stringPtrValue(call.req.ReasoningEffort, ""), stringPtrValue(call.req.GlmThinkingType, ""))
	if effort == "" {
		return
	}
	set(effort)
	call.body["max_tokens"] = call.outputTokens()
	if family == "gpt" {
		delete(call.body, "temperature")
	}
}

func (call *proxyOpenAILikeCall) effort() string {
	return strings.ToLower(strings.TrimSpace(stringPtrValue(call.req.ReasoningEffort, "")))
}

func (call *proxyOpenAILikeCall) setGLMReasoning() {
	call.body["max_tokens"] = call.outputTokens()
	effort := call.effort()
	thinkingType := proxyGLMThinkingTypeFromRequest(stringPtrValue(call.req.GlmThinkingType, ""), effort)
	alwaysThinks := proxyGLMRequiresThinking(call.model)
	if alwaysThinks {
		thinkingType = "enabled"
		effort = proxyGLMRequiredEffort(effort)
	}
	call.body["thinking"] = map[string]any{"type": thinkingType}
	if thinkingType != "enabled" || !proxyGLMSupportsReasoningEffort(call.model) {
		return
	}
	switch effort {
	case "xhigh", "max":
		call.body["reasoning_effort"] = "max"
	case "low":
		call.body["reasoning_effort"] = "high"
		if alwaysThinks {
			call.body["reasoning_effort"] = "low"
		}
	case "enable", "enabled", "on", "true", "medium", "high":
		call.body["reasoning_effort"] = "high"
	}
}

func (call *proxyOpenAILikeCall) setKimiReasoning(family string) {
	effort := call.effort()
	switch family {
	case "kimi_toggle":
		if effort != "" {
			call.body["thinking"] = map[string]any{"type": proxyGLMThinkingTypeFromRequest("", effort)}
		}
	case "kimi_effort":
		if effort = proxyKimiEffort(effort); effort != "" {
			call.body["reasoning_effort"] = effort
		}
	}
}

func (call *proxyOpenAILikeCall) setDeepSeekReasoning() {
	call.body["max_tokens"] = call.outputTokens()
	effort := call.effort()
	switch effort {
	case "":
		return // The provider's default thinking mode.
	case "low", "high", "max":
	case "minimal":
		effort = "low"
	case "medium", "xhigh":
		effort = "high"
	case "ultra":
		effort = "max"
	default:
		call.body["thinking"] = map[string]any{"type": "disabled"}
		return
	}
	call.body["thinking"] = map[string]any{"type": "enabled"}
	call.body["reasoning_effort"] = effort
}

// send asks the provider, once more without the advanced settings if it says
// that it does not know one of them.
func (call *proxyOpenAILikeCall) send(retryBudget *llmRetryBudget) (map[string]any, int, error) {
	ask := proxyDoJSON
	if call.flex {
		ask = proxyDoNeuralWattFlex
	}
	status, data, raw, err := ask(call.ctx, call.target, call.headers, call.body)
	if err != nil {
		return nil, http.StatusBadGateway, err
	}
	if status == http.StatusBadRequest &&
		!call.flex &&
		!call.asksForReasoning() &&
		proxyHasAdvancedParams(call.body) &&
		proxyUnsupportedParameter(raw, data) &&
		!proxyServiceTierError(raw, data) &&
		retryBudget.take() {
		plain := cloneMap(call.body)
		delete(plain, "max_completion_tokens")
		plain["max_tokens"] = call.requestedTokens
		if status, data, raw, err = proxyDoJSON(call.ctx, call.target, call.headers, plain); err != nil {
			return nil, http.StatusBadGateway, err
		}
	}
	if status < 200 || status >= 300 {
		return data, status, fmt.Errorf("%s", scrubProxySecret(proxyErrorDetail(status, data, raw), call.apiKey))
	}
	if data == nil {
		return nil, http.StatusBadGateway, fmt.Errorf("OpenAI-like provider returned invalid JSON")
	}
	return data, http.StatusOK, nil
}

func (call *proxyOpenAILikeCall) asksForReasoning() bool {
	for _, key := range []string{"reasoning_effort", "reasoning", "thinking"} {
		if _, ok := call.body[key]; ok {
			return true
		}
	}
	return false
}

// answer adds to the provider's answer what we know about it, and refuses one
// without text, except for the Publisher.
func (call *proxyOpenAILikeCall) answer(data map[string]any) (map[string]any, int, error) {
	choice := map[string]any{}
	if choices := sliceFromAny(data["choices"]); len(choices) > 0 {
		choice = mapFromAny(choices[0])
	}
	meta := buildProxyResponseMetadata(
		"openai_compatible",
		strings.TrimSpace(extractionStringFromAny(choice["finish_reason"])),
		mapFromAny(data["usage"]),
	)
	meta["reasoning_observed"] = proxyChatReasoningObserved(data)
	data[proxyResponseMetadataKey] = meta
	if call.policy.Purpose != "publisher" && strings.TrimSpace(chatCompletionText(data)) == "" {
		if stringFromMap(meta, "termination_kind") == "length" {
			return data, http.StatusOK, &proxyFinalOutputExhaustedError{Provider: call.provider}
		}
		return data, http.StatusBadGateway, &proxyEmptyContentError{Provider: call.provider}
	}
	proxyAttachLLMGatewayServiceTierTrace(data, call.overrideTrace)
	proxyAttachRequestOverrideTrace(data, call.overrideTrace)
	return data, http.StatusOK, nil
}
