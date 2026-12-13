package dynglance

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func renderThemeTestPage(t *testing.T, app *application, cookie string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.SetPathValue("page", "")
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: "theme", Value: cookie})
	}
	rec := httptest.NewRecorder()
	app.handlePageRequest(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("page status = %d", rec.Code)
	}
	return rec.Body.String()
}

func TestColorSchemeMetaFollowsActivePreset(t *testing.T) {
	app := newIngressTestApp(t, "")
	if body := renderThemeTestPage(t, app, ""); !strings.Contains(body, `<meta name="color-scheme" content="dark">`) {
		t.Errorf("default dark theme: color-scheme meta is not dark")
	}
	if body := renderThemeTestPage(t, app, "default-light"); !strings.Contains(body, `<meta name="color-scheme" content="light">`) {
		t.Errorf("default-light preset: color-scheme meta is not light")
	}

	app = newIngressTestApp(t, `
theme:
  light: true
  background-color: 240 13 95
`)
	if body := renderThemeTestPage(t, app, ""); !strings.Contains(body, `<meta name="color-scheme" content="light">`) {
		t.Errorf("light base theme: color-scheme meta is not light")
	}
}

// With the picker disabled, a theme a visitor picked earlier must not be
// restored from localStorage over the theme the admin configured.
func TestThemeRestoreSkippedWhenPickerDisabled(t *testing.T) {
	app := newIngressTestApp(t, `
theme:
  disable-picker: true
`)
	if body := renderThemeTestPage(t, app, ""); strings.Contains(body, `localStorage.getItem("dynglance-theme")`) {
		t.Errorf("page restores a stored theme although the picker is disabled")
	}

	app = newIngressTestApp(t, "")
	if body := renderThemeTestPage(t, app, ""); !strings.Contains(body, `localStorage.getItem("dynglance-theme")`) {
		t.Errorf("page does not restore a stored theme with the picker enabled")
	}
}

func newAutoThemeTestApp(t *testing.T, theme string) (*application, error) {
	t.Helper()
	cfg, err := newConfigFromYAML([]byte(theme + `
pages:
  - name: Home
    columns:
      - size: full
        widgets: []
`))
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	return newApplication(cfg)
}

func TestThemeAutoConfig(t *testing.T) {
	app, err := newAutoThemeTestApp(t, `
theme:
  auto:
    light: default-light
    dark: default
`)
	if err != nil {
		t.Fatalf("application: %v", err)
	}
	auto := app.Config.Theme.Auto
	if auto.Light == nil || auto.Light.Key != "default-light" || !auto.Light.Light {
		t.Errorf("light preset = %+v, want default-light", auto.Light)
	}
	if auto.Dark != &app.Config.Theme.themeProperties {
		t.Errorf("dark preset is not the top-level theme")
	}

	// Presets must be built even without the picker, or auto mode has no CSS to switch to.
	app, err = newAutoThemeTestApp(t, `
theme:
  disable-picker: true
  presets:
    my-dark:
      background-color: 222 20 7
  auto:
    light: default-light
    dark: my-dark
`)
	if err != nil {
		t.Fatalf("application with disabled picker: %v", err)
	}
	if app.Config.Theme.Auto.Dark.CSS == "" || app.Config.Theme.Auto.Light.CSS == "" {
		t.Errorf("auto presets have no CSS with the picker disabled")
	}

	for name, theme := range map[string]string{
		"missing dark": `
theme:
  auto:
    light: default-light
`,
		"unknown preset": `
theme:
  auto:
    light: nope
    dark: default
`,
		"preset named auto": `
theme:
  presets:
    auto:
      light: true
  auto:
    light: default-light
    dark: default
`,
	} {
		if _, err := newAutoThemeTestApp(t, theme); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestThemeAutoRenderedPage(t *testing.T) {
	app, err := newAutoThemeTestApp(t, `
theme:
  auto:
    light: default-light
    dark: default
`)
	if err != nil {
		t.Fatalf("application: %v", err)
	}

	for _, cookie := range []string{"", "auto"} {
		body := renderThemeTestPage(t, app, cookie)
		for _, want := range []string{
			`<meta name="color-scheme" content="light dark">`,
			`theme: "auto",`,
			`window.matchMedia("(prefers-color-scheme: dark)")`,
			`key: "default-light"`,
			`key: "default"`,
			`scheme: "light"`,
			`data-key="auto" aria-label="auto theme"`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("cookie %q: page lacks %s", cookie, want)
			}
		}
		if strings.Contains(body, "</style>\\u003c") || strings.Contains(body, `css: :root`) {
			t.Errorf("cookie %q: preset CSS is not a quoted JS string", cookie)
		}
		// The auto swatch has no colour dots to give it width, so it needs one of its own.
		end := strings.Index(body, `data-key="auto"`)
		if end < 0 || !strings.Contains(body[strings.LastIndex(body[:end], "<button"):end], "min-width:") {
			t.Errorf("cookie %q: auto swatch has no min-width", cookie)
		}
	}

	// A manual pick overrides the device setting.
	body := renderThemeTestPage(t, app, "default-light")
	if !strings.Contains(body, `<meta name="color-scheme" content="light">`) || !strings.Contains(body, `theme: "default-light",`) {
		t.Errorf("manual pick of default-light not rendered")
	}
	body = renderThemeTestPage(t, app, "default")
	if !strings.Contains(body, `<meta name="color-scheme" content="dark">`) || !strings.Contains(body, `theme: "default",`) {
		t.Errorf("manual pick of the top-level theme not rendered")
	}

	// Without auto mode the page carries no auto data.
	body = renderThemeTestPage(t, newIngressTestApp(t, ""), "")
	if strings.Contains(body, "prefers-color-scheme") || strings.Contains(body, `data-key="auto"`) {
		t.Errorf("auto data rendered although auto is not configured")
	}
}

func TestThemeAutoSetThemeRequest(t *testing.T) {
	app, err := newAutoThemeTestApp(t, `
theme:
  auto:
    light: default-light
    dark: default
`)
	if err != nil {
		t.Fatalf("application: %v", err)
	}
	post := func(app *application, key string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/set-theme/"+key, nil)
		req.SetPathValue("key", key)
		rec := httptest.NewRecorder()
		app.handleThemeChangeRequest(rec, req)
		return rec
	}

	rec := post(app, "auto")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("set-theme auto status = %d, want 204", rec.Code)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "theme" || cookies[0].Value != "auto" {
		t.Errorf("set-theme auto cookies = %v", cookies)
	}

	if rec := post(app, "default-light"); rec.Code != http.StatusOK || rec.Header().Get("X-Scheme") != "light" {
		t.Errorf("set-theme default-light = %d, scheme %q", rec.Code, rec.Header().Get("X-Scheme"))
	}

	// The page sets the theme-color meta from this, so browser chrome follows a manual pick.
	if rec := post(app, "default-light"); rec.Header().Get("X-Color") != app.Config.Theme.Auto.Light.BackgroundColorAsHex {
		t.Errorf("set-theme default-light X-Color = %q, want %q", rec.Header().Get("X-Color"), app.Config.Theme.Auto.Light.BackgroundColorAsHex)
	}

	if rec := post(newIngressTestApp(t, ""), "auto"); rec.Code != http.StatusNotFound {
		t.Errorf("set-theme auto without auto mode = %d, want 404", rec.Code)
	}
}
