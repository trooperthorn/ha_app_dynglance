package dynglance

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestFetchRemoteServerInfoRejectsInvalidURL(t *testing.T) {
	_, err := fetchRemoteServerInfo(&serverStatsRequest{
		URL:     "http://bad host",
		Token:   "secret",
		Timeout: durationField(time.Second),
	})
	if err == nil {
		t.Fatal("invalid server url was accepted")
	}
}

func TestFetchRemoteServerInfoSendsHeaders(t *testing.T) {
	var gotAccess, gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAccess = r.Header.Get("CF-Access-Client-Id")
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"hostname":"remote"}`))
	}))
	defer server.Close()

	info, err := fetchRemoteServerInfo(&serverStatsRequest{
		URL:     server.URL,
		Token:   "token",
		Headers: map[string]string{"CF-Access-Client-Id": "id", "Authorization": "ignored"},
		Timeout: durationField(time.Second),
	})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if info.Hostname != "remote" {
		t.Fatalf("got hostname %q", info.Hostname)
	}
	if gotAccess != "id" || gotAuth != "Bearer token" {
		t.Fatalf("got CF-Access-Client-Id %q Authorization %q", gotAccess, gotAuth)
	}
}

func TestFetchRemoteServerInfoHeadersNotSentToOtherHostOnRedirect(t *testing.T) {
	originURL, gotToken := crossHostRedirect(t, `{"hostname":"remote"}`)

	_, err := fetchRemoteServerInfo(&serverStatsRequest{
		URL:     originURL,
		Headers: map[string]string{"X-Token": "abc"},
		Timeout: durationField(time.Second),
	})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if *gotToken != "" {
		t.Fatalf("header sent to the redirect target: X-Token %q", *gotToken)
	}
}

// A remote agent that answers `null` used to leave the server marked reachable with no info,
// which broke the widget's template.
func TestRemoteServerAnsweringNullIsUnreachable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("null"))
	}))
	defer server.Close()

	widget := &serverStatsWidget{Servers: []serverStatsRequest{{Type: "remote", URL: server.URL, Timeout: durationField(time.Second)}}}
	widget.update(context.Background())

	if serv := widget.Servers[0]; serv.IsReachable || serv.Info == nil {
		t.Fatalf("reachable %v, info %v; want unreachable with a placeholder", serv.IsReachable, serv.Info)
	}
}
