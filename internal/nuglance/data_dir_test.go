package nuglance

import (
	"os"
	"path/filepath"
	"testing"
)

// In the Home Assistant app only /data is writable, so a config without cache-dir or
// db-path must not fall back to paths under /app.
func TestDataDirDefaults(t *testing.T) {
	data := t.TempDir()
	t.Setenv("NUGLANCE_DATA_DIR", data)
	dir := t.TempDir()
	configPath := filepath.Join(dir, "nuglance.yml")
	writeSettingsTestFile(t, configPath, "pages:\n  - name: Home\n    columns:\n      - size: full\n        widgets:\n          - type: to-do\n            id: chores\n            storage: server\n")
	cfg, err := loadTestConfig(t, configPath)
	if err != nil {
		t.Fatal(err)
	}
	app, err := newApplication(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(data, "cache"); app.Config.Server.CacheDir != want {
		t.Errorf("cache-dir = %q, want %q", app.Config.Server.CacheDir, want)
	}
	if _, err := os.Stat(filepath.Join(data, "cache")); err != nil {
		t.Errorf("cache dir not created: %v", err)
	}
	if want := filepath.Join(data, "nuglance.db"); app.todoStorage == nil || app.todoStorage.path != want {
		t.Errorf("to-do database = %+v, want %q", app.todoStorage, want)
	}
}
