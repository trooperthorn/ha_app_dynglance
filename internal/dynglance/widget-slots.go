package dynglance

import (
	"context"
	"encoding/json"
	"html/template"
	"sync"
	"sync/atomic"
	"time"
)

// widgetSlot guards one top-level widget of a page, and the widgets inside it, and keeps its
// last rendered HTML. A page is served from these, so one slow widget holds up only itself.
type widgetSlot struct {
	root widget
	mu   sync.Mutex
	html atomic.Pointer[template.HTML]
}

// store renders the top-level widget and keeps the result. Call it with mu held.
func (s *widgetSlot) store() template.HTML {
	html := s.root.Render()
	s.html.Store(&html)
	return html
}

// widgetUpdateTimeout bounds one widget's update() so a stalled fetch can't hold its slot forever; see docs/design.md.
const widgetUpdateTimeout = 25 * time.Second

// pageWidgetWait is how long a page request waits for widgets that already have content to refresh.
// After that it serves their last HTML and pushes the result to live-update clients when it arrives.
var pageWidgetWait = 2 * time.Second

func updateWidget(w widget) {
	ctx, cancel := context.WithTimeout(context.Background(), widgetUpdateTimeout)
	defer cancel()
	w.update(withSharedFetchMaxAge(ctx, w.getCacheDuration()))
}

// withWidget runs fn holding the slot of the widget's top-level widget, then re-renders that
// top-level widget so the next page request shows the change.
func (a *application) withWidget(id uint64, fn func()) {
	s := a.widgetSlots[id]
	s.mu.Lock()
	defer s.mu.Unlock()
	fn()
	s.store()
}

func (p *page) topLevelWidgets() []widget {
	roots := append([]widget{}, p.HeadWidgets...)
	for c := range p.Columns {
		roots = append(roots, p.Columns[c].Widgets...)
	}
	return roots
}

// refreshPageWidgets brings the page's top-level widgets up to date and returns their HTML by ID.
// Widgets that have never rendered are waited for. Widgets that have content get pageWidgetWait;
// a widget another request is already refreshing is served as it was.
func (a *application) refreshPageWidgets(p *page) map[uint64]template.HTML {
	var first, refreshing sync.WaitGroup
	var servedStale atomic.Bool
	now := time.Now()

	for _, root := range p.topLevelWidgets() {
		s := a.widgetSlots[root.GetID()]
		if s.html.Load() == nil {
			first.Add(1)
			go func() {
				defer first.Done()
				s.mu.Lock()
				defer s.mu.Unlock()
				if now := time.Now(); root.requiresUpdate(&now) {
					updateWidget(root)
				}
				s.store()
			}()
			continue
		}
		if !root.requiresUpdate(&now) || !s.mu.TryLock() {
			continue
		}
		refreshing.Add(1)
		go func() {
			defer s.mu.Unlock()
			updateWidget(root)
			html := s.store()
			refreshing.Done()
			if servedStale.Load() && p.DynamicUpdatesEnabled() {
				a.broadcastWidgetHTML(p, root.GetID(), html)
			}
		}()
	}

	first.Wait()
	done := make(chan struct{})
	go func() { refreshing.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(pageWidgetWait):
		servedStale.Store(true)
	}

	html := make(map[uint64]template.HTML)
	for _, root := range p.topLevelWidgets() {
		if h := a.widgetSlots[root.GetID()].html.Load(); h != nil {
			html[root.GetID()] = *h
		}
	}
	return html
}

func (a *application) broadcastWidgetHTML(p *page, widgetID uint64, html template.HTML) {
	msg, err := json.Marshal(struct {
		WidgetID uint64 `json:"widgetId"`
		HTML     string `json:"html"`
	}{widgetID, string(html)})
	if err != nil {
		return
	}
	a.sseBroadcastWidgetUpdate(p, string(msg))
}
