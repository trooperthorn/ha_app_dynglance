package dynglance

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"gopkg.in/yaml.v3"
)

var cameraTestJPEG = []byte("\xff\xd8\xff\xe0fake-jpeg")

// newCameraTestServer answers camera_proxy like Home Assistant. Entities named in replies get
// that status and content type instead of a JPEG.
func newCameraTestServer(t *testing.T, hits *atomic.Int32, replies map[string][2]string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+homeAssistantTestToken {
			http.Error(w, "401: Unauthorized", http.StatusUnauthorized)
			return
		}
		entity, ok := strings.CutPrefix(r.URL.Path, "/api/camera_proxy/")
		if !ok {
			http.NotFound(w, r)
			return
		}
		if reply, ok := replies[entity]; ok {
			w.Header().Set("Content-Type", reply[1])
			var status int
			fmt.Sscan(reply[0], &status)
			w.WriteHeader(status)
			w.Write([]byte("<svg onload=alert(1)>"))
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(cameraTestJPEG)
	}))
	t.Cleanup(server.Close)
	return server
}

func newCameraTestWidget(t *testing.T, config string) *cameraWidget {
	t.Helper()
	var list widgets
	if err := yaml.Unmarshal([]byte(config), &list); err != nil {
		t.Fatalf("parsing config: %v", err)
	}
	widget := list[0].(*cameraWidget)
	if err := widget.initialize(); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	return widget
}

func getSnapshot(widget *cameraWidget, index string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	widget.serveSnapshot(w, httptest.NewRequest("GET", "/", nil), index)
	return w
}

func TestCameraWidgetServesSnapshots(t *testing.T) {
	var hits atomic.Int32
	server := newCameraTestServer(t, &hits, map[string][2]string{
		"camera.svg":  {"200", "image/svg+xml"},
		"camera.html": {"200", "text/html"},
		"camera.down": {"500", "text/plain"},
	})
	widget := newCameraTestWidget(t, fmt.Sprintf(`
- type: camera
  url: %s
  token: %s
  cameras:
    - entity: camera.front_door
      name: Front door
    - entity: camera.svg
    - entity: camera.html
    - entity: camera.down
`, server.URL, homeAssistantTestToken))

	w := getSnapshot(widget, "0")
	if w.Code != http.StatusOK || w.Body.String() != string(cameraTestJPEG) {
		t.Fatalf("snapshot: %d %q", w.Code, w.Body.String())
	}
	for header, want := range map[string]string{
		"Content-Type":           "image/jpeg",
		"Cache-Control":          "no-store",
		"X-Content-Type-Options": "nosniff",
	} {
		if got := w.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}

	// A second request right away is answered from the reused snapshot.
	getSnapshot(widget, "0")
	if hits.Load() != 1 {
		t.Errorf("upstream hits = %d, want 1", hits.Load())
	}

	for _, index := range []string{"1", "2", "3"} {
		if w := getSnapshot(widget, index); w.Code != http.StatusBadGateway || strings.Contains(w.Body.String(), "svg") {
			t.Errorf("camera %s: %d %q, want 502 without the upstream body", index, w.Code, w.Body.String())
		}
	}
	for _, index := range []string{"4", "-1", "x", "1e1"} {
		if w := getSnapshot(widget, index); w.Code != http.StatusNotFound {
			t.Errorf("index %q: %d, want 404", index, w.Code)
		}
	}

	if got := widget.Render(); !strings.Contains(string(got), `alt="Front door"`) || !strings.Contains(string(got), "/camera/3") || !strings.Contains(string(got), `data-camera-refresh="10000"`) {
		t.Errorf("render:\n%s", got)
	}
	if strings.Contains(string(widget.Render()), homeAssistantTestToken) {
		t.Error("the token is in the page")
	}
}

func TestCameraWidgetRejectedTokenStopsRequests(t *testing.T) {
	var hits atomic.Int32
	server := newCameraTestServer(t, &hits, nil)
	widget := newCameraTestWidget(t, fmt.Sprintf(`
- type: camera
  url: %s
  token: wrong
  cameras:
    - entity: camera.a
    - entity: camera.b
`, server.URL))

	for _, index := range []string{"0", "1", "0"} {
		if w := getSnapshot(widget, index); w.Code != http.StatusBadGateway {
			t.Errorf("camera %s: %d", index, w.Code)
		}
	}
	if hits.Load() != 1 {
		t.Errorf("upstream hits = %d, want 1: a rejected token must stop requests", hits.Load())
	}
}

func TestCameraWidgetConfigValidation(t *testing.T) {
	t.Setenv("HA_TOKEN", "")
	cases := map[string]string{
		"no url":       "token: x\n  cameras: [{entity: camera.a}]",
		"api url":      "url: http://ha:8123/api\n  token: x\n  cameras: [{entity: camera.a}]",
		"no token":     "url: http://ha:8123\n  cameras: [{entity: camera.a}]",
		"no cameras":   "url: http://ha:8123\n  token: x",
		"not a camera": "url: http://ha:8123\n  token: x\n  cameras: [{entity: sensor.a}]",
		"path":         "url: http://ha:8123\n  token: x\n  cameras: [{entity: camera.a/../b}]",
		"fast refresh": "url: http://ha:8123\n  token: x\n  refresh: 1s\n  cameras: [{entity: camera.a}]",
		"columns":      "url: http://ha:8123\n  token: x\n  columns: 5\n  cameras: [{entity: camera.a}]",
	}
	for name, body := range cases {
		var list widgets
		if err := yaml.Unmarshal([]byte("- type: camera\n  "+body), &list); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := list[0].initialize(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}

	t.Setenv("HA_TOKEN", "from-env")
	widget := newCameraTestWidget(t, "- type: camera\n  url: http://ha:8123/\n  refresh: 30s\n  cameras: [{entity: camera.a}]")
	if widget.Token != "from-env" || widget.URL != "http://ha:8123" || widget.RefreshMillis != 30000 || widget.Columns != 1 {
		t.Errorf("widget = token %q url %q refresh %d columns %d", widget.Token, widget.URL, widget.RefreshMillis, widget.Columns)
	}
}

func TestCameraSnapshotRoute(t *testing.T) {
	var hits atomic.Int32
	server := newCameraTestServer(t, &hits, nil)
	dir := t.TempDir()
	configPath := filepath.Join(dir, "dynglance.yml")
	writeSettingsTestFile(t, configPath, fmt.Sprintf(`server:
  port: 8080
pages:
  - name: Home
    columns:
      - size: full
        widgets:
          - type: camera
            url: %s
            token: %s
            cameras: [{entity: camera.a}]
          - type: clock
`, server.URL, homeAssistantTestToken))
	cfg, err := loadTestConfig(t, configPath)
	if err != nil {
		t.Fatal(err)
	}
	app, err := newApplication(cfg)
	if err != nil {
		t.Fatal(err)
	}

	request := func(widgetID uint64, index string) int {
		r := httptest.NewRequest("GET", "/", nil)
		r.SetPathValue("widget", fmt.Sprint(widgetID))
		r.SetPathValue("index", index)
		w := httptest.NewRecorder()
		app.handleWidgetCameraRequest(w, r)
		return w.Code
	}

	for id, widget := range app.widgetByID {
		switch widget.GetType() {
		case "camera":
			if code := request(id, "0"); code != http.StatusOK {
				t.Errorf("camera: %d", code)
			}
		case "clock":
			if code := request(id, "0"); code != http.StatusNotFound {
				t.Errorf("clock: %d, want 404", code)
			}
		}
	}
	if code := request(999999, "0"); code != http.StatusNotFound {
		t.Errorf("unknown widget: %d", code)
	}
}
