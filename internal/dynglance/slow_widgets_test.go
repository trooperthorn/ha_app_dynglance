package dynglance

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// slowTestWidget's update takes `delay` and counts its runs, so tests can see what waits for it.
type slowTestWidget struct {
	widgetBase
	delay   atomic.Int64
	updates atomic.Int32
	label   string
}

func (w *slowTestWidget) initialize() error {
	w.withTitle(w.label).withCacheDuration(time.Minute)
	return nil
}

func (w *slowTestWidget) update(ctx context.Context) {
	select {
	case <-time.After(time.Duration(w.delay.Load())):
	case <-ctx.Done():
	}
	n := w.updates.Add(1)
	w.label = fmt.Sprintf("%s-v%d", strings.SplitN(w.label, "-v", 2)[0], n)
	w.withError(nil).scheduleNextUpdate()
}

func (w *slowTestWidget) Render() template.HTML {
	return template.HTML(fmt.Sprintf(`<div class="widget" data-widget-id="%d">%s</div>`, w.GetID(), w.label))
}

func (w *slowTestWidget) GetType() string { return "slow-test" }

// newSlowWidgetsTestApp builds a page with a fast and a slow widget, both updated once.
func newSlowWidgetsTestApp(t *testing.T) (*application, *page, *slowTestWidget, *slowTestWidget) {
	t.Helper()
	cfg, err := newConfigFromYAML([]byte("pages:\n  - name: Home\n    columns:\n      - size: full\n        widgets:\n          - type: clock\n          - type: clock\n"))
	if err != nil {
		t.Fatal(err)
	}
	fast := &slowTestWidget{label: "fast"}
	slow := &slowTestWidget{label: "slow"}
	ws := cfg.Pages[0].Columns[0].Widgets
	for i, w := range []*slowTestWidget{fast, slow} {
		w.setID(ws[i].GetID())
		if err := w.initialize(); err != nil {
			t.Fatal(err)
		}
		ws[i] = w
	}

	app, err := newApplication(cfg)
	if err != nil {
		t.Fatal(err)
	}
	app.prewarmWidgets()
	return app, &app.Config.Pages[0], fast, slow
}

func requestPageContent(app *application) (string, time.Duration) {
	r := httptest.NewRequest("GET", "/api/pages/home/content/", nil)
	r.SetPathValue("page", "home")
	w := httptest.NewRecorder()
	start := time.Now()
	app.handlePageContentRequest(w, r)
	return w.Body.String(), time.Since(start)
}

func makeOutdated(ws ...*slowTestWidget) {
	for _, w := range ws {
		w.nextUpdate = time.Now().Add(-time.Second)
	}
}

// A widget that has shown content once must not hold up the page while it refreshes.
func TestSlowWidgetDoesNotHoldUpThePage(t *testing.T) {
	app, _, fast, slow := newSlowWidgetsTestApp(t)
	defer func(d time.Duration) { pageWidgetWait = d }(pageWidgetWait)
	pageWidgetWait = 300 * time.Millisecond

	slow.delay.Store(int64(time.Second))
	makeOutdated(fast, slow)

	body, took := requestPageContent(app)
	if took > 800*time.Millisecond {
		t.Fatalf("page content took %v, waiting for the slow widget", took)
	}
	if !strings.Contains(body, "fast-v2") {
		t.Errorf("the fast widget wasn't refreshed: %s", body)
	}
	if !strings.Contains(body, "slow-v1") {
		t.Errorf("the slow widget's last content is missing: %s", body)
	}

	// Once the refresh lands, the next page request shows it without waiting.
	deadline := time.Now().Add(3 * time.Second)
	for slow.updates.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	body, took = requestPageContent(app)
	if !strings.Contains(body, "slow-v2") || took > 200*time.Millisecond {
		t.Errorf("after the refresh: took %v, body %s", took, body)
	}
}

// A widget that has never rendered is waited for, so the first page has real content.
func TestFirstPageLoadWaitsForNewWidgets(t *testing.T) {
	app, page, _, slow := newSlowWidgetsTestApp(t)
	for _, root := range page.topLevelWidgets() {
		app.widgetSlots[root.GetID()].html.Store(nil)
	}
	slow.delay.Store(int64(500 * time.Millisecond))
	makeOutdated(slow)

	body, took := requestPageContent(app)
	if took < 400*time.Millisecond || !strings.Contains(body, "slow-v2") {
		t.Errorf("took %v, body %s; want the new content after waiting", took, body)
	}
}

// A request for one widget must not wait for another widget on the same page.
func TestWidgetRequestDoesNotWaitForAnotherWidget(t *testing.T) {
	app, _, fast, slow := newSlowWidgetsTestApp(t)

	slow.delay.Store(int64(4 * time.Second))
	makeOutdated(slow)
	go requestPageContent(app) // starts the slow refresh
	time.Sleep(200 * time.Millisecond)

	r := httptest.NewRequest("GET", "/", nil)
	r.SetPathValue("widget", fmt.Sprint(fast.GetID()))
	w := httptest.NewRecorder()
	start := time.Now()
	app.handleWidgetContentRequest(w, r)
	if took := time.Since(start); took > time.Second {
		t.Fatalf("the fast widget's request took %v, waiting for the slow widget", took)
	}
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "fast-v1") {
		t.Errorf("fast widget: %d %s", w.Code, w.Body.String())
	}
}
