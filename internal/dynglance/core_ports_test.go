package dynglance

import (
	"context"
	"html/template"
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

// A clash used to leave one page unreachable. The later page now gets a
// numbered slug, so both are served and the config still loads.
func TestDuplicatePageSlugsAreNumbered(t *testing.T) {
	page := func(fields string) string {
		return "  - " + fields + "\n    columns:\n      - size: full\n        widgets: []\n"
	}

	tests := []struct {
		name  string
		pages string
		want  []string
	}{
		{"names differ only in case", page("name: Home") + page("name: home"), []string{"home", "home-2"}},
		{"names differ only in separators", page("name: RSS / Feeds") + page("name: RSS Feeds"), []string{"rss-feeds", "rss-feeds-2"}},
		{"explicit slug matches a name", page("name: Feeds") + page("name: Other\n    slug: feeds"), []string{"feeds", "feeds-2"}},
		{"three of the same", page("name: Home") + page("name: Home") + page("name: Home"), []string{"home", "home-2", "home-3"}},
		{"numbered slug already taken", page("name: Home") + page("name: Home 2") + page("name: Home"), []string{"home", "home-2", "home-3"}},
		{"later page has an empty slug", page("name: Home") + page(`name: "?"`), []string{"home", "page"}},
		{"first page with an empty slug is served at /", page(`name: "?"`) + page("name: Feeds"), []string{"", "feeds"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := newConfigFromYAML([]byte("pages:\n" + tt.pages))
			if err != nil {
				t.Fatalf("config was refused: %v", err)
			}
			app, err := newApplication(cfg)
			if err != nil {
				t.Fatalf("application: %v", err)
			}
			for i, want := range tt.want {
				if got := cfg.Pages[i].Slug; got != want {
					t.Errorf("page %d slug = %q, want %q", i+1, got, want)
				}
				if app.slugToPage[want] == nil {
					t.Errorf("slug %q is not served", want)
				}
			}
		})
	}
}

func TestExtensionTitleURLDropsScriptSchemes(t *testing.T) {
	titleURL := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(extensionHeaderTitleURL, titleURL)
		w.Write([]byte("hello"))
	}))
	defer srv.Close()

	for raw, want := range map[string]string{
		"javascript:alert(1)":     "",
		" JavaScript:alert(1)":    "",
		"data:text/html,<b>x</b>": "",
		"vbscript:msgbox(1)":      "",
		"https://example.com/":    "https://example.com/",
		"/status":                 "/status",
		"steam://open/games":      "steam://open/games",
	} {
		titleURL = raw
		ext, err := fetchExtension(extensionRequestOptions{URL: srv.URL})
		if err != nil {
			t.Fatalf("fetchExtension: %v", err)
		}
		if ext.TitleURL != want {
			t.Errorf("Widget-Title-URL %q gave title URL %q, want %q", raw, ext.TitleURL, want)
		}
	}
}

func TestLobstersDiscussionURLMustBeHTTP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[
			{"title": "bad", "url": "https://example.com/a", "comments_url": "javascript:alert(1)"},
			{"title": "good", "url": "https://example.com/b", "comments_url": "https://lobste.rs/s/abc"}
		]`))
	}))
	defer srv.Close()

	posts, err := fetchLobstersPostsFromFeed(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("fetchLobstersPostsFromFeed: %v", err)
	}
	if len(posts) != 2 {
		t.Fatalf("got %d posts, want 2", len(posts))
	}
	if posts[0].DiscussionUrl != "" {
		t.Errorf("javascript: comments_url kept as %q", posts[0].DiscussionUrl)
	}
	if posts[1].DiscussionUrl != "https://lobste.rs/s/abc" {
		t.Errorf("https comments_url = %q", posts[1].DiscussionUrl)
	}
}

// The login page is shown before sign-in, so it must not carry the custom footer HTML.
func TestCustomFooterHiddenBeforeSignIn(t *testing.T) {
	app := newIngressTestApp(t, `
branding:
  custom-footer: <p>private-footer-text</p>
`)

	render := func(tmpl *template.Template, pg *page) string {
		data := &templateData{App: app, Page: pg}
		app.populateTemplateRequestData(&data.Request, httptest.NewRequest("GET", "/", nil))
		var out strings.Builder
		if err := tmpl.Execute(&out, data); err != nil {
			t.Fatalf("%s: %v", tmpl.Name(), err)
		}
		return out.String()
	}

	if strings.Contains(render(loginPageTemplate, nil), "private-footer-text") {
		t.Error("login page shows the custom footer")
	}
	if !strings.Contains(render(pageTemplate, &app.Config.Pages[0]), "private-footer-text") {
		t.Error("signed-in page lost the custom footer")
	}
}
