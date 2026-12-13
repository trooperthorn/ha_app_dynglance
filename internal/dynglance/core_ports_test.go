package dynglance

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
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

// The live-update stream lasts far longer than the server's ReadTimeout and must not be cut off by it.
func TestSSEStreamOutlivesServerReadTimeout(t *testing.T) {
	app := newIngressTestApp(t, "")
	app.DynamicUpdateEnabled = true

	srv := httptest.NewUnstartedServer(http.HandlerFunc(app.handleSSEUpdates))
	srv.Config.ReadTimeout = 100 * time.Millisecond
	srv.Start()
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	closed := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, resp.Body)
		closed <- err
	}()

	select {
	case err := <-closed:
		t.Fatalf("stream closed after the read timeout (err %v)", err)
	case <-time.After(time.Second):
	}
}

func TestDuplicatePageSlugsAreRejected(t *testing.T) {
	cfg, err := newConfigFromYAML([]byte(`
pages:
  - name: Home
    columns:
      - size: full
        widgets: []
  - name: home
    columns:
      - size: full
        widgets: []
`))
	if err != nil {
		t.Fatalf("config: %v", err)
	}

	_, err = newApplication(cfg)
	if err == nil {
		t.Fatal("two pages with the slug \"home\" were accepted; the first one would be unreachable")
	}
	if !strings.Contains(err.Error(), `"home"`) {
		t.Errorf("error does not name the slug: %v", err)
	}
}
