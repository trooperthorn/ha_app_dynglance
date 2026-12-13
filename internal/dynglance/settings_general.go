package dynglance

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"golang.org/x/text/language"
)

// homeAssistantLocaleResponse is what the General form fills in from Home Assistant. A value
// Home Assistant doesn't give in a usable form is left empty.
type homeAssistantLocaleResponse struct {
	Language string `json:"language,omitempty"`
	Units    string `json:"units,omitempty"`
	Error    string `json:"error,omitempty"`
}

type homeAssistantLocaleConfigJson struct {
	Language   string            `json:"language"`
	UnitSystem map[string]string `json:"unit_system"`
}

// handleSettingsHomeAssistantLocale reads Home Assistant's language and unit system from
// /api/config with HA_TOKEN, at the address the weather widget uses. The hour format is a
// per-user setting of the Home Assistant frontend, not part of that config.
func (a *application) handleSettingsHomeAssistantLocale(w http.ResponseWriter, r *http.Request, _ *settingsEditor) {
	token := os.Getenv("HA_TOKEN")
	if token == "" {
		writeSettingsJSON(w, http.StatusBadRequest, homeAssistantLocaleResponse{Error: "Set the app's home_assistant_token option first; DynGlance needs it to read Home Assistant's settings."})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, defaultWeatherHAURL+"/api/config", nil)
	if err != nil {
		writeSettingsJSON(w, http.StatusInternalServerError, homeAssistantLocaleResponse{Error: "Could not build the request"})
		return
	}
	request.Header.Set("Authorization", "Bearer "+token)
	// Not through the shared fetcher: it would answer from its cache for a few seconds.
	var config homeAssistantLocaleConfigJson
	status, _, body, err := doRequestReadAll(defaultHTTPClient, request)
	if err == nil && status != http.StatusOK {
		err = fmt.Errorf("HTTP %d", status)
	}
	if err == nil {
		err = json.Unmarshal(body, &config)
	}
	if err != nil {
		slog.Warn("Reading Home Assistant's locale failed", "error", err)
		message := redactTestError(err.Error(), []string{token})
		writeSettingsJSON(w, http.StatusBadGateway, homeAssistantLocaleResponse{Error: fmt.Sprintf("Could not read Home Assistant's settings from %s: %s", defaultWeatherHAURL, message)})
		return
	}

	var out homeAssistantLocaleResponse
	if _, err := language.Parse(config.Language); err == nil {
		out.Language = config.Language
	}
	switch config.UnitSystem["temperature"] {
	case "°F":
		out.Units = "imperial"
	case "°C":
		out.Units = "metric"
	}
	writeSettingsJSON(w, http.StatusOK, out)
}
