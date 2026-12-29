package httpapi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/config"
)

// noConfigFolder leaves no place for settings.
func noConfigFolder(t *testing.T) {
	t.Helper()
	for _, key := range []string{"ARCHIVE_CENTER_DATA_DIR", "AppData", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(key, "")
	}
}

func TestRuntimeConfigThatCannotBeKept(t *testing.T) {
	body := map[string]any{"mainModel": "kept in memory"}
	saving := func() (*Server, bool) {
		s := NewServer(config.Default())
		s.PersistRuntimeConfig = true
		_, saved := s.updateAndPersistRuntimeConfig(body)
		return s, saved
	}
	t.Run("nowhere", func(t *testing.T) {
		noConfigFolder(t)
		s, saved := saving()
		if saved || s.runtimeConfigSnapshot().MainModel != "kept in memory" || runtimeConfigPersistence(s, saved) != "runtime_only_save_failed" {
			t.Errorf("saved %v, %s", saved, runtimeConfigPersistence(s, saved))
		}
		if err := s.LoadPersistedRuntimeConfig(); err == nil {
			t.Error("read from nowhere")
		}
	})
	t.Run("folder in its place", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("ARCHIVE_CENTER_DATA_DIR", dir)
		mustWrite(t, filepath.Join(dir, "runtime-config.json", "x"), "")
		s, saved := saving()
		if err := s.LoadPersistedRuntimeConfig(); saved || err == nil {
			t.Errorf("saved %v, read %v", saved, err)
		}
	})
	t.Run("files", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("ARCHIVE_CENTER_DATA_DIR", dir)
		s := NewServer(config.Default())
		before := s.runtimeConfigSnapshot()
		if err := s.LoadPersistedRuntimeConfig(); err != nil || s.runtimeConfigSnapshot().Synced != before.Synced {
			t.Errorf("without a file: %v", err)
		}
		mustWrite(t, filepath.Join(dir, "runtime-config.json"), `{"mainModel": "a`)
		if err := s.LoadPersistedRuntimeConfig(); err == nil || !strings.Contains(err.Error(), "unexpected end") || s.runtimeConfigSnapshot().MainModel != before.MainModel {
			t.Errorf("half a file: %v", err)
		}
		other, saved := saving()
		if !saved || runtimeConfigPersistence(other, saved) != "data_dir" || runtimeConfigPersistence(s, false) != "runtime_only" {
			t.Errorf("saved %v", saved)
		}
		if err := s.LoadPersistedRuntimeConfig(); err != nil || s.runtimeConfigSnapshot().MainModel != "kept in memory" {
			t.Errorf("read back: %v", err)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 1 {
			t.Errorf("left: %v", entries)
		}
	})
}

func TestFolderThatCannotBeMade(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	mustWrite(t, file, "kept")
	if err := writeDataFileAtomic(filepath.Join(file, "folder", "config.json"), []byte("x")); err == nil {
		t.Error("written below a file")
	}
	if left, err := os.ReadFile(file); string(left) != "kept" {
		t.Errorf("%q %v", left, err)
	}
}
