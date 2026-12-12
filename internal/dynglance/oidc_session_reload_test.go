package dynglance

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestOIDCSessionStoreSurvivesReloadOfSameProvider(t *testing.T) {
	a := oidcSessionStoreFor(&oidcConfig{IssuerURL: "https://idp.example", ClientID: "dash"})
	b := oidcSessionStoreFor(&oidcConfig{IssuerURL: "https://idp.example", ClientID: "dash", AllowedUsers: []string{"x"}})
	if a != b {
		t.Fatal("reload with the same issuer and client ID got a new session store")
	}

	c := oidcSessionStoreFor(&oidcConfig{IssuerURL: "https://other.example", ClientID: "dash"})
	if c == a {
		t.Fatal("a different issuer reused the old session store")
	}
	d := oidcSessionStoreFor(&oidcConfig{IssuerURL: "https://other.example", ClientID: "other"})
	if d == c {
		t.Fatal("a different client ID reused the old session store")
	}
}

func newOIDCSessionTestApp(cfg *oidcConfig) *application {
	app := &application{OIDCEnabled: true, oidcSessions: newSessionStore()}
	app.Config.Auth.OIDC = cfg
	return app
}

func oidcSessionRequest(app *application, username string, groups []string) *http.Request {
	app.oidcSessions.set("sid-"+username, &oidcSession{Username: username, Groups: groups, CreatedAt: time.Now()})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: OIDC_SESSION_COOKIE_NAME, Value: "sid-" + username})
	return req
}

func TestOIDCSessionRecheckedAgainstCurrentConfig(t *testing.T) {
	cases := map[string]struct {
		cfg      *oidcConfig
		users    map[string]*user
		username string
		groups   []string
		allowed  bool
	}{
		"no allowlist":             {&oidcConfig{}, nil, "bob", nil, true},
		"allowed user":             {&oidcConfig{AllowedUsers: []string{"alice"}}, nil, "alice", nil, true},
		"allowed group":            {&oidcConfig{AllowedGroups: []string{"admins"}}, nil, "bob", []string{"users", "admins"}, true},
		"removed from allowlist":   {&oidcConfig{AllowedUsers: []string{"alice"}}, nil, "bob", nil, false},
		"group no longer allowed":  {&oidcConfig{AllowedGroups: []string{"admins"}}, nil, "bob", []string{"users"}, false},
		"password user now exists": {&oidcConfig{}, map[string]*user{"bob": {}}, "bob", nil, false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			app := newOIDCSessionTestApp(tc.cfg)
			app.Config.Auth.Users = tc.users
			req := oidcSessionRequest(app, tc.username, tc.groups)

			got := app.getAuthenticatedUser(httptest.NewRecorder(), req)
			if (got != nil) != tc.allowed {
				t.Fatalf("authenticated = %v, want %v", got != nil, tc.allowed)
			}
			if _, kept := app.oidcSessions.get("sid-" + tc.username); kept != tc.allowed {
				t.Fatalf("session kept = %v, want %v", kept, tc.allowed)
			}
		})
	}
}
