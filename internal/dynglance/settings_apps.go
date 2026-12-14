package dynglance

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"time"

	"gopkg.in/yaml.v3"
)

// The Supervisor's address inside the app network.
const supervisorURL = "http://supervisor"

// supervisorHTTPClient carries the Supervisor token, so unlike defaultHTTPClient it never
// sends a request through an HTTP_PROXY from the environment.
var supervisorHTTPClient = &http.Client{Timeout: 10 * time.Second}

var appSlugPattern = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)

type discoveredApp struct {
	Name            string `json:"name"`
	Slug            string `json:"slug"`
	State           string `json:"state"`
	UpdateAvailable bool   `json:"updateAvailable"`
	URL             string `json:"url"`
}

type supervisorInfoJson struct {
	Data struct {
		// Deprecated in the Supervisor API, with no removal date; GET /addons needs the
		// manager role. See docs/decisions.md ("Settings adds your Home Assistant apps").
		Addons *[]struct {
			Name            string `json:"name"`
			Slug            string `json:"slug"`
			State           string `json:"state"`
			UpdateAvailable bool   `json:"update_available"`
		} `json:"addons"`
	} `json:"data"`
}

// discoverApps lists the installed apps from /supervisor/info, which the default hassio_role
// may read. The error is meant for the Settings page.
func discoverApps(ctx context.Context) ([]discoveredApp, int, error) {
	token := os.Getenv("SUPERVISOR_TOKEN")
	if token == "" {
		return nil, http.StatusBadRequest, fmt.Errorf("listing apps works only when DynGlance runs as a Home Assistant app")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, supervisorURL+"/supervisor/info", nil)
	if err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("could not build the request")
	}
	request.Header.Set("Authorization", "Bearer "+token)
	status, _, body, err := doRequestReadAll(supervisorHTTPClient, request)
	if err != nil {
		slog.Warn("Listing the Home Assistant apps failed", "error", err)
		return nil, http.StatusBadGateway, fmt.Errorf("could not reach the Supervisor: %s", redactTestError(err.Error(), []string{token}))
	}
	if status != http.StatusOK {
		slog.Warn("Listing the Home Assistant apps failed", "status", status)
		return nil, http.StatusBadGateway, fmt.Errorf("the Supervisor answered HTTP %d; the app needs the hassio_api permission, which it has from this version on, so restart the app after updating", status)
	}
	var info supervisorInfoJson
	if err := json.Unmarshal(body, &info); err != nil {
		return nil, http.StatusBadGateway, fmt.Errorf("could not read the Supervisor's answer")
	}
	if info.Data.Addons == nil {
		return nil, http.StatusBadGateway, fmt.Errorf("this Supervisor no longer lists apps in /supervisor/info, so DynGlance can't find them; add links to your apps by hand")
	}
	apps := []discoveredApp{}
	for _, a := range *info.Data.Addons {
		if !appSlugPattern.MatchString(a.Slug) {
			continue
		}
		apps = append(apps, discoveredApp{
			Name:            cmp.Or(a.Name, a.Slug),
			Slug:            a.Slug,
			State:           a.State,
			UpdateAvailable: a.UpdateAvailable,
			URL:             "https://my.home-assistant.io/redirect/supervisor_app/?app=" + url.QueryEscape(a.Slug),
		})
	}
	slices.SortFunc(apps, func(a, b discoveredApp) int { return cmp.Compare(a.Name, b.Name) })
	return apps, http.StatusOK, nil
}

// escapeConfigVariables keeps ${...} in text from another source literal when the config loads.
func escapeConfigVariables(text string) string {
	return configVariablePattern.ReplaceAllStringFunc(text, func(match string) string {
		if match[0] == '\\' {
			return match
		}
		return `\` + match
	})
}

// appsBookmarksWidget is a bookmarks widget with a link to the page of each app.
func appsBookmarksWidget(apps []discoveredApp) builderWidget {
	str := func(value string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value} }
	links := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, a := range apps {
		links.Content = append(links.Content, &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
			str("title"), str(escapeConfigVariables(a.Name)),
			str("url"), str(a.URL),
			str("icon"), str("mdi:puzzle"),
		}})
	}
	group := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{str("links"), links}}
	groups := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{group}}
	return builderWidget{Fields: []builderField{
		{K: "type", V: nodeToBuilderValue(str("bookmarks"))},
		{K: "title", V: nodeToBuilderValue(str("Apps"))},
		{K: "groups", V: nodeToBuilderValue(groups)},
	}}
}

type appsResponse struct {
	Apps   []discoveredApp `json:"apps,omitempty"`
	Widget *builderWidget  `json:"widget,omitempty"`
	Error  string          `json:"error,omitempty"`
}

func (a *application) handleSettingsAppsList(w http.ResponseWriter, r *http.Request, _ *settingsEditor) {
	apps, status, err := discoverApps(r.Context())
	if err != nil {
		writeSettingsJSON(w, status, appsResponse{Error: "Couldn't list your apps: " + err.Error()})
		return
	}
	writeSettingsJSON(w, http.StatusOK, appsResponse{Apps: apps})
}

// handleSettingsAppsAdd builds the widget from a fresh list, so only installed apps, with the
// Supervisor's own names, reach ui/pages.yml.
func (a *application) handleSettingsAppsAdd(w http.ResponseWriter, r *http.Request, editor *settingsEditor) {
	var req struct {
		Slugs []string `json:"slugs"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeSettingsJSON(w, http.StatusBadRequest, appsResponse{Error: "Bad request"})
		return
	}
	apps, status, err := discoverApps(r.Context())
	if err != nil {
		writeSettingsJSON(w, status, appsResponse{Error: "Couldn't list your apps: " + err.Error()})
		return
	}
	picked := slices.DeleteFunc(apps, func(app discoveredApp) bool { return !slices.Contains(req.Slugs, app.Slug) })
	if len(picked) == 0 {
		writeSettingsJSON(w, http.StatusBadRequest, appsResponse{Error: "Pick at least one installed app."})
		return
	}
	widget := appsBookmarksWidget(picked)
	slog.Info("Settings added Home Assistant app links", "user", editor.Name, "apps", len(picked))
	writeSettingsJSON(w, http.StatusOK, appsResponse{Widget: &widget})
}
