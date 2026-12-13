package dynglance

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestWidgetTypeNamesMatchNewWidget(t *testing.T) {
	source, err := os.ReadFile("widget.go")
	if err != nil {
		t.Fatal(err)
	}
	start := bytes.Index(source, []byte("func newWidget("))
	end := bytes.Index(source[start:], []byte("\n}\n"))
	body := string(source[start : start+end])

	var accepted []string
	for _, match := range regexp.MustCompile(`(?m)^\s*case (.+):`).FindAllStringSubmatch(body, -1) {
		for _, name := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(match[1], -1) {
			if _, err := newWidget(name[1]); err == nil {
				accepted = append(accepted, name[1])
			}
		}
	}
	slices.Sort(accepted)
	listed := slices.Clone(widgetTypeNames)
	slices.Sort(listed)
	if !slices.Equal(accepted, listed) {
		t.Errorf("widgetTypeNames = %v\nnewWidget accepts %v", listed, accepted)
	}
}

func TestFormSchemas(t *testing.T) {
	schemas, err := buildFormSchemas()
	if err != nil {
		t.Fatal(err)
	}

	find := func(fields []formField, key string) *formField {
		for i := range fields {
			if fields[i].Key == key {
				return &fields[i]
			}
		}
		return nil
	}

	for scope, options := range formSelectOptions {
		fields := schemas.Widgets[scope]
		switch scope {
		case "page":
			fields = schemas.Page
		case "column":
			fields = schemas.Column
		case "locale":
			fields = schemas.Locale
		}
		for key := range options {
			if f := find(fields, key); f == nil || f.Kind != "select" {
				t.Errorf("select %s.%s has no field: %+v", scope, key, f)
			}
		}
	}

	checks := []struct {
		fields    []formField
		key, kind string
		common    bool
	}{
		{schemas.Widgets["home-assistant"], "token", "secret", false},
		{schemas.Widgets["html"], "source", "textarea", false},
		{schemas.Widgets["custom-api"], "template", "textarea", false},
		{schemas.Widgets["monitor"], "sites", "yaml", false},
		{schemas.Widgets["weather"], "title", "text", true},
		{schemas.Widgets["weather"], "cache", "text", true},
		{schemas.Widgets["weather"], "hide-header", "bool", true},
		{schemas.Page, "allowed-users", "list", false},
		{schemas.Page, "head-widgets", "yaml", false},
	}
	for _, c := range checks {
		f := find(c.fields, c.key)
		if f == nil || f.Kind != c.kind || f.Common != c.common {
			t.Errorf("%s: got %+v, want kind %s common %v", c.key, f, c.kind, c.common)
		}
	}
	for name, fields := range schemas.Widgets {
		if find(fields, "type") != nil {
			t.Errorf("%s lists type as an option", name)
		}
	}
	if find(schemas.Page, "columns") != nil {
		t.Error("page lists columns as an option")
	}
}

const builderSampleYAML = `pages:
  - name: Apps
    slug: apps
    width: wide
    allowed-users: [alice, bob]
    future-option: {a: 1}
    columns:
      - size: small
        widgets:
          - type: home-assistant
            title: House
            url: http://ha.local:8123
            token: ${secret:ha_token}
            entities:
              - entity: sensor.a
                name: A
          - type: weather
            location: London
            collapsible: true
            cache: 30m
      - size: full
        widgets:
          - type: monitor
            sites:
              - title: NAS
                url: https://nas.local
            not-a-known-option: 3
  - name: Empty
    columns: []
`

func decodeAny(t *testing.T, text []byte) any {
	t.Helper()
	var v any
	if err := yaml.Unmarshal(text, &v); err != nil {
		t.Fatalf("%v\n%s", err, text)
	}
	return v
}

func TestBuilderRoundTripKeepsEveryOption(t *testing.T) {
	pages, err := uiPagesToBuilder([]byte(builderSampleYAML))
	if err != nil {
		t.Fatal(err)
	}
	// Through JSON, as the page sends it.
	encoded, _ := json.Marshal(pages)
	var fromClient []builderPage
	if err := json.Unmarshal(encoded, &fromClient); err != nil {
		t.Fatal(err)
	}
	out, err := builderToUIPages(fromClient)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := decodeAny(t, out), decodeAny(t, []byte(builderSampleYAML)); !reflect.DeepEqual(got, want) {
		t.Errorf("round trip changed the pages:\n%s", out)
	}
	if !bytes.Contains(out, []byte(`token: "${secret:ha_token}"`)) {
		t.Errorf("reference not kept as written:\n%s", out)
	}
	if bytes.Index(out, []byte("slug:")) > bytes.Index(out, []byte("width:")) {
		t.Errorf("key order changed:\n%s", out)
	}
}

func TestBuilderValuesCannotChangeTheYAMLAroundThem(t *testing.T) {
	sneaky := "x\n    columns: []\n  - name: injected"
	title := "${secret:a} # not a comment"
	pages := []builderPage{{
		Fields: []builderField{{K: "name", V: builderValue{S: &sneaky, T: "str"}}},
		Columns: []builderColumn{{Widgets: []builderWidget{{Fields: []builderField{
			{K: "type", V: builderValue{S: ptr("clock"), T: "str"}},
			{K: "title", V: builderValue{S: &title, T: "str"}},
		}}}}},
	}}
	out, err := builderToUIPages(pages)
	if err != nil {
		t.Fatal(err)
	}
	back, err := uiPagesToBuilder(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(back) != 1 || *back[0].Fields[0].V.S != sneaky || *back[0].Columns[0].Widgets[0].Fields[1].V.S != title {
		t.Errorf("values changed:\n%s", out)
	}
}

func ptr[T any](v T) *T { return &v }

func TestBuilderRefusesBadInput(t *testing.T) {
	one := func(fields ...builderField) []builderPage {
		return []builderPage{{Fields: fields}}
	}
	cases := map[string][]builderPage{
		"bad key":       one(builderField{K: "a: b", V: builderValue{S: ptr("x")}}),
		"empty key":     one(builderField{K: "", V: builderValue{S: ptr("x")}}),
		"twice":         one(builderField{K: "name", V: builderValue{S: ptr("a")}}, builderField{K: "name", V: builderValue{S: ptr("b")}}),
		"columns field": one(builderField{K: "columns", V: builderValue{Y: ptr("[]")}}),
		"bad int":       one(builderField{K: "n", V: builderValue{S: ptr("1x"), T: "int"}}),
		"bad bool":      one(builderField{K: "n", V: builderValue{S: ptr("yes"), T: "bool"}}),
		"bad type":      one(builderField{K: "n", V: builderValue{S: ptr("1"), T: "binary"}}),
		"no value":      one(builderField{K: "n"}),
		"bad yaml":      one(builderField{K: "n", V: builderValue{Y: ptr("[unclosed")}}),
		"anchor":        one(builderField{K: "n", V: builderValue{Y: ptr("a: &x 1\nb: *x")}}),
	}
	for name, pages := range cases {
		if _, err := builderToUIPages(pages); err == nil {
			t.Errorf("%s: no error", name)
		}
	}

	empty := ""
	out, err := builderToUIPages(one(builderField{K: "head-widgets", V: builderValue{Y: &empty}}))
	if err != nil || bytes.Contains(out, []byte("head-widgets")) {
		t.Errorf("an empty YAML box should leave the option out: %v\n%s", err, out)
	}
}

func TestBuilderReadsOnlyShapesItCanKeep(t *testing.T) {
	for name, text := range map[string]string{
		"empty":         "",
		"only comments": "# nothing yet\n",
		"no pages":      "pages:\n",
	} {
		pages, err := uiPagesToBuilder([]byte(text))
		if err != nil || len(pages) != 0 {
			t.Errorf("%s: %v %v", name, pages, err)
		}
	}
	for name, text := range map[string]string{
		"anchors":     "pages:\n  - &p\n    name: A\n  - *p\n",
		"other key":   "server: {}\n",
		"page scalar": "pages:\n  - just text\n",
		"bad columns": "pages:\n  - name: A\n    columns: 3\n",
		"bad yaml":    "pages: [\n",
	} {
		if _, err := uiPagesToBuilder([]byte(text)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func useTestSecretsDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	old := settingsSecretsDir
	settingsSecretsDir = dir
	t.Cleanup(func() { settingsSecretsDir = old })
	return dir
}

func TestSettingsSecretNames(t *testing.T) {
	dir := useTestSecretsDir(t)

	writeSettingsTestFile(t, filepath.Join(dir, "ha_token"), "super-secret-value")
	writeSettingsTestFile(t, filepath.Join(dir, "bad name"), "x")
	os.Mkdir(filepath.Join(dir, "folder"), 0o700)

	if got := settingsSecretNames(); !slices.Equal(got, []string{"ha_token"}) {
		t.Errorf("names = %v", got)
	}

	app, _ := newSettingsTestApp(t)
	w := httptest.NewRecorder()
	app.handleSettingsBuilderGet(w, httptest.NewRequest("GET", "/", nil), &settingsEditor{Name: "alice"})
	if strings.Contains(w.Body.String(), "super-secret-value") {
		t.Error("the builder response holds a secret's value")
	}
	if !strings.Contains(w.Body.String(), `"secrets":["ha_token"]`) {
		t.Errorf("secret name missing: %s", w.Body.String())
	}
}

func TestBuilderEndpoints(t *testing.T) {
	writeSettingsTestFile(t, filepath.Join(useTestSecretsDir(t), "ha_token"), "token-value")
	app, dir := newSettingsTestApp(t)
	uiPath := filepath.Join(dir, "ui", "pages.yml")
	// allowed-users needs an auth method, which the test config doesn't have, and a page needs a column.
	valid := strings.Replace(builderSampleYAML, "    allowed-users: [alice, bob]\n", "", 1)
	valid = strings.Replace(valid, "  - name: Empty\n    columns: []\n", "", 1)
	writeSettingsTestFile(t, uiPath, "# my notes\n"+valid)

	w := httptest.NewRecorder()
	app.handleSettingsBuilderGet(w, httptest.NewRequest("GET", "/", nil), &settingsEditor{Name: "alice"})
	var loaded builderResponse
	if err := json.Unmarshal(w.Body.Bytes(), &loaded); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %v %s", w.Code, err, w.Body.String())
	}
	if loaded.Problem != "" || len(loaded.Pages) != 1 || !loaded.Comments || len(loaded.Schemas.Widgets) != len(widgetTypeNames) {
		t.Fatalf("loaded = problem %q, %d pages, comments %v", loaded.Problem, len(loaded.Pages), loaded.Comments)
	}

	// Rename the first page and save through the builder.
	loaded.Pages[0].Fields[0].V.S = ptr("Apps renamed")
	save := callSettings(t, app.handleSettingsBuilderSave, "POST", "/", builderSaveRequest{Pages: loaded.Pages, BaseVersion: loaded.Version}, "")
	if save.status != http.StatusOK || !save.resp.OK {
		t.Fatalf("save: %d %+v", save.status, save.resp)
	}
	written, _ := os.ReadFile(uiPath)
	if !bytes.Contains(written, []byte("name: Apps renamed")) || !bytes.Contains(written, []byte("future-option:")) {
		t.Errorf("written:\n%s", written)
	}
	entries, _ := listHistoryEntries(filepath.Join(dir, "ui", ".history"))
	if len(entries) != 2 { // the file as it was, then this save
		t.Errorf("history = %+v", entries)
	}

	// The old version is now stale.
	if stale := callSettings(t, app.handleSettingsBuilderSave, "POST", "/", builderSaveRequest{Pages: loaded.Pages, BaseVersion: loaded.Version}, ""); stale.status != http.StatusConflict {
		t.Errorf("stale save: %d %+v", stale.status, stale.resp)
	}

	// Check reports a config error and returns the YAML it checked.
	bad := []builderPage{{
		Fields:  []builderField{{K: "name", V: builderValue{S: ptr("Bad")}}},
		Columns: []builderColumn{{Fields: []builderField{{K: "size", V: builderValue{S: ptr("full")}}}, Widgets: []builderWidget{{Fields: []builderField{{K: "type", V: builderValue{S: ptr("no-such-widget")}}}}}}},
	}}
	w = httptest.NewRecorder()
	body, _ := json.Marshal(builderSaveRequest{Pages: bad})
	r := httptest.NewRequest("POST", "/", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	app.handleSettingsBuilderCheck(w, r, &settingsEditor{Name: "alice"})
	var check builderCheckResponse
	json.Unmarshal(w.Body.Bytes(), &check)
	if check.OK || !strings.Contains(check.Error, "no-such-widget") || !strings.Contains(check.YAML, "type: no-such-widget") {
		t.Errorf("check = %+v", check)
	}

	// A file the builder can't keep is reported, not rewritten.
	writeSettingsTestFile(t, uiPath, "pages:\n  - &a\n    name: A\n    columns: []\n")
	w = httptest.NewRecorder()
	app.handleSettingsBuilderGet(w, httptest.NewRequest("GET", "/", nil), &settingsEditor{Name: "alice"})
	json.Unmarshal(w.Body.Bytes(), &loaded)
	if !strings.Contains(loaded.Problem, "anchors") {
		t.Errorf("problem = %q", loaded.Problem)
	}
}
