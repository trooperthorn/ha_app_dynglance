package dynglance

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var homeAssistantWidgetTemplate = mustParseTemplate("home-assistant.html", "widget-base.html")

// Also keeps the configured ID from changing the request path.
var homeAssistantEntityIDPattern = regexp.MustCompile(`^[a-z0-9_]+\.[a-z0-9_]+$`)

var homeAssistantDecimalPattern = regexp.MustCompile(`^-?[0-9]+(?:\.([0-9]+))?$`)

// The REST API returns raw values such as 25.3888888888889; HA applies display precision only in its own frontend.
const homeAssistantDefaultMaxDecimals = 2

var (
	errHomeAssistantUnauthorized   = errors.New("home assistant rejected the token (401); fix it and reload the config")
	errHomeAssistantEntityNotFound = errors.New("entity not found")
)

type homeAssistantWidget struct {
	widgetBase    `yaml:",inline"`
	Frameless     bool                  `yaml:"frameless"`
	URL           string                `yaml:"url"`
	Token         string                `yaml:"token"`
	AllowInsecure bool                  `yaml:"allow-insecure"`
	Style         string                `yaml:"style"`
	Entities      []homeAssistantEntity `yaml:"entities"`
	tokenRejected bool
}

type homeAssistantEntity struct {
	Entity      string          `yaml:"entity"`
	Name        string          `yaml:"name"`
	Icon        customIconField `yaml:"icon"`
	Unit        string          `yaml:"unit"`
	Precision   *int            `yaml:"precision"`
	Attribute   string          `yaml:"attribute"`
	DisplayName string          `yaml:"-"`
	Value       string          `yaml:"-"`
	ValueClass  string          `yaml:"-"`
}

type homeAssistantState struct {
	State      string                     `json:"state"`
	Attributes map[string]json.RawMessage `json:"attributes"`
}

func (widget *homeAssistantWidget) initialize() error {
	widget.withTitle("Home Assistant").withCacheDuration(30 * time.Second)

	if widget.UpdateInterval == nil {
		interval := updateIntervalField(30 * time.Second)
		widget.UpdateInterval = &interval
	}

	parsed, err := url.Parse(widget.URL)
	if widget.URL == "" || err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return errors.New("url is required and must be an http or https address, e.g. http://homeassistant:8123")
	}
	// The widget adds /api itself; a doubled /api/api makes every entity read as not found.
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

	if widget.Style != "" && widget.Style != "list" && widget.Style != "grid" {
		return fmt.Errorf("invalid style %q, must be list or grid", widget.Style)
	}

	if len(widget.Entities) == 0 {
		return errors.New("at least one entity is required")
	}

	for i := range widget.Entities {
		entity := &widget.Entities[i]
		if !homeAssistantEntityIDPattern.MatchString(entity.Entity) {
			return fmt.Errorf("invalid entity id %q", entity.Entity)
		}
		if entity.Precision != nil && (*entity.Precision < 0 || *entity.Precision > 10) {
			return fmt.Errorf("precision of %q must be between 0 and 10", entity.Entity)
		}
		entity.DisplayName = cmp.Or(entity.Name, entity.Entity)
	}

	return nil
}

func (widget *homeAssistantWidget) setProviders(providers *widgetProviders) {
	widget.widgetBase.setProviders(providers)

	if widget.Providers == nil {
		return
	}

	for i := range widget.Entities {
		widget.Entities[i].Icon.prepare(widget.Providers)
	}
}

func (widget *homeAssistantWidget) update(ctx context.Context) {
	if widget.tokenRejected {
		return
	}

	client := ternary(widget.AllowInsecure, defaultInsecureHTTPClient, defaultHTTPClient)

	fetch := func(id string) (homeAssistantState, error) {
		return fetchHomeAssistantState(ctx, client, widget.URL, widget.Token, id)
	}

	// Home Assistant counts every 401 as a failed login: it logs a warning, raises a notification
	// and, with login_attempts_threshold set, bans the app's IP. So the first entity is read alone,
	// and a rejected token stops all requests until the config is reloaded.
	firstState, firstErr := fetch(widget.Entities[0].Entity)
	states, errs := []homeAssistantState{firstState}, []error{firstErr}

	var err error
	if !errors.Is(firstErr, errHomeAssistantUnauthorized) {
		ids := make([]string, len(widget.Entities)-1)
		for i := range ids {
			ids[i] = widget.Entities[i+1].Entity
		}

		var restStates []homeAssistantState
		var restErrs []error
		restStates, restErrs, err = workerPoolDo(newJob(fetch, ids))
		states, errs = append(states, restStates...), append(errs, restErrs...)
	}
	if err == nil {
		err = homeAssistantUpdateError(errs)
	}

	if errors.Is(err, errHomeAssistantUnauthorized) {
		widget.tokenRejected = true
		widget.cacheType = cacheTypeInfinite
	}

	if !widget.canContinueUpdateAfterHandlingErr(err) {
		return
	}

	for i := range widget.Entities {
		widget.Entities[i].applyState(states[i], errs[i])
	}
}

// A rejected token fails the whole widget; other failures fail it only when no entity could be read.
func homeAssistantUpdateError(errs []error) error {
	var firstErr error
	failed := 0

	for _, err := range errs {
		if err == nil || errors.Is(err, errHomeAssistantEntityNotFound) {
			continue
		}
		if errors.Is(err, errHomeAssistantUnauthorized) {
			return err
		}
		failed++
		if firstErr == nil {
			firstErr = err
		}
	}

	if failed == 0 {
		return nil
	}
	if failed == len(errs) {
		return firstErr
	}
	return fmt.Errorf("%w: %v", errPartialContent, firstErr)
}

func fetchHomeAssistantState(ctx context.Context, client requestDoer, baseURL, token, entityID string) (homeAssistantState, error) {
	var state homeAssistantState

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/states/"+entityID, nil)
	if err != nil {
		return state, err
	}
	request.Header.Set("Authorization", "Bearer "+token)

	status, body, err := fetchRequestBody(client, request)
	if err != nil {
		return state, err
	}

	switch status {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return state, errHomeAssistantUnauthorized
	case http.StatusNotFound:
		return state, errHomeAssistantEntityNotFound
	default:
		return state, fmt.Errorf("unexpected status code %d for %s", status, entityID)
	}

	if err := json.Unmarshal(body, &state); err != nil {
		return state, fmt.Errorf("invalid response for %s: %w", entityID, err)
	}

	return state, nil
}

func (entity *homeAssistantEntity) applyState(state homeAssistantState, err error) {
	entity.DisplayName = cmp.Or(entity.Name, homeAssistantStringAttribute(state, "friendly_name"), entity.Entity)

	switch {
	case errors.Is(err, errHomeAssistantEntityNotFound):
		entity.Value, entity.ValueClass = "Not found", "color-negative"
		return
	case err != nil:
		entity.Value, entity.ValueClass = "Error", "color-negative"
		return
	case state.State == "unavailable":
		entity.Value, entity.ValueClass = "Unavailable", "color-negative"
		return
	case state.State == "unknown":
		entity.Value, entity.ValueClass = "Unknown", "color-subdue"
		return
	}

	value, unit := state.State, homeAssistantStringAttribute(state, "unit_of_measurement")
	if entity.Attribute != "" {
		var found bool
		value, found = homeAssistantAttributeText(state.Attributes[entity.Attribute])
		if !found {
			entity.Value, entity.ValueClass = "Unknown", "color-subdue"
			return
		}
		unit = ""
	}

	unit = cmp.Or(entity.Unit, unit)
	value = homeAssistantRound(value, entity.Precision)
	if unit == "" && entity.Attribute == "" {
		value = homeAssistantHumanizeState(value)
	}
	if unit != "" {
		value += " " + unit
	}

	entity.Value, entity.ValueClass = value, ""
}

func homeAssistantStringAttribute(state homeAssistantState, name string) string {
	var value string
	if json.Unmarshal(state.Attributes[name], &value) != nil {
		return ""
	}
	return value
}

func homeAssistantAttributeText(raw json.RawMessage) (string, bool) {
	var value any
	if len(raw) == 0 || json.Unmarshal(raw, &value) != nil || value == nil {
		return "", false
	}

	switch v := value.(type) {
	case string:
		return v, true
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), true
	default:
		return string(raw), true
	}
}

func homeAssistantRound(value string, precision *int) string {
	match := homeAssistantDecimalPattern.FindStringSubmatch(value)
	if match == nil {
		return value
	}

	if precision == nil && len(match[1]) <= homeAssistantDefaultMaxDecimals {
		return value
	}

	number, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return value
	}

	if precision != nil {
		return strconv.FormatFloat(number, 'f', *precision, 64)
	}

	rounded := strconv.FormatFloat(number, 'f', homeAssistantDefaultMaxDecimals, 64)
	return strings.TrimSuffix(strings.TrimRight(rounded, "0"), ".")
}

// States such as "not_home" or "heat_cool" are snake_case identifiers; the HA frontend translates them.
func homeAssistantHumanizeState(state string) string {
	state = strings.ReplaceAll(state, "_", " ")
	first, size := utf8.DecodeRuneInString(state)
	if first == utf8.RuneError {
		return state
	}
	return string(unicode.ToUpper(first)) + state[size:]
}

func (widget *homeAssistantWidget) Render() template.HTML {
	return widget.renderTemplate(widget, homeAssistantWidgetTemplate)
}
