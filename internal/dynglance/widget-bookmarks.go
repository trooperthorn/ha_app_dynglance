package dynglance

import (
	"errors"
	"html/template"
)

var (
	bookmarksWidgetTemplate     = mustParseTemplate("bookmarks.html", "widget-base.html")
	bookmarksGridWidgetTemplate = mustParseTemplate("bookmarks-grid.html", "widget-base.html")
)

type bookmarksWidget struct {
	widgetBase    `yaml:",inline"`
	cachedHTML    template.HTML `yaml:"-"`
	Frameless     bool          `yaml:"frameless"`
	Style         string        `yaml:"style"`
	AutoIcons     bool          `yaml:"auto-icons"`
	defaultTarget string
	Groups        []struct {
		Title     string         `yaml:"title"`
		Color     *hslColorField `yaml:"color"`
		SameTab   *bool          `yaml:"same-tab"`
		HideArrow bool           `yaml:"hide-arrow"`
		Target    string         `yaml:"target"`
		Links     []struct {
			Title       string          `yaml:"title"`
			URL         string          `yaml:"url"`
			Description string          `yaml:"description"`
			Icon        customIconField `yaml:"icon"`
			// Duplicated raw/processed fields because templates can't dereference *bool; see docs/decisions.md.
			SameTabRaw   *bool  `yaml:"same-tab"`
			SameTab      bool   `yaml:"-"`
			HideArrowRaw *bool  `yaml:"hide-arrow"`
			HideArrow    bool   `yaml:"-"`
			Target       string `yaml:"target"`
		} `yaml:"links"`
	} `yaml:"groups"`
}

func (widget *bookmarksWidget) setDefaultLinkTarget(target string) {
	widget.defaultTarget = target
}

func (widget *bookmarksWidget) initialize() error {
	widget.withTitle("Bookmarks").withError(nil)

	switch widget.Style {
	case "":
	case "grid":
		if len(widget.Groups) != 1 {
			return errors.New("grid style can only be used with exactly one group")
		}
	default:
		return errors.New("style must be grid or left out")
	}

	for g := range widget.Groups {
		group := &widget.Groups[g]
		for l := range group.Links {
			link := &group.Links[l]
			sameTab := link.SameTabRaw
			if sameTab == nil {
				sameTab = group.SameTab
			}
			link.SameTab = sameTab != nil && *sameTab

			if link.HideArrowRaw == nil {
				link.HideArrow = group.HideArrow
			} else {
				link.HideArrow = *link.HideArrowRaw
			}

			if link.Target == "" {
				if group.Target != "" {
					link.Target = group.Target
				} else {
					link.Target = linkTargetFor(sameTab, widget.defaultTarget)
				}
			}
		}
	}

	return nil
}

func (widget *bookmarksWidget) setProviders(providers *widgetProviders) {
	widget.widgetBase.setProviders(providers)
	widget.cacheIcons()
	widget.cacheAutoIcons(providers.imageCache)
	widget.cachedHTML = widget.renderTemplate(widget, widget.template())
}

func (widget *bookmarksWidget) template() *template.Template {
	if widget.Style == "grid" {
		return bookmarksGridWidgetTemplate
	}
	return bookmarksWidgetTemplate
}

func (widget *bookmarksWidget) Render() template.HTML {
	if widget.cachedHTML == "" {
		widget.cachedHTML = widget.renderTemplate(widget, widget.template())
	}

	return widget.cachedHTML
}

func (widget *bookmarksWidget) cacheIcons() {
	if widget.Providers == nil {
		return
	}

	for g := range widget.Groups {
		group := &widget.Groups[g]
		for l := range group.Links {
			group.Links[l].Icon.prepare(widget.Providers)
		}
	}
}
