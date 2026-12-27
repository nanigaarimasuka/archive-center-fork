package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// newEmbeddingStatusError describes a non-2xx embedding answer with the
// provider's own message when it sent one as JSON: "404 Not Found" alone does
// not tell a retired model from an account setting. A key it repeats is masked.
func newEmbeddingStatusError(resp *http.Response, raw []byte, apiKey string) *embeddingStatusError {
	message := "embedding upstream returned " + resp.Status
	var data map[string]any
	if json.Unmarshal(raw, &data) == nil && len(data) > 0 {
		text := stringFromMap(mapFromAny(data["error"]), "message")
		if text == "" {
			text = proxyErrorDetail(resp.StatusCode, data, "")
		}
		if detail := []rune(strings.TrimSpace(scrubProxySecret(text, normalizeConfigSecret(apiKey)))); len(detail) > 0 && string(detail) != http.StatusText(resp.StatusCode) {
			message += ": " + string(detail[:min(len(detail), 300)])
		}
	}
	return &embeddingStatusError{code: resp.StatusCode, message: message}
}

// handleEmbeddingTest embeds one short fixed text with the settings in the
// request, so the user can try them without saving. Nothing is stored.
func (s *Server) handleEmbeddingTest(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeBadRequest(w, err.Error())
		return
	}
	cfg := completeTurnExtractionConfigFromMeta(map[string]any{"embedding": body}).Embedder
	cfg.APIKey = normalizeConfigSecret(cfg.APIKey)
	cfg.Endpoint = cfg.resolvedEndpoint()
	cfg.RetryCount = 0
	if missing := cfg.missingFields(); len(missing) > 0 {
		writeJSON(w, http.StatusOK, map[string]any{"status": "error", "code": "embedding_config_incomplete", "missing_fields": missing})
		return
	}
	started := time.Now()
	embedding, model, err := callQueryEmbedding(withoutUpstreamFailureTracking(r.Context()), cfg, "Archive Center embedding test")
	result := map[string]any{"elapsed_ms": time.Since(started).Milliseconds(), "model": strings.TrimSpace(cfg.Model)}
	dimensions := len(parseFloat32JSONList(embedding))
	switch {
	case err != nil:
		result["status"], result["code"], result["error"] = "error", "embedding_call_failed", scrubProxySecret(err.Error(), cfg.APIKey)
	case dimensions == 0:
		result["status"], result["code"], result["error"] = "error", "embedding_call_failed", "embedding_data_empty"
	default:
		result["status"], result["dimensions"], result["response_model"] = "ok", dimensions, model
	}
	writeJSON(w, http.StatusOK, result)
}
