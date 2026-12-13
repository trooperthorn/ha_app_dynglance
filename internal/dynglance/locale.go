package dynglance

import (
	"fmt"
	"sync/atomic"

	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

// localeConfig is the top-level locale: block. See "Locale" in docs/docs/configuration.md.
type localeConfig struct {
	Language   string `yaml:"language"`
	HourFormat string `yaml:"hour-format"`
	Units      string `yaml:"units"`
}

func (l localeConfig) validate() error {
	if l.Language != "" {
		if _, err := language.Parse(l.Language); err != nil {
			return fmt.Errorf("locale: language must be a language tag such as en-GB or de, got %q", l.Language)
		}
	}
	if l.HourFormat != "" && l.HourFormat != "12h" && l.HourFormat != "24h" {
		return fmt.Errorf("locale: hour-format must be 12h or 24h, got %q", l.HourFormat)
	}
	if l.Units != "" && l.Units != "metric" && l.Units != "imperial" {
		return fmt.Errorf("locale: units must be metric or imperial, got %q", l.Units)
	}
	return nil
}

// HTMLLang is the page's lang attribute, which the browser uses for month and day names.
func (l localeConfig) HTMLLang() string {
	if l.Language == "" {
		return "en"
	}
	return l.Language
}

// localeDefaulter is a widget with options the locale gives a default for.
type localeDefaulter interface {
	setLocaleDefaults(locale localeConfig)
}

func applyLocaleDefaults(w widget, locale localeConfig) {
	if d, ok := w.(localeDefaulter); ok {
		d.setLocaleDefaults(locale)
	}
}

// The number format of the config in use. Templates run while a reload builds the next
// application, so it is swapped atomically once that application exists.
var numberPrinter atomic.Pointer[message.Printer]

func init() { setNumberLanguage("") }

func setNumberLanguage(lang string) {
	tag := language.English
	if lang != "" {
		if parsed, err := language.Parse(lang); err == nil {
			tag = parsed
		}
	}
	numberPrinter.Store(message.NewPrinter(tag))
}

func formatLocalNumber(value any) string {
	return numberPrinter.Load().Sprint(value)
}

func formatLocalNumberf(format string, value any) string {
	return numberPrinter.Load().Sprintf(format, value)
}
