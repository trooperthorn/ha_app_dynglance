package dynglance

import (
	"context"
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func executeCustomAPITestTemplate(t *testing.T, text string, data any) string {
	t.Helper()
	tmpl, err := template.New("").Funcs(customAPITemplateFuncs(nil)).Parse(text)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	var out strings.Builder
	if err := tmpl.Execute(&out, data); err != nil {
		t.Fatalf("execute: %v", err)
	}
	return out.String()
}

func TestCustomAPIWithAllowInsecure(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":"yes"}`))
	}))
	defer srv.Close()

	cases := map[string]struct {
		arg  string
		want string
	}{
		"bool true":    {`true`, "yes"},
		"string true":  {`"TRUE"`, "yes"},
		"bool false":   {`false`, ""},
		"string false": {`"no"`, ""},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := executeCustomAPITestTemplate(t,
				`{{ (newRequest .URL | withAllowInsecure `+tc.arg+` | getResponse).JSON.String "ok" }}`,
				map[string]string{"URL": srv.URL})
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func basicAuthEchoServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok {
			_, _ = w.Write([]byte(`{"auth":"none"}`))
			return
		}
		_, _ = w.Write([]byte(`{"auth":"` + user + `:` + pass + `"}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCustomAPIBasicAuthOption(t *testing.T) {
	srv := basicAuthEchoServer(t)

	var req CustomAPIRequest
	doc := "url: " + srv.URL + "\nbasic-auth:\n  username: user\n  password: secret\n"
	if err := yaml.Unmarshal([]byte(doc), &req); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if err := req.initialize(); err != nil {
		t.Fatalf("initialize: %v", err)
	}

	data, err := fetchCustomAPIResponse(context.Background(), &req)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if got := data.JSON.String("auth"); got != "user:secret" {
		t.Fatalf("auth = %q, want %q", got, "user:secret")
	}
}

func TestCustomAPIWithBasicAuth(t *testing.T) {
	srv := basicAuthEchoServer(t)

	got := executeCustomAPITestTemplate(t,
		`{{ (newRequest .URL | withBasicAuth "user" "secret" | getResponse).JSON.String "auth" }}`,
		map[string]string{"URL": srv.URL})
	if got != "user:secret" {
		t.Fatalf("auth = %q, want %q", got, "user:secret")
	}

	got = executeCustomAPITestTemplate(t,
		`{{ (newRequest .URL | getResponse).JSON.String "auth" }}`,
		map[string]string{"URL": srv.URL})
	if got != "none" {
		t.Fatalf("auth without credentials = %q, want %q", got, "none")
	}
}
