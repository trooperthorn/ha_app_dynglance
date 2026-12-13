package dynglance

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The widget Test button in the page builder runs one update of the widget being edited and
// reports how it went, without saving anything. See "Page builder" in docs/docs/home-assistant.md.
const widgetTestTimeout = 20 * time.Second

type widgetTestRequest struct {
	Widget builderWidget `json:"widget"`
}

type widgetTestResponse struct {
	OK        bool   `json:"ok"`
	LatencyMs int64  `json:"latencyMs"`
	Status    int    `json:"status,omitempty"`
	Error     string `json:"error,omitempty"`
}

var (
	testErrorStatusPattern = regexp.MustCompile(`status code (\d{3})\b|(?:^|: )([1-5]\d\d) [A-Z][a-z]`)
	urlUserinfoPattern     = regexp.MustCompile(`(://)[^/@\s"]+@`)
)

// redactTestError removes the values of the widget's ${...} references, URL credentials and
// query parameters that look like keys from an error shown in the browser.
func redactTestError(message string, secrets []string) string {
	for _, secret := range secrets {
		if len(secret) >= 4 {
			message = strings.ReplaceAll(message, secret, "[redacted]")
		}
	}
	message = urlUserinfoPattern.ReplaceAllString(message, "${1}[redacted]@")
	return redactSecretQueryParams(message)
}

func builderString(key, value string) builderField {
	return builderField{K: key, V: builderValue{S: &value, T: "str"}}
}

// widgetUpdateError is the widget's error after an update, or the first of its children's.
func widgetUpdateError(w widget) error {
	if base, ok := w.(interface{ updateError() error }); ok {
		if err := base.updateError(); err != nil {
			return err
		}
	}
	if container, ok := w.(interface{ childWidgets() widgets }); ok {
		for _, child := range container.childWidgets() {
			if err := widgetUpdateError(child); err != nil {
				return fmt.Errorf("%s: %w", child.GetType(), err)
			}
		}
	}
	return nil
}

// referencedValues resolves the ${...} references in the widget's options, so they can be
// taken out of its error.
func referencedValues(fields []builderField) []string {
	var values []string
	var walk func(text string)
	walk = func(text string) {
		for _, match := range configVariablePattern.FindAll([]byte(text), -1) {
			if value, err := resolveConfigVariable(match, false); err == nil && value != string(match) {
				values = append(values, value)
			}
		}
	}
	for _, field := range fields {
		if field.V.S != nil {
			walk(*field.V.S)
		}
		if field.V.Y != nil {
			walk(*field.V.Y)
		}
		if field.V.L != nil {
			for _, item := range *field.V.L {
				walk(item)
			}
		}
	}
	return values
}

func testErrorStatus(message string) int {
	groups := testErrorStatusPattern.FindStringSubmatch(message)
	if groups == nil {
		return 0
	}
	status, _ := strconv.Atoi(groups[1] + groups[2])
	return status
}

func (a *application) handleSettingsWidgetTest(w http.ResponseWriter, r *http.Request, editor *settingsEditor) {
	var req widgetTestRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	secrets := referencedValues(req.Widget.Fields)
	fail := func(err error) {
		writeSettingsJSON(w, http.StatusOK, widgetTestResponse{Error: redactTestError(err.Error(), secrets)})
	}

	page := builderPage{
		Fields:  []builderField{builderString("name", "Widget test")},
		Columns: []builderColumn{{Fields: []builderField{builderString("size", "full")}, Widgets: []builderWidget{req.Widget}}},
	}
	contents, err := builderToUIPages([]builderPage{page})
	if err != nil {
		fail(err)
		return
	}
	cfg, err := newConfigFromYAML(contents)
	if err != nil {
		fail(err)
		return
	}
	widget := cfg.Pages[0].Columns[0].Widgets[0]
	widget.setProviders(&widgetProviders{
		assetResolver: func(asset string) string {
			return appLocalURL(a.Config.Server.BaseURL, a.StaticAssetPath("", asset))
		},
		imageCache: a.imageCache,
		baseURL:    a.Config.Server.BaseURL,
		app:        a,
	})

	ctx, cancel := context.WithTimeout(r.Context(), widgetTestTimeout)
	defer cancel()
	start := time.Now()
	widget.update(ctx)
	response := widgetTestResponse{LatencyMs: time.Since(start).Milliseconds()}

	if err := widgetUpdateError(widget); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("no answer within %s: %w", widgetTestTimeout, err)
		}
		response.Status = testErrorStatus(err.Error())
		response.Error = redactTestError(err.Error(), secrets)
	} else {
		response.OK = true
	}
	slog.Info("Settings tested a widget", "user", editor.Name, "type", widget.GetType(), "ok", response.OK, "latency_ms", response.LatencyMs)
	writeSettingsJSON(w, http.StatusOK, response)
}
