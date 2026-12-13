package dynglance

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIngressSettingsFromEnv(t *testing.T) {
	t.Setenv(ingressPortEnv, "8099")
	t.Setenv(settingsEditorsEnv, " Alice \n\nbob\n")

	got, err := ingressSettingsFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if got.port != 8099 {
		t.Errorf("port = %d, want 8099", got.port)
	}
	if len(got.editors) != 2 {
		t.Errorf("editors = %v, want alice and bob", got.editors)
	}
	for _, name := range []string{"alice", "bob"} {
		if _, ok := got.editors[name]; !ok {
			t.Errorf("editors = %v, missing %q", got.editors, name)
		}
	}

	t.Setenv(ingressPortEnv, "")
	t.Setenv(settingsEditorsEnv, "")
	if got, err := ingressSettingsFromEnv(); err != nil || got.port != 0 || len(got.editors) != 0 {
		t.Errorf("unset env: got %+v, %v; want everything off", got, err)
	}

	for _, bad := range []string{"0", "70000", "http", "-1"} {
		t.Setenv(ingressPortEnv, bad)
		if _, err := ingressSettingsFromEnv(); err == nil {
			t.Errorf("port %q: want an error", bad)
		}
	}
}

func useTestIngressProxy(t *testing.T) {
	t.Helper()
	previous := ingressProxyAddr
	ingressProxyAddr = "127.0.0.1"
	t.Cleanup(func() { ingressProxyAddr = previous })
}

func TestEditorForFailsClosed(t *testing.T) {
	useTestIngressProxy(t)
	settings := ingressSettings{port: 8099, editors: map[string]struct{}{"alice": {}}}

	request := func(viaIngress bool, peer, id, name string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/settings", nil)
		r.RemoteAddr = peer + ":40000"
		if id != "" {
			r.Header.Set(remoteUserIDHeader, id)
		}
		if name != "" {
			r.Header.Set(remoteUserNameHeader, name)
		}
		if viaIngress {
			r = r.WithContext(context.WithValue(r.Context(), ingressListenerKey{}, true))
		}
		return r
	}

	cases := []struct {
		name     string
		settings ingressSettings
		r        *http.Request
		allowed  bool
	}{
		{"editor", settings, request(true, "127.0.0.1", "u1", "alice"), true},
		{"editor in other case", settings, request(true, "127.0.0.1", "u1", "Alice"), true},
		{"not on the list", settings, request(true, "127.0.0.1", "u2", "mallory"), false},
		{"direct port", settings, request(false, "127.0.0.1", "u1", "alice"), false},
		{"other peer", settings, request(true, "10.0.0.5", "u1", "alice"), false},
		{"no user id", settings, request(true, "127.0.0.1", "", "alice"), false},
		{"no user name", settings, request(true, "127.0.0.1", "u1", ""), false},
		{"settings off", ingressSettings{port: 8099, editors: map[string]struct{}{}}, request(true, "127.0.0.1", "u1", "alice"), false},
	}
	for _, c := range cases {
		if got := c.settings.editorFor(c.r) != nil; got != c.allowed {
			t.Errorf("%s: allowed = %v, want %v", c.name, got, c.allowed)
		}
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

const settingsTestConfig = `
server:
  host: 127.0.0.1
  port: %d
pages:
  - name: Home
    columns:
      - size: full
        widgets: []
`

type testResponse struct {
	status int
	body   string
}

func getWithUser(t *testing.T, port int, path, userName string) testResponse {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
	if err != nil {
		t.Fatal(err)
	}
	if userName != "" {
		req.Header.Set(remoteUserIDHeader, "id-"+userName)
		req.Header.Set(remoteUserNameHeader, userName)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return testResponse{status: -1, body: err.Error()}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return testResponse{status: resp.StatusCode, body: string(body)}
}

func waitFor(t *testing.T, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestSettingsOnlyOnIngressForEditors(t *testing.T) {
	useTestIngressProxy(t)
	directPort, ingressPort := freePort(t), freePort(t)

	cfg, err := newConfigFromYAML([]byte(fmt.Sprintf(settingsTestConfig, directPort)))
	if err != nil {
		t.Fatal(err)
	}
	app, err := newApplication(cfg)
	if err != nil {
		t.Fatal(err)
	}
	app.ConfigPath = "dynglance.yml"
	app.ingress = ingressSettings{port: ingressPort, editors: map[string]struct{}{"alice": {}}}
	app.configStatus = &configLoadStatus{}
	app.configStatus.loaded(time.Now())

	start, stop := app.server()
	go start()
	t.Cleanup(func() { stop() })
	waitFor(t, "both listeners", func() bool {
		return getWithUser(t, directPort, "/api/healthz", "").status == http.StatusOK &&
			getWithUser(t, ingressPort, "/api/healthz", "").status == http.StatusOK
	})

	if got := getWithUser(t, directPort, "/settings", "alice"); got.status != http.StatusNotFound {
		t.Errorf("direct port /settings: status %d, want 404", got.status)
	}
	if got := getWithUser(t, ingressPort, "/settings", "bob"); got.status != http.StatusNotFound {
		t.Errorf("Ingress /settings for a non-editor: status %d, want 404", got.status)
	}
	if got := getWithUser(t, ingressPort, "/settings", ""); got.status != http.StatusNotFound {
		t.Errorf("Ingress /settings without user headers: status %d, want 404", got.status)
	}

	got := getWithUser(t, ingressPort, "/settings", "alice")
	if got.status != http.StatusOK || !strings.Contains(got.body, "Signed in through Home Assistant as alice") {
		t.Fatalf("Ingress /settings for an editor: status %d, body %.300q", got.status, got.body)
	}

	if got := getWithUser(t, ingressPort, "/", "alice"); !strings.Contains(got.body, `/settings" class="nav-item"`) {
		t.Errorf("editor's dashboard has no Settings link")
	}
	if got := getWithUser(t, ingressPort, "/", "bob"); strings.Contains(got.body, `/settings" class="nav-item"`) {
		t.Errorf("non-editor's dashboard shows the Settings link")
	}
	if got := getWithUser(t, directPort, "/", "alice"); strings.Contains(got.body, `/settings" class="nav-item"`) {
		t.Errorf("direct port dashboard shows the Settings link")
	}

	app.configStatus.failed(time.Now(), errors.New("dynglance.yml line 7: unknown widget type"))
	if got := getWithUser(t, ingressPort, "/", "alice"); !strings.Contains(got.body, "unknown widget type") {
		t.Errorf("editor's dashboard has no banner for the failed reload")
	}
	if got := getWithUser(t, ingressPort, "/", "bob"); strings.Contains(got.body, "unknown widget type") {
		t.Errorf("non-editor sees the failed reload")
	}
	if got := getWithUser(t, ingressPort, "/settings", "alice"); !strings.Contains(got.body, "unknown widget type") {
		t.Errorf("Settings does not show the failed reload")
	}
}

func TestIngressPortRefusesOtherPeers(t *testing.T) {
	// The Supervisor address is left as it is, so a request from 127.0.0.1 is "another peer".
	handler := onlyFromIngressProxy(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("handler reached")
	}))
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "127.0.0.1:40000"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("status %d, want 403", w.Code)
	}
}

func TestRecoveryModeUntilConfigIsFixed(t *testing.T) {
	useTestIngressProxy(t)
	directPort, ingressPort := freePort(t), freePort(t)
	t.Setenv(ingressPortEnv, fmt.Sprint(ingressPort))
	t.Setenv(settingsEditorsEnv, "alice")

	dir := t.TempDir()
	configPath := filepath.Join(dir, "dynglance.yml")
	broken := strings.Replace(fmt.Sprintf(settingsTestConfig, directPort),
		"widgets: []", "widgets:\n          - type: no-such-widget", 1)
	if err := os.WriteFile(configPath, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveApp(ctx, configPath) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	waitFor(t, "the recovery page", func() bool {
		return getWithUser(t, ingressPort, "/", "alice").status == http.StatusServiceUnavailable
	})

	editor := getWithUser(t, ingressPort, "/", "alice")
	if !strings.Contains(editor.body, "no-such-widget") {
		t.Errorf("editor's recovery page has no error: %.400q", editor.body)
	}
	other := getWithUser(t, ingressPort, "/", "bob")
	if other.status != http.StatusServiceUnavailable || strings.Contains(other.body, "no-such-widget") {
		t.Errorf("non-editor recovery page: status %d, shows the error: %v", other.status, strings.Contains(other.body, "no-such-widget"))
	}
	if got := getWithUser(t, directPort, "/", ""); got.status != -1 {
		t.Errorf("direct port answers in recovery mode with status %d", got.status)
	}

	if err := os.WriteFile(configPath, []byte(fmt.Sprintf(settingsTestConfig, directPort)), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the dashboard after the fix", func() bool {
		return getWithUser(t, ingressPort, "/", "alice").status == http.StatusOK &&
			getWithUser(t, directPort, "/", "").status == http.StatusOK
	})
}

func TestStartupConfigErrorWithoutIngressStillExits(t *testing.T) {
	t.Setenv(ingressPortEnv, "")
	t.Setenv(settingsEditorsEnv, "")

	configPath := filepath.Join(t.TempDir(), "dynglance.yml")
	if err := os.WriteFile(configPath, []byte("pages: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- serveApp(context.Background(), configPath) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("serveApp kept running with a broken config and no Ingress port")
	}
}
