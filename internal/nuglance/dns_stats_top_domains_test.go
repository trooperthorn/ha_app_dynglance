package nuglance

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func dnsStatsTestServer(t *testing.T, path, body string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func checkTopBlockedDomains(t *testing.T, got []dnsStatsBlockedDomain) {
	t.Helper()
	want := []dnsStatsBlockedDomain{{"ads.example", 40}, {"track.example", 20}}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	}
}

// An unnamed entry ahead of named ones used to index past the end of the result and panic.
func TestTechnitiumTopDomainsSkipUnnamedEntry(t *testing.T) {
	url := dnsStatsTestServer(t, "/api/dashboard/stats/get", `{"status":"ok","response":{
		"stats":{"totalQueries":1000,"totalBlocked":100},
		"topBlockedDomains":[{"name":"","hits":50},{"name":"ads.example","hits":40},{"name":"track.example","hits":20}]
	}}`)

	stats, err := fetchTechnitiumStats(url, false, "token", true)
	if err != nil {
		t.Fatal(err)
	}
	checkTopBlockedDomains(t, stats.TopBlockedDomains)
}

func TestAdguardTopDomainsSkipUnnamedEntry(t *testing.T) {
	url := dnsStatsTestServer(t, "/control/stats", `{
		"num_dns_queries":1000,"num_blocked_filtering":100,
		"top_blocked_domains":[{},{"ads.example":40},{"track.example":20}]
	}`)

	stats, err := fetchAdguardStats(url, false, "user", "pass", true)
	if err != nil {
		t.Fatal(err)
	}
	checkTopBlockedDomains(t, stats.TopBlockedDomains)
}
