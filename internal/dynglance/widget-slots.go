package dynglance

import (
	"bytes"
	"context"
	"encoding/json"
	"html/template"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// widgetSlot guards one top-level widget of a page, and the widgets inside it, and keeps its
// last rendered HTML. A page is served from these without waiting, so a slow widget holds up only itself.
type widgetSlot struct {
	root widget
	mu   sync.Mutex
	html atomic.Pointer[template.HTML]
	// placeholder is the widget's frame with a loading spinner, served until its first update finishes.
	placeholder template.HTML
}

// store renders the top-level widget and keeps the result. Call it with mu held.
func (s *widgetSlot) store() template.HTML {
	html := s.root.Render()
	s.html.Store(&html)
	return html
}

// widgetUpdateTimeout bounds one widget's update() so a stalled fetch can't hold its slot forever; see docs/design.md.
const widgetUpdateTimeout = 25 * time.Second

func updateWidget(w widget) {
	ctx, cancel := context.WithTimeout(context.Background(), widgetUpdateTimeout)
	defer cancel()
	w.update(withSharedFetchMaxAge(ctx, w.getCacheDuration()))
}

var widgetPlaceholderTemplate = mustParseTemplate("widget-base.html")

// renderPlaceholder renders only the widget's frame, as a lazy-load spinner. Call it before the
// widget is first updated, while nothing else uses it.
func (w *widgetBase) renderPlaceholder() template.HTML {
	lazy, available := w.LazyLoad, w.ContentAvailable
	w.LazyLoad, w.ContentAvailable = true, false
	defer func() { w.LazyLoad, w.ContentAvailable = lazy, available }()

	var buf bytes.Buffer
	if err := widgetPlaceholderTemplate.Execute(&buf, w); err != nil {
		slog.Error("Failed to render widget placeholder", "widget", w.ID, "error", err)
	}
	return template.HTML(buf.String()) // #nosec G203 -- rendered by html/template from the widget's own config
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

// pageWidgets starts updates for the page's top-level widgets that are missing or out of date and
// returns at once: each widget's last HTML (or its placeholder), the IDs still loading, which the
// browser fetches one by one, and a WaitGroup for the updates started here.
func (a *application) pageWidgets(p *page) (map[uint64]template.HTML, []uint64, *sync.WaitGroup) {
	html := make(map[uint64]template.HTML)
	var pending []uint64
	var loads sync.WaitGroup
	now := time.Now()

	for _, root := range p.topLevelWidgets() {
		id := root.GetID()
		s := a.widgetSlots[id]
		// A busy slot (another request or a running update) is treated as loading.
		loading := true
		if s.mu.TryLock() {
			if root.requiresUpdate(&now) {
				loads.Add(1)
				go func() {
					defer loads.Done()
					defer s.mu.Unlock()
					updateWidget(root)
					s.store()
				}()
			} else {
				// Nothing to fetch, or a lazy-load widget that the browser asks for itself.
				if s.html.Load() == nil {
					s.store()
				}
				loading = root.IsLazyLoad()
				s.mu.Unlock()
			}
		}

		if h := s.html.Load(); h != nil {
			html[id] = *h
		} else {
			html[id] = s.placeholder
		}
		if loading {
			pending = append(pending, id)
		}
	}
	return html, pending, &loads
}

func joinIDs(ids []uint64) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = strconv.FormatUint(id, 10)
	}
	return strings.Join(s, ",")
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
