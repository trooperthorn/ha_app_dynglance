package dynglance

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const themeHandWrittenConfig = `server:
  host: 127.0.0.1
  port: 8080
theme:
  primary-color: 10 20 30
  presets:
    paper:
      light: true
      background-color: 0 0 95
pages:
  - name: Home
    columns:
      - size: full
        widgets: []
`

const themeUIPages = `theme:
  primary-color: 200 50 50
  background-color: 240 13 20
  contrast-multiplier: 1.2
  auto:
    light: paper
    dark: default
branding:
  logo-text: Hi
pages:
  - name: Apps
    columns:
      - size: full
        widgets: []
`

func newThemeTestApp(t *testing.T) (*application, string) {
	t.Helper()
	dir := t.TempDir()
	configPath := filepath.Join(dir, "dynglance.yml")
	writeSettingsTestFile(t, configPath, themeHandWrittenConfig)
	writeSettingsTestFile(t, filepath.Join(dir, "ui", "pages.yml"), themeUIPages)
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

func TestUIThemeAndBrandingMergeUnderHandWritten(t *testing.T) {
	app, _ := newThemeTestApp(t)
	theme := app.Config.Theme
	if got := theme.PrimaryColor.String(); !strings.Contains(got, "10") {
		t.Errorf("primary-color = %s, want the hand-written 10 20 30", got)
	}
	if theme.BackgroundColor == nil || theme.ContrastMultiplier != 1.2 {
		t.Errorf("ui theme keys not applied: background %v, contrast %v", theme.BackgroundColor, theme.ContrastMultiplier)
	}
	if theme.Auto == nil || theme.Auto.LightKey != "paper" {
		t.Errorf("auto = %+v", theme.Auto)
	}
	if app.Config.Branding.LogoText != "Hi" {
		t.Errorf("logo-text = %q", app.Config.Branding.LogoText)
	}
	if len(app.Config.Pages) != 2 {
		t.Errorf("pages = %v", pageTitles(&app.Config))
	}
}

func TestUIPagesRefusesOtherSections(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "dynglance.yml")
	writeSettingsTestFile(t, configPath, themeHandWrittenConfig)
	writeSettingsTestFile(t, filepath.Join(dir, "ui", "pages.yml"), "server:\n  port: 9000\n")
	if _, err := loadTestConfig(t, configPath); err == nil || !strings.Contains(err.Error(), "pages:, theme:, branding: and locale:") {
		t.Errorf("error = %v", err)
	}
}

func builderFieldValue(fields []builderField, key string) string {
	for _, f := range fields {
		if f.K == key && f.V.S != nil {
			return *f.V.S
		}
	}
	return ""
}

func TestBuilderEditsThemeAndBranding(t *testing.T) {
	app, dir := newThemeTestApp(t)

	w := httptest.NewRecorder()
	app.handleSettingsBuilderGet(w, httptest.NewRequest("GET", "/", nil), &settingsEditor{Name: "alice"})
	var loaded builderResponse
	if err := json.Unmarshal(w.Body.Bytes(), &loaded); err != nil || loaded.Problem != "" {
		t.Fatalf("%v %q %s", err, loaded.Problem, w.Body.String())
	}
	if got := builderFieldValue(loaded.Theme, "auto-light"); got != "paper" {
		t.Errorf("auto-light = %q, fields %+v", got, loaded.Theme)
	}
	if builderFieldValue(loaded.Branding, "logo-text") != "Hi" {
		t.Errorf("branding = %+v", loaded.Branding)
	}
	if !slices.Equal(loaded.MainTheme, []string{"primary-color", "presets"}) {
		t.Errorf("hand-written theme keys = %v", loaded.MainTheme)
	}
	if !slices.Contains(loaded.ThemePresets, "paper") || !slices.Contains(loaded.ThemePresets, "default") {
		t.Errorf("presets = %v", loaded.ThemePresets)
	}
	keys := []string{}
	for _, f := range loaded.Schemas.Theme {
		keys = append(keys, f.Key+"="+f.Kind)
	}
	for _, want := range []string{"background-color=text", "light=bool", "auto-light=select", "auto-dark=select"} {
		if !slices.Contains(keys, want) {
			t.Errorf("theme form lacks %s: %v", want, keys)
		}
	}
	if slices.ContainsFunc(keys, func(k string) bool { return strings.HasPrefix(k, "auto=") }) {
		t.Errorf("theme form still has auto as one field: %v", keys)
	}

	theme := []builderField{
		{K: "primary-color", V: builderValue{S: ptr("200 50 50"), T: "str"}},
		{K: "auto-light", V: builderValue{S: ptr("paper"), T: "str"}},
		{K: "auto-dark", V: builderValue{S: ptr("default"), T: "str"}},
	}
	branding := []builderField{{K: "logo-text", V: builderValue{S: ptr("Home"), T: "str"}}}
	save := callSettings(t, app.handleSettingsBuilderSave, "POST", "/", builderSaveRequest{Pages: loaded.Pages, Theme: theme, Branding: branding, BaseVersion: loaded.Version}, "")
	if save.status != http.StatusOK || !save.resp.OK {
		t.Fatalf("save: %d %+v", save.status, save.resp)
	}
	written, _ := os.ReadFile(filepath.Join(dir, "ui", "pages.yml"))
	for _, want := range []string{"theme:\n  primary-color: 200 50 50\n  auto:\n    light: paper\n    dark: default\n", "branding:\n  logo-text: Home\n", "pages:\n  - name: Apps"} {
		if !bytes.Contains(written, []byte(want)) {
			t.Errorf("written lacks %q:\n%s", want, written)
		}
	}
	if bytes.Contains(written, []byte("background-color")) {
		t.Errorf("a removed theme option was kept:\n%s", written)
	}
}
