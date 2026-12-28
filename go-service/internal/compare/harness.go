// Package compare provides a baseline comparison harness between the Python 0.8
// backend and the Go shadow backend. Only read-only routes are permitted; any
// unsafe route is rejected before a request is sent.
package compare

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
)

var (
	// ErrUnsafeRoute is returned when the requested endpoint is not in the
	// read-only allowlist.
	ErrUnsafeRoute = errors.New("route is not in the read-only allowlist")

	// ErrStatusMismatch is returned when the status codes differ.
	ErrStatusMismatch = errors.New("status code mismatch")
)

// Harness compares responses between the Python 0.8 backend and the Go
// shadow backend.
type Harness struct {
	PythonBaseURL string
	GoBaseURL     string
	HTTPClient    *http.Client
}

// Result captures the outcome of a single comparison.
type Result struct {
	Endpoint     string
	Allowed      bool
	StatusMatch  bool
	KeysMatch    bool
	PythonStatus int
	GoStatus     int
	PythonKeys   []string
	GoKeys       []string
	MissingKeys  []string
	ExtraKeys    []string
	DurationMS   int64
	Error        string
}

// NewHarness creates a comparison harness.
func NewHarness(pythonURL, goURL string) *Harness {
	return &Harness{
		PythonBaseURL: strings.TrimRight(pythonURL, "/"),
		GoBaseURL:     strings.TrimRight(goURL, "/"),
		HTTPClient:    &http.Client{},
	}
}

// do executes a single HTTP request and returns the body, status, and any error.
func (h *Harness) do(ctx context.Context, url, method string, body []byte) ([]byte, int, error) {
	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, bodyReader)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := h.HTTPClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return respBody, resp.StatusCode, nil
}
