package dynglance

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeAdguard answers /control/stats like AdGuard Home with 90 days of retention. supportsRecent
// mimics 0.107.72 and later, which take the `recent` lookback in milliseconds; older versions
// ignore it. Under 24 hours of retention, newer versions refuse a 24 hour `recent`.
func fakeAdguard(t *testing.T, supportsRecent bool, retentionHours int) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hours := retentionHours
		if recent := r.URL.Query().Get("recent"); recent != "" && supportsRecent {
			if recent != "86400000" {
				t.Errorf("recent = %s", recent)
			}
			if retentionHours < 24 {
				http.Error(w, "recent: out of range", http.StatusBadRequest)
				return
			}
			hours = 24
		}
		units, perUnit := "hours", 10
		if hours/24 > 7 {
			units, perUnit, hours = "days", 240, hours/24
		}
		queries, blocked := make([]int, hours), make([]int, hours)
		for i := range queries {
			queries[i], blocked[i] = perUnit, perUnit/10
		}
		json.NewEncoder(w).Encode(map[string]any{
			"time_units":            units,
			"num_dns_queries":       hours * perUnit,
			"num_blocked_filtering": hours * perUnit / 10,
			"dns_queries":           queries,
			"blocked_filtering":     blocked,
		})
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func TestAdguardStatsCoverTheLastDay(t *testing.T) {
	t.Run("newer AdGuard returns the last 24 hours", func(t *testing.T) {
		stats, err := fetchAdguardStats(fakeAdguard(t, true, 90*24), false, "u", "p", false)
		if err != nil {
			t.Fatal(err)
		}
		if stats.TotalQueries != 240 || stats.BlockedQueries != 24 {
			t.Errorf("totals = %d queries, %d blocked; want the last day's 240 and 24", stats.TotalQueries, stats.BlockedQueries)
		}
		if stats.Series[0].Queries != 30 {
			t.Errorf("first bar = %d queries, want three hours of 10", stats.Series[0].Queries)
		}
	})

	t.Run("older AdGuard sending days gets no graph", func(t *testing.T) {
		stats, err := fetchAdguardStats(fakeAdguard(t, false, 90*24), false, "u", "p", false)
		if err != nil {
			t.Fatal(err)
		}
		for _, bar := range stats.Series {
			if bar.Queries != 0 {
				t.Fatalf("daily values drawn as hours: %+v", stats.Series)
			}
		}
		html := string((&dnsStatsWidget{widgetBase: widgetBase{ContentAvailable: true}, Service: dnsServiceAdguard, Stats: stats}).Render())
		if strings.Contains(html, "dns-stats-graph") {
			t.Error("graph shown for daily data")
		}
	})

	t.Run("retention under a day still loads", func(t *testing.T) {
		stats, err := fetchAdguardStats(fakeAdguard(t, true, 6), false, "u", "p", false)
		if err != nil {
			t.Fatal(err)
		}
		if stats.TotalQueries != 60 {
			t.Errorf("total = %d, want 60", stats.TotalQueries)
		}
	})
}
