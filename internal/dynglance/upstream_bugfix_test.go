package dynglance

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestReleaseRequestSourcePrefix(t *testing.T) {
	cases := map[string]struct {
		doc      string
		source   releaseSource
		repoName string
	}{
		"string form":         {`gitlab:owner/repo`, releaseSourceGitlab, "owner/repo"},
		"struct form":         {`repository: gitlab:owner/repo`, releaseSourceGitlab, "owner/repo"},
		"struct form default": {`repository: owner/repo`, releaseSourceGithub, "owner/repo"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var r releaseRequest
			if err := yaml.Unmarshal([]byte(tc.doc), &r); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if r.source != tc.source || r.Repository != tc.repoName {
				t.Fatalf("got source %q repository %q, want %q %q", r.source, r.Repository, tc.source, tc.repoName)
			}
		})
	}

	var r releaseRequest
	if err := yaml.Unmarshal([]byte(`repository: nope:owner/repo`), &r); err == nil {
		t.Fatal("unknown source prefix in struct form was accepted")
	}
}

func TestQbLoginStatusHandling(t *testing.T) {
	cases := map[string]struct {
		status int
		body   string
		ok     bool
	}{
		"qBittorrent 5.2+ 204": {http.StatusNoContent, "", true},
		"older 200 Ok.":        {http.StatusOK, "Ok.", true},
		"200 Fails.":           {http.StatusOK, "Fails.", false},
		"403 banned":           {http.StatusForbidden, "", false},
		"200 with empty body":  {http.StatusOK, "", false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			widget := &torrentingWidget{}
			host := &TorrentingHostConfig{URL: srv.URL, client: srv.Client()}
			err := widget.qbLogin(context.Background(), host)
			if (err == nil) != tc.ok {
				t.Fatalf("qbLogin error = %v, want ok=%v", err, tc.ok)
			}
		})
	}
}

func TestChangeDetectionWatchLink(t *testing.T) {
	cases := map[string]struct {
		body string
		want string
	}{
		"open_link":        {`{"title":"t","open_link":"https://new.example/","url":"https://old.example/","last_changed":10}`, "https://new.example/"},
		"url only (older)": {`{"title":"t","url":"https://old.example/","last_changed":10}`, "https://old.example/"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			watches, err := fetchWatchesFromChangeDetection(srv.Client(), srv.URL, []string{"id-" + name}, "")
			if err != nil {
				t.Fatalf("fetch: %v", err)
			}
			if len(watches) != 1 || watches[0].URL != tc.want {
				t.Fatalf("got %+v, want URL %q", watches, tc.want)
			}
		})
	}
}

// jellyfinAuthServer fails the test if the token ever travels in the query string,
// and fails it unless every request carries the token in a header.
func jellyfinAuthServer(t *testing.T, token, serverType string, body func(path string) string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("api_key") {
			t.Errorf("%s: token sent in query string: %s", r.URL.Path, r.URL.RawQuery)
		}
		if got, want := r.Header.Get("Authorization"), `MediaBrowser Token="`+token+`"`; got != want {
			t.Errorf("%s: Authorization = %q, want %q", r.URL.Path, got, want)
		}
		if serverType == "emby" && r.Header.Get("X-Emby-Token") != token {
			t.Errorf("%s: X-Emby-Token missing for Emby", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body(r.URL.Path)))
	}))
}

func TestJellyfinEmbySessionsSendTokenInHeader(t *testing.T) {
	for _, serverType := range []string{"jellyfin", "emby"} {
		t.Run(serverType, func(t *testing.T) {
			token := "tok-sessions-" + serverType
			srv := jellyfinAuthServer(t, token, serverType, func(string) string { return `[]` })
			defer srv.Close()

			widget := &playingWidget{}
			host := &PlayingHostConfig{BaseURL: srv.URL, Token: token}
			var err error
			if serverType == "jellyfin" {
				_, err = widget.fetchJellyfinSessions(context.Background(), host)
			} else {
				_, err = widget.fetchEmbySessions(context.Background(), host)
			}
			if err != nil {
				t.Fatalf("fetch sessions: %v", err)
			}
		})
	}
}

func TestJellyfinEmbyLatestSendsTokenInHeader(t *testing.T) {
	for _, serverType := range []string{"jellyfin", "emby"} {
		t.Run(serverType, func(t *testing.T) {
			token := "tok-latest-" + serverType
			srv := jellyfinAuthServer(t, token, serverType, func(path string) string {
				switch path {
				case "/Users":
					return `[{"Id":"u1","Name":"admin"}]`
				case "/UserViews":
					return `{"Items":[{"Id":"lib1","Name":"Movies"}]}`
				default:
					return `[]`
				}
			})
			defer srv.Close()

			widget := &latestMediaWidget{ItemCount: 5}
			host := &latestMediaHostConfig{BaseURL: srv.URL, Token: token, Libraries: []string{"Movies"}}
			if _, err := widget.fetchJellyfinEmbyLatest(context.Background(), host, serverType); err != nil {
				t.Fatalf("fetch latest: %v", err)
			}
		})
	}
}
