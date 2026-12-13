package dynglance

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
)

func TestQuickLaunchURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://nas.local":      "https://nas.local",
		"http://10.0.0.2:8080/x": "http://10.0.0.2:8080/x",
		"/hassio/ingress/abc":    "/hassio/ingress/abc",
		"./apps":                 "./apps",
		"javascript:alert(1)":    "",
		"JavaScript:alert(1)":    "",
		"data:text/html,x":       "",
		"smb://nas/share":        "",
		"https://":               "",
		"  ":                     "",
	} {
		if got := quickLaunchURL(raw); got != want {
			t.Errorf("quickLaunchURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

const quickLaunchTestConfig = `server:
  port: 8080
auth:
  secret-key: %s
  require-auth: false
  users:
    admin:
      password: correct-horse-battery
pages:
  - name: Home
    columns:
      - size: full
        widgets:
          - type: bookmarks
            groups:
              - title: Media
                links:
                  - title: Jellyfin
                    url: http://jellyfin.local:8096
                    description: Films
                  - title: Sneaky
                    url: javascript:alert(1)
                  - title: Local add-on
                    url: /hassio/ingress/abc
                    same-tab: true
          - type: group
            widgets:
              - type: monitor
                sites:
                  - title: NAS
                    url: https://nas.local
                  - title: SSH
                    url: tcp://nas.local:22
          - type: docker-containers
            sock-path: tcp://127.0.0.1:1
  - name: Hidden
    hide-from-navigation: true
    columns:
      - size: full
        widgets:
          - type: bookmarks
            groups:
              - links:
                  - title: Router
                    url: http://192.168.1.1
  - name: Admin only
    allowed-users: [admin]
    columns:
      - size: full
        widgets:
          - type: bookmarks
            groups:
              - links:
                  - title: Proxmox
                    url: https://pve.local:8006
`

func TestQuickLaunchItems(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "dynglance.yml")
	writeSettingsTestFile(t, configPath, fmt.Sprintf(quickLaunchTestConfig, base64.StdEncoding.EncodeToString(make([]byte, AUTH_SECRET_KEY_LENGTH))))
	cfg, err := loadTestConfig(t, configPath)
	if err != nil {
		t.Fatal(err)
	}
	app, err := newApplication(cfg)
	if err != nil {
		t.Fatal(err)
	}

	// Containers come from the last update; set them as an update would.
	for _, w := range app.widgetByID {
		if containers, ok := w.(*dockerContainersWidget); ok {
			containers.Containers = dockerContainerList{
				{Name: "grafana", URL: "http://grafana.local:3000", Children: dockerContainerList{{Name: "grafana-db", URL: "http://db.local"}}},
				{Name: "no-link"},
			}
		}
	}

	titles := func(items []quickLaunchItem) []string {
		var out []string
		for _, item := range items {
			out = append(out, item.Kind+":"+item.Title)
		}
		slices.Sort(out)
		return out
	}

	// Signed out: the admin-only page and its bookmark are left out.
	w := httptest.NewRecorder()
	app.handleQuickLaunchRequest(w, httptest.NewRequest("GET", "/api/quick-launch", nil))
	var anonymous []quickLaunchItem
	if err := json.Unmarshal(w.Body.Bytes(), &anonymous); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %v %s", w.Code, err, w.Body.String())
	}
	want := []string{
		"bookmark:Jellyfin", "bookmark:Local add-on", "bookmark:Router",
		"container:grafana", "container:grafana-db",
		"page:Home",
		"site:NAS",
	}
	if got := titles(anonymous); !slices.Equal(got, want) {
		t.Errorf("signed out:\n got %v\nwant %v", got, want)
	}

	for _, item := range anonymous {
		switch item.Title {
		case "Jellyfin":
			if !item.NewTab || item.Detail != "Media Films" || item.Page != "Home" {
				t.Errorf("Jellyfin = %+v", item)
			}
		case "Local add-on":
			if item.NewTab {
				t.Errorf("same-tab bookmark opens a new tab: %+v", item)
			}
		case "Home":
			if item.URL != "./home" {
				t.Errorf("page URL = %q", item.URL)
			}
		}
	}

	admin := app.quickLaunchItems(httptest.NewRequest("GET", "/", nil), &authenticatedUser{Username: "admin"})
	if got := titles(admin); !slices.Contains(got, "bookmark:Proxmox") || !slices.Contains(got, "page:Admin only") {
		t.Errorf("admin is missing the admin-only page: %v", got)
	}
}
