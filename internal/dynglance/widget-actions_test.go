package dynglance

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

type actionsCall struct {
	path string
	body map[string]any
}

// newActionsTestServer answers service calls like Home Assistant and records them.
func newActionsTestServer(t *testing.T, calls chan<- actionsCall, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+homeAssistantTestToken {
			http.Error(w, "401: Unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "bad method", http.StatusMethodNotAllowed)
			return
		}
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		json.Unmarshal(raw, &body)
		switch r.URL.Path {
		case "/api/services/light/broken":
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"message":"extra keys not allowed @ data['brightnes']"}`))
			return
		case "/api/services/nope/nope":
			http.NotFound(w, r)
			return
		}
		calls <- actionsCall{path: r.URL.Path, body: body}
		w.Write([]byte("[]"))
	}))
	t.Cleanup(server.Close)
	return server
}

func newActionsTestWidget(t *testing.T, config string) *actionsWidget {
	t.Helper()
	var list widgets
	if err := yaml.Unmarshal([]byte(config), &list); err != nil {
		t.Fatalf("parsing config: %v", err)
	}
	widget := list[0].(*actionsWidget)
	if err := widget.initialize(); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	return widget
}

func pressAction(widget *actionsWidget, action string) (int, actionsResult) {
	r := httptest.NewRequest("POST", "/", nil)
	r.SetPathValue("action", action)
	w := httptest.NewRecorder()
	widget.handleRequest(w, r)
	var result actionsResult
	json.Unmarshal(w.Body.Bytes(), &result)
	return w.Code, result
}

func TestActionsWidgetCallsConfiguredServices(t *testing.T) {
	calls := make(chan actionsCall, 10)
	var hits atomic.Int32
	server := newActionsTestServer(t, calls, &hits)
	widget := newActionsTestWidget(t, fmt.Sprintf(`
- type: actions
  url: %s
  token: %s
  actions:
    - name: Wake desktop
      service: wake_on_lan.send_magic_packet
      data:
        mac: "aa:bb:cc:dd:ee:ff"
      confirm: true
    - service: light.turn_on
      entity: light.kitchen
      data: {brightness_pct: 40}
    - service: light.broken
    - service: nope.nope
`, server.URL, homeAssistantTestToken))

	if code, result := pressAction(widget, "run/0"); code != http.StatusOK || !result.OK {
		t.Fatalf("run/0: %d %+v", code, result)
	}
	call := <-calls
	if call.path != "/api/services/wake_on_lan/send_magic_packet" || call.body["mac"] != "aa:bb:cc:dd:ee:ff" || len(call.body) != 1 {
		t.Errorf("call = %+v", call)
	}

	pressAction(widget, "run/1")
	call = <-calls
	if call.path != "/api/services/light/turn_on" || call.body["entity_id"] != "light.kitchen" || call.body["brightness_pct"] != float64(40) {
		t.Errorf("call = %+v", call)
	}

	if code, result := pressAction(widget, "run/2"); code != http.StatusBadGateway || !strings.Contains(result.Error, "extra keys not allowed") {
		t.Errorf("run/2: %d %+v", code, result)
	}
	if code, result := pressAction(widget, "run/3"); code != http.StatusBadGateway || !strings.Contains(result.Error, "no service nope.nope") {
		t.Errorf("run/3: %d %+v", code, result)
	}

	for _, action := range []string{"run/4", "run/-1", "run/x", "0", "stop/0", "run/0/extra"} {
		if code, _ := pressAction(widget, action); code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", action, code)
		}
	}

	// A second press inside the cooldown doesn't reach Home Assistant.
	before := hits.Load()
	if code, _ := pressAction(widget, "run/0"); code != http.StatusTooManyRequests {
		t.Errorf("second press: %d, want 429", code)
	}
	if hits.Load() != before {
		t.Error("a press inside the cooldown reached Home Assistant")
	}

	html := string(widget.Render())
	for _, want := range []string{`data-action-index="0"`, `data-action-confirm="Wake desktop?"`, ">Wake desktop<", ">light.kitchen<"} {
		if !strings.Contains(html, want) {
			t.Errorf("render is missing %s:\n%s", want, html)
		}
	}
	for _, leak := range []string{homeAssistantTestToken, "aa:bb:cc", "wake_on_lan"} {
		if strings.Contains(html, leak) {
			t.Errorf("render contains %q", leak)
		}
	}
}

func TestActionsWidgetRejectedTokenStopsRequests(t *testing.T) {
	var hits atomic.Int32
	server := newActionsTestServer(t, make(chan actionsCall, 1), &hits)
	widget := newActionsTestWidget(t, fmt.Sprintf(`
- type: actions
  url: %s
  token: wrong
  actions: [{service: light.toggle}, {service: switch.toggle}]
`, server.URL))

	for _, action := range []string{"run/0", "run/1", "run/0"} {
		widget.Actions[0].lastRun = time.Time{}
		if code, _ := pressAction(widget, action); code != http.StatusBadGateway {
			t.Errorf("%s: %d", action, code)
		}
	}
	if hits.Load() != 1 {
		t.Errorf("hits = %d, want 1", hits.Load())
	}
}

func TestActionsWidgetConfigValidation(t *testing.T) {
	t.Setenv("HA_TOKEN", "x")
	cases := map[string]string{
		"no url":      "actions: [{service: light.toggle}]",
		"no actions":  "url: http://ha:8123",
		"bad service": "url: http://ha:8123\n  actions: [{service: light}]",
		"path":        "url: http://ha:8123\n  actions: [{service: light.toggle/../../x}]",
		"bad entity":  "url: http://ha:8123\n  actions: [{service: light.toggle, entity: Light}]",
		"both":        "url: http://ha:8123\n  actions: [{service: light.toggle, entity: light.a, data: {entity_id: light.b}}]",
	}
	for name, body := range cases {
		var list widgets
		if err := yaml.Unmarshal([]byte("- type: actions\n  "+body), &list); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := list[0].initialize(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// Control widgets load on any page; anyone who may open the page sees them, and only a signed-in
// user (DynGlance login, or a Home Assistant user through Ingress) may use them.
func TestControlWidgetsNeedASignedInUser(t *testing.T) {
	calls := make(chan actionsCall, 10)
	var hits atomic.Int32
	server := newActionsTestServer(t, calls, &hits)
	useTestIngressProxy(t)

	secret := base64.StdEncoding.EncodeToString(make([]byte, AUTH_SECRET_KEY_LENGTH))
	config := fmt.Sprintf(`server:
  port: 8080
auth:
  secret-key: %s
  require-auth: false
  users:
    admin:
      password: correct-horse-battery
pages:
  - name: Controls
    columns:
      - size: full
        widgets:
          - type: group
            widgets:
              - type: actions
                url: %s
                token: %s
                actions: [{service: light.toggle}]
          - type: docker-controller
            sock-path: tcp://127.0.0.1:1
`, secret, server.URL, homeAssistantTestToken)
	configPath := filepath.Join(t.TempDir(), "dynglance.yml")
	writeSettingsTestFile(t, configPath, config)
	cfg, err := loadTestConfig(t, configPath)
	if err != nil {
		t.Fatalf("an open page with control widgets must load: %v", err)
	}
	app, err := newApplication(cfg)
	if err != nil {
		t.Fatal(err)
	}

	var actionsID, dockerID uint64
	for id, w := range app.widgetByID {
		switch w.GetType() {
		case "actions":
			actionsID = id
		case "docker-controller":
			dockerID = id
		}
	}

	press := func(widgetID uint64, action string, prepare func(*http.Request) *http.Request) int {
		r := httptest.NewRequest("POST", "/", nil)
		r.SetPathValue("widget", fmt.Sprint(widgetID))
		r.SetPathValue("action", action)
		if prepare != nil {
			r = prepare(r)
		}
		w := httptest.NewRecorder()
		app.handleWidgetActionRequest(w, r)
		return w.Code
	}
	resetCooldown := func() { app.widgetByID[actionsID].(*actionsWidget).Actions[0].lastRun = time.Time{} }

	// A visitor may open the page but not press.
	if code := press(actionsID, "run/0", nil); code != http.StatusUnauthorized {
		t.Errorf("visitor, actions: %d, want 401", code)
	}
	if code := press(dockerID, "containers/abc123abc123/stop", nil); code != http.StatusUnauthorized {
		t.Errorf("visitor, docker-controller: %d, want 401", code)
	}
	if hits.Load() != 0 {
		t.Fatalf("a visitor's press reached Home Assistant")
	}
	page := httptest.NewRecorder()
	app.handlePageRequest(page, func() *http.Request {
		r := httptest.NewRequest("GET", "/controls", nil)
		r.SetPathValue("page", "controls")
		return r
	}())
	if !strings.Contains(page.Body.String(), "data-controls-locked") {
		t.Error("the page doesn't mark controls as locked for a visitor")
	}

	// Signed in to DynGlance.
	signedIn := func(r *http.Request) *http.Request {
		user := app.Config.Auth.Users["admin"]
		token, err := generateSessionToken(user.usernameHash, app.authSecretKey, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		r.AddCookie(&http.Cookie{Name: AUTH_SESSION_COOKIE_NAME, Value: token})
		return r
	}
	resetCooldown()
	if code := press(actionsID, "run/0", signedIn); code != http.StatusOK {
		t.Errorf("signed in: %d, want 200", code)
	}
	<-calls

	// A Home Assistant user through the sidebar.
	viaIngress := func(r *http.Request) *http.Request {
		r.RemoteAddr = ingressProxyAddr + ":40000"
		r.Header.Set(remoteUserIDHeader, "u1")
		r.Header.Set(remoteUserNameHeader, "alice")
		return r.WithContext(context.WithValue(r.Context(), ingressListenerKey{}, true))
	}
	resetCooldown()
	if code := press(actionsID, "run/0", viaIngress); code != http.StatusOK {
		t.Errorf("Home Assistant user via Ingress: %d, want 200", code)
	}
	<-calls

	// The same headers on the direct port don't count.
	resetCooldown()
	direct := func(r *http.Request) *http.Request {
		r.Header.Set(remoteUserIDHeader, "u1")
		r.Header.Set(remoteUserNameHeader, "alice")
		return r
	}
	if code := press(actionsID, "run/0", direct); code != http.StatusUnauthorized {
		t.Errorf("forged headers on the direct port: %d, want 401", code)
	}
}
