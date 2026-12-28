package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/dto"
)

func publisherV3TestContent(ref, currentArc string, nextBeats ...string) string {
	items := []any{
		map[string]any{"role": "book_author", "field": "current_arc", "text": currentArc, "source_refs": []any{ref}},
	}
	for _, text := range nextBeats {
		items = append(items, map[string]any{"role": "book_author", "field": "next_beats", "text": text, "source_refs": []any{ref}})
	}
	content := map[string]any{
		"contract_version": publisherWireContractVersion,
		"items":            items,
	}
	data, _ := json.Marshal(content)
	return string(data)
}

func publisherV3OpenAIResponse(ref, currentArc string, nextBeats ...string) string {
	response := map[string]any{
		"model": "test-supervisor",
		"choices": []any{map[string]any{
			"message": map[string]any{"content": publisherV3TestContent(ref, currentArc, nextBeats...)},
		}},
	}
	data, _ := json.Marshal(response)
	return string(data)
}

func anySliceContains(values []any, needle string) bool {
	for _, value := range values {
		if strings.Contains(extractionStringFromAny(value), needle) {
			return true
		}
	}
	return false
}

func TestConfigUpdateProjectGUISettingsTraceMasksSecrets(t *testing.T) {
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.RegisterRoutes(mux)

	const mainKey = "test-main-secret-seq02"
	const criticKey = "test-critic-secret-seq02"
	const embeddingKey = "test-embedding-secret-seq02"
	updateReq := httptest.NewRequest(http.MethodPost, "/config/update", bytes.NewReader([]byte(`{
		"mainProvider":"ollama",
		"mainApiKey":"`+mainKey+`",
		"mainEndpoint":"http://127.0.0.1:11434/v1",
		"mainModel":"glm-5.1:cloud",
		"mainTimeout":61,
		"mainTemperature":0.65,
		"mainMaxCompletionTokens":2048,
		"mainReasoningPreset":"glm",
		"mainReasoningEffort":"enable",
		"mainReasoningBudgetTokens":4096,
		"criticProvider":"ollama",
		"criticApiKey":"`+criticKey+`",
		"criticEndpoint":"http://127.0.0.1:11434/v1",
		"criticModel":"glm-5.1:cloud",
		"criticTimeout":62,
		"criticTemperature":0.21,
		"criticMaxCompletionTokens":1536,
		"criticReasoningPreset":"custom",
		"criticReasoningEffort":"high",
		"criticReasoningBudgetTokens":2048,
		"supervisorProvider":"ollama",
		"supervisorApiKey":"`+mainKey+`",
		"supervisorEndpoint":"http://127.0.0.1:11434/v1",
		"supervisorModel":"glm-5.1:cloud",
		"supervisorTimeout":63,
		"supervisorTemperature":0.65,
		"supervisorMaxCompletionTokens":2048,
		"supervisorReasoningPreset":"glm",
		"supervisorReasoningEffort":"enable",
		"supervisorReasoningBudgetTokens":4096,
		"embeddingProvider":"ollama",
		"embeddingApiKey":"`+embeddingKey+`",
		"embeddingEndpoint":"http://127.0.0.1:11434",
		"embeddingModel":"nomic-embed-text",
		"embeddingTimeout":64,
		"topK":7
	}`)))
	updateReq.Header.Set("Content-Type", "application/json")
	updateRec := httptest.NewRecorder()
	mux.ServeHTTP(updateRec, updateReq)
	if updateRec.Code != http.StatusOK {
		t.Fatalf("config/update status = %d, body=%s", updateRec.Code, updateRec.Body.String())
	}
	body := updateRec.Body.String()
	for _, secret := range []string{mainKey, criticKey, embeddingKey} {
		if strings.Contains(body, secret) {
			t.Fatalf("config/update response leaked secret %q: %s", secret, body)
		}
	}

	var updateResp map[string]any
	if err := json.Unmarshal(updateRec.Body.Bytes(), &updateResp); err != nil {
		t.Fatalf("decode config/update response: %v", err)
	}
	if updateResp["backend_instance_id"] != srv.BackendInstanceID {
		t.Fatalf("backend_instance_id = %v, want %q", updateResp["backend_instance_id"], srv.BackendInstanceID)
	}
	trace, ok := updateResp["runtime_config_trace"].(map[string]any)
	if !ok {
		t.Fatalf("runtime_config_trace missing from config/update response: %+v", updateResp)
	}
	if trace["top_k"] != float64(7) {
		t.Fatalf("runtime_config_trace.top_k = %v, want 7", trace["top_k"])
	}
	if trace["synced"] != true {
		t.Fatalf("runtime_config_trace.synced = %v, want true", trace["synced"])
	}
	mainTrace, ok := trace["main"].(map[string]any)
	if !ok {
		t.Fatalf("main trace missing: %+v", trace)
	}
	if mainTrace["provider"] != "ollama" || mainTrace["endpoint_host"] != "127.0.0.1:11434" || mainTrace["model"] != "glm-5.1:cloud" {
		t.Fatalf("main trace did not reflect GUI settings: %+v", mainTrace)
	}
	if mainTrace["config_authority"] != "runtime_config" || mainTrace["model_source"] != "runtime.mainModel" || mainTrace["provider_source"] != "runtime.mainProvider" {
		t.Fatalf("main trace did not expose runtime UI authority/source: %+v", mainTrace)
	}
	if mainTrace["temperature"] != float64(0.65) || mainTrace["max_completion_tokens"] != float64(2048) {
		t.Fatalf("main trace did not reflect generation settings: %+v", mainTrace)
	}
	if mainTrace["reasoning_preset"] != "glm" || mainTrace["reasoning_effort"] != "enable" || mainTrace["reasoning_budget_tokens"] != float64(4096) || mainTrace["glm_thinking_type"] != "enabled" {
		t.Fatalf("main trace did not reflect reasoning settings: %+v", mainTrace)
	}
	criticTrace, ok := trace["critic"].(map[string]any)
	if !ok {
		t.Fatalf("critic trace missing: %+v", trace)
	}
	if criticTrace["provider"] != "ollama" || criticTrace["temperature"] != float64(0.21) || criticTrace["max_completion_tokens"] != float64(1536) {
		t.Fatalf("critic trace did not reflect GUI settings: %+v", criticTrace)
	}
	if criticTrace["config_authority"] != "runtime_config" || criticTrace["model_source"] != "runtime.criticModel" || criticTrace["provider_source"] != "runtime.criticProvider" {
		t.Fatalf("critic trace did not expose runtime UI authority/source: %+v", criticTrace)
	}
	if criticTrace["reasoning_preset"] != "custom" || criticTrace["reasoning_effort"] != "high" || criticTrace["reasoning_budget_tokens"] != float64(2048) {
		t.Fatalf("critic trace did not reflect reasoning settings: %+v", criticTrace)
	}
	supervisorTrace, ok := trace["supervisor"].(map[string]any)
	if !ok {
		t.Fatalf("supervisor trace missing: %+v", trace)
	}
	if supervisorTrace["reasoning_preset"] != "glm" || supervisorTrace["reasoning_effort"] != "enable" || supervisorTrace["reasoning_budget_tokens"] != float64(4096) || supervisorTrace["glm_thinking_type"] != "enabled" {
		t.Fatalf("supervisor trace did not reflect reasoning settings: %+v", supervisorTrace)
	}
	if supervisorTrace["config_authority"] != "runtime_config" || supervisorTrace["model_source"] != "runtime.supervisorModel" || supervisorTrace["provider_source"] != "runtime.supervisorProvider" {
		t.Fatalf("supervisor trace did not expose runtime UI authority/source: %+v", supervisorTrace)
	}
	embeddingTrace, ok := trace["embedding"].(map[string]any)
	if !ok {
		t.Fatalf("embedding trace missing: %+v", trace)
	}
	if embeddingTrace["provider"] != "ollama" || embeddingTrace["endpoint_host"] != "127.0.0.1:11434" || embeddingTrace["model"] != "nomic-embed-text" {
		t.Fatalf("embedding trace did not reflect GUI settings: %+v", embeddingTrace)
	}
	if embeddingTrace["config_authority"] != "runtime_config" || embeddingTrace["model_source"] != "runtime.embeddingModel" || embeddingTrace["provider_source"] != "runtime.embeddingProvider" {
		t.Fatalf("embedding trace did not expose runtime UI authority/source: %+v", embeddingTrace)
	}

	cfg := srv.supervisorLLMConfig()
	if cfg.Provider != "ollama" || cfg.Temperature != 0.65 || cfg.MaxTokens != 2048 {
		t.Fatalf("supervisor runtime config = provider %q temp %v max %d, want ollama/0.65/2048", cfg.Provider, cfg.Temperature, cfg.MaxTokens)
	}
	if cfg.ReasoningPreset != "glm" || cfg.ReasoningEffort != "enable" || cfg.ReasoningBudgetTokens != 4096 {
		t.Fatalf("supervisor reasoning config = preset %q effort %q budget %d, want glm/enable/4096", cfg.ReasoningPreset, cfg.ReasoningEffort, cfg.ReasoningBudgetTokens)
	}
}

func TestRuntimeConfigTraceMatchesRoleCompletenessContracts(t *testing.T) {
	standard := configuredTrace("openai", "key", "https://example.test/v1", "model", 0)
	missing, _ := standard["missing_fields"].([]string)
	if standard["configured"] != false || !strings.Contains(strings.Join(missing, ","), "timeout_ms") {
		t.Fatalf("standard trace accepted zero timeout: %+v", standard)
	}
	standard = configuredTrace("openai", "key", "https://example.test/v1", "model", 60)
	if standard["configured"] != true {
		t.Fatalf("standard trace rejected complete config: %+v", standard)
	}

	sourceSearch := sourceSearchConfiguredTrace("gemini", "key", "", "gemini-search", 60)
	if sourceSearch["configured"] != true {
		t.Fatalf("source-search trace must allow provider default endpoint: %+v", sourceSearch)
	}
}

func TestConfigUpdatePropagatesLLMGatewayServiceTierToAllGenerationRoles(t *testing.T) {
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.RegisterRoutes(mux)

	updateReq := httptest.NewRequest(http.MethodPost, "/config/update", bytes.NewReader([]byte(`{
		"mainProvider":"llmgateway",
		"mainApiKey":"main-key",
		"mainEndpoint":"https://api.llmgateway.io/v1",
		"mainModel":"openai/gpt-test",
		"mainLlmGatewayServiceTier":"standard",
		"supervisorProvider":"llmgateway",
		"supervisorApiKey":"supervisor-key",
		"supervisorEndpoint":"https://api.llmgateway.io/v1",
		"supervisorModel":"google-vertex/gemini-test",
		"supervisorLlmGatewayServiceTier":"priority",
		"criticProvider":"llmgateway",
		"criticApiKey":"critic-key",
		"criticEndpoint":"https://api.llmgateway.io/v1",
		"criticModel":"google-ai-studio/gemini-test",
		"criticLlmGatewayServiceTier":"flex"
	}`)))
	updateReq.Header.Set("Content-Type", "application/json")
	updateRec := httptest.NewRecorder()
	mux.ServeHTTP(updateRec, updateReq)
	if updateRec.Code != http.StatusOK {
		t.Fatalf("config/update status = %d, body=%s", updateRec.Code, updateRec.Body.String())
	}

	mainCfg := srv.chapterLLMConfig()
	supervisorCfg := srv.supervisorLLMConfig()
	criticCfg := srv.completeTurnExtractionConfig(map[string]any{}).Critic
	if mainCfg.Provider != "llmgateway" || mainCfg.LLMGatewayServiceTier != "standard" {
		t.Fatalf("main LLM Gateway config = %+v", mainCfg)
	}
	if supervisorCfg.Provider != "llmgateway" || supervisorCfg.LLMGatewayServiceTier != "priority" {
		t.Fatalf("supervisor LLM Gateway config = %+v", supervisorCfg)
	}
	if criticCfg.Provider != "llmgateway" || criticCfg.LLMGatewayServiceTier != "flex" {
		t.Fatalf("critic LLM Gateway config = %+v", criticCfg)
	}

	var updateResp map[string]any
	if err := json.Unmarshal(updateRec.Body.Bytes(), &updateResp); err != nil {
		t.Fatalf("decode config/update response: %v", err)
	}
	trace := mapFromAny(updateResp["runtime_config_trace"])
	if mapFromAny(trace["main"])["llm_gateway_service_tier"] != "standard" ||
		mapFromAny(trace["supervisor"])["llm_gateway_service_tier"] != "priority" ||
		mapFromAny(trace["critic"])["llm_gateway_service_tier"] != "flex" {
		t.Fatalf("runtime service tier trace missing: %+v", trace)
	}
}

func TestConfigUpdatePropagatesClaudePromptCacheModeToAllGenerationRoles(t *testing.T) {
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.RegisterRoutes(mux)

	updateReq := httptest.NewRequest(http.MethodPost, "/config/update", bytes.NewReader([]byte(`{
		"mainProvider":"claude",
		"mainApiKey":"main-key",
		"mainEndpoint":"https://api.anthropic.com",
		"mainModel":"claude-main",
		"mainClaudePromptCacheMode":"ephemeral_5m",
		"supervisorProvider":"claude",
		"supervisorApiKey":"supervisor-key",
		"supervisorEndpoint":"https://api.anthropic.com",
		"supervisorModel":"claude-supervisor",
		"supervisorClaudePromptCacheMode":"ephemeral_1h",
		"criticProvider":"claude",
		"criticApiKey":"critic-key",
		"criticEndpoint":"https://api.anthropic.com",
		"criticModel":"claude-critic",
		"criticClaudePromptCacheMode":"off"
	}`)))
	updateReq.Header.Set("Content-Type", "application/json")
	updateRec := httptest.NewRecorder()
	mux.ServeHTTP(updateRec, updateReq)
	if updateRec.Code != http.StatusOK {
		t.Fatalf("config/update status = %d, body=%s", updateRec.Code, updateRec.Body.String())
	}

	mainCfg := srv.chapterLLMConfig()
	supervisorCfg := srv.supervisorLLMConfig()
	criticCfg := srv.completeTurnExtractionConfig(map[string]any{}).Critic
	if mainCfg.Provider != "claude" || mainCfg.ClaudePromptCacheMode != "ephemeral_5m" {
		t.Fatalf("main Claude cache config = %+v", mainCfg)
	}
	if supervisorCfg.Provider != "claude" || supervisorCfg.ClaudePromptCacheMode != "ephemeral_1h" {
		t.Fatalf("supervisor Claude cache config = %+v", supervisorCfg)
	}
	if criticCfg.Provider != "claude" || criticCfg.ClaudePromptCacheMode != "off" {
		t.Fatalf("critic Claude cache config = %+v", criticCfg)
	}

	var updateResp map[string]any
	if err := json.Unmarshal(updateRec.Body.Bytes(), &updateResp); err != nil {
		t.Fatalf("decode config/update response: %v", err)
	}
	trace := mapFromAny(updateResp["runtime_config_trace"])
	if mapFromAny(trace["main"])["claude_prompt_cache_mode"] != "ephemeral_5m" ||
		mapFromAny(trace["supervisor"])["claude_prompt_cache_mode"] != "ephemeral_1h" ||
		mapFromAny(trace["critic"])["claude_prompt_cache_mode"] != "off" {
		t.Fatalf("runtime Claude prompt cache trace missing: %+v", trace)
	}

	req := dto.ProxyPluginMainRequest{}
	applyProxyOverridesFromLLMConfig(&req, criticCfg)
	if req.ClaudePromptCacheMode == nil || *req.ClaudePromptCacheMode != "off" {
		t.Fatalf("critic proxy request cache mode = %v", req.ClaudePromptCacheMode)
	}
}

func TestConfigUpdateSupervisorTraceDoesNotInferMainConfig(t *testing.T) {
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.RegisterRoutes(mux)

	updateReq := httptest.NewRequest(http.MethodPost, "/config/update", bytes.NewReader([]byte(`{
		"mainProvider":"openai",
		"mainApiKey":"sk-main",
		"mainEndpoint":"https://api.example.com/v1",
		"mainModel":"main-runtime-model",
		"supervisorTimeout":30
	}`)))
	updateReq.Header.Set("Content-Type", "application/json")
	updateRec := httptest.NewRecorder()
	mux.ServeHTTP(updateRec, updateReq)
	if updateRec.Code != http.StatusOK {
		t.Fatalf("config/update status = %d, body=%s", updateRec.Code, updateRec.Body.String())
	}

	var updateResp map[string]any
	if err := json.Unmarshal(updateRec.Body.Bytes(), &updateResp); err != nil {
		t.Fatalf("decode config/update response: %v", err)
	}
	trace := updateResp["runtime_config_trace"].(map[string]any)
	supervisorTrace := trace["supervisor"].(map[string]any)
	if supervisorTrace["configured"] != false {
		t.Fatalf("supervisor configured = %v, want false when supervisor fields are empty: %+v", supervisorTrace["configured"], supervisorTrace)
	}
	if supervisorTrace["model"] != "" || supervisorTrace["endpoint_host"] != "" {
		t.Fatalf("supervisor trace inferred main values: %+v", supervisorTrace)
	}
	if supervisorTrace["model_source"] != "unset" || supervisorTrace["api_key_source"] != "unset" || supervisorTrace["endpoint_source"] != "unset" {
		t.Fatalf("supervisor trace should mark empty runtime fields as unset: %+v", supervisorTrace)
	}
	missing, ok := supervisorTrace["missing_fields"].([]any)
	if !ok || len(missing) != 4 {
		t.Fatalf("supervisor missing_fields = %#v, want provider/api_key/endpoint/model", supervisorTrace["missing_fields"])
	}
}

func TestRuntimeLLMConfigUsesProviderDefaultEndpointWhenUnset(t *testing.T) {
	srv := setupTestServer()
	srv.RuntimeConfig.Synced = true
	srv.RuntimeConfig.MainProvider = "openai"
	srv.RuntimeConfig.MainAPIKey = "sk-main"
	srv.RuntimeConfig.MainEndpoint = ""
	srv.RuntimeConfig.MainModel = "gpt-test"
	srv.RuntimeConfig.MainTimeoutSec = 120
	srv.RuntimeConfig.CriticProvider = "neuralwatt"
	srv.RuntimeConfig.CriticAPIKey = "nw-critic"
	srv.RuntimeConfig.CriticEndpoint = ""
	srv.RuntimeConfig.CriticModel = "critic-test"
	srv.RuntimeConfig.CriticTimeoutSec = 120

	mainCfg := srv.chapterLLMConfig()
	if mainCfg.Endpoint != "https://api.openai.com/v1" || !mainCfg.hasConfig() {
		t.Fatalf("main config = %+v, want configured OpenAI default endpoint", mainCfg)
	}
	completeCfg := srv.completeTurnExtractionConfig(map[string]any{})
	if completeCfg.Critic.Endpoint != "https://api.neuralwatt.com/v1" || !completeCfg.Critic.hasConfig() {
		t.Fatalf("critic config = %+v, want configured NeuralWatt default endpoint", completeCfg.Critic)
	}

	trace := srv.runtimeConfigTrace()
	mainTrace := trace["main"].(map[string]any)
	if mainTrace["configured"] != true || mainTrace["endpoint_host"] != "api.openai.com" || mainTrace["endpoint_source"] != "provider_default.openai" {
		t.Fatalf("main trace = %+v", mainTrace)
	}
	criticTrace := trace["critic"].(map[string]any)
	if criticTrace["configured"] != true || criticTrace["endpoint_host"] != "api.neuralwatt.com" || criticTrace["endpoint_source"] != "provider_default.neuralwatt" {
		t.Fatalf("critic trace = %+v", criticTrace)
	}
}

func TestChapterLLMConfigDoesNotDefaultProvider(t *testing.T) {
	srv := setupTestServer()
	srv.RuntimeConfig.Synced = true
	srv.RuntimeConfig.MainAPIKey = "sk-main"
	srv.RuntimeConfig.MainEndpoint = "https://api.example.com/v1"
	srv.RuntimeConfig.MainModel = "chapter-model"

	cfg := srv.chapterLLMConfig()
	if cfg.Provider != "" {
		t.Fatalf("chapter provider = %q, want empty when runtime main provider is empty", cfg.Provider)
	}
	if cfg.hasConfig() {
		t.Fatalf("chapter config hasConfig=true, want false when provider is empty")
	}
	missing := cfg.missingFields()
	foundProvider := false
	for _, field := range missing {
		if field == "provider" {
			foundProvider = true
		}
	}
	if !foundProvider {
		t.Fatalf("chapter missing fields = %v, want provider", missing)
	}
}
