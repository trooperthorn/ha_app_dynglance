package dynglance

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func useTestSupervisor(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	target, _ := url.Parse(server.URL)
	previous := supervisorHTTPClient
	supervisorHTTPClient = &http.Client{Transport: rewriteToServerTransport{target: target}, Timeout: 5 * time.Second}
	t.Cleanup(func() { supervisorHTTPClient = previous })
}

const supervisorInfoBody = `{"result":"ok","data":{"version":"2026.12.0","addons":[
	{"name":"Zeta","slug":"core_zeta","state":"started","update_available":true,"version":"1.0","repository":"core","icon":true},
	{"name":"Alpha app","slug":"a0d7b954_alpha","state":"stopped","update_available":false},
	{"name":"Odd ${secret:pihole} \"name\"","slug":"local_odd","state":"started"},
	{"name":"Bad slug","slug":"../etc","state":"started"}
]}}`

type appsResult struct {
	Apps   []discoveredApp `json:"apps"`
	Widget builderWidget   `json:"widget"`
	Error  string          `json:"error"`
}

func callApps(t *testing.T, app *application, method, body string) (int, appsResult) {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if method == http.MethodGet {
		app.handleSettingsAppsList(w, r, &settingsEditor{Name: "alice"})
	} else {
		app.handleSettingsAppsAdd(w, r, &settingsEditor{Name: "alice"})
	}
	var out appsResult
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%v: %s", err, w.Body.String())
	}
	return w.Code, out
}

func TestSettingsAppsNeedsTheSupervisor(t *testing.T) {
	app, _ := newLocaleTestApp(t)
	t.Setenv("SUPERVISOR_TOKEN", "")
	if status, out := callApps(t, app, http.MethodGet, ""); status != http.StatusBadRequest || !strings.Contains(out.Error, "Home Assistant app") {
		t.Errorf("%d %+v", status, out)
	}
}

func TestSettingsAppsList(t *testing.T) {
	app, _ := newLocaleTestApp(t)
	t.Setenv("SUPERVISOR_TOKEN", "sv-token")
	useTestSupervisor(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/supervisor/info" || r.Header.Get("Authorization") != "Bearer sv-token" {
			http.Error(w, `{"result":"error","message":"forbidden"}`, http.StatusForbidden)
			return
		}
		w.Write([]byte(supervisorInfoBody))
	})

	status, out := callApps(t, app, http.MethodGet, "")
	if status != http.StatusOK || out.Error != "" {
		t.Fatalf("%d %+v", status, out)
	}
	names := []string{}
	for _, a := range out.Apps {
		names = append(names, a.Name)
	}
	if strings.Join(names, "|") != `Alpha app|Odd ${secret:pihole} "name"|Zeta` {
		t.Errorf("apps not sorted or bad slug kept: %q", names)
	}
	zeta := out.Apps[2]
	if zeta.Slug != "core_zeta" || zeta.State != "started" || !zeta.UpdateAvailable {
		t.Errorf("zeta = %+v", zeta)
	}
	if zeta.URL != "https://my.home-assistant.io/redirect/supervisor_app/?app=core_zeta" {
		t.Errorf("url = %q", zeta.URL)
	}
}

func TestSettingsAppsErrors(t *testing.T) {
	app, _ := newLocaleTestApp(t)
	t.Setenv("SUPERVISOR_TOKEN", "sv-token")
	body := ""
	code := http.StatusForbidden
	useTestSupervisor(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		w.Write([]byte(body))
	})

	status, out := callApps(t, app, http.MethodGet, "")
	if status != http.StatusBadGateway || !strings.Contains(out.Error, "403") || !strings.Contains(out.Error, "hassio_api") || strings.Contains(out.Error, "sv-token") {
		t.Errorf("forbidden: %d %+v", status, out)
	}

	code, body = http.StatusOK, `{"result":"ok","data":{"version":"2027.6.0"}}`
	if status, out := callApps(t, app, http.MethodGet, ""); status != http.StatusBadGateway || !strings.Contains(out.Error, "no longer lists") {
		t.Errorf("without addons: %d %+v", status, out)
	}
}

func TestSettingsAppsAddBuildsBookmarks(t *testing.T) {
	app, _ := newLocaleTestApp(t)
	t.Setenv("SUPERVISOR_TOKEN", "sv-token")
	useTestSupervisor(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(supervisorInfoBody)) })

	status, out := callApps(t, app, http.MethodPost, `{"slugs":["core_zeta","local_odd","not_installed"]}`)
	if status != http.StatusOK || out.Error != "" {
		t.Fatalf("%d %+v", status, out)
	}
	if builderFieldValue(out.Widget.Fields, "type") != "bookmarks" || builderFieldValue(out.Widget.Fields, "title") != "Apps" {
		t.Errorf("widget = %+v", out.Widget.Fields)
	}

	// Through Save's own writer and a full config load, the odd name stays text.
	page := builderPage{
		Fields:  []builderField{{K: "name", V: builderValue{S: ptr("Apps"), T: "str"}}},
		Columns: []builderColumn{{Fields: []builderField{{K: "size", V: builderValue{S: ptr("full"), T: "str"}}}, Widgets: []builderWidget{out.Widget}}},
	}
	text, err := builderToUIPages([]builderPage{page})
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Pages []struct {
			Columns []struct {
				Widgets []struct {
					Groups []struct {
						Links []struct {
							Title string `yaml:"title"`
							URL   string `yaml:"url"`
						} `yaml:"links"`
					} `yaml:"groups"`
				} `yaml:"widgets"`
			} `yaml:"columns"`
		} `yaml:"pages"`
	}
	if err := parseConfigVariables(text, &parsed); err != nil {
		t.Fatalf("%v\n%s", err, text)
	}
	links := parsed.Pages[0].Columns[0].Widgets[0].Groups[0].Links
	// In name order, like the list; the odd name stays text.
	if len(links) != 2 || links[0].Title != `Odd ${secret:pihole} "name"` || links[1].Title != "Zeta" {
		t.Errorf("links = %+v\n%s", links, text)
	}
	if links[0].URL != "https://my.home-assistant.io/redirect/supervisor_app/?app=local_odd" {
		t.Errorf("url = %q", links[0].URL)
	}

	if status, out := callApps(t, app, http.MethodPost, `{"slugs":["not_installed"]}`); status != http.StatusBadRequest || out.Error == "" {
		t.Errorf("nothing picked: %d %+v", status, out)
	}
}
