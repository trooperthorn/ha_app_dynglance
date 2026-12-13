package dynglance

import (
	"context"
	"html/template"
)

type htmlWidget struct {
	widgetBase    `yaml:",inline"`
	Frameless     bool          `yaml:"frameless"`
	Source        template.HTML `yaml:"source"`
	processedHTML template.HTML `yaml:"-"`
}

func (widget *htmlWidget) initialize() error {
	widget.withTitle("").withError(nil)
	widget.processedHTML = widget.Source

	return nil
}

func (widget *htmlWidget) setProviders(providers *widgetProviders) {
	widget.widgetBase.setProviders(providers)
	// The source is written by the user, so every image in it is on a configured host.
	var srcs []string
	for _, match := range imgSrcPattern.FindAllStringSubmatch(string(widget.Source), -1) {
		srcs = append(srcs, match[2])
	}
	widget.processedHTML = rewriteImgSrcs(withPinnedImages(context.Background()), widget.Source, providers, srcs...)
}

func (widget *htmlWidget) Render() template.HTML {
	return widget.processedHTML
}
