package dynglance

import (
	"strings"
	"testing"
)

const linkTargetTestConfig = `link-target: _parent
pages:
  - name: Home
    link-target: _top
    columns:
      - size: full
        widgets:
          - type: bookmarks
            groups:
              - links:
                  - title: Default
                    url: https://a.example
                  - title: Same tab
                    url: https://b.example
                    same-tab: true
              - target: _blank
                links:
                  - title: Group target
                    url: https://c.example
          - type: monitor
            sites:
              - title: Default
                url: https://d.example
              - title: New tab
                url: https://e.example
                same-tab: false
          - type: group
            widgets:
              - type: bookmarks
                groups:
                  - links:
                      - title: Nested
                        url: https://f.example
  - name: Other
    columns:
      - size: full
        widgets:
          - type: bookmarks
            groups:
              - links:
                  - title: Global
                    url: https://g.example
`

func TestPageLinkTarget(t *testing.T) {
	cfg, err := newConfigFromYAML([]byte(linkTargetTestConfig))
	if err != nil {
		t.Fatal(err)
	}

	home := cfg.Pages[0].Columns[0].Widgets
	bookmarks := home[0].(*bookmarksWidget)
	if got := []string{bookmarks.Groups[0].Links[0].Target, bookmarks.Groups[0].Links[1].Target, bookmarks.Groups[1].Links[0].Target}; strings.Join(got, ",") != "_top,,_blank" {
		t.Errorf("bookmarks targets = %q", got)
	}

	monitor := home[1].(*monitorWidget)
	if got := monitor.Sites[0].Target + "," + monitor.Sites[1].Target; got != "_top,_blank" {
		t.Errorf("monitor targets = %q", got)
	}
	monitor.ContentAvailable = true
	for i := range monitor.Sites {
		monitor.Sites[i].URL = monitor.Sites[i].DefaultURL
		monitor.Sites[i].Status = &siteStatus{Code: 200}
		monitor.Sites[i].StatusStyle = "ok"
	}
	if html := string(monitor.Render()); !strings.Contains(html, `target="_top"`) {
		t.Error("monitor link rendered without the page target")
	}

	nested := home[2].(*groupWidget).Widgets[0].(*bookmarksWidget)
	if got := nested.Groups[0].Links[0].Target; got != "_top" {
		t.Errorf("bookmarks inside a group = %q", got)
	}

	other := cfg.Pages[1].Columns[0].Widgets[0].(*bookmarksWidget)
	if got := other.Groups[0].Links[0].Target; got != "_parent" {
		t.Errorf("page without link-target = %q, want the top-level _parent", got)
	}

	if _, err := newConfigFromYAML([]byte(strings.Replace(linkTargetTestConfig, "link-target: _top", "link-target: popup", 1))); err == nil || !strings.Contains(err.Error(), "link-target") {
		t.Errorf("invalid link-target: %v", err)
	}
}

func TestLinkTargetFor(t *testing.T) {
	yes, no := true, false
	cases := []struct {
		sameTab *bool
		def     string
		want    string
	}{
		{nil, "", "_blank"},
		{nil, "_top", "_top"},
		{nil, "_self", ""},
		{&yes, "_top", ""},
		{&no, "_top", "_blank"},
	}
	for _, c := range cases {
		if got := linkTargetFor(c.sameTab, c.def); got != c.want {
			t.Errorf("linkTargetFor(%v, %q) = %q, want %q", c.sameTab, c.def, got, c.want)
		}
	}
}
