package dynglance

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const navidromeTestNowPlaying = `{"subsonic-response":{"status":"ok","nowPlaying":{"entry":[
	{"id":"1","username":"old","title":"Legacy","duration":240,"minutesAgo":1},
	{"id":"2","username":"exact","title":"Exact","duration":240,"minutesAgo":0,"state":"playing","positionMs":95500},
	{"id":"3","username":"paused","title":"Paused","duration":240,"minutesAgo":0,"state":"paused","positionMs":30000},
	{"id":"4","username":"done","title":"Done","duration":180,"minutesAgo":3}
]}}}`

func fetchNavidromeTestSessions(t *testing.T, showPaused bool) map[string]mediaSession {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/getNowPlaying.view" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(navidromeTestNowPlaying))
	}))
	t.Cleanup(srv.Close)

	noThumbnails := false
	widget := &playingWidget{ShowPaused: showPaused, ShowThumbnail: &noThumbnails}
	sessions, err := widget.fetchNavidromeSessions(context.Background(), &PlayingHostConfig{BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}

	byUser := make(map[string]mediaSession)
	for _, s := range sessions {
		byUser[s.UserName] = s
	}
	return byUser
}

func TestNavidromeSessionState(t *testing.T) {
	sessions := fetchNavidromeTestSessions(t, true)

	if s := sessions["paused"]; s.IsPlaying || s.State != "paused" {
		t.Errorf("paused entry: IsPlaying=%v State=%q, want false and paused", s.IsPlaying, s.State)
	}
	if s := sessions["exact"]; !s.IsPlaying || s.Offset != 95500 || s.Coarse {
		t.Errorf("exact entry: IsPlaying=%v Offset=%d Coarse=%v, want true 95500 false", s.IsPlaying, s.Offset, s.Coarse)
	}
	if s := sessions["old"]; !s.IsPlaying || s.Offset != 60000 || !s.Coarse {
		t.Errorf("entry without state: IsPlaying=%v Offset=%d Coarse=%v, want true 60000 true", s.IsPlaying, s.Offset, s.Coarse)
	}
	if _, ok := sessions["done"]; ok {
		t.Error("entry whose offset reached its duration is still listed")
	}

	if _, ok := fetchNavidromeTestSessions(t, false)["paused"]; ok {
		t.Error("paused entry listed with show-paused off")
	}
}

func TestPlayingTemplateMarksCoarseSessions(t *testing.T) {
	widget := &playingWidget{
		widgetBase: widgetBase{ContentAvailable: true},
		Sessions: []mediaSession{
			{ServerURL: "http://nd", UserName: "a", Title: "Song", IsPlaying: true, Coarse: true, Duration: 1000},
		},
	}

	html := string(widget.Render())
	if !strings.Contains(html, `data-coarse="true"`) || !strings.Contains(html, `data-title="Song"`) {
		t.Fatalf("session is missing data-coarse or data-title: %s", html)
	}
}
