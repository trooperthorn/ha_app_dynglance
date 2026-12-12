package dynglance

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestPiholeV6WithoutPasswordSkipsAuth(t *testing.T) {
	authCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth":
			authCalls++
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		case "/api/stats/summary":
			w.Write([]byte(`{"queries":{"total":100,"blocked":25,"percent_blocked":25},"gravity":{"domains_being_blocked":5000}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	stats, _, err := fetchPiholeStats(server.URL, false, "", "", false, false)
	if err != nil {
		t.Fatalf("passwordless Pi-hole failed: %v", err)
	}
	if authCalls != 0 {
		t.Fatalf("made %d auth requests without a password", authCalls)
	}
	if stats.TotalQueries != 100 || stats.BlockedQueries != 25 {
		t.Fatalf("got %d total %d blocked", stats.TotalQueries, stats.BlockedQueries)
	}
}

// Sends every request the widget makes to the test server, keeping the path and query.
type redditTestTransport struct{ target *url.URL }

func (t redditTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = t.target.Scheme, t.target.Host
	return http.DefaultTransport.RoundTrip(r)
}

func redditTestWidget(t *testing.T, handler http.HandlerFunc) *redditWidget {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	target, _ := url.Parse(server.URL)

	widget := &redditWidget{Subreddit: "golang", SortBy: "hot", Limit: 15}
	widget.Proxy.client = &http.Client{Transport: redditTestTransport{target}}
	return widget
}

const redditTestFeed = `<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
<entry>
  <id>t3_abc</id>
  <title>First &amp;amp; post</title>
  <link href="https://www.reddit.com/r/golang/comments/abc/first/"/>
  <category term="golang"/>
  <updated>2026-12-01T10:00:00+00:00</updated>
  <published>2026-12-01T10:00:00+00:00</published>
  <content type="html">&lt;a href=&quot;https://go.dev/blog/x&quot;&gt;[link]&lt;/a&gt;</content>
</entry>
<entry>
  <id>t3_def</id>
  <title>Bad link</title>
  <link href="javascript:alert(1)"/>
  <published>2026-12-01T09:00:00+00:00</published>
  <content type="html"></content>
</entry>
</feed>`

func TestRedditRSSFallbackParsesFeed(t *testing.T) {
	widget := redditTestWidget(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/r/golang/hot/.rss" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(redditTestFeed))
	})

	posts, err := widget.fetchSubredditPostsFromRSS()
	if err != nil {
		t.Fatalf("rss fetch: %v", err)
	}
	if len(posts) != 2 {
		t.Fatalf("got %d posts, want 2", len(posts))
	}
	first := posts[0]
	if first.Title != "First & post" || !first.StatsUnknown || first.TargetUrl != "https://go.dev/blog/x" || first.TargetUrlDomain != "go.dev" {
		t.Fatalf("unexpected first post: %+v", first)
	}
	if posts[1].DiscussionUrl != "" {
		t.Fatalf("non-http link kept: %q", posts[1].DiscussionUrl)
	}
}

func resetRedditRSSBackoff(t *testing.T) {
	t.Helper()
	reset := func() {
		redditRSSRateLimit.Lock()
		redditRSSRateLimit.until = time.Time{}
		redditRSSRateLimit.Unlock()
	}
	reset()
	t.Cleanup(reset)
}

func TestRedditRSSBackoffFromHeaders(t *testing.T) {
	cases := map[string]struct {
		status  int
		headers map[string]string
		want    time.Duration
	}{
		"quota left":         {200, map[string]string{"x-ratelimit-remaining": "5", "x-ratelimit-reset": "300"}, 0},
		"quota exhausted":    {200, map[string]string{"x-ratelimit-remaining": "0", "x-ratelimit-reset": "300"}, 300 * time.Second},
		"429 retry-after":    {429, map[string]string{"retry-after": "120"}, 120 * time.Second},
		"429 without hints":  {429, nil, time.Minute},
		"no rate limit info": {200, nil, 0},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			resetRedditRSSBackoff(t)
			response := &http.Response{StatusCode: tc.status, Header: http.Header{}}
			for k, v := range tc.headers {
				response.Header.Set(k, v)
			}

			backoffRedditRSS(response)

			redditRSSRateLimit.Lock()
			got := time.Until(redditRSSRateLimit.until)
			redditRSSRateLimit.Unlock()

			if tc.want == 0 {
				if got > 0 {
					t.Fatalf("backed off for %s, want none", got)
				}
				return
			}
			if got < tc.want-5*time.Second || got > tc.want {
				t.Fatalf("backed off for %s, want about %s", got, tc.want)
			}
		})
	}
}

func TestRedditRSSSkipsRequestsDuringBackoff(t *testing.T) {
	resetRedditRSSBackoff(t)
	redditRSSRateLimit.Lock()
	redditRSSRateLimit.until = time.Now().Add(time.Minute)
	redditRSSRateLimit.Unlock()

	// Direct mode: no proxy and no request-url-template, so nothing may leave the process.
	widget := &redditWidget{Subreddit: "golang", SortBy: "hot"}
	_, err := widget.fetchSubredditPostsFromRSS()
	if !errors.Is(err, errRedditRateLimited) {
		t.Fatalf("got %v, want the rate limit error", err)
	}
}

func TestRedditKeepsPostsWhileRateLimited(t *testing.T) {
	resetRedditRSSBackoff(t)
	saved := getRedditGuestToken
	getRedditGuestToken = func() (string, error) { return "guest", nil }
	t.Cleanup(func() { getRedditGuestToken = saved })

	widget := redditTestWidget(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".rss") {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		http.Error(w, "blocked", http.StatusForbidden)
	})
	widget.Posts = forumPostList{{Title: "kept"}}

	widget.update(context.Background())

	if len(widget.Posts) != 1 || widget.Posts[0].Title != "kept" {
		t.Fatalf("posts replaced: %+v", widget.Posts)
	}
	if widget.Error != nil {
		t.Fatalf("rate limit shown as an error: %v", widget.Error)
	}
	if widget.Notice == nil {
		t.Fatal("rate limit notice missing")
	}
}
