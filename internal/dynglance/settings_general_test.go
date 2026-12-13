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

const localeHandWrittenConfig = `server:
  host: 127.0.0.1
  port: 8080
locale:
  units: imperial
pages:
  - name: Home
    columns:
      - size: full
        widgets: []
`

const localeUIPages = `locale:
  language: de
  units: metric
  hour-format: 24h
pages:
  - name: Apps
    columns:
      - size: full
        widgets: []
`

func newLocaleTestApp(t *testing.T) (*application, string) {
	t.Helper()
	dir := t.TempDir()
	configPath := filepath.Join(dir, "dynglance.yml")
	writeSettingsTestFile(t, configPath, localeHandWrittenConfig)
	writeSettingsTestFile(t, filepath.Join(dir, "ui", "pages.yml"), localeUIPages)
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

func TestUILocaleMergesUnderHandWritten(t *testing.T) {
	app, _ := newLocaleTestApp(t)
	locale := app.Config.Locale
	if locale.Language != "de" || locale.HourFormat != "24h" {
		t.Errorf("ui locale not applied: %+v", locale)
	}
	if locale.Units != "imperial" {
		t.Errorf("units = %q, want the hand-written imperial", locale.Units)
	}
}

func TestUILocaleIsValidated(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "dynglance.yml")
	writeSettingsTestFile(t, configPath, themeHandWrittenConfig)
	writeSettingsTestFile(t, filepath.Join(dir, "ui", "pages.yml"), "locale:\n  hour-format: 25h\n")
	if _, err := loadTestConfig(t, configPath); err == nil || !strings.Contains(err.Error(), "hour-format") {
		t.Errorf("error = %v", err)
	}
}

func TestBuilderEditsLocale(t *testing.T) {
	app, dir := newLocaleTestApp(t)

	w := httptest.NewRecorder()
	app.handleSettingsBuilderGet(w, httptest.NewRequest("GET", "/", nil), &settingsEditor{Name: "alice"})
	var loaded builderResponse
	if err := json.Unmarshal(w.Body.Bytes(), &loaded); err != nil || loaded.Problem != "" {
		t.Fatalf("%v %q %s", err, loaded.Problem, w.Body.String())
	}
	if builderFieldValue(loaded.Locale, "language") != "de" || builderFieldValue(loaded.Locale, "hour-format") != "24h" {
		t.Errorf("locale = %+v", loaded.Locale)
	}
	if !slices.Equal(loaded.MainLocale, []string{"units"}) {
		t.Errorf("hand-written locale keys = %v", loaded.MainLocale)
	}
	schema := map[string]formField{}
	for _, f := range loaded.Schemas.Locale {
		schema[f.Key] = f
	}
	if schema["language"].Kind != "text" {
		t.Errorf("language field = %+v", schema["language"])
	}
	if f := schema["hour-format"]; f.Kind != "select" || !slices.Equal(f.Options, []string{"12h", "24h"}) {
		t.Errorf("hour-format field = %+v", f)
	}
	if f := schema["units"]; f.Kind != "select" || !slices.Equal(f.Options, []string{"metric", "imperial"}) {
		t.Errorf("units field = %+v", f)
	}

	locale := []builderField{
		{K: "language", V: builderValue{S: ptr("en-GB"), T: "str"}},
		{K: "hour-format", V: builderValue{S: ptr("12h"), T: "str"}},
	}
	save := callSettings(t, app.handleSettingsBuilderSave, "POST", "/", builderSaveRequest{Pages: loaded.Pages, Theme: loaded.Theme, Branding: loaded.Branding, Locale: locale, BaseVersion: loaded.Version}, "")
	if save.status != http.StatusOK || !save.resp.OK {
		t.Fatalf("save: %d %+v", save.status, save.resp)
	}
	written, _ := os.ReadFile(filepath.Join(dir, "ui", "pages.yml"))
	for _, want := range []string{"locale:\n  language: en-GB\n  hour-format: 12h\n", "pages:\n  - name: Apps"} {
		if !bytes.Contains(written, []byte(want)) {
			t.Errorf("written lacks %q:\n%s", want, written)
		}
	}
	if bytes.Contains(written, []byte("units")) {
		t.Errorf("a removed locale option was kept:\n%s", written)
	}
}

type haLocaleResult struct {
	Language string `json:"language"`
	Units    string `json:"units"`
	Error    string `json:"error"`
}

func callHALocale(t *testing.T, app *application) (int, haLocaleResult) {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/", strings.NewReader("{}"))
	r.Header.Set("Content-Type", "application/json")
	app.handleSettingsHomeAssistantLocale(w, r, &settingsEditor{Name: "alice"})
	var out haLocaleResult
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%v: %s", err, w.Body.String())
	}
	return w.Code, out
}

func TestSettingsHomeAssistantLocale(t *testing.T) {
	app, _ := newLocaleTestApp(t)
	body := `{"language":"en-GB","unit_system":{"length":"km","temperature":"°C"}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/config" || r.Header.Get("Authorization") != "Bearer test-token" {
			http.Error(w, "401: Unauthorized", http.StatusUnauthorized)
			return
		}
		w.Write([]byte(body))
	}))
	defer server.Close()
	useTestServerForDefaultHTTPClient(t, server)

	t.Setenv("HA_TOKEN", "")
	if status, out := callHALocale(t, app); status != http.StatusBadRequest || !strings.Contains(out.Error, "home_assistant_token") {
		t.Errorf("without a token: %d %+v", status, out)
	}

	t.Setenv("HA_TOKEN", "wrong-token")
	if status, out := callHALocale(t, app); status != http.StatusBadGateway || !strings.Contains(out.Error, "401") || strings.Contains(out.Error, "wrong-token") {
		t.Errorf("with a refused token: %d %+v", status, out)
	}

	t.Setenv("HA_TOKEN", "test-token")
	if status, out := callHALocale(t, app); status != http.StatusOK || out.Language != "en-GB" || out.Units != "metric" {
		t.Errorf("metric: %d %+v", status, out)
	}

	body = `{"language":"en","unit_system":{"length":"mi","temperature":"°F"}}`
	if _, out := callHALocale(t, app); out.Language != "en" || out.Units != "imperial" {
		t.Errorf("imperial: %+v", out)
	}

	body = `{"language":"not a tag!","unit_system":{}}`
	if _, out := callHALocale(t, app); out.Language != "" || out.Units != "" || out.Error != "" {
		t.Errorf("unusable values should be left out: %+v", out)
	}
}
