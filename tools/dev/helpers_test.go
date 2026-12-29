package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tree writes files, given by path and content, into a new folder.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func read(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// answers is a runner that knows the outcome by a word of the command.
func answers(outcomes map[string]outcome, errs map[string]error) runner {
	return func(_ context.Context, c command) (outcome, error) {
		line := c.name + " " + strings.Join(c.args, " ")
		for word, err := range errs {
			if strings.Contains(line, word) {
				return outcome{}, err
			}
		}
		for word, got := range outcomes {
			if strings.Contains(line, word) {
				return got, nil
			}
		}
		return outcome{}, nil
	}
}

func check(t *testing.T, name, got string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if text, unwanted := strings.CutPrefix(want, "!"); strings.Contains(got, text) == unwanted {
			t.Errorf("%s: want %q in\n%s", name, want, got)
		}
	}
}
