package dynglance

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The app copies these files on first start (ha-addon/dynglance/run.sh).
const starterDir = "../../ha-addon/dynglance/starter"

// The starter must load as the app loads it: dynglance.yml with no pages, and its page in
// ui/pages.yml, where Settings can edit it.
func TestStarterConfigLoads(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"dynglance.yml", "ui/pages.yml"} {
		contents, err := os.ReadFile(filepath.Join(starterDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), contents, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	main, err := os.ReadFile(filepath.Join(dir, "dynglance.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(main), "\npages:") {
		t.Error("dynglance.yml should hold only server settings; the page belongs in ui/pages.yml")
	}

	contents, _, err := parseYAMLIncludes(filepath.Join(dir, "dynglance.yml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := newConfigFromYAML(contents)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.CacheDir != "/data/cache" || cfg.Server.DBPath != "/data/dynglance.db" {
		t.Errorf("cache-dir %q, db-path %q: both belong in /data so they survive updates", cfg.Server.CacheDir, cfg.Server.DBPath)
	}
	if len(cfg.Pages) != 1 || !cfg.Pages[0].ManagedBySettings {
		t.Fatalf("want one page managed by Settings, got %d", len(cfg.Pages))
	}

	var types []string
	for _, column := range cfg.Pages[0].Columns {
		for _, w := range column.Widgets {
			types = append(types, w.GetType())
		}
	}
	if got := strings.Join(types, " "); got != "clock weather search bookmarks" {
		t.Errorf("widgets: %s", got)
	}

	// Keep the test off the network and out of /data: no image cache, no database.
	cfg.Server.CacheDir, cfg.Server.DBPath = "", ""
	app, err := newApplication(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/home", nil)
	r.SetPathValue("page", "home")
	w := httptest.NewRecorder()
	app.handlePageRequest(w, r)
	if w.Code != 200 {
		t.Fatalf("page: %d", w.Code)
	}
}
