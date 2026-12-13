package dynglance

import (
	"fmt"
	"html/template"
	"net/http"
	"time"
)

var (
	themeStyleTemplate         = mustParseTemplate("theme-style.gotmpl")
	themePresetPreviewTemplate = mustParseTemplate("theme-preset-preview.html")
)

func (a *application) handleThemeChangeRequest(w http.ResponseWriter, r *http.Request) {
	if a.handleUnauthorizedResponse(w, r, showUnauthorizedJSON) {
		return
	}

	themeKey := r.PathValue("key")
	isAuto := themeKey == themeAutoKey && a.Config.Theme.Auto != nil

	properties, exists := a.Config.Theme.Presets.Get(themeKey)
	if !exists && themeKey != "default" && !isAuto {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	if themeKey == "default" {
		properties = &a.Config.Theme.themeProperties
	}

	http.SetCookie(w, &http.Cookie{ // #nosec G124 -- Secure/SameSite/HttpOnly are all set; gosec can't verify a non-literal Secure value
		Name:     "theme",
		Value:    themeKey,
		Path:     a.effectiveBaseURL(r) + "/",
		SameSite: http.SameSiteLaxMode,
		Secure:   a.isRequestHTTPS(r),
		HttpOnly: true,
		Expires:  time.Now().Add(2 * 365 * 24 * time.Hour),
	})

	// The browser picks the light or dark preset itself, so there is no CSS to send.
	if isAuto {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	w.Header().Set("Content-Type", "text/css")
	w.Header().Set("X-Scheme", ternary(properties.Light, "light", "dark"))
	w.Header().Set("X-Color", properties.BackgroundColorAsHex)
	w.Write([]byte(properties.CSS))
}

const themeAutoKey = "auto"

// themeAuto names the presets used while the visitor's device is in light or dark mode.
type themeAuto struct {
	LightKey string `yaml:"light"`
	DarkKey  string `yaml:"dark"`

	Light *themeProperties `yaml:"-"`
	Dark  *themeProperties `yaml:"-"`
}

func (t *themeAuto) init(base *themeProperties, presets *orderedYAMLMap[string, *themeProperties]) error {
	if _, exists := presets.Get(themeAutoKey); exists {
		return fmt.Errorf("a preset cannot be named %q while auto is set", themeAutoKey)
	}

	resolve := func(option, key string) (*themeProperties, error) {
		if key == "" {
			return nil, fmt.Errorf("%s is required", option)
		}
		if preset, exists := presets.Get(key); exists {
			return preset, nil
		}
		if key == "default" {
			return base, nil
		}
		return nil, fmt.Errorf("%s: no preset named %q", option, key)
	}

	var err error
	if t.Light, err = resolve("light", t.LightKey); err != nil {
		return err
	}
	if t.Dark, err = resolve("dark", t.DarkKey); err != nil {
		return err
	}
	return nil
}

// selectedTheme returns the theme to render and whether the visitor follows the device's light or dark mode.
func (a *application) selectedTheme(r *http.Request) (*themeProperties, bool) {
	cfg := &a.Config.Theme

	if !cfg.DisablePicker {
		if cookie, err := r.Cookie("theme"); err == nil {
			if preset, exists := cfg.Presets.Get(cookie.Value); exists {
				return preset, false
			}
			if cookie.Value == "default" {
				return &cfg.themeProperties, false
			}
		}
	}

	if cfg.Auto != nil {
		return cfg.Auto.Dark, true
	}
	return &cfg.themeProperties, false
}

type themeProperties struct {
	BackgroundColor          *hslColorField `yaml:"background-color"`
	PrimaryColor             *hslColorField `yaml:"primary-color"`
	PositiveColor            *hslColorField `yaml:"positive-color"`
	NegativeColor            *hslColorField `yaml:"negative-color"`
	Light                    bool           `yaml:"light"`
	ContrastMultiplier       float32        `yaml:"contrast-multiplier"`
	TextSaturationMultiplier float32        `yaml:"text-saturation-multiplier"`

	Key                  string        `yaml:"-"`
	CSS                  template.CSS  `yaml:"-"`
	PreviewHTML          template.HTML `yaml:"-"`
	BackgroundColorAsHex string        `yaml:"-"`
}

func (t *themeProperties) init() error {
	css, err := executeTemplateToString(themeStyleTemplate, t)
	if err != nil {
		return fmt.Errorf("compiling theme style: %v", err)
	}
	t.CSS = template.CSS(whitespaceAtBeginningOfLinePattern.ReplaceAllString(css, "")) // #nosec G203 -- output of the app's own themeStyleTemplate, not external input

	previewHTML, err := executeTemplateToString(themePresetPreviewTemplate, t)
	if err != nil {
		return fmt.Errorf("compiling theme preview: %v", err)
	}
	t.PreviewHTML = template.HTML(previewHTML) // #nosec G203 -- output of the app's own themePresetPreviewTemplate, not external input

	if t.BackgroundColor != nil {
		t.BackgroundColorAsHex = t.BackgroundColor.ToHex()
	} else {
		t.BackgroundColorAsHex = "#151519"
	}

	return nil
}

func (t1 *themeProperties) SameAs(t2 *themeProperties) bool {
	if t1 == nil && t2 == nil {
		return true
	}
	if t1 == nil || t2 == nil {
		return false
	}
	if t1.Light != t2.Light {
		return false
	}
	if t1.ContrastMultiplier != t2.ContrastMultiplier {
		return false
	}
	if t1.TextSaturationMultiplier != t2.TextSaturationMultiplier {
		return false
	}
	if !t1.BackgroundColor.SameAs(t2.BackgroundColor) {
		return false
	}
	if !t1.PrimaryColor.SameAs(t2.PrimaryColor) {
		return false
	}
	if !t1.PositiveColor.SameAs(t2.PositiveColor) {
		return false
	}
	if !t1.NegativeColor.SameAs(t2.NegativeColor) {
		return false
	}
	return true
}
