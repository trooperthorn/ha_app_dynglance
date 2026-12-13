package dynglance

import (
	"encoding/json"
	"path"
	"strings"
)

const manifestMaxShortcuts = 4

type manifestIcon struct {
	Src   string `json:"src"`
	Type  string `json:"type,omitempty"`
	Sizes string `json:"sizes"`
}

type manifestShortcut struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// buildManifest marshals the manifest with encoding/json because branding and
// page names are user text that html/template would escape for HTML, not JSON.
func (a *application) buildManifest(customAppIcon bool) ([]byte, error) {
	branding := &a.Config.Branding
	baseURL := a.Config.Server.BaseURL

	var icons []manifestIcon
	if customAppIcon {
		icon := manifestIcon{Src: branding.AppIconURL, Type: iconMIMEType(branding.AppIconURL), Sizes: "512x512"}
		if icon.Type == "image/svg+xml" {
			icon.Sizes = "any"
		}
		icons = append(icons, icon)
	} else {
		icons = []manifestIcon{
			{appLocalURL(baseURL, a.StaticAssetPath("", "app-icon.svg")), "image/svg+xml", "any"},
			{appLocalURL(baseURL, a.StaticAssetPath("", "app-icon-192.png")), "image/png", "192x192"},
			{appLocalURL(baseURL, a.StaticAssetPath("", "app-icon-512.png")), "image/png", "512x512"},
		}
	}

	// The browser fetches the manifest without credentials, so only list pages an anonymous viewer can open.
	shortcuts := []manifestShortcut{}
	for i := range a.Config.Pages {
		p := &a.Config.Pages[i]
		if p.HideFromNavigation || !a.canUserAccessPage(nil, p) {
			continue
		}
		if len(shortcuts) == manifestMaxShortcuts {
			break
		}
		shortcuts = append(shortcuts, manifestShortcut{Name: p.Title, URL: appLocalURL(baseURL, "/"+p.Slug)})
	}

	return json.MarshalIndent(struct {
		Name            string             `json:"name"`
		Display         string             `json:"display"`
		BackgroundColor string             `json:"background_color"`
		ThemeColor      string             `json:"theme_color"`
		Scope           string             `json:"scope"`
		StartURL        string             `json:"start_url"`
		Icons           []manifestIcon     `json:"icons"`
		Shortcuts       []manifestShortcut `json:"shortcuts"`
	}{
		Name:            branding.AppName,
		Display:         "standalone",
		BackgroundColor: branding.AppBackgroundColor,
		ThemeColor:      branding.AppBackgroundColor,
		Scope:           "./",
		StartURL:        "./",
		Icons:           icons,
		Shortcuts:       shortcuts,
	}, "", "    ")
}

func iconMIMEType(url string) string {
	url, _, _ = strings.Cut(url, "#")
	url, _, _ = strings.Cut(url, "?")
	switch strings.ToLower(path.Ext(url)) {
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".ico":
		return "image/x-icon"
	}
	return ""
}
