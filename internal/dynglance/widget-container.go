package dynglance

import (
	"context"
	"sync"
	"time"
)

type containerWidgetBase struct {
	Widgets widgets `yaml:"widgets"`
}

func (widget *containerWidgetBase) setDefaultLinkTarget(target string) {
	for _, w := range widget.Widgets {
		applyDefaultLinkTarget(w, target)
	}
}

func (widget *containerWidgetBase) setLocaleDefaults(locale localeConfig) {
	for i := range widget.Widgets {
		applyLocaleDefaults(widget.Widgets[i], locale)
	}
}

func (widget *containerWidgetBase) childWidgets() widgets {
	return widget.Widgets
}

func (widget *containerWidgetBase) _initializeWidgets() error {
	for i := range widget.Widgets {
		if err := widget.Widgets[i].initialize(); err != nil {
			return formatWidgetInitError(err, widget.Widgets[i])
		}
	}

	return nil
}

func (widget *containerWidgetBase) _update(ctx context.Context) {
	var wg sync.WaitGroup
	now := time.Now()

	for w := range widget.Widgets {
		widget := widget.Widgets[w]

		if !widget.requiresUpdate(&now) {
			continue
		}

		wg.Add(1)
		go func() {
			defer wg.Done()
			widget.update(withSharedFetchMaxAge(ctx, widget.getCacheDuration()))
		}()
	}

	wg.Wait()
}

func (widget *containerWidgetBase) _setProviders(providers *widgetProviders) {
	for i := range widget.Widgets {
		widget.Widgets[i].setProviders(providers)
	}
}

func (widget *containerWidgetBase) _requiresUpdate(now *time.Time) bool {
	for i := range widget.Widgets {
		if widget.Widgets[i].requiresUpdate(now) {
			return true
		}
	}

	return false
}
