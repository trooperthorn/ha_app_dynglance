package dynglance

import "testing"

func TestTitleToSlug(t *testing.T) {
	// The slug becomes the single path segment of the page routes (GET /{page}
	// and GET /api/pages/{page}/content), so URL separators left in the slug
	// make the page unreachable.
	tests := []struct {
		name  string
		title string
		want  string
	}{
		{"spaces", "RSS Feeds", "rss-feeds"},
		{"repeated spaces", "RSS   Feeds", "rss-feeds"},
		{"path separator", "RSS / Feeds", "rss-feeds"},
		{"backslash", `Media\Music`, "media-music"},
		{"query separator", "FAQ?", "faq"},
		{"fragment separator", "Week #2", "week-2"},
		{"percent", "100% Uptime", "100-uptime"},
		{"leading and trailing separators", "/ Homelab /", "homelab"},
		{"dots preserved", "Homelab 2.0", "homelab-2.0"},
		{"apostrophes preserved", "Bob's Setup", "bob's-setup"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := titleToSlug(tt.title); got != tt.want {
				t.Errorf("titleToSlug(%q) = %q, want %q", tt.title, got, tt.want)
			}
		})
	}
}
