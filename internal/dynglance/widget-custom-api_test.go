package dynglance

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
