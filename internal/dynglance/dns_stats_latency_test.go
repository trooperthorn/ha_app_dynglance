package dynglance

import (
	"strings"
	"testing"
)

func renderDNSStats(t *testing.T, service string, stats *dnsStats) string {
	t.Helper()
	widget := &dnsStatsWidget{
		widgetBase: widgetBase{ContentAvailable: true},
		Service:    service,
		HideGraph:  true,
		Stats:      stats,
	}
	return string(widget.Render())
}

// AdGuard reports avg_processing_time in seconds; anything under 1 ms used to be truncated to 0,
// which made the widget show "0 DOMAINS" instead of the latency.
func TestAdguardSubMillisecondLatency(t *testing.T) {
	url := dnsStatsTestServer(t, "/control/stats", `{
		"num_dns_queries":1000,"num_blocked_filtering":100,"avg_processing_time":0.00042
	}`)

	stats, err := fetchAdguardStats(url, false, "user", "pass", true)
	if err != nil {
		t.Fatal(err)
	}

	html := renderDNSStats(t, dnsServiceAdguard, stats)
	if !strings.Contains(html, "0.4ms") || strings.Contains(html, "DOMAINS") {
		t.Fatalf("want 0.4ms latency and no domains column, got %s", html)
	}
}

func TestDNSStatsLatencyFormatting(t *testing.T) {
	cases := []struct {
		name    string
		service string
		stats   dnsStats
		want    string
	}{
		{"adguard above 10 ms", dnsServiceAdguard, dnsStats{ResponseTime: 12.6}, ">13ms<"},
		{"blocky keeps whole ms", dnsServiceBlocky, dnsStats{ResponseTime: 3}, ">3ms<"},
		{"blocky without latency shows domains", dnsServiceBlocky, dnsStats{DomainsBlocked: 1500}, "DOMAINS"},
		{"technitium shows domains", dnsServiceTechnitium, dnsStats{DomainsBlocked: 1500}, "DOMAINS"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stats := tc.stats
			html := renderDNSStats(t, tc.service, &stats)
			if !strings.Contains(html, tc.want) {
				t.Fatalf("want %q in %s", tc.want, html)
			}
		})
	}
}
