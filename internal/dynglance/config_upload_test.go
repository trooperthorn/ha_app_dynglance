package dynglance

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const uploadTestPage = `- name: Home
  columns:
    - size: full
      widgets: []
`

// newUploadTestApp lays out dynglance.yml with its pages in uploads/pages.yml, as an install that migrated via include mode would.
func newUploadTestApp(t *testing.T) (*application, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "uploads"), 0o750); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "dynglance.yml"), "pages:\n  - $include: uploads/pages.yml\n")
	writeTestFile(t, filepath.Join(dir, "uploads", "pages.yml"), uploadTestPage)
	return &application{ConfigPath: filepath.Join(dir, "dynglance.yml")}, dir
}

func writeTestFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func runConfigUpload(t *testing.T, a *application, req configUploadRequest) (int, configUploadResponse) {
	t.Helper()
	rec := httptest.NewRecorder()
	switch req.Mode {
	case "include":
		a.handleConfigUploadInclude(rec, req)
	case "replace":
		a.handleConfigUploadReplace(rec, req)
	}
	var resp configUploadResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response %q: %v", rec.Body.String(), err)
	}
	return rec.Code, resp
}

func TestConfigUploadIncludeRunsStartupChecks(t *testing.T) {
	a, dir := newUploadTestApp(t)
	fragment := filepath.Join(dir, "uploads", "pages.yml")

	// Valid YAML, but the page has no columns, so the app would refuse to start with it.
	code, resp := runConfigUpload(t, a, configUploadRequest{Mode: "include", Filename: "pages.yml", Content: "- name: Home\n"})
	if code != http.StatusBadRequest || !strings.Contains(resp.Error, "has no columns") {
		t.Fatalf("got %d %+v, want 400 naming the startup check", code, resp)
	}
	if got := readTestFile(t, fragment); got != uploadTestPage {
		t.Fatalf("fragment was overwritten by a config that fails startup checks:\n%s", got)
	}
}

func TestConfigUploadIncludeAcceptsFragmentNotYetIncluded(t *testing.T) {
	a, dir := newUploadTestApp(t)

	code, resp := runConfigUpload(t, a, configUploadRequest{Mode: "include", Filename: "widgets.yml", Content: "- type: clock\n"})
	if code != http.StatusOK || resp.IncludeLine != "$include: uploads/widgets.yml" {
		t.Fatalf("got %d %+v", code, resp)
	}
	if got := readTestFile(t, filepath.Join(dir, "uploads", "widgets.yml")); got != "- type: clock\n" {
		t.Fatalf("fragment = %q", got)
	}
}

func TestConfigUploadIncludeKeepsBackupAndLeavesNoTempFile(t *testing.T) {
	a, dir := newUploadTestApp(t)
	fragment := filepath.Join(dir, "uploads", "pages.yml")
	updated := strings.Replace(uploadTestPage, "Home", "Start", 1)

	code, resp := runConfigUpload(t, a, configUploadRequest{Mode: "include", Filename: "pages.yml", Content: updated})
	if code != http.StatusOK {
		t.Fatalf("got %d %+v", code, resp)
	}
	if got := readTestFile(t, fragment); got != updated {
		t.Fatalf("fragment = %q", got)
	}

	backups, _ := filepath.Glob(fragment + ".bak-*")
	if len(backups) != 1 {
		t.Fatalf("backups = %v, want one", backups)
	}
	if got := readTestFile(t, backups[0]); got != uploadTestPage {
		t.Fatalf("backup = %q, want the previous fragment", got)
	}

	entries, _ := os.ReadDir(filepath.Join(dir, "uploads"))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".upload-tmp") {
			t.Fatalf("temporary file left behind: %s", e.Name())
		}
	}
}

func TestConfigUploadReplaceAcceptsReservedPageSlug(t *testing.T) {
	a, _ := newUploadTestApp(t)
	content := strings.Replace("pages:\n"+indentTestLines(uploadTestPage), "name: Home", "name: Settings", 1)

	code, resp := runConfigUpload(t, a, configUploadRequest{Mode: "replace", Content: content})
	if code != http.StatusOK {
		t.Fatalf("got %d %+v, want 200: a reserved slug only warns", code, resp)
	}
	if got := readTestFile(t, a.ConfigPath); got != content {
		t.Fatalf("config = %q", got)
	}
}

func TestConfigUploadReplaceKeepsBackup(t *testing.T) {
	a, dir := newUploadTestApp(t)
	before := readTestFile(t, a.ConfigPath)
	replacement := "pages:\n" + indentTestLines(uploadTestPage)

	code, resp := runConfigUpload(t, a, configUploadRequest{Mode: "replace", Content: replacement})
	if code != http.StatusOK {
		t.Fatalf("got %d %+v", code, resp)
	}
	if got := readTestFile(t, a.ConfigPath); got != replacement {
		t.Fatalf("config = %q", got)
	}
	backups, _ := filepath.Glob(filepath.Join(dir, "dynglance.yml.bak-*"))
	if len(backups) != 1 || readTestFile(t, backups[0]) != before {
		t.Fatalf("backups = %v, want one holding the previous config", backups)
	}
}

func indentTestLines(s string) string {
	return "  " + strings.ReplaceAll(strings.TrimSuffix(s, "\n"), "\n", "\n  ") + "\n"
}

func TestReservedPageSlugsWarnButLoad(t *testing.T) {
	var logs strings.Builder
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(prev)

	for _, slug := range []string{"login", "logout", "callback"} {
		_, err := newConfigFromYAML([]byte("pages:\n  - name: " + slug + "\n    columns:\n      - size: full\n        widgets: []\n"))
		if err == nil || !strings.Contains(err.Error(), `"`+slug+`" is reserved`) {
			t.Errorf("slug %q: err = %v, want the reserved-slug error main already gave", slug, err)
		}
	}

	for _, slug := range []string{"config-upload", "settings", "api", "static", "assets", ".cache", "manifest.json"} {
		for _, page := range []string{"name: Home\n    slug: " + slug, "name: " + slug} {
			logs.Reset()
			_, err := newConfigFromYAML([]byte("pages:\n  - " + page + "\n    columns:\n      - size: full\n        widgets: []\n"))
			if err != nil {
				t.Errorf("page %q: err = %v, want the config to load", page, err)
			}
			if !strings.Contains(logs.String(), "slug="+slug) || !strings.Contains(logs.String(), "reserved") {
				t.Errorf("page %q: no reserved-slug warning in %q", page, logs.String())
			}
		}
	}

	if _, err := newConfigFromYAML([]byte("pages:\n  - name: Settings\n    slug: my-settings\n    columns:\n      - size: full\n        widgets: []\n")); err != nil {
		t.Errorf("a reserved title with its own slug should be allowed: %v", err)
	}
}

func TestBackupPruningKeepsFilesThatOnlyLookLikeBackups(t *testing.T) {
	dir := t.TempDir()
	fragment := filepath.Join(dir, "pages.yml")
	lookalike := fragment + ".bak-0-old.yml"
	writeTestFile(t, fragment, uploadTestPage)
	writeTestFile(t, lookalike, uploadTestPage)
	for i := 1; i <= configUploadBackupsToKeep; i++ {
		writeTestFile(t, fragment+".bak-176500000"+strconv.Itoa(i), uploadTestPage)
	}

	if err := backupConfigFile(fragment); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lookalike); err != nil {
		t.Fatalf("pruning removed a file that is not a backup: %v", err)
	}
	if _, err := os.Stat(fragment + ".bak-1765000001"); !os.IsNotExist(err) {
		t.Fatalf("oldest real backup was not pruned: %v", err)
	}
}
