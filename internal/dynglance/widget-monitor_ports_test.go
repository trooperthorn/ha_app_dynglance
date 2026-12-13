package dynglance

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestMonitorDisabledSiteIsNotChecked(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	for _, style := range []string{"", "compact"} {
		widget := newTestMonitorWidget(t, fmt.Sprintf(`
style: %q
show-failing-only: true
sites:
  - title: Paused
    url: %s
    disabled: true
`, style, server.URL))
		widget.update(context.Background())

		if hits.Load() != 0 {
			t.Fatalf("%q: a disabled site was requested", style)
		}
		site := widget.Sites[0]
		if site.StatusStyle != "disabled" || site.StatusLabel != "Disabled" || widget.HasFailing {
			t.Errorf("%q: style %q, label %q, failing %v", style, site.StatusStyle, site.StatusLabel, widget.HasFailing)
		}
		if html := string(widget.Render()); !strings.Contains(html, "All sites are online") {
			t.Errorf("%q: show-failing-only should hide a disabled site", style)
		}
	}
}

func TestMonitorHistoryKeepsTheLastChecks(t *testing.T) {
	var fail atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer server.Close()
	open, _ := openAndClosedTCPAddresses(t)

	widget := newTestMonitorWidget(t, fmt.Sprintf(`
show-history: true
sites:
  - title: Web
    url: %s/history-test
  - title: Port
    url: tcp://%s
`, server.URL, open))

	for i := range 17 {
		fail.Store(i == 16)
		widget.update(context.Background())
	}

	for _, site := range widget.Sites {
		if len(site.History) != monitorHistoryMaxPoints {
			t.Errorf("%s: %d points, want %d", site.Title, len(site.History), monitorHistoryMaxPoints)
		}
	}
	web := widget.Sites[0].History
	if web[len(web)-1].Style != "error" || web[len(web)-2].Style != "ok" {
		t.Errorf("newest points: %+v", web[len(web)-2:])
	}
	if html := string(widget.Render()); strings.Count(html, "monitor-history-point ") != 2*monitorHistoryMaxPoints {
		t.Errorf("rendered %d points", strings.Count(html, "monitor-history-point "))
	}
}

func TestMonitorHistoryDropsOldChecks(t *testing.T) {
	now := time.Now()
	history := []monitorHistoryPoint{{Time: now.Add(-2 * time.Hour)}, {Time: now.Add(-30 * time.Minute)}}
	history = appendMonitorHistory(history, monitorHistoryPoint{Time: now})
	if len(history) != 2 || !history[0].Time.Equal(now.Add(-30*time.Minute)) {
		t.Errorf("history = %+v", history)
	}
}
