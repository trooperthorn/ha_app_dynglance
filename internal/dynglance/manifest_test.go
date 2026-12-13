package dynglance

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

type testManifest struct {
	Name            string `json:"name"`
	BackgroundColor string `json:"background_color"`
	ThemeColor      string `json:"theme_color"`
	Scope           string `json:"scope"`
	StartURL        string `json:"start_url"`
	Icons           []struct {
		Src   string `json:"src"`
		Type  string `json:"type"`
		Sizes string `json:"sizes"`
	} `json:"icons"`
	Shortcuts []struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	} `json:"shortcuts"`
}

func newManifestTestApp(t *testing.T, yaml string) *application {
	t.Helper()
	cfg, err := newConfigFromYAML([]byte(yaml))
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	app, err := newApplication(cfg)
	if err != nil {
		t.Fatalf("application: %v", err)
	}
	return app
}

func parseTestManifest(t *testing.T, app *application) testManifest {
	t.Helper()
	var m testManifest
	if err := json.Unmarshal(app.parsedManifest, &m); err != nil {
		t.Fatalf("manifest is not valid JSON: %v\n%s", err, app.parsedManifest)
	}
	return m
}

func TestManifestDefaultBranding(t *testing.T) {
	app := newIngressTestApp(t, "")
	m := parseTestManifest(t, app)

	// Used for apple-touch-icon, which iOS ignores when it is an SVG.
	if !strings.HasSuffix(app.Config.Branding.AppIconURL, "/app-icon-512.png") {
		t.Errorf("default app icon URL = %q", app.Config.Branding.AppIconURL)
	}

	if m.Name != "DynGlance" || m.Scope != "./" || m.StartURL != "./" {
		t.Errorf("name/scope/start_url = %q %q %q", m.Name, m.Scope, m.StartURL)
	}
	if m.BackgroundColor != "#151519" || m.ThemeColor != "#151519" {
		t.Errorf("colors = %q %q", m.BackgroundColor, m.ThemeColor)
	}

	want := []struct{ suffix, typ, sizes string }{
		{"/app-icon.svg", "image/svg+xml", "any"},
		{"/app-icon-192.png", "image/png", "192x192"},
		{"/app-icon-512.png", "image/png", "512x512"},
	}
	if len(m.Icons) != len(want) {
		t.Fatalf("icons = %+v", m.Icons)
	}
	for i, w := range want {
		icon := m.Icons[i]
		if !strings.HasPrefix(icon.Src, "./static/") || !strings.HasSuffix(icon.Src, w.suffix) || icon.Type != w.typ || icon.Sizes != w.sizes {
			t.Errorf("icon %d = %+v, want %s %s %s", i, icon, w.suffix, w.typ, w.sizes)
		}
		asset := strings.TrimPrefix(icon.Src, "./static/"+getStaticFSHash()+"/")
		if _, err := staticFS.Open(asset); err != nil {
			t.Errorf("icon %s is not an embedded static asset: %v", icon.Src, err)
		}
	}

	if len(m.Shortcuts) != 1 || m.Shortcuts[0].Name != "Home" || m.Shortcuts[0].URL != "./home" {
		t.Errorf("shortcuts = %+v", m.Shortcuts)
	}
}

func TestManifestCustomBranding(t *testing.T) {
	cases := []struct{ iconURL, src, typ, sizes string }{
		{"/assets/icon.png", "./assets/icon.png", "image/png", "512x512"},
		{"https://example.com/icon.SVG?v=2", "https://example.com/icon.SVG?v=2", "image/svg+xml", "any"},
		{"/assets/icon.webp", "./assets/icon.webp", "image/webp", "512x512"},
		{"/assets/icon", "./assets/icon", "", "512x512"},
	}
	for _, tc := range cases {
		m := parseTestManifest(t, newIngressTestApp(t, fmt.Sprintf(`
branding:
  app-name: 'Tom & Jerry''s <Den> C:\home'
  app-icon-url: %q
  app-background-color: "#102030"
`, tc.iconURL)))

		if m.Name != `Tom & Jerry's <Den> C:\home` {
			t.Errorf("name = %q", m.Name)
		}
		if m.BackgroundColor != "#102030" || m.ThemeColor != "#102030" {
			t.Errorf("colors = %q %q", m.BackgroundColor, m.ThemeColor)
		}
		if len(m.Icons) != 1 {
			t.Fatalf("icons for %s = %+v", tc.iconURL, m.Icons)
		}
		if icon := m.Icons[0]; icon.Src != tc.src || icon.Type != tc.typ || icon.Sizes != tc.sizes {
			t.Errorf("icon for %s = %+v", tc.iconURL, icon)
		}
	}
}

const manifestTestPages = `
pages:
  - name: Home
    columns: [{size: full, widgets: []}]
  - name: Hidden
    hide-from-navigation: true
    columns: [{size: full, widgets: []}]
  - name: Private
    allowed-users: [admin]
    columns: [{size: full, widgets: []}]
  - name: 'Lights \ "Scenes"'
    slug: lights
    columns: [{size: full, widgets: []}]
  - name: Cameras
    columns: [{size: full, widgets: []}]
  - name: Network
    columns: [{size: full, widgets: []}]
  - name: Extra
    columns: [{size: full, widgets: []}]
`

func manifestTestAuth(requireAuth bool) string {
	return fmt.Sprintf(`
auth:
  secret-key: %s
  require-auth: %t
  users:
    admin:
      password: correct-horse-battery
`, base64.StdEncoding.EncodeToString(make([]byte, AUTH_SECRET_KEY_LENGTH)), requireAuth)
}

func TestManifestShortcutsOnlyPublicVisiblePages(t *testing.T) {
	m := parseTestManifest(t, newManifestTestApp(t, manifestTestAuth(false)+manifestTestPages))

	want := []struct{ name, url string }{
		{"Home", "./home"},
		{`Lights \ "Scenes"`, "./lights"},
		{"Cameras", "./cameras"},
		{"Network", "./network"},
	}
	if len(m.Shortcuts) != len(want) {
		t.Fatalf("shortcuts = %+v", m.Shortcuts)
	}
	for i, w := range want {
		if m.Shortcuts[i].Name != w.name || m.Shortcuts[i].URL != w.url {
			t.Errorf("shortcut %d = %+v, want %+v", i, m.Shortcuts[i], w)
		}
	}
}

func TestManifestHasNoShortcutsWhenAuthRequired(t *testing.T) {
	m := parseTestManifest(t, newManifestTestApp(t, manifestTestAuth(true)+manifestTestPages))
	if len(m.Shortcuts) != 0 {
		t.Errorf("shortcuts with require-auth = %+v", m.Shortcuts)
	}
}

func TestManifestShortcutsWithBaseURL(t *testing.T) {
	m := parseTestManifest(t, newManifestTestApp(t, `
server:
  base-url: /dash
pages:
  - name: Home
    columns: [{size: full, widgets: []}]
  - name: Hidden
    hide-from-navigation: true
    columns: [{size: full, widgets: []}]
`))
	if len(m.Shortcuts) != 1 || m.Shortcuts[0].URL != "/dash/home" {
		t.Errorf("shortcuts with base-url = %+v", m.Shortcuts)
	}
}
