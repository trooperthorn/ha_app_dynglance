package dynglance

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newHostTestHandler(t *testing.T, yaml string) http.Handler {
	t.Helper()
	app := newIngressTestApp(t, yaml)
	return app.requestGuards(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
}

func serveWithHost(h http.Handler, method, host, remoteAddr string, header map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://placeholder/api/widgets/1/action/x", nil)
	r.Host = host
	r.RemoteAddr = remoteAddr
	for k, v := range header {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func TestDNSRebindingRequestIsRefused(t *testing.T) {
	handler := newHostTestHandler(t, "")

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		rec := serveWithHost(handler, method, "rebind.attacker.example:8080", "192.168.1.20:5000", map[string]string{
			"Origin": "http://rebind.attacker.example:8080",
		})
		if rec.Code != http.StatusMisdirectedRequest {
			t.Errorf("%s with attacker Host: got %d, want %d", method, rec.Code, http.StatusMisdirectedRequest)
		}
	}
}

func TestHostAllowlist(t *testing.T) {
	// Built by hand because newApplication would contact the OIDC issuer.
	app := &application{}
	app.Config.Server.BaseURL = "https://Dash.Example.com/dynglance"
	app.Config.Server.AllowedHosts = []string{"home.example.org", " other.example.net:8443 ", ""}
	app.Config.Auth.OIDC = &oidcConfig{RedirectURL: "https://sso.example.io/api/oidc/callback"}
	if err := app.initAllowedHosts(); err != nil {
		t.Fatal(err)
	}
	handler := app.requestGuards(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	cases := []struct {
		host string
		want int
	}{
		{"192.168.1.10:8080", http.StatusNoContent},
		{"192.168.1.10", http.StatusNoContent},
		{"[::1]:8080", http.StatusNoContent},
		{"[fd00::5]", http.StatusNoContent},
		{"localhost:8080", http.StatusNoContent},
		{"LOCALHOST", http.StatusNoContent},
		{"homeassistant:8080", http.StatusNoContent},
		{"a0d7b954-dynglance:8080", http.StatusNoContent},
		{"homeassistant.local:8080", http.StatusNoContent},
		{"homeassistant.local.:8080", http.StatusNoContent},
		{"dash.lan", http.StatusNoContent},
		{"dash.home.arpa", http.StatusNoContent},
		{"dash.internal:8080", http.StatusNoContent},
		{"dash.example.com", http.StatusNoContent},
		{"sso.example.io:443", http.StatusNoContent},
		{"home.example.org:8080", http.StatusNoContent},
		{"other.example.net", http.StatusNoContent},
		{"", http.StatusNoContent},
		{"evil.example", http.StatusMisdirectedRequest},
		{"evil.example:8080", http.StatusMisdirectedRequest},
		{"dash.example.com.evil.example", http.StatusMisdirectedRequest},
		{"evil-local.example", http.StatusMisdirectedRequest},
		{"evil.lan.example", http.StatusMisdirectedRequest},
		{"sub.home.example.org", http.StatusMisdirectedRequest},
		{"127.0.0.1.nip.io", http.StatusMisdirectedRequest},
	}

	for _, c := range cases {
		t.Run(c.host, func(t *testing.T) {
			rec := serveWithHost(handler, http.MethodGet, c.host, "192.168.1.20:5000", nil)
			if rec.Code != c.want {
				t.Fatalf("got %d, want %d", rec.Code, c.want)
			}
		})
	}
}

func TestHostAllowlistRefusalTellsAdminWhatToAdd(t *testing.T) {
	handler := newHostTestHandler(t, "")
	rec := serveWithHost(handler, http.MethodGet, "Dash.Example.com:8080", "192.168.1.20:5000", nil)

	if rec.Code != http.StatusMisdirectedRequest {
		t.Fatalf("got %d, want %d", rec.Code, http.StatusMisdirectedRequest)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("Content-Type = %q", ct)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "server.allowed-hosts") || !strings.Contains(body, "    - dash.example.com") {
		t.Errorf("body does not name the entry to add:\n%s", body)
	}
}

func TestHostAllowlistIngressBypass(t *testing.T) {
	handler := newHostTestHandler(t, "")
	ingress := map[string]string{ingressPathHeader: "/api/hassio_ingress/abc123"}

	if rec := serveWithHost(handler, http.MethodGet, "ha.example.com", "172.30.32.2:41000", ingress); rec.Code != http.StatusNoContent {
		t.Errorf("Ingress request: got %d, want %d", rec.Code, http.StatusNoContent)
	}
	if rec := serveWithHost(handler, http.MethodGet, "ha.example.com", "172.30.32.2:41000", nil); rec.Code != http.StatusMisdirectedRequest {
		t.Errorf("Supervisor address without X-Ingress-Path: got %d, want %d", rec.Code, http.StatusMisdirectedRequest)
	}
	if rec := serveWithHost(handler, http.MethodGet, "ha.example.com", "192.168.1.20:5000", ingress); rec.Code != http.StatusMisdirectedRequest {
		t.Errorf("forged X-Ingress-Path on the direct port: got %d, want %d", rec.Code, http.StatusMisdirectedRequest)
	}
}

func TestHostAllowlistWildcard(t *testing.T) {
	handler := newHostTestHandler(t, `
server:
  allowed-hosts: ["*"]
`)
	if rec := serveWithHost(handler, http.MethodGet, "anything.example.com", "192.168.1.20:5000", nil); rec.Code != http.StatusNoContent {
		t.Errorf("got %d, want %d", rec.Code, http.StatusNoContent)
	}
}

func TestAllowedHostsRejectsURLs(t *testing.T) {
	cfg, err := newConfigFromYAML([]byte(`
server:
  allowed-hosts:
    - https://dash.example.com
pages:
  - name: Home
    columns:
      - size: full
        widgets: []
`))
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	if _, err := newApplication(cfg); err == nil || !strings.Contains(err.Error(), "allowed-hosts") {
		t.Fatalf("URL entry accepted, err = %v", err)
	}
}

func TestRejectedHostLoggedOncePerName(t *testing.T) {
	defaultLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(defaultLogger) })

	app := &application{}
	for i := 0; i < 3; i++ {
		app.logRejectedHost("evil.example")
	}
	if len(app.rejectedHosts) != 1 {
		t.Fatalf("rejectedHosts = %v", app.rejectedHosts)
	}
	for i := 0; i < maxLoggedRejectedHosts*2; i++ {
		app.logRejectedHost(fmt.Sprintf("h%d.example", i))
	}
	if len(app.rejectedHosts) != maxLoggedRejectedHosts {
		t.Fatalf("rejectedHosts grew to %d, want cap %d", len(app.rejectedHosts), maxLoggedRejectedHosts)
	}
}
