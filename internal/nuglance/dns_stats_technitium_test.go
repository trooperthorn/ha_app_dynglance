package nuglance

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Technitium answers a rejected token with HTTP 200 and a status, not with an error code.
func TestTechnitiumStatusIsAnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"server":"dns02","status":"invalid-token","errorMessage":"Invalid token or session expired."}`))
	}))
	defer server.Close()

	_, err := fetchTechnitiumStats(server.URL, false, "secret-token-1", true)
	if err == nil || !strings.Contains(err.Error(), "Invalid token or session expired.") {
		t.Fatalf("got %v, want Technitium's error message", err)
	}
	if strings.Contains(err.Error(), "secret-token-1") {
		t.Errorf("error shows the token: %v", err)
	}
}

// The token travels in the query string, so a connection error must not repeat the URL with it.
func TestTechnitiumConnectionErrorHidesToken(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	url := server.URL
	server.Close()

	_, err := fetchTechnitiumStats(url, false, "secret-token-2", true)
	if err == nil {
		t.Fatal("want an error from a closed server")
	}
	if strings.Contains(err.Error(), "secret-token-2") {
		t.Errorf("error shows the token: %v", err)
	}
}
