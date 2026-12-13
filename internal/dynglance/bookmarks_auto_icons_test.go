package dynglance

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"gopkg.in/yaml.v3"
)

var (
	iconTestPNG = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)
	testICO     = append([]byte("\x00\x00\x01\x00"), make([]byte, 64)...)
)

func TestBookmarkAutoIcons(t *testing.T) {
	var otherHostHits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherHostHits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(iconTestPNG)
	}))
	defer other.Close()

	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/declared/":
			_, _ = w.Write([]byte(`<html><head><link rel="shortcut icon" href="/static/icon.png"></head></html>`))
		case "/elsewhere/":
			_, _ = w.Write([]byte(`<html><head><link rel="icon" href="` + other.URL + `/icon.png"></head></html>`))
		case "/static/icon.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(iconTestPNG)
		case "/favicon.ico":
			w.Header().Set("Content-Type", "image/x-icon")
			_, _ = w.Write(testICO)
		default:
			_, _ = w.Write([]byte(`<html><head><title>no icon</title></head></html>`))
		}
	}))
	defer site.Close()

	widget := &bookmarksWidget{}
	if err := yaml.Unmarshal([]byte(`
auto-icons: true
groups:
  - links:
      - title: Declared
        url: `+site.URL+`/declared/
      - title: Plain
        url: `+site.URL+`/plain/
      - title: Elsewhere
        url: `+site.URL+`/elsewhere/
      - title: Own icon
        url: `+site.URL+`/declared/
        icon: /assets/mine.png
      - title: Relative
        url: /lovelace
`), widget); err != nil {
		t.Fatal(err)
	}
	if err := widget.initialize(); err != nil {
		t.Fatal(err)
	}
	// Stand-ins for the guard, which refuses loopback: a fetch without private access fails here
	// the way it would for a LAN address.
	original := fetchIconPage
	t.Cleanup(func() { fetchIconPage = original })
	fetchIconPage = func(ctx context.Context, pageURL string) (*http.Response, error) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
		return http.DefaultClient.Do(req)
	}
	cache := newImageCache("", t.TempDir())
	cache.fetch = func(ctx context.Context, rawURL string, _ bool, allowPrivate bool) (*http.Response, error) {
		if !allowPrivate {
			return nil, errDisallowedAddress
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		return http.DefaultClient.Do(req)
	}
	widget.setProviders(&widgetProviders{imageCache: cache})

	links := widget.Groups[0].Links
	for i, wantSuffix := range []string{".png", ".ico", ".ico"} {
		got := string(links[i].Icon.URL)
		if !strings.Contains(got, "/.cache/") || !strings.HasSuffix(got, wantSuffix) {
			t.Errorf("%s: icon %q, want a cached %s", links[i].Title, got, wantSuffix)
		}
	}
	if otherHostHits.Load() != 0 {
		t.Error("an icon on another private host was fetched")
	}
	if got := string(links[3].Icon.URL); !strings.HasSuffix(got, "/assets/mine.png") {
		t.Errorf("own icon replaced: %q", got)
	}
	if got := string(links[4].Icon.URL); got != "" {
		t.Errorf("relative link got an icon: %q", got)
	}
}

func TestBookmarkAutoIconsAreOptIn(t *testing.T) {
	var hits atomic.Int32
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer site.Close()

	widget := &bookmarksWidget{}
	if err := yaml.Unmarshal([]byte("groups:\n  - links:\n      - title: A\n        url: "+site.URL+"\n"), widget); err != nil {
		t.Fatal(err)
	}
	_ = widget.initialize()
	original := fetchIconPage
	t.Cleanup(func() { fetchIconPage = original })
	fetchIconPage = func(ctx context.Context, pageURL string) (*http.Response, error) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
		return http.DefaultClient.Do(req)
	}
	widget.setProviders(&widgetProviders{imageCache: newImageCache("", t.TempDir())})
	if hits.Load() != 0 {
		t.Error("a site was fetched without auto-icons")
	}
}
