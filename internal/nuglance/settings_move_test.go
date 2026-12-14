package nuglance

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const moveTestConfig = `# my dashboard
server:
  port: 8080

pages:
  # the first page
  - name: Home
    columns:
      - size: full
        widgets:
          - type: clock

  - name: News
    columns:
      - size: full
        widgets:
          $include: uploads/news.yml
#   a comment inside the last page
`

const moveTestFragment = `- type: rss
  title: Feeds
  feeds:
    - url: https://example.com/feed.xml
      title: "${secret:feed_title}"
`

func newMoveTestApp(t *testing.T, config string) (*application, string) {
	t.Helper()
	dir := t.TempDir()
	writeSettingsTestFile(t, filepath.Join(dir, "uploads", "news.yml"), moveTestFragment)
	writeSettingsTestFile(t, filepath.Join(useTestSecretsDir(t), "feed_title"), "Feed")
	configPath := filepath.Join(dir, "nuglance.yml")
	writeSettingsTestFile(t, configPath, config)
	cfg, err := loadTestConfig(t, configPath)
	if err != nil {
		t.Fatal(err)
	}
	app, err := newApplication(cfg)
	if err != nil {
		t.Fatal(err)
	}
	app.ConfigPath = configPath
	app.configStatus = &configLoadStatus{}
	return app, dir
}

func loadBuilder(t *testing.T, app *application) builderResponse {
	t.Helper()
	w := httptest.NewRecorder()
	app.handleSettingsBuilderGet(w, httptest.NewRequest("GET", "/", nil), &settingsEditor{Name: "alice"})
	var loaded builderResponse
	if err := json.Unmarshal(w.Body.Bytes(), &loaded); err != nil {
		t.Fatal(err)
	}
	return loaded
}

func TestMovePageToSettings(t *testing.T) {
	app, dir := newMoveTestApp(t, moveTestConfig)
	reloads := 0
	app.reloadConfig = func() bool { reloads++; return true }

	loaded := loadBuilder(t, app)
	if len(loaded.MovablePages) != 2 || loaded.MovablePages[1].Name != "News" || loaded.MovablePages[1].Index != 1 {
		t.Fatalf("movable = %+v", loaded.MovablePages)
	}

	call := callSettings(t, app.handleSettingsBuilderMove, "POST", "/", builderMoveRequest{Index: 1, Name: "News", BaseVersion: loaded.Version}, "")
	if call.status != http.StatusOK || !call.resp.OK {
		t.Fatalf("%d %+v", call.status, call.resp)
	}

	main := readTestFile(t, filepath.Join(dir, "nuglance.yml"))
	want := "# my dashboard\nserver:\n  port: 8080\n\npages:\n  # the first page\n  - name: Home\n    columns:\n      - size: full\n        widgets:\n          - type: clock\n\n"
	if main != want {
		t.Errorf("nuglance.yml =\n%s\nwant\n%s", main, want)
	}
	backups, _ := filepath.Glob(filepath.Join(dir, "nuglance.yml.bak-*"))
	if len(backups) != 1 || readTestFile(t, backups[0]) != moveTestConfig {
		t.Errorf("backups = %v", backups)
	}
	if readTestFile(t, filepath.Join(dir, "uploads", "news.yml")) != moveTestFragment {
		t.Error("the included fragment changed")
	}

	ui := readTestFile(t, filepath.Join(dir, "ui", "pages.yml"))
	if !strings.Contains(ui, "name: News") || !strings.Contains(ui, "type: rss") || !strings.Contains(ui, "${secret:feed_title}") {
		t.Errorf("ui/pages.yml =\n%s", ui)
	}
	if reloads != 1 {
		t.Errorf("reloads = %d", reloads)
	}

	// The whole config still loads, with News now from ui/pages.yml.
	cfg, err := loadTestConfig(t, filepath.Join(dir, "nuglance.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Pages) != 2 || cfg.Pages[1].Title != "News" || !cfg.Pages[1].ManagedBySettings {
		t.Errorf("pages = %+v", cfg.Pages)
	}
	if after := loadBuilder(t, app); len(after.MovablePages) != 1 {
		t.Errorf("movable after = %+v", after.MovablePages)
	}
}

func TestMovePageRefusals(t *testing.T) {
	t.Run("stale version", func(t *testing.T) {
		app, dir := newMoveTestApp(t, moveTestConfig)
		call := callSettings(t, app.handleSettingsBuilderMove, "POST", "/", builderMoveRequest{Index: 1, Name: "News", BaseVersion: "old"}, "")
		if call.status != http.StatusConflict {
			t.Errorf("%d %+v", call.status, call.resp)
		}
		if readTestFile(t, filepath.Join(dir, "nuglance.yml")) != moveTestConfig {
			t.Error("nuglance.yml changed")
		}
	})

	t.Run("renamed since loading", func(t *testing.T) {
		app, dir := newMoveTestApp(t, moveTestConfig)
		loaded := loadBuilder(t, app)
		call := callSettings(t, app.handleSettingsBuilderMove, "POST", "/", builderMoveRequest{Index: 1, Name: "Old name", BaseVersion: loaded.Version}, "")
		if call.status != http.StatusConflict {
			t.Errorf("%d %+v", call.status, call.resp)
		}
		if readTestFile(t, filepath.Join(dir, "nuglance.yml")) != moveTestConfig {
			t.Error("nuglance.yml changed")
		}
	})

	t.Run("after a page-level include", func(t *testing.T) {
		config := strings.Replace(moveTestConfig, "  # the first page\n", "  - $include: uploads/more.yml\n", 1)
		app, dir := newMoveTestApp(t, moveTestConfig)
		writeSettingsTestFile(t, filepath.Join(dir, "uploads", "more.yml"), "- name: More\n  columns:\n    - size: full\n      widgets: []\n")
		writeSettingsTestFile(t, filepath.Join(dir, "nuglance.yml"), config)
		loaded := loadBuilder(t, app)
		if len(loaded.MovablePages) != 0 {
			t.Errorf("movable = %+v", loaded.MovablePages)
		}
		call := callSettings(t, app.handleSettingsBuilderMove, "POST", "/", builderMoveRequest{Index: 2, Name: "News", BaseVersion: loaded.Version}, "")
		if call.status == http.StatusOK {
			t.Errorf("%d %+v", call.status, call.resp)
		}
		if readTestFile(t, filepath.Join(dir, "nuglance.yml")) != config {
			t.Error("nuglance.yml changed")
		}
		if _, err := os.Stat(filepath.Join(dir, "ui", "pages.yml")); err == nil {
			t.Error("ui/pages.yml was written")
		}
	})
}

// Moving a page that isn't last leaves the next page, and the comment above it, alone.
func TestMoveFirstPage(t *testing.T) {
	config := strings.Replace(moveTestConfig, "\n  - name: News\n", "\n  # news below\n  - name: News\n", 1)
	app, dir := newMoveTestApp(t, config)
	loaded := loadBuilder(t, app)
	call := callSettings(t, app.handleSettingsBuilderMove, "POST", "/", builderMoveRequest{Index: 0, Name: "Home", BaseVersion: loaded.Version}, "")
	if call.status != http.StatusOK {
		t.Fatalf("%d %+v", call.status, call.resp)
	}
	want := "# my dashboard\nserver:\n  port: 8080\n\npages:\n  # the first page\n  # news below\n  - name: News\n    columns:\n      - size: full\n        widgets:\n          $include: uploads/news.yml\n#   a comment inside the last page\n"
	if got := readTestFile(t, filepath.Join(dir, "nuglance.yml")); got != want {
		t.Errorf("nuglance.yml =\n%s\nwant\n%s", got, want)
	}
}

// Moving the last page left in nuglance.yml leaves an empty pages: there.
func TestMoveOnlyPage(t *testing.T) {
	config := "server:\n  port: 8080\npages:\n  - name: Home\n    columns:\n      - size: full\n        widgets:\n          - type: clock\n"
	app, dir := newMoveTestApp(t, config)
	loaded := loadBuilder(t, app)
	call := callSettings(t, app.handleSettingsBuilderMove, "POST", "/", builderMoveRequest{Index: 0, Name: "Home", BaseVersion: loaded.Version}, "")
	if call.status != http.StatusOK {
		t.Fatalf("%d %+v", call.status, call.resp)
	}
	cfg, err := loadTestConfig(t, filepath.Join(dir, "nuglance.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Pages) != 1 || !cfg.Pages[0].ManagedBySettings {
		t.Errorf("pages = %+v", cfg.Pages)
	}
}
