package dynglance

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

const homeAssistantTestToken = "test-token-value"

func newHomeAssistantTestServer(t *testing.T, states map[string]string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+homeAssistantTestToken {
			http.Error(w, `{"message":"Unauthorized"}`, http.StatusUnauthorized)
			return
		}
		id, ok := strings.CutPrefix(r.URL.Path, "/api/states/")
		if !ok || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		body, ok := states[id]
		switch {
		case !ok:
			http.Error(w, `{"message":"Entity not found."}`, http.StatusNotFound)
		case body == "500":
			http.Error(w, "boom", http.StatusInternalServerError)
		default:
			w.Write([]byte(body))
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func newHomeAssistantTestWidget(t *testing.T, config string) *homeAssistantWidget {
	t.Helper()
	var list widgets
	if err := yaml.Unmarshal([]byte(config), &list); err != nil {
		t.Fatalf("parsing config: %v", err)
	}
	widget := list[0].(*homeAssistantWidget)
	if err := widget.initialize(); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	return widget
}

func TestHomeAssistantWidgetShowsStates(t *testing.T) {
	server := newHomeAssistantTestServer(t, map[string]string{
		"sensor.living_room":  `{"entity_id":"sensor.living_room","state":"25.3888888888889","attributes":{"friendly_name":"Living Room","unit_of_measurement":"°C"}}`,
		"sensor.humidity":     `{"entity_id":"sensor.humidity","state":"48.25","attributes":{"friendly_name":"Humidity","unit_of_measurement":"%"}}`,
		"light.porch":         `{"entity_id":"light.porch","state":"unavailable","attributes":{"friendly_name":"Porch"}}`,
		"sensor.outside":      `{"entity_id":"sensor.outside","state":"unknown","attributes":{"friendly_name":"Outside"}}`,
		"person.sean":         `{"entity_id":"person.sean","state":"not_home","attributes":{"friendly_name":"Sean"}}`,
		"climate.hall":        `{"entity_id":"climate.hall","state":"heat","attributes":{"friendly_name":"Hall","current_temperature":21.456}}`,
		"sensor.power":        `{"entity_id":"sensor.power","state":"1234.5678","attributes":{"unit_of_measurement":"W"}}`,
		"sensor.no_attribute": `{"entity_id":"sensor.no_attribute","state":"5","attributes":{}}`,
	})

	widget := newHomeAssistantTestWidget(t, `
- type: home-assistant
  url: `+server.URL+`/
  token: `+homeAssistantTestToken+`
  entities:
    - entity: sensor.living_room
    - entity: sensor.humidity
      name: Bathroom
    - entity: light.porch
    - entity: sensor.outside
    - entity: person.sean
    - entity: climate.hall
      attribute: current_temperature
      unit: °C
      precision: 1
    - entity: sensor.power
      precision: 0
      unit: watts
    - entity: sensor.no_attribute
      attribute: battery
    - entity: sensor.missing
`)

	widget.update(context.Background())

	if widget.Error != nil || widget.Notice != nil {
		t.Fatalf("unexpected error %v, notice %v", widget.Error, widget.Notice)
	}

	want := []struct{ name, value, class string }{
		{"Living Room", "25.39 °C", ""},
		{"Bathroom", "48.25 %", ""},
		{"Porch", "Unavailable", "color-negative"},
		{"Outside", "Unknown", "color-subdue"},
		{"Sean", "Not home", ""},
		{"Hall", "21.5 °C", ""},
		{"sensor.power", "1235 watts", ""},
		{"sensor.no_attribute", "Unknown", "color-subdue"},
		{"sensor.missing", "Not found", "color-negative"},
	}
	for i, w := range want {
		got := widget.Entities[i]
		if got.DisplayName != w.name || got.Value != w.value || got.ValueClass != w.class {
			t.Errorf("entity %d: got (%q, %q, %q), want (%q, %q, %q)", i, got.DisplayName, got.Value, got.ValueClass, w.name, w.value, w.class)
		}
	}

	html := string(widget.Render())
	if !strings.Contains(html, "25.39 °C") || !strings.Contains(html, "Unavailable") {
		t.Fatalf("rendered widget is missing states:\n%s", html)
	}
	if strings.Contains(html, homeAssistantTestToken) {
		t.Fatal("rendered widget contains the token")
	}
}

func TestHomeAssistantWidgetGridStyle(t *testing.T) {
	server := newHomeAssistantTestServer(t, map[string]string{
		"sensor.a": `{"state":"7","attributes":{"friendly_name":"Seven"}}`,
	})

	widget := newHomeAssistantTestWidget(t, `
- type: home-assistant
  url: `+server.URL+`
  token: `+homeAssistantTestToken+`
  style: grid
  entities:
    - entity: sensor.a
`)

	widget.update(context.Background())

	html := string(widget.Render())
	if widget.Error != nil || !strings.Contains(html, "dynamic-columns") || !strings.Contains(html, "Seven") {
		t.Fatalf("grid render failed (error %v):\n%s", widget.Error, html)
	}
}

func TestHomeAssistantWidgetRejectedToken(t *testing.T) {
	server := newHomeAssistantTestServer(t, map[string]string{
		"sensor.a": `{"state":"1","attributes":{}}`,
	})

	widget := newHomeAssistantTestWidget(t, `
- type: home-assistant
  url: `+server.URL+`
  token: wrong-token
  entities:
    - entity: sensor.a
`)

	widget.update(context.Background())

	if !errors.Is(widget.Error, errHomeAssistantUnauthorized) {
		t.Fatalf("got error %v, want the 401 error", widget.Error)
	}
	if widget.Entities[0].Value != "" {
		t.Fatalf("entity was filled in despite the 401: %q", widget.Entities[0].Value)
	}
	if strings.Contains(widget.Error.Error(), "wrong-token") {
		t.Fatal("error message contains the token")
	}
}

func TestHomeAssistantWidgetRejectedTokenStopsRequests(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, `{"message":"Unauthorized"}`, http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)

	widget := newHomeAssistantTestWidget(t, `
- type: home-assistant
  url: `+server.URL+`
  token: revoked-token
  entities:
    - entity: sensor.a
    - entity: sensor.b
    - entity: sensor.c
`)

	widget.update(context.Background())
	widget.update(context.Background())

	if got := requests.Load(); got != 1 {
		t.Fatalf("sent %d requests with a rejected token, want 1", got)
	}
	if now := time.Now().Add(time.Hour); widget.requiresUpdate(&now) {
		t.Fatal("widget still schedules updates after the token was rejected")
	}
	if !errors.Is(widget.Error, errHomeAssistantUnauthorized) {
		t.Fatalf("got error %v, want the 401 error", widget.Error)
	}
}

func TestHomeAssistantWidgetPartialFailure(t *testing.T) {
	server := newHomeAssistantTestServer(t, map[string]string{
		"sensor.a": `{"state":"1","attributes":{}}`,
		"sensor.b": "500",
	})

	widget := newHomeAssistantTestWidget(t, `
- type: home-assistant
  url: `+server.URL+`
  token: `+homeAssistantTestToken+`
  entities:
    - entity: sensor.a
    - entity: sensor.b
`)

	widget.update(context.Background())

	if widget.Error != nil || !errors.Is(widget.Notice, errPartialContent) {
		t.Fatalf("got error %v, notice %v; want a partial content notice", widget.Error, widget.Notice)
	}
	if widget.Entities[0].Value != "1" || widget.Entities[1].Value != "Error" {
		t.Fatalf("got values %q and %q", widget.Entities[0].Value, widget.Entities[1].Value)
	}
}

func TestHomeAssistantWidgetTokenFromEnvironment(t *testing.T) {
	t.Setenv("HA_TOKEN", "from-env")

	widget := newHomeAssistantTestWidget(t, `
- type: home-assistant
  url: http://homeassistant:8123
  entities:
    - entity: sensor.a
`)
	if widget.Token != "from-env" {
		t.Fatalf("got token %q, want the HA_TOKEN value", widget.Token)
	}

	widget = newHomeAssistantTestWidget(t, `
- type: home-assistant
  url: http://homeassistant:8123
  token: from-config
  entities:
    - entity: sensor.a
`)
	if widget.Token != "from-config" {
		t.Fatalf("got token %q, want the configured token", widget.Token)
	}
}

func TestHomeAssistantWidgetConfigValidation(t *testing.T) {
	t.Setenv("HA_TOKEN", "")

	cases := map[string]string{
		"no url":         "token: x\n  entities: [{entity: sensor.a}]",
		"url with /api":  "url: http://ha:8123/api/\n  token: x\n  entities: [{entity: sensor.a}]",
		"bad url scheme": "url: ftp://ha\n  token: x\n  entities: [{entity: sensor.a}]",
		"no token":       "url: http://ha:8123\n  entities: [{entity: sensor.a}]",
		"no entities":    "url: http://ha:8123\n  token: x",
		"path in entity": "url: http://ha:8123\n  token: x\n  entities: [{entity: sensor.a/../../config}]",
		"no domain":      "url: http://ha:8123\n  token: x\n  entities: [{entity: temperature}]",
		"bad precision":  "url: http://ha:8123\n  token: x\n  entities: [{entity: sensor.a, precision: 11}]",
		"bad style":      "url: http://ha:8123\n  token: x\n  style: cards\n  entities: [{entity: sensor.a}]",
	}

	for name, body := range cases {
		var list widgets
		if err := yaml.Unmarshal([]byte("- type: home-assistant\n  "+body), &list); err != nil {
			t.Fatalf("%s: parsing config: %v", name, err)
		}
		if err := list[0].initialize(); err == nil {
			t.Errorf("%s: initialize accepted an invalid config", name)
		}
	}
}

func TestHomeAssistantRound(t *testing.T) {
	precision := func(p int) *int { return &p }

	cases := []struct {
		value     string
		precision *int
		want      string
	}{
		{"25.3888888888889", nil, "25.39"},
		{"20.0000000001", nil, "20"},
		{"86.0", nil, "86.0"},
		{"48.25", nil, "48.25"},
		{"-3.14159", nil, "-3.14"},
		{"42", nil, "42"},
		{"25.3888888888889", precision(1), "25.4"},
		{"25", precision(2), "25.00"},
		{"1234.5678", precision(0), "1235"},
		{"1e5", nil, "1e5"},
		{"2026-12-13T10:00:00+00:00", precision(1), "2026-12-13T10:00:00+00:00"},
		{"on", precision(1), "on"},
	}

	for _, c := range cases {
		if got := homeAssistantRound(c.value, c.precision); got != c.want {
			t.Errorf("homeAssistantRound(%q): got %q, want %q", c.value, got, c.want)
		}
	}
}
