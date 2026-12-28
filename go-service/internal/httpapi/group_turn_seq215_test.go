package httpapi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seq215ArchiveCenterJSSource(t *testing.T) string {
	t.Helper()
	candidates := []string{
		filepath.Join("..", "..", "..", "Archive Center.js"),
		filepath.Join("..", "Archive Center.js"),
		"Archive Center.js",
		filepath.Join("Archive Center 2.0", "Archive Center.js"),
	}
	for _, candidate := range candidates {
		data, err := os.ReadFile(candidate)
		if err == nil {
			return string(data)
		}
	}
	t.Fatalf("Archive Center.js not found from test working directory; tried %v", candidates)
	return ""
}

func seq215RequireJSSourceContains(t *testing.T, source string, markers ...string) {
	t.Helper()
	for _, marker := range markers {
		if !strings.Contains(source, marker) {
			t.Fatalf("Archive Center.js missing marker %q", marker)
		}
	}
}
