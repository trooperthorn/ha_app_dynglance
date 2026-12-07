package dynglance

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"
)

func TestSessionTokensAreUniqueAndRevocable(t *testing.T) {
	secret := make([]byte, AUTH_SECRET_KEY_LENGTH)
	hash, err := computeUsernameHash("admin", "pw", secret)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	a, err := generateSessionToken(hash, secret, now)
	if err != nil {
		t.Fatal(err)
	}
	b, err := generateSessionToken(hash, secret, now)
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("tokens issued in the same second must differ (nonce)")
	}

	revokeSessionToken(a)
	if !sessionTokenRevoked(a) {
		t.Fatal("revoked token not reported as revoked")
	}
	if sessionTokenRevoked(b) {
		t.Fatal("unrelated token reported as revoked")
	}
}

func TestUsernameHashChangesWithCredential(t *testing.T) {
	secret := make([]byte, AUTH_SECRET_KEY_LENGTH)
	before, _ := computeUsernameHash("admin", "old", secret)
	after, _ := computeUsernameHash("admin", "new", secret)
	if string(before) == string(after) {
		t.Fatal("changing the password must change the username hash")
	}
}

func TestUserWithPasswordRejectsUnknownAndWrong(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("right"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	dummy, _ := bcrypt.GenerateFromPassword([]byte("dummy"), bcrypt.MinCost)

	app := &application{}
	app.Config.Auth.Users = map[string]*user{"admin": {PasswordHash: hash}}
	app.Config.Auth.dummyPasswordHash = dummy

	if app.userWithPassword("admin", "right") == nil {
		t.Fatal("valid credentials rejected")
	}
	if app.userWithPassword("admin", "wrong") != nil {
		t.Fatal("wrong password accepted")
	}
	if app.userWithPassword("nobody", "dummy") != nil {
		t.Fatal("unknown user accepted with the dummy password")
	}
}

func TestSameOriginMiddleware(t *testing.T) {
	app := &application{}
	handler := app.sameOriginMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	cases := []struct {
		name   string
		method string
		host   string
		header map[string]string
		cookie bool
		want   int
	}{
		{"get from anywhere", http.MethodGet, "dash.lan", map[string]string{"Origin": "https://evil.example"}, true, http.StatusNoContent},
		{"same host post", http.MethodPost, "dash.lan:8080", map[string]string{"Origin": "http://dash.lan:8080"}, true, http.StatusNoContent},
		{"cross site post", http.MethodPost, "dash.lan:8080", map[string]string{"Origin": "https://evil.example"}, true, http.StatusForbidden},
		{"ha ingress post", http.MethodPost, "172.30.33.5:8080", map[string]string{"Origin": "https://ha.example:8123", "X-Forwarded-Host": "ha.example:8123"}, true, http.StatusNoContent},
		{"ingress cross site post", http.MethodPost, "172.30.33.5:8080", map[string]string{"Origin": "https://evil.example", "X-Forwarded-Host": "ha.example:8123"}, true, http.StatusForbidden},
		{"api client no origin no cookie", http.MethodPost, "dash.lan", nil, false, http.StatusNoContent},
		{"browser without origin but cookies", http.MethodPost, "dash.lan", nil, true, http.StatusForbidden},
		{"null origin", http.MethodPost, "dash.lan", map[string]string{"Origin": "null"}, true, http.StatusForbidden},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest(c.method, "http://"+c.host+"/api/x", strings.NewReader(""))
			r.Host = c.host
			for k, v := range c.header {
				r.Header.Set(k, v)
			}
			if c.cookie {
				r.AddCookie(&http.Cookie{Name: AUTH_SESSION_COOKIE_NAME, Value: "x"})
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, r)
			if rec.Code != c.want {
				t.Fatalf("got %d, want %d", rec.Code, c.want)
			}
		})
	}
}

func TestRedactedError(t *testing.T) {
	err := redactedError(errors.New(`Get "http://plex:32400/library?X-Plex-Token=abcd&x=1": timeout`))
	if strings.Contains(err.Error(), "abcd") {
		t.Fatalf("token not redacted: %s", err)
	}
	if !strings.Contains(err.Error(), "x=1") {
		t.Fatalf("non-secret param removed: %s", err)
	}
}

func TestReadLimited(t *testing.T) {
	if _, err := readLimited(strings.NewReader(strings.Repeat("a", maxResponseBytes+1))); !errors.Is(err, errResponseTooLarge) {
		t.Fatalf("oversized body not rejected: %v", err)
	}
	if b, err := readLimited(strings.NewReader("ok")); err != nil || string(b) != "ok" {
		t.Fatalf("small body: %q %v", b, err)
	}
}

func TestMonitorRequiresSiteURL(t *testing.T) {
	cases := map[string]struct {
		yaml    string
		wantErr bool
	}{
		"missing url":    {"sites:\n  - title: No URL\n", true},
		"url":            {"sites:\n  - title: Ok\n    url: https://example.com\n", false},
		"check-url only": {"sites:\n  - title: Ok\n    check-url: http://10.0.0.2/health\n", false},
		"method, no url": {"sites:\n  - title: Bad\n    method: HEAD\n", true},
		"bad method":     {"sites:\n  - title: Bad\n    url: https://example.com\n    method: DELETE\n", true},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var widget monitorWidget
			if err := yaml.Unmarshal([]byte(c.yaml), &widget); err != nil {
				t.Fatal(err)
			}
			err := widget.initialize()
			if (err != nil) != c.wantErr {
				t.Fatalf("initialize() error = %v, wantErr %v", err, c.wantErr)
			}
		})
	}
}
