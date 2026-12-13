package dynglance

import (
	"context"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
)

const (
	autoIconTimeout      = 5 * time.Second
	autoIconMaxPageBytes = 512 << 10
)

// cacheAutoIcons gives links without an icon their site's own icon, for `auto-icons: true`.
// See "Bookmarks" in docs/docs/configuration.md.
func (widget *bookmarksWidget) cacheAutoIcons(cache *imageCache) {
	if !widget.AutoIcons || cache == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), autoIconTimeout)
	defer cancel()

	var wg sync.WaitGroup
	for g := range widget.Groups {
		for l := range widget.Groups[g].Links {
			link := &widget.Groups[g].Links[l]
			if link.Icon.URL != "" || !strings.HasPrefix(link.URL, "http://") && !strings.HasPrefix(link.URL, "https://") {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				if cached := findSiteIcon(ctx, cache, link.URL); cached != "" {
					link.Icon.URL = template.URL(cached) // #nosec G203 -- the image cache's own local path
				}
			}()
		}
	}
	wg.Wait()
}

// findSiteIcon caches the icon a page declares, or its /favicon.ico, and returns the cached URL.
// Private addresses are allowed only on the bookmark's own host, which the user configured.
func findSiteIcon(ctx context.Context, cache *imageCache, pageURL string) string {
	candidates := declaredIcons(ctx, pageURL)
	if base, err := url.Parse(pageURL); err == nil {
		candidates = append(candidates, base.ResolveReference(&url.URL{Path: "/favicon.ico"}).String())
	}

	for _, candidate := range candidates {
		allowPrivate := onConfiguredHost(candidate, []string{pageURL})
		if cached, err := cache.CacheURLWithClient(withPinnedImages(ctx), candidate, false, allowPrivate); err == nil && cached != "" {
			return cached
		}
	}
	return ""
}

// fetchIconPage gets a bookmark's page, private addresses allowed only on its own host. Tests
// replace it, since the guard refuses httptest's loopback servers.
var fetchIconPage = func(ctx context.Context, pageURL string) (*http.Response, error) {
	if err := validateFetchURL(pageURL, true); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "text/html")
	setBrowserUserAgentHeader(req)
	req = req.WithContext(context.WithValue(ctx, privateAuthorityKey{}, urlAuthority(req.URL)))
	return privateHTTPClient.Do(req)
}

// declaredIcons reads the icons a page lists in <link rel="... icon ...">, resolved against the page.
func declaredIcons(ctx context.Context, pageURL string) []string {
	resp, err := fetchIconPage(ctx, pageURL)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}

	var icons []string
	tokens := html.NewTokenizer(io.LimitReader(resp.Body, autoIconMaxPageBytes))
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			return icons
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := tokens.TagName()
			if string(name) == "body" {
				return icons
			}
			if string(name) != "link" || !hasAttr {
				continue
			}
			var rel, href string
			for {
				key, value, more := tokens.TagAttr()
				switch string(key) {
				case "rel":
					rel = strings.ToLower(string(value))
				case "href":
					href = string(value)
				}
				if !more {
					break
				}
			}
			if href == "" || !strings.Contains(" "+rel+" ", " icon ") && !strings.Contains(rel, "apple-touch-icon") {
				continue
			}
			if ref, err := resp.Request.URL.Parse(href); err == nil {
				icons = append(icons, ref.String())
			}
		}
	}
}
