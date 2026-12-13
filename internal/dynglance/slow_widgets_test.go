package dynglance

import (
	"context"
	"fmt"
	"html/template"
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

func requestWidgetContent(app *application, w widget) (string, time.Duration) {
	r := httptest.NewRequest("GET", "/", nil)
	r.SetPathValue("widget", fmt.Sprint(w.GetID()))
	rec := httptest.NewRecorder()
	start := time.Now()
	app.handleWidgetContentRequest(rec, r)
	return rec.Body.String(), time.Since(start)
}

func pendingAttr(ids ...uint64) string {
	return fmt.Sprintf(`data-pending-widgets="%s"`, joinIDs(ids))
}

// A widget that has shown content once is served as it was while it refreshes, and the browser is
// told to fetch it.
func TestSlowWidgetDoesNotHoldUpThePage(t *testing.T) {
	app, _, fast, slow := newSlowWidgetsTestApp(t)
	slow.delay.Store(int64(time.Second))
	makeOutdated(slow)

	body, took := requestPageContent(app)
	if took > 200*time.Millisecond {
		t.Fatalf("page content took %v, waiting for the slow widget", took)
	}
	if !strings.Contains(body, "fast-v1") || !strings.Contains(body, "slow-v1") {
		t.Errorf("want both widgets' last content: %s", body)
	}
	if !strings.Contains(body, pendingAttr(slow.GetID())) {
		t.Errorf("the slow widget isn't marked for the browser to fetch: %s", body)
	}

	// The browser's request for the slow widget waits for the refresh and gets the new content.
	html, _ := requestWidgetContent(app, slow)
	if !strings.Contains(html, "slow-v2") {
		t.Errorf("slow widget request: %s", html)
	}
	if body, _ = requestPageContent(app); !strings.Contains(body, "slow-v2") || strings.Contains(body, "data-pending-widgets") {
		t.Errorf("after the refresh: %s", body)
	}
	if fast.updates.Load() != 1 {
		t.Errorf("the fast widget, which wasn't due, was updated %d times", fast.updates.Load())
	}
}

// A widget that has never rendered gets a placeholder instead of holding up the first page.
func TestFirstPageLoadDoesNotWaitForNewWidgets(t *testing.T) {
	app, page, _, slow := newSlowWidgetsTestApp(t)
	for _, root := range page.topLevelWidgets() {
		app.widgetSlots[root.GetID()].html.Store(nil)
	}
	slow.delay.Store(int64(500 * time.Millisecond))
	makeOutdated(slow)

	body, took := requestPageContent(app)
	if took > 200*time.Millisecond {
		t.Fatalf("page content took %v, waiting for a widget that never loaded", took)
	}
	placeholder := fmt.Sprintf(`data-widget-id="%d"`, slow.GetID())
	if !strings.Contains(body, placeholder) || !strings.Contains(body, `data-lazy-load="true"`) || strings.Contains(body, "slow-v") {
		t.Errorf("want the slow widget's placeholder: %s", body)
	}
	if !strings.Contains(body, pendingAttr(slow.GetID())) {
		t.Errorf("the placeholder isn't marked for the browser to fetch: %s", body)
	}
	if !strings.Contains(body, "fast-v1") {
		t.Errorf("the fast widget, which wasn't due, should render straight away: %s", body)
	}

	html, took := requestWidgetContent(app, slow)
	if !strings.Contains(html, "slow-v2") || took < 300*time.Millisecond {
		t.Errorf("slow widget request took %v: %s", took, html)
	}
}

// A request for one widget must not wait for another widget on the same page.
func TestWidgetRequestDoesNotWaitForAnotherWidget(t *testing.T) {
	app, _, fast, slow := newSlowWidgetsTestApp(t)

	slow.delay.Store(int64(4 * time.Second))
	makeOutdated(slow)
	requestPageContent(app) // starts the slow refresh

	html, took := requestWidgetContent(app, fast)
	if took > time.Second {
		t.Fatalf("the fast widget's request took %v, waiting for the slow widget", took)
	}
	if !strings.Contains(html, "fast-v1") {
		t.Errorf("fast widget: %s", html)
	}
}
