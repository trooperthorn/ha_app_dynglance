package dynglance

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// Quick launch lists what the page can jump to: pages, bookmarks, monitored sites and containers
// with a link, taken only from pages the user may open. The page filters the list as you type.
type quickLaunchItem struct {
	Title  string `json:"title"`
	URL    string `json:"url"`
	Kind   string `json:"kind"`
	Detail string `json:"detail,omitempty"`
	Icon   string `json:"icon,omitempty"`
	Invert bool   `json:"invert,omitempty"`
	NewTab bool   `json:"newTab,omitempty"`
	Page   string `json:"page,omitempty"`
}

// quickLaunchURL keeps http(s) and relative links, the ones the dashboard itself renders as links.
func quickLaunchURL(raw string) string {
	raw = strings.TrimSpace(raw)
	parsed, err := url.Parse(raw)
	if raw == "" || err != nil {
		return ""
	}
	switch parsed.Scheme {
	case "http", "https":
		if parsed.Host == "" {
			return ""
		}
		return raw
	case "":
		return raw
	}
	return ""
}

func (a *application) quickLaunchItems(r *http.Request, user *authenticatedUser) []quickLaunchItem {
	items := []quickLaunchItem{}
	seen := map[string]bool{}
	add := func(item quickLaunchItem) {
		item.URL = quickLaunchURL(item.URL)
		if item.URL == "" || item.Title == "" {
			return
		}
		key := item.Kind + "\x00" + item.URL + "\x00" + item.Title
		if seen[key] {
			return
		}
		seen[key] = true
		items = append(items, item)
	}

	baseURL := a.effectiveBaseURL(r)
	for i := range a.Config.Pages {
		page := &a.Config.Pages[i]
		if !a.canUserAccessPage(user, page) {
			continue
		}
		if !page.HideFromNavigation {
			add(quickLaunchItem{Title: page.Title, URL: appLocalURL(baseURL, "/"+page.Slug), Kind: "page"})
		}

		var walk func(ws widgets)
		walk = func(ws widgets) {
			for _, w := range ws {
				switch v := w.(type) {
				case *bookmarksWidget:
					for _, group := range v.Groups {
						for _, link := range group.Links {
							add(quickLaunchItem{Title: link.Title, URL: link.URL, Kind: "bookmark", Detail: strings.TrimSpace(group.Title + " " + link.Description), Icon: string(link.Icon.URL), Invert: link.Icon.AutoInvert, NewTab: link.Target == "_blank", Page: page.Title})
						}
					}
				case *monitorWidget:
					for _, site := range v.Sites {
						if site.SiteStatusRequest == nil || isTCPURL(site.DefaultURL) {
							continue
						}
						add(quickLaunchItem{Title: site.Title, URL: site.DefaultURL, Kind: "site", Detail: site.Description, Icon: string(site.Icon.URL), Invert: site.Icon.AutoInvert, NewTab: site.Target == "_blank", Page: page.Title})
					}
				case *dockerContainersWidget:
					var addContainers func(list dockerContainerList)
					addContainers = func(list dockerContainerList) {
						for _, container := range list {
							add(quickLaunchItem{Title: container.Name, URL: container.URL, Kind: "container", Detail: container.Description, Icon: string(container.Icon.URL), Invert: container.Icon.AutoInvert, NewTab: container.Target == "_blank", Page: page.Title})
							addContainers(container.Children)
						}
					}
					addContainers(v.Containers)
				case *groupWidget:
					walk(v.Widgets)
				case *splitColumnWidget:
					walk(v.Widgets)
				}
			}
		}
		// A widget busy updating is skipped rather than waited for; the list is rebuilt on every open.
		for _, root := range page.topLevelWidgets() {
			slot := a.widgetSlots[root.GetID()]
			if !slot.mu.TryLock() {
				continue
			}
			walk(widgets{root})
			slot.mu.Unlock()
		}
	}
	return items
}

func (a *application) handleQuickLaunchRequest(w http.ResponseWriter, r *http.Request) {
	if a.handleUnauthorizedResponse(w, r, showUnauthorizedJSON) {
		return
	}
	user := a.getAuthenticatedUser(w, r)

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(a.quickLaunchItems(r, user))
}
