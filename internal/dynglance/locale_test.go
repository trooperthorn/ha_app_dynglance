package dynglance

import (
	"strings"
	"testing"
)

const localeTestConfig = `
locale:
  language: de-DE
  hour-format: HOURS
  units: imperial
pages:
  - name: Home
    columns:
      - size: full
        widgets:
          - type: clock
          - type: weather
            location: 52.52,13.40
          - type: weather
            location: 52.52,13.40
            hour-format: 12h
            units: metric
          - type: group
            widgets:
              - type: clock
`

func newLocaleTestConfig(t *testing.T, hourFormat string) *config {
	t.Helper()
	cfg, err := newConfigFromYAML([]byte(strings.Replace(localeTestConfig, "HOURS", hourFormat, 1)))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestLocaleWidgetDefaults(t *testing.T) {
	widgets := newLocaleTestConfig(t, "12h").Pages[0].Columns[0].Widgets
	if got := widgets[0].(*clockWidget).HourFormat; got != "12h" {
		t.Errorf("clock hour-format = %q, want the locale's 12h", got)
	}
	if got := widgets[3].(*groupWidget).Widgets[0].(*clockWidget).HourFormat; got != "12h" {
		t.Errorf("clock in a group hour-format = %q, want 12h", got)
	}

	widgets = newLocaleTestConfig(t, "24h").Pages[0].Columns[0].Widgets
	weather := widgets[1].(*weatherWidget)
	if weather.HourFormat != "24h" || weather.Units != "imperial" {
		t.Errorf("weather = %q %q, want the locale's 24h imperial", weather.HourFormat, weather.Units)
	}
	own := widgets[2].(*weatherWidget)
	if own.HourFormat != "12h" || own.Units != "metric" {
		t.Errorf("weather with its own options = %q %q", own.HourFormat, own.Units)
	}
}

func TestLocaleLanguage(t *testing.T) {
	app, err := newApplication(newLocaleTestConfig(t, "24h"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { setNumberLanguage("") })
	if got := formatLocalNumber(1234567); got != "1.234.567" {
		t.Errorf("formatNumber in de-DE = %q", got)
	}
	if body := renderBackgroundlessPage(t, app); !strings.Contains(body, `<html lang="de-DE"`) {
		t.Error("the page's lang isn't the locale's language")
	}

	app = newIngressTestApp(t, "")
	if got := formatLocalNumber(1234567); got != "1,234,567" {
		t.Errorf("formatNumber without a locale = %q", got)
	}
	if body := renderBackgroundlessPage(t, app); !strings.Contains(body, `<html lang="en"`) {
		t.Error("the page's lang without a locale isn't en")
	}
}

func renderBackgroundlessPage(t *testing.T, app *application) string {
	t.Helper()
	return renderThemeTestPage(t, app, "")
}

func TestLocaleValidation(t *testing.T) {
	for _, bad := range []string{"language: not a tag!", "hour-format: 13h", "units: kelvin"} {
		config := "locale:\n  " + bad + "\npages:\n  - name: Home\n    columns:\n      - size: full\n        widgets: []\n"
		if _, err := newConfigFromYAML([]byte(config)); err == nil || !strings.Contains(err.Error(), "locale") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}
