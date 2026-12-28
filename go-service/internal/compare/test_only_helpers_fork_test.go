package compare

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// The functions of this file are used by tests only.

// Compare sends the same request to both backends and compares the responses.
// If the endpoint is not in the read-only allowlist, it returns ErrUnsafeRoute
// immediately without making any network calls.
func (h *Harness) Compare(ctx context.Context, method, path string, body []byte) (*Result, error) {
	endpoint := method + " " + path
	if !isAllowed(method, path) {
		return &Result{Endpoint: endpoint, Allowed: false}, ErrUnsafeRoute
	}

	result := &Result{Endpoint: endpoint, Allowed: true}
	start := time.Now()

	// Call Python backend.
	pyBody, pyStatus, pyErr := h.do(ctx, h.PythonBaseURL+path, method, body)
	if pyErr != nil {
		return nil, fmt.Errorf("python backend: %w", pyErr)
	}
	result.PythonStatus = pyStatus

	// Call Go shadow backend.
	goBody, goStatus, goErr := h.do(ctx, h.GoBaseURL+path, method, body)
	if goErr != nil {
		return nil, fmt.Errorf("go backend: %w", goErr)
	}
	result.GoStatus = goStatus

	result.DurationMS = time.Since(start).Milliseconds()
	result.StatusMatch = pyStatus == goStatus

	var pyMap, goMap map[string]any
	_ = json.Unmarshal(pyBody, &pyMap)
	_ = json.Unmarshal(goBody, &goMap)

	result.PythonKeys = sortedKeys(pyMap)
	result.GoKeys = sortedKeys(goMap)
	result.MissingKeys, result.ExtraKeys = keyDiff(pyMap, goMap)
	result.KeysMatch = len(result.MissingKeys) == 0 && len(result.ExtraKeys) == 0

	return result, nil
}
