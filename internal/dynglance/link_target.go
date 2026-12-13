package dynglance

import "slices"

// Values accepted by the top-level and page `link-target` options.
var linkTargetValues = []string{"", "_blank", "_self", "_top", "_parent"}

func validLinkTarget(target string) bool {
	return slices.Contains(linkTargetValues, target)
}

// linkTargetDefaulter is a widget whose links follow the page's `link-target` when they don't set
// their own. It's called before initialize.
type linkTargetDefaulter interface {
	setDefaultLinkTarget(target string)
}

func applyDefaultLinkTarget(w widget, target string) {
	if d, ok := w.(linkTargetDefaulter); ok {
		d.setDefaultLinkTarget(target)
	}
}

// linkTargetFor returns a link's target attribute: an explicit same-tab wins, then the page's
// default, then a new tab as before. "_self" is the same as no target.
func linkTargetFor(sameTab *bool, pageDefault string) string {
	switch {
	case sameTab != nil && *sameTab:
		return ""
	case sameTab != nil:
		return "_blank"
	case pageDefault == "_self":
		return ""
	case pageDefault != "":
		return pageDefault
	default:
		return "_blank"
	}
}
