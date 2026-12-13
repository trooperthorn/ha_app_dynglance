package dynglance

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const handWrittenConfig = `server:
  host: 127.0.0.1
  port: %d
pages:
  - name: Home
    columns:
      - size: full
        widgets: []
`

const uiPagesConfig = `pages:
  - name: Apps
    columns:
      - size: full
        widgets:
          - type: html
            source: "${env:DG_SETTINGS_TEST_VALUE}"
`

func writeSettingsTestFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func loadTestConfig(t *testing.T, configPath string) (*config, error) {
	t.Helper()
	contents, _, err := parseYAMLIncludes(configPath)
	if err != nil {
		return nil, err
	}
	return newConfigFromYAML(contents)
}

func TestUIPagesAreMergedAfterHandWrittenPages(t *testing.T) {
	t.Setenv("DG_SETTINGS_TEST_VALUE", "resolved")
	dir := t.TempDir()
	configPath := filepath.Join(dir, "dynglance.yml")
	writeSettingsTestFile(t, configPath, fmt.Sprintf(handWrittenConfig, 8080))
	writeSettingsTestFile(t, filepath.Join(dir, "ui", "pages.yml"), uiPagesConfig)

	cfg, err := loadTestConfig(t, configPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Pages) != 2 || cfg.Pages[0].Title != "Home" || cfg.Pages[1].Title != "Apps" {
		t.Fatalf("pages = %v, want Home then Apps", pageTitles(cfg))
	}
	if cfg.Pages[0].ManagedBySettings || !cfg.Pages[1].ManagedBySettings {
		t.Errorf("ManagedBySettings = %v, %v; want false, true", cfg.Pages[0].ManagedBySettings, cfg.Pages[1].ManagedBySettings)
	}
	html, ok := cfg.Pages[1].Columns[0].Widgets[0].(*htmlWidget)
	if !ok || string(html.Source) != "resolved" {
		t.Errorf("variable in ui/pages.yml was not resolved: %#v", cfg.Pages[1].Columns[0].Widgets[0])
	}
}

func pageTitles(cfg *config) []string {
	var titles []string
	for i := range cfg.Pages {
		titles = append(titles, cfg.Pages[i].Title)
	}
	return titles
}

func TestUIPagesWithoutHandWrittenPages(t *testing.T) {
	t.Setenv("DG_SETTINGS_TEST_VALUE", "x")
	dir := t.TempDir()
	configPath := filepath.Join(dir, "dynglance.yml")
	writeSettingsTestFile(t, configPath, "server:\n  port: 8080\n")
	writeSettingsTestFile(t, filepath.Join(dir, "ui", "pages.yml"), uiPagesConfig)

	cfg, err := loadTestConfig(t, configPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Pages) != 1 || !cfg.Pages[0].ManagedBySettings {
		t.Fatalf("pages = %v, want only Apps from ui/pages.yml", pageTitles(cfg))
	}
}

func TestUIPagesErrorsNameTheFileAndLine(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "dynglance.yml")
	uiPath := filepath.Join(dir, "ui", "pages.yml")
	writeSettingsTestFile(t, configPath, fmt.Sprintf(handWrittenConfig, 8080))

	cases := map[string]struct{ ui, want string }{
		"other key":  {"server:\n  port: 9000\n", uiPath + " line 1:"},
		"not a list": {"pages: nope\n", uiPath + " line 1:"},
		// yaml.v3 reports line 2 for this text on its own; the merged text must say the same.
		"bad yaml":        {"pages:\n  - name: A\n    slug: [unclosed\n", uiPath + " line 2:"},
		"missing env var": {"pages:\n  - name: A\n    slug: \"${env:DG_NOT_SET_ANYWHERE}\"\n", uiPath + " line 3:"},
	}
	for name, c := range cases {
		writeSettingsTestFile(t, uiPath, c.ui)
		_, err := loadTestConfig(t, configPath)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want it to contain %q", name, err, c.want)
		}
	}

	writeSettingsTestFile(t, uiPath, "")
	if cfg, err := loadTestConfig(t, configPath); err != nil || len(cfg.Pages) != 1 {
		t.Errorf("empty ui/pages.yml: %v, pages %v", err, cfg)
	}
}

func newSettingsTestApp(t *testing.T) (*application, string) {
	t.Helper()
	dir := t.TempDir()
	configPath := filepath.Join(dir, "dynglance.yml")
	writeSettingsTestFile(t, configPath, fmt.Sprintf(handWrittenConfig, 8080))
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

type settingsCall struct {
	status int
	resp   settingsJSONResponse
}

func callSettings(t *testing.T, handler func(http.ResponseWriter, *http.Request, *settingsEditor), method, target string, body any, pathID string) settingsCall {
	t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, _ := json.Marshal(body)
		reader = bytes.NewReader(encoded)
	}
	r := httptest.NewRequest(method, target, reader)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if pathID != "" {
		r.SetPathValue("id", pathID)
	}
	w := httptest.NewRecorder()
	handler(w, r, &settingsEditor{ID: "u1", Name: "Alice"})
	var resp settingsJSONResponse
	json.Unmarshal(w.Body.Bytes(), &resp)
	return settingsCall{status: w.Code, resp: resp}
}

func TestSaveUIPages(t *testing.T) {
	t.Setenv("DG_SETTINGS_TEST_VALUE", "the-resolved-secret")
	app, dir := newSettingsTestApp(t)
	reloads := 0
	app.reloadConfig = func() bool { reloads++; return true }
	uiPath := filepath.Join(dir, "ui", "pages.yml")
	historyDir := filepath.Join(dir, "ui", ".history")

	// Invalid content is refused and nothing is written.
	bad := callSettings(t, app.handleSettingsUIPagesSave, "POST", "/", uiPagesSaveRequest{Content: "pages:\n  - name: A\n    columns:\n      - size: full\n        widgets:\n          - type: no-such-widget\n", BaseVersion: "none"}, "")
	if bad.status != http.StatusUnprocessableEntity || !strings.Contains(bad.resp.Error, "no-such-widget") {
		t.Fatalf("invalid save: %d %+v", bad.status, bad.resp)
	}
	if _, err := os.Stat(uiPath); !os.IsNotExist(err) {
		t.Fatal("invalid save wrote ui/pages.yml")
	}

	// A stale base version is refused.
	if got := callSettings(t, app.handleSettingsUIPagesSave, "POST", "/", uiPagesSaveRequest{Content: uiPagesConfig, BaseVersion: "abc"}, ""); got.status != http.StatusConflict {
		t.Fatalf("stale save: %d %+v", got.status, got.resp)
	}

	first := callSettings(t, app.handleSettingsUIPagesSave, "POST", "/", uiPagesSaveRequest{Content: uiPagesConfig, BaseVersion: "none"}, "")
	if first.status != http.StatusOK || !first.resp.OK || reloads != 1 {
		t.Fatalf("first save: %d %+v, reloads %d", first.status, first.resp, reloads)
	}

	// References are stored as written, never resolved, in the file and its history.
	onDisk, _ := os.ReadFile(uiPath)
	if string(onDisk) != uiPagesConfig {
		t.Errorf("ui/pages.yml = %q, want the submitted text byte for byte", onDisk)
	}
	entries, _ := listHistoryEntries(historyDir)
	if len(entries) != 1 || entries[0].SavedBy != "alice" {
		t.Fatalf("history after first save = %+v", entries)
	}
	files, _ := os.ReadDir(historyDir)
	for _, f := range files {
		contents, _ := os.ReadFile(filepath.Join(historyDir, f.Name()))
		if bytes.Contains(contents, []byte("the-resolved-secret")) {
			t.Errorf("history file %s holds a resolved value", f.Name())
		}
	}

	// Saving against the old version after a change is refused.
	if got := callSettings(t, app.handleSettingsUIPagesSave, "POST", "/", uiPagesSaveRequest{Content: uiPagesConfig + "\n", BaseVersion: "none"}, ""); got.status != http.StatusConflict {
		t.Errorf("save on a stale version after a change: %d", got.status)
	}

	second := strings.Replace(uiPagesConfig, "Apps", "Tools", 1)
	if got := callSettings(t, app.handleSettingsUIPagesSave, "POST", "/", uiPagesSaveRequest{Content: second, BaseVersion: first.resp.Version}, ""); got.status != http.StatusOK {
		t.Fatalf("second save: %d %+v", got.status, got.resp)
	}

	entries, _ = listHistoryEntries(historyDir)
	if len(entries) != 2 {
		t.Fatalf("history after second save = %+v", entries)
	}
	oldest := entries[len(entries)-1].ID

	current, _ := os.ReadFile(uiPath)
	restore := callSettings(t, app.handleSettingsHistoryRestore, "POST", "/", settingsRestoreRequest{BaseVersion: contentVersion(current, true)}, oldest)
	if restore.status != http.StatusOK {
		t.Fatalf("restore: %d %+v", restore.status, restore.resp)
	}
	if onDisk, _ := os.ReadFile(uiPath); string(onDisk) != uiPagesConfig {
		t.Errorf("after restore ui/pages.yml = %q", onDisk)
	}

	if got := callSettings(t, app.handleSettingsHistoryRestore, "POST", "/", settingsRestoreRequest{}, "../dynglance"); got.status != http.StatusNotFound {
		t.Errorf("restore with a path in the id: %d", got.status)
	}
}

func TestFirstSaveKeepsAnExistingFile(t *testing.T) {
	app, dir := newSettingsTestApp(t)
	uiPath := filepath.Join(dir, "ui", "pages.yml")
	before := "pages: []\n"
	writeSettingsTestFile(t, uiPath, before)

	got := callSettings(t, app.handleSettingsUIPagesSave, "POST", "/", uiPagesSaveRequest{Content: "pages:\n", BaseVersion: contentVersion([]byte(before), true)}, "")
	if got.status != http.StatusOK || !strings.Contains(got.resp.Message, "Restart the app") {
		t.Fatalf("save without a watcher: %d %+v", got.status, got.resp)
	}
	entries, _ := listHistoryEntries(filepath.Join(dir, "ui", ".history"))
	if len(entries) != 2 || entries[1].SavedBy != "before-settings" {
		t.Fatalf("history = %+v, want the new save and the file from before", entries)
	}
	contents, _ := os.ReadFile(filepath.Join(dir, "ui", ".history", entries[1].ID+".yml"))
	if string(contents) != before {
		t.Errorf("before-settings entry = %q", contents)
	}
}

func TestHistoryIsPruned(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	for i := range settingsHistoryToKeep + 5 {
		if err := writeHistoryEntry(dir, start.Add(time.Duration(i)*time.Second), "alice", []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	pruneHistory(dir, settingsHistoryToKeep)
	entries, _ := listHistoryEntries(dir)
	if len(entries) != settingsHistoryToKeep {
		t.Fatalf("kept %d entries, want %d", len(entries), settingsHistoryToKeep)
	}
	if want := start.Add(time.Duration(settingsHistoryToKeep+4) * time.Second).Format(settingsHistoryLayout); !strings.HasPrefix(entries[0].ID, want) {
		t.Errorf("newest entry %s, want it to start with %s", entries[0].ID, want)
	}
}

func TestHistoryEntriesInTheSameMillisecondAreKept(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	for _, contents := range []string{"first", "second", "third"} {
		if err := writeHistoryEntry(dir, at, "alice", []byte(contents)); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := listHistoryEntries(dir)
	if len(entries) != 3 {
		t.Fatalf("entries = %+v, want 3", entries)
	}
	newest, _ := os.ReadFile(filepath.Join(dir, entries[0].ID+".yml"))
	if string(newest) != "third" {
		t.Errorf("newest entry holds %q, want third", newest)
	}
}

func TestLineDiff(t *testing.T) {
	got := lineDiff("a\nb\nc", "a\nc\nd")
	want := "  a\n- b\n  c\n+ d\n"
	if got != want {
		t.Errorf("lineDiff = %q, want %q", got, want)
	}
}

func TestSettingsSaveAppliesThroughIngress(t *testing.T) {
	useTestIngressProxy(t)
	directPort, ingressPort := freePort(t), freePort(t)
	t.Setenv(ingressPortEnv, fmt.Sprint(ingressPort))
	t.Setenv(settingsEditorsEnv, "alice")
	t.Setenv("DG_SETTINGS_TEST_VALUE", "x")

	configPath := filepath.Join(t.TempDir(), "dynglance.yml")
	writeSettingsTestFile(t, configPath, fmt.Sprintf(handWrittenConfig, directPort))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveApp(ctx, configPath) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	waitFor(t, "the dashboard", func() bool {
		return getWithUser(t, ingressPort, "/", "alice").status == http.StatusOK
	})

	post := func(user, origin string, body any) (int, settingsJSONResponse) {
		encoded, _ := json.Marshal(body)
		req, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/api/settings/ui-pages", ingressPort), bytes.NewReader(encoded))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(remoteUserIDHeader, "id-"+user)
		req.Header.Set(remoteUserNameHeader, user)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out settingsJSONResponse
		json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	save := uiPagesSaveRequest{Content: uiPagesConfig, BaseVersion: uiPagesMissingVersion}
	if status, _ := post("bob", "", save); status != http.StatusNotFound {
		t.Errorf("save by a non-editor: status %d, want 404", status)
	}
	if status, _ := post("alice", "https://evil.example", save); status != http.StatusForbidden {
		t.Errorf("cross-site save: status %d, want 403", status)
	}
	if got := getWithUser(t, directPort, "/api/settings/ui-pages", "alice"); got.status != http.StatusNotFound {
		t.Errorf("direct port has the Settings API: status %d", got.status)
	}

	status, resp := post("alice", "", save)
	if status != http.StatusOK || !resp.OK {
		t.Fatalf("save: %d %+v", status, resp)
	}
	waitFor(t, "the saved page", func() bool {
		return getWithUser(t, ingressPort, "/apps", "alice").status == http.StatusOK
	})
}
