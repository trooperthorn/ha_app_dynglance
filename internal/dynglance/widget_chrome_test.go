package dynglance

import (
	"errors"
	"strings"
	"testing"
)

func newChromeTestClocks(t *testing.T, prefix, widgets string) []*clockWidget {
	t.Helper()
	cfg, err := newConfigFromYAML([]byte(prefix + `
pages:
  - name: Home
    columns:
      - size: full
        widgets:
` + widgets))
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	app, err := newApplication(cfg)
	if err != nil {
		t.Fatalf("application: %v", err)
	}
	var clocks []*clockWidget
	for _, w := range app.Config.Pages[0].Columns[0].Widgets {
		clocks = append(clocks, w.(*clockWidget))
	}
	return clocks
}

func renderClockWithError(w *clockWidget, contentAvailable bool) string {
	w.ContentAvailable = contentAvailable
	w.Error = errors.New("upstream said no")
	return string(w.renderTemplate(w, clockWidgetTemplate))
}

func TestWidgetErrorShownByDefault(t *testing.T) {
	w := newChromeTestClocks(t, "", "          - type: clock\n")[0]
	html := renderClockWithError(w, false)
	if !strings.Contains(html, "ERROR") || !strings.Contains(html, "upstream said no") {
		t.Errorf("default error state should show ERROR and the message, got %s", html)
	}
}

func TestHideErrorsShowsNeutralState(t *testing.T) {
	w := newChromeTestClocks(t, "", "          - type: clock\n            hide-errors: true\n")[0]
	html := renderClockWithError(w, false)
	if strings.Contains(html, "ERROR") || strings.Contains(html, "upstream said no") {
		t.Errorf("hide-errors should hide ERROR and the message, got %s", html)
	}
	if !strings.Contains(html, "Unavailable") {
		t.Errorf("hide-errors should show the unavailable state, got %s", html)
	}
}

func TestHideErrorsGlobalDefaultAndOverride(t *testing.T) {
	clocks := newChromeTestClocks(t, "widget-defaults:\n  hide-errors: true\n",
		"          - type: clock\n          - type: clock\n            hide-errors: false\n")

	if html := renderClockWithError(clocks[0], false); strings.Contains(html, "upstream said no") {
		t.Errorf("global hide-errors should hide the message, got %s", html)
	}
	if html := renderClockWithError(clocks[1], false); !strings.Contains(html, "upstream said no") {
		t.Errorf("hide-errors: false should override the global default, got %s", html)
	}
}

func TestStaleContentErrorIsTappable(t *testing.T) {
	w := newChromeTestClocks(t, "", "          - type: clock\n")[0]
	html := renderClockWithError(w, true)
	if !strings.Contains(html, `<button type="button" class="notice-icon notice-icon-major"`) ||
		!strings.Contains(html, `data-popover-trigger="click"`) ||
		!strings.Contains(html, `data-popover-text="upstream said no"`) {
		t.Errorf("stale content error should be a tappable popover button, got %s", html)
	}
}

func TestHideErrorsHidesStaleContentIndicator(t *testing.T) {
	w := newChromeTestClocks(t, "", "          - type: clock\n            hide-errors: true\n")[0]
	html := renderClockWithError(w, true)
	if strings.Contains(html, "notice-icon-major") || strings.Contains(html, "upstream said no") {
		t.Errorf("hide-errors should hide the stale content indicator, got %s", html)
	}
}

func TestCollapsibleWidgets(t *testing.T) {
	clocks := newChromeTestClocks(t, "", `          - type: clock
          - type: clock
            collapsible: true
          - type: clock
            collapsed: true
          - type: clock
            collapsed: true
            hide-header: true
`)
	render := func(w *clockWidget) string { return string(w.renderTemplate(w, clockWidgetTemplate)) }

	if html := render(clocks[0]); strings.Contains(html, "widget-collapse-toggle") || strings.Contains(html, "data-collapsible") {
		t.Errorf("widgets are not collapsible by default, got %s", html)
	}

	html := render(clocks[1])
	if !strings.Contains(html, "data-collapsible") || !strings.Contains(html, `data-collapse-key="clock:Clock"`) ||
		!strings.Contains(html, `aria-expanded="true"`) || strings.Contains(html, "widget-collapsed") {
		t.Errorf("collapsible: true should add an expanded toggle, got %s", html)
	}

	html = render(clocks[2])
	if !strings.Contains(html, "widget-collapse-toggle") || !strings.Contains(html, "widget-collapsed") ||
		!strings.Contains(html, `aria-expanded="false"`) {
		t.Errorf("collapsed: true should start collapsed with a toggle, got %s", html)
	}

	if html := render(clocks[3]); strings.Contains(html, "widget-collapsed") || strings.Contains(html, "data-collapsible") {
		t.Errorf("a widget without a header must not start collapsed, got %s", html)
	}
}

func TestHideErrorsCoversPlayingContentError(t *testing.T) {
	render := func(hide bool) string {
		w := &playingWidget{}
		w.HideErrors = &hide
		w.ContentAvailable = true
		w.Error = errors.New("plex is down")
		return string(w.Render())
	}

	if html := render(false); !strings.Contains(html, "plex is down") {
		t.Errorf("playing should show its content error by default, got %s", html)
	}
	if html := render(true); strings.Contains(html, "plex is down") || !strings.Contains(html, "Unavailable") {
		t.Errorf("hide-errors should hide the playing content error, got %s", html)
	}
}
