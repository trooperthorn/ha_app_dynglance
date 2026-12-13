package dynglance

import (
	"net/http/httptest"
	"strings"
	"testing"
)

const pageBackgroundTestConfig = `
pages:
  - name: Home
    page-background: /assets/home.jpg
    page-background-blur: 6
    page-background-opacity: 40
    columns:
      - size: full
        widgets: []
  - name: Plain
    columns:
      - size: full
        widgets: []
  - name: Own
    page-background: https://images.example.com/own.png
    global-background: false
    columns:
      - size: full
        widgets: []
`

func renderBackgroundTestPage(t *testing.T, app *application, slug string) string {
	t.Helper()
	r := httptest.NewRequest("GET", "/"+slug, nil)
	r.SetPathValue("page", slug)
	w := httptest.NewRecorder()
	app.handlePageRequest(w, r)
	return w.Body.String()
}

func backgroundStyle(body string) string {
	start := strings.Index(body, "body::before")
	if start < 0 {
		return ""
	}
	end := strings.Index(body[start:], "}")
	return body[start : start+end]
}

func TestPageBackground(t *testing.T) {
	cfg, err := newConfigFromYAML([]byte(pageBackgroundTestConfig))
	if err != nil {
		t.Fatal(err)
	}
	app, err := newApplication(cfg)
	if err != nil {
		t.Fatal(err)
	}

	home := backgroundStyle(renderBackgroundTestPage(t, app, "home"))
	for _, want := range []string{"url(./assets/home.jpg)", "filter:blur(6px)", "opacity:40%"} {
		if !strings.Contains(home, want) {
			t.Errorf("home background lacks %s: %q", want, home)
		}
	}

	if plain := backgroundStyle(renderBackgroundTestPage(t, app, "plain")); !strings.Contains(plain, "url(./assets/home.jpg)") || !strings.Contains(plain, "blur(6px)") {
		t.Errorf("a page without its own background doesn't get the global one: %q", plain)
	}

	own := backgroundStyle(renderBackgroundTestPage(t, app, "own"))
	if !strings.Contains(own, "images.example.com/own.png") || strings.Contains(own, "blur") || !strings.Contains(own, "opacity:100%") {
		t.Errorf("own background: %q", own)
	}
}

func TestNoBackgroundByDefault(t *testing.T) {
	app := newIngressTestApp(t, "")
	if style := backgroundStyle(renderThemeTestPage(t, app, "")); style != "" {
		t.Errorf("a background was added without one configured: %q", style)
	}
}

func TestPageBackgroundLimits(t *testing.T) {
	for _, option := range []string{"page-background-blur: 51", "page-background-blur: -1", "page-background-opacity: 101", "page-background-opacity: -5"} {
		config := strings.Replace(pageBackgroundTestConfig, "page-background-blur: 6\n    page-background-opacity: 40", option, 1)
		if _, err := newConfigFromYAML([]byte(config)); err == nil {
			t.Errorf("%s accepted", option)
		}
	}
}
