package dynglance

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func newTestMonitorWidget(t *testing.T, doc string) *monitorWidget {
	t.Helper()

	widget := &monitorWidget{}
	if err := yaml.Unmarshal([]byte(doc), widget); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if err := widget.initialize(); err != nil {
		t.Fatalf("initialize: %v", err)
	}

	return widget
}

func openAndClosedTCPAddresses(t *testing.T) (string, string) {
	t.Helper()

	open, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = open.Close() })
	go func() {
		for {
			conn, err := open.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()

	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	closedAddress := closed.Addr().String()
	_ = closed.Close()

	return open.Addr().String(), closedAddress
}

func TestMonitorTCPCheck(t *testing.T) {
	open, closed := openAndClosedTCPAddresses(t)

	status, _ := fetchSiteStatusTask(&SiteStatusRequest{DefaultURL: "tcp://" + open})
	if status.Error != nil {
		t.Fatalf("open port reported an error: %v", status.Error)
	}

	status, _ = fetchSiteStatusTask(&SiteStatusRequest{DefaultURL: "tcp://" + closed})
	if status.Error == nil {
		t.Fatal("closed port reported no error")
	}
}

func TestMonitorTCPURLValidation(t *testing.T) {
	for _, url := range []string{"tcp://host", "tcp://:80", "tcp://host:0", "tcp://host:65536"} {
		widget := &monitorWidget{}
		doc := "sites:\n  - title: x\n    url: " + url
		if err := yaml.Unmarshal([]byte(doc), widget); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if err := widget.initialize(); err == nil {
			t.Errorf("%s was accepted", url)
		}
	}

	newTestMonitorWidget(t, "sites:\n  - title: x\n    url: tcp://[::1]:5432")
}

func TestMonitorTCPSiteStatusAndLink(t *testing.T) {
	open, closed := openAndClosedTCPAddresses(t)

	widget := newTestMonitorWidget(t, `
sites:
  - title: Database
    url: tcp://`+open+`
  - title: NAS
    url: http://nas.example
    check-url: tcp://`+open+`
`)
	widget.update(context.Background())

	if widget.HasFailing {
		t.Fatal("open ports reported as failing")
	}
	for i := range widget.Sites {
		if widget.Sites[i].StatusStyle != "ok" || widget.Sites[i].StatusLabel != "Open" {
			t.Fatalf("site %d: got style %q label %q", i, widget.Sites[i].StatusStyle, widget.Sites[i].StatusLabel)
		}
	}
	if widget.Sites[0].URL != "" {
		t.Fatalf("tcp url used as the link: %q", widget.Sites[0].URL)
	}
	if widget.Sites[1].URL != "http://nas.example" {
		t.Fatalf("url not used as the link: %q", widget.Sites[1].URL)
	}

	html := string(widget.Render())
	if strings.Contains(html, "tcp://") {
		t.Fatalf("tcp url rendered as a link: %s", html)
	}
	if !strings.Contains(html, `href="http://nas.example"`) {
		t.Fatalf("site link missing: %s", html)
	}

	widget = newTestMonitorWidget(t, "style: compact\nsites:\n  - title: Database\n    url: tcp://"+closed)
	widget.update(context.Background())

	if !widget.HasFailing || widget.Sites[0].StatusStyle != "error" || widget.Sites[0].StatusLabel != "ERROR" {
		t.Fatalf("closed port: failing %v style %q label %q", widget.HasFailing, widget.Sites[0].StatusStyle, widget.Sites[0].StatusLabel)
	}
	if html := string(widget.Render()); strings.Contains(html, "tcp://") {
		t.Fatalf("tcp url rendered as a link: %s", html)
	}
}

func TestMonitorSendsHeaders(t *testing.T) {
	var gotToken, gotHost, gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotToken = r.Header.Get("X-Token")
		gotHost = r.Host
		gotAuth = r.Header.Get("Authorization")
	}))
	defer server.Close()

	widget := newTestMonitorWidget(t, `
sites:
  - title: App
    url: `+server.URL+`
    headers:
      X-Token: abc
      host: app.internal
`)
	widget.update(context.Background())

	if widget.Sites[0].Status.Code != http.StatusOK {
		t.Fatalf("got status %d, error %v", widget.Sites[0].Status.Code, widget.Sites[0].Status.Error)
	}
	if gotToken != "abc" || gotHost != "app.internal" || gotAuth != "" {
		t.Fatalf("got X-Token %q Host %q Authorization %q", gotToken, gotHost, gotAuth)
	}
}

// Returns a URL on 127.0.0.1 that redirects to localhost, and the X-Token value the localhost hop received.
func crossHostRedirect(t *testing.T, body string) (string, *string) {
	t.Helper()

	var gotToken string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotToken = r.Header.Get("X-Token")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(target.Close)
	targetURL := strings.Replace(target.URL, "127.0.0.1", "localhost", 1)

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetURL+r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(origin.Close)

	return origin.URL, &gotToken
}

func TestMonitorHeadersNotSentToOtherHostOnRedirect(t *testing.T) {
	originURL, gotToken := crossHostRedirect(t, "")

	status, _ := fetchSiteStatusTask(&SiteStatusRequest{
		DefaultURL: originURL,
		Headers:    map[string]string{"X-Token": "abc"},
	})
	if status.Code != http.StatusOK {
		t.Fatalf("got status %d, error %v", status.Code, status.Error)
	}
	if *gotToken != "" {
		t.Fatalf("header sent to the redirect target: X-Token %q", *gotToken)
	}
}
