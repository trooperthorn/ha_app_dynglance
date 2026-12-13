package dynglance

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func callWidgetTest(t *testing.T, app *application, fields []builderField) widgetTestResponse {
	t.Helper()
	body, _ := json.Marshal(widgetTestRequest{Widget: builderWidget{Fields: fields}})
	r := httptest.NewRequest("POST", "/", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	app.handleSettingsWidgetTest(w, r, &settingsEditor{Name: "alice"})
	var resp widgetTestResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %v %s", w.Code, err, w.Body.String())
	}
	return resp
}

var str = builderString

func TestSettingsWidgetTest(t *testing.T) {
	secrets := useTestSecretsDir(t)
	writeSettingsTestFile(t, filepath.Join(secrets, "api_token"), "s3cr3t-value")
	app, _ := newSettingsTestApp(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("token") != "s3cr3t-value" {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		if r.URL.Path == "/denied" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("bad token s3cr3t-value"))
			return
		}
		_, _ = w.Write([]byte(`{"n": 1}`))
	}))
	defer server.Close()

	ok := callWidgetTest(t, app, []builderField{
		str("type", "custom-api"),
		str("url", server.URL+"/ok?token=${secret:api_token}"),
		str("template", "{{ .JSON.Int \"n\" }}"),
	})
	if !ok.OK || ok.Error != "" || ok.LatencyMs < 0 {
		t.Errorf("working widget: %+v", ok)
	}

	denied := callWidgetTest(t, app, []builderField{
		str("type", "custom-api"),
		str("url", server.URL+"/denied?token=${secret:api_token}"),
		str("template", "x"),
	})
	if denied.OK || denied.Status != 401 || denied.Error == "" {
		t.Errorf("refused widget: %+v", denied)
	}
	if strings.Contains(denied.Error, "s3cr3t-value") {
		t.Errorf("the secret is in the error: %q", denied.Error)
	}

	broken := callWidgetTest(t, app, []builderField{str("type", "no-such-widget")})
	if broken.OK || !strings.Contains(broken.Error, "no-such-widget") {
		t.Errorf("unknown type: %+v", broken)
	}
}

func TestRedactTestError(t *testing.T) {
	got := redactTestError(`Get "https://user:pa55@host/api?apikey=abc123&x=1": refused, body: hunter2`, []string{"hunter2"})
	for _, leak := range []string{"pa55", "abc123", "hunter2"} {
		if strings.Contains(got, leak) {
			t.Errorf("%q leaks %s", got, leak)
		}
	}
	if !strings.Contains(got, "x=1") || !strings.Contains(got, "host/api") {
		t.Errorf("redacted too much: %q", got)
	}
}
