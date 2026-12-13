package dynglance

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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

func TestActionsWidgetNeedsLoginOrPageAccess(t *testing.T) {
	t.Setenv("HA_TOKEN", "x")
	auth := func(requireAuth string) string {
		return fmt.Sprintf(`auth:
  secret-key: %s
%s  users:
    admin:
      password: correct-horse-battery
`, base64.StdEncoding.EncodeToString(make([]byte, AUTH_SECRET_KEY_LENGTH)), requireAuth)
	}
	page := func(extra, widget string) string {
		return fmt.Sprintf(`pages:
  - name: Controls
%s    columns:
      - size: full
        widgets:
%s`, extra, widget)
	}
	actions := "          - type: actions\n            url: http://ha:8123\n            actions: [{service: light.toggle}]\n"
	inGroup := "          - type: group\n            widgets:\n              - type: actions\n                url: http://ha:8123\n                actions: [{service: light.toggle}]\n"

	cases := []struct {
		name, config string
		ok           bool
	}{
		{"no auth", page("", actions), false},
		{"no auth, in a group", page("", inGroup), false},
		{"login required", auth("") + page("", actions), true},
		{"login optional", auth("  require-auth: false\n") + page("", actions), false},
		{"login optional, page restricted", auth("  require-auth: false\n") + page("    allowed-users: [admin]\n", inGroup), true},
		{"no actions widget", page("", "          - type: clock\n"), true},
	}
	for _, c := range cases {
		_, err := newConfigFromYAML([]byte(c.config))
		if c.ok && err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if !c.ok && (err == nil || !strings.Contains(err.Error(), "changes things (actions)")) {
			t.Errorf("%s: err = %v, want the actions widget error", c.name, err)
		}
	}
}

func TestDockerControllerNeedsLoginOrPageAccess(t *testing.T) {
	secret := base64.StdEncoding.EncodeToString(make([]byte, AUTH_SECRET_KEY_LENGTH))
	auth := "auth:\n  secret-key: " + secret + "\n  users:\n    admin:\n      password: correct-horse-battery\n"
	page := func(extra, widget string) string {
		return "pages:\n  - name: Docker\n" + extra + "    columns:\n      - size: full\n        widgets:\n" + widget
	}
	controller := "          - type: docker-controller\n"
	inSplit := "          - type: split-column\n            widgets:\n              - type: docker-controller\n"
	readOnly := "          - type: docker-containers\n"

	cases := []struct {
		name, config string
		ok           bool
	}{
		{"open page", page("", controller), false},
		{"open page, in a split column", page("", inSplit), false},
		{"head widget", "pages:\n  - name: Docker\n    head-widgets:\n" + strings.ReplaceAll(controller, "          ", "      ") + "    columns:\n      - size: full\n        widgets: []\n", false},
		{"login required", auth + page("", controller), true},
		{"restricted page", auth + "  require-auth: false\n" + page("    allowed-users: [admin]\n", inSplit), true},
		{"read-only containers widget", page("", readOnly), true},
	}
	for _, c := range cases {
		_, err := newConfigFromYAML([]byte(c.config))
		if c.ok && err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if !c.ok && (err == nil || !strings.Contains(err.Error(), "changes things (docker-controller)")) {
			t.Errorf("%s: err = %v, want the docker-controller error", c.name, err)
		}
	}
}
