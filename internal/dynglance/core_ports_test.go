package dynglance

import (
	"slices"
	"testing"
)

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

func TestSelfhstIconsPinnedToMainBranch(t *testing.T) {
	icon := newCustomIconField("sh:home-assistant")
	want := "https://cdn.jsdelivr.net/gh/selfhst/icons@main/svg/home-assistant.svg"
	if string(icon.URL) != want {
		t.Fatalf("sh: icon URL = %q, want %q", icon.URL, want)
	}

	fallbacks := iconFallbackURLs(want)
	wantFallbacks := []string{
		"https://cdn.jsdelivr.net/gh/selfhst/icons@main/webp/home-assistant.webp",
		"https://cdn.jsdelivr.net/gh/selfhst/icons@main/png/home-assistant.png",
	}
	if !slices.Equal(fallbacks, wantFallbacks) {
		t.Errorf("fallbacks = %q, want %q", fallbacks, wantFallbacks)
	}

	// Full URLs written in the old form keep their fallbacks.
	if got := iconFallbackURLs("https://cdn.jsdelivr.net/gh/selfhst/icons/svg/x.svg"); len(got) != 2 {
		t.Errorf("fallbacks for unpinned URL = %q", got)
	}
}

// The Reddit JSON API now rejects these requests, so the step always failed.
func TestDiagnoseSkipsRedditAPI(t *testing.T) {
	for _, step := range diagnosticSteps {
		if step.name == "fetch data from Reddit API" {
			t.Fatalf("diagnose still runs %q", step.name)
		}
	}
}
