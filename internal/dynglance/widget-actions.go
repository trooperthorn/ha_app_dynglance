package dynglance

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var actionsWidgetTemplate = mustParseTemplate("actions.html", "widget-base.html")

var homeAssistantServicePattern = regexp.MustCompile(`^[a-z0-9_]+\.[a-z0-9_]+$`)

// A double click or an impatient tap sends one call, not several.
const actionsCooldown = time.Second

// The actions widget calls Home Assistant services from buttons. The page only says which
// configured button was pressed; the service and its data come from the config, so a request
// can't call anything else. Config validation keeps it off pages anyone can open
// (actionsWidgetsNeedAccess).
type actionsWidget struct {
	widgetBase    `yaml:",inline"`
	Frameless     bool                `yaml:"frameless"`
	URL           string              `yaml:"url"`
	Token         string              `yaml:"token"`
	AllowInsecure bool                `yaml:"allow-insecure"`
	Actions       []actionsWidgetItem `yaml:"actions"`
	tokenRejected atomic.Bool
}

type actionsWidgetItem struct {
	Name    string          `yaml:"name"`
	Icon    customIconField `yaml:"icon"`
	Service string          `yaml:"service"`
	Entity  string          `yaml:"entity"`
	Data    map[string]any  `yaml:"data"`
	Confirm bool            `yaml:"confirm"`
	body    []byte
	mu      sync.Mutex
	lastRun time.Time
}

func (widget *actionsWidget) initialize() error {
	widget.withTitle("Actions").withError(nil)

	parsed, err := url.Parse(widget.URL)
	if widget.URL == "" || err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return errors.New("url is required and must be an http or https address, e.g. http://homeassistant:8123")
	}
	if strings.HasSuffix(strings.TrimRight(parsed.Path, "/"), "/api") {
		return errors.New("url must be the Home Assistant address without /api, e.g. http://homeassistant:8123")
	}
	widget.URL = strings.TrimRight(widget.URL, "/")

	if widget.Token == "" {
		widget.Token = os.Getenv("HA_TOKEN")
	}
	if widget.Token == "" {
		return errors.New("token is required: set token, or the HA_TOKEN environment variable (the app's home_assistant_token option)")
	}

	if len(widget.Actions) == 0 {
		return errors.New("at least one action is required")
	}
	for i := range widget.Actions {
		action := &widget.Actions[i]
		if !homeAssistantServicePattern.MatchString(action.Service) {
			return fmt.Errorf("action %d: invalid service %q, e.g. light.toggle or wake_on_lan.send_magic_packet", i+1, action.Service)
		}
		if action.Entity != "" && !homeAssistantEntityIDPattern.MatchString(action.Entity) {
			return fmt.Errorf("action %d: invalid entity id %q", i+1, action.Entity)
		}

		data := map[string]any{}
		for key, value := range action.Data {
			data[key] = value
		}
		if action.Entity != "" {
			if _, set := data["entity_id"]; set {
				return fmt.Errorf("action %d: set entity or data.entity_id, not both", i+1)
			}
			data["entity_id"] = action.Entity
		}
		action.body, err = json.Marshal(data)
		if err != nil {
			return fmt.Errorf("action %d: data can't be sent as JSON: %w", i+1, err)
		}

		action.Name = cmp.Or(action.Name, action.Entity, action.Service)
	}

	return nil
}

func (widget *actionsWidget) setProviders(providers *widgetProviders) {
	widget.widgetBase.setProviders(providers)
	if widget.Providers == nil {
		return
	}
	for i := range widget.Actions {
		widget.Actions[i].Icon.prepare(widget.Providers)
	}
}

func (widget *actionsWidget) Render() template.HTML {
	return widget.renderTemplate(widget, actionsWidgetTemplate)
}

type actionsResult struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

func writeActionsResult(w http.ResponseWriter, status int, result actionsResult) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(result)
}

// handleRequest answers POST .../action/run/<index>.
func (widget *actionsWidget) handleRequest(w http.ResponseWriter, r *http.Request) {
	index, found := strings.CutPrefix(r.PathValue("action"), "run/")
	i, err := strconv.Atoi(index)
	if !found || err != nil || i < 0 || i >= len(widget.Actions) {
		writeActionsResult(w, http.StatusNotFound, actionsResult{Error: "no such action"})
		return
	}
	action := &widget.Actions[i]

	// Home Assistant counts every 401 as a failed login and may ban the app's address.
	if widget.tokenRejected.Load() {
		writeActionsResult(w, http.StatusBadGateway, actionsResult{Error: "Home Assistant rejected the token; fix it and reload the config"})
		return
	}

	action.mu.Lock()
	defer action.mu.Unlock()
	if time.Since(action.lastRun) < actionsCooldown {
		writeActionsResult(w, http.StatusTooManyRequests, actionsResult{Error: "Wait a moment before pressing again"})
		return
	}
	action.lastRun = time.Now()

	if err := widget.callService(r, action); err != nil {
		slog.Warn("Action failed", "action", action.Name, "service", action.Service, "error", err)
		writeActionsResult(w, http.StatusBadGateway, actionsResult{Error: err.Error()})
		return
	}
	slog.Info("Action called", "action", action.Name, "service", action.Service)
	writeActionsResult(w, http.StatusOK, actionsResult{OK: true})
}

func (widget *actionsWidget) callService(r *http.Request, action *actionsWidgetItem) error {
	domain, service, _ := strings.Cut(action.Service, ".")
	request, err := http.NewRequestWithContext(r.Context(), http.MethodPost, widget.URL+"/api/services/"+domain+"/"+service, bytes.NewReader(action.body))
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+widget.Token)
	request.Header.Set("Content-Type", "application/json")

	client := ternary(widget.AllowInsecure, defaultInsecureHTTPClient, defaultHTTPClient)
	status, _, body, err := doRequestReadAll(client, request)
	if err != nil {
		return errors.New("Home Assistant could not be reached")
	}

	switch status {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized:
		widget.tokenRejected.Store(true)
		return errors.New("Home Assistant rejected the token; fix it and reload the config")
	case http.StatusBadRequest:
		var reply struct {
			Message string `json:"message"`
		}
		json.Unmarshal(body, &reply)
		message, _ := limitStringLength(cmp.Or(reply.Message, "bad request"), 200)
		return fmt.Errorf("Home Assistant refused the call: %s", message)
	case http.StatusNotFound:
		return fmt.Errorf("Home Assistant has no service %s", action.Service)
	default:
		return fmt.Errorf("Home Assistant answered %d", status)
	}
}

// actionsWidgetsNeedAccess returns an error when a page anyone could open holds an actions
// widget. A page is protected when it lists allowed users or groups, or when every page needs
// a login.
func actionsWidgetsNeedAccess(config *config, everyPageNeedsLogin bool) error {
	var hasActions func(ws widgets) bool
	hasActions = func(ws widgets) bool {
		for _, w := range ws {
			switch v := w.(type) {
			case *actionsWidget:
				return true
			case *groupWidget:
				if hasActions(v.Widgets) {
					return true
				}
			case *splitColumnWidget:
				if hasActions(v.Widgets) {
					return true
				}
			}
		}
		return false
	}

	for i := range config.Pages {
		page := &config.Pages[i]
		if everyPageNeedsLogin || len(page.AllowedUsers) > 0 || len(page.AllowedGroups) > 0 {
			continue
		}
		found := hasActions(page.HeadWidgets)
		for c := range page.Columns {
			found = found || hasActions(page.Columns[c].Widgets)
		}
		if found {
			return fmt.Errorf("page %d (%s) has an actions widget but anyone can open it: set up login (auth) or allowed-users on the page", i+1, page.Title)
		}
	}
	return nil
}
