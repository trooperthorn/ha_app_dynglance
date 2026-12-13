package dynglance

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPiholeV6WithoutPasswordSkipsAuth(t *testing.T) {
	authCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth":
			authCalls++
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		case "/api/stats/summary":
			w.Write([]byte(`{"queries":{"total":100,"blocked":25,"percent_blocked":25},"gravity":{"domains_being_blocked":5000}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	stats, _, err := fetchPiholeStats(server.URL, false, "", "", false, false)
	if err != nil {
		t.Fatalf("passwordless Pi-hole failed: %v", err)
	}
	if authCalls != 0 {
		t.Fatalf("made %d auth requests without a password", authCalls)
	}
	if stats.TotalQueries != 100 || stats.BlockedQueries != 25 {
		t.Fatalf("got %d total %d blocked", stats.TotalQueries, stats.BlockedQueries)
	}
}
