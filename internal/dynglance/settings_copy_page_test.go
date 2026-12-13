package dynglance

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

const copyPageHandWritten = `server:
  host: 127.0.0.1
  port: 8080
pages:
  - name: Home
    columns:
      - size: full
        widgets:
          - type: custom-api
            url: https://example.com/api?token=${secret:api_token}
            template: x
          - type: monitor
            sites:
              - title: Router
                url: http://192.168.1.1
  - name: Anchored
    columns: &cols
      - size: full
        widgets: []
`

func TestBuilderOffersHandWrittenPagesToCopy(t *testing.T) {
	writeSettingsTestFile(t, filepath.Join(useTestSecretsDir(t), "api_token"), "token-value")
	dir := t.TempDir()
	configPath := filepath.Join(dir, "dynglance.yml")
	writeSettingsTestFile(t, configPath, copyPageHandWritten)
	cfg, err := loadTestConfig(t, configPath)
	if err != nil {
		t.Fatal(err)
	}
	app, err := newApplication(cfg)
	if err != nil {
		t.Fatal(err)
	}
	app.ConfigPath = configPath

	w := httptest.NewRecorder()
	app.handleSettingsBuilderGet(w, httptest.NewRequest("GET", "/", nil), &settingsEditor{Name: "alice"})
	var loaded builderResponse
	if err := json.Unmarshal(w.Body.Bytes(), &loaded); err != nil {
		t.Fatal(err)
	}
	if len(loaded.CopyablePages) != 1 {
		t.Fatalf("copyable pages = %d, want Home only (Anchored uses an anchor)", len(loaded.CopyablePages))
	}
	home := loaded.CopyablePages[0]
	if copiedFieldValue(home.Fields, "name") != "Home" || len(home.Columns) != 1 || len(home.Columns[0].Widgets) != 2 {
		t.Fatalf("home = %+v", home)
	}
	api := home.Columns[0].Widgets[0].Fields
	if got := copiedFieldValue(api, "url"); got != "https://example.com/api?token=${secret:api_token}" {
		t.Errorf("url = %q, want the reference kept, not the secret", got)
	}
	var sites string
	for _, f := range home.Columns[0].Widgets[1].Fields {
		if f.K == "sites" && f.V.Y != nil {
			sites = *f.V.Y
		}
	}
	if !strings.Contains(sites, "title: Router") {
		t.Errorf("sites = %q", sites)
	}
	if strings.Contains(w.Body.String(), "token-value") {
		t.Error("the secret's value is in the response")
	}
}

func copiedFieldValue(fields []builderField, key string) string {
	for _, f := range fields {
		if f.K == key && f.V.S != nil {
			return *f.V.S
		}
	}
	return ""
}
