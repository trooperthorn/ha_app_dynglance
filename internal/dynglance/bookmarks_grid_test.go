package dynglance

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func newTestBookmarks(t *testing.T, config string) (*bookmarksWidget, error) {
	t.Helper()
	widget := &bookmarksWidget{}
	if err := yaml.Unmarshal([]byte(config), widget); err != nil {
		t.Fatal(err)
	}
	return widget, widget.initialize()
}

func TestBookmarksGridStyle(t *testing.T) {
	widget, err := newTestBookmarks(t, `
style: grid
groups:
  - links:
      - title: Jellyfin
        url: http://jellyfin.local/
        icon: /assets/jellyfin.png
        description: Movies
      - title: Plain
        url: https://example.com/
        same-tab: true
`)
	if err != nil {
		t.Fatal(err)
	}
	html := string(widget.Render())
	for _, want := range []string{`class="bookmarks-grid"`, `bookmarks-grid-icon`, `>Jellyfin<`, `>Movies<`, `target="_blank"`} {
		if !strings.Contains(html, want) {
			t.Errorf("grid output lacks %s:\n%s", want, html)
		}
	}
	if strings.Count(html, `target=`) != 1 {
		t.Errorf("same-tab link got a target:\n%s", html)
	}
	if strings.Contains(html, "bookmarks-group-title") {
		t.Error("grid rendered the list layout")
	}
}

func TestBookmarksGridNeedsOneGroup(t *testing.T) {
	_, err := newTestBookmarks(t, "style: grid\ngroups:\n  - links: []\n  - links: []\n")
	if err == nil || !strings.Contains(err.Error(), "one group") {
		t.Errorf("two groups in a grid: %v", err)
	}
	_, err = newTestBookmarks(t, "style: tiles\ngroups:\n  - links: []\n")
	if err == nil || !strings.Contains(err.Error(), "style") {
		t.Errorf("unknown style: %v", err)
	}
}
