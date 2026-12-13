package dynglance

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func decodeWithVariables(text string) (map[string]any, error) {
	var out map[string]any
	err := parseConfigVariables([]byte(text), &out)
	return out, err
}

func setTestEnv(t *testing.T) {
	t.Helper()
	for k, v := range map[string]string{
		"HOST":           "0.0.0.0",
		"PORT":           "8080",
		"RSS_TITLE":      "News",
		"RSS_CATEGORY":   "tech",
		"RSS_LIMIT":      "10",
		"RSS_URL":        "https://example.com/feed.xml",
		"OIDC_SECRET":    "s3cret",
		"IMMICH_URL":     "immich.lan",
		"IMMICH_API_KEY": "abc123",
		"HA_TOKEN":       "eyJ.token.sig",
		"ENABLED":        "true",
		"UPLOAD_PASS":    "correct horse battery",
		"FIRST":          "first",
		"SECOND":         "second",
		"EMPTY":          "",
		"SPACED":         "  padded ",
	} {
		t.Setenv(k, v)
	}
}

// Every way docs/docs/*.md, ha-addon/dynglance/run.sh and the HA guide use ${...}, except
// ${readFileFromEnv:...} (TestConfigVariablesReadFileFromEnv) and ${secret:...}, which reads
// the fixed /run/secrets directory and cannot be set up from a test.
func TestConfigVariablesDocumentedForms(t *testing.T) {
	setTestEnv(t)

	cases := []struct {
		name string
		yaml string
		want map[string]any
	}{
		{"whole scalar", "host: ${HOST}", map[string]any{"host": "0.0.0.0"}},
		{"integer", "port: ${PORT}", map[string]any{"port": 8080}},
		{"boolean", "enabled: ${env:ENABLED}", map[string]any{"enabled": true}},
		{"inside a URL", "url: http://domain.com/rss/${RSS_CATEGORY}.xml", map[string]any{"url": "http://domain.com/rss/tech.xml"}},
		{"host part of a URL", "url: https://${IMMICH_URL}/api/server/statistics", map[string]any{"url": "https://immich.lan/api/server/statistics"}},
		{"escaped", `something: \${NOT_AN_ENV_VAR}`, map[string]any{"something": "${NOT_AN_ENV_VAR}"}},
		{"escaped in double quotes", `something: "\${NOT_AN_ENV_VAR}"`, map[string]any{"something": "${NOT_AN_ENV_VAR}"}},
		{"trailing comment", "client-secret: ${OIDC_SECRET}        # required", map[string]any{"client-secret": "s3cret"}},
		{"nested map", "headers:\n  x-api-key: ${IMMICH_API_KEY}", map[string]any{"headers": map[string]any{"x-api-key": "abc123"}}},
		{"env prefix in double quotes", `Authorization: "Bearer ${env:HA_TOKEN}"`, map[string]any{"Authorization": "Bearer eyJ.token.sig"}},
		{"plain env in double quotes", `Authorization: "Bearer ${HA_TOKEN}"`, map[string]any{"Authorization": "Bearer eyJ.token.sig"}},
		{"single quotes", `Authorization: 'Bearer ${HA_TOKEN}'`, map[string]any{"Authorization": "Bearer eyJ.token.sig"}},
		{"list item", "feeds:\n  - url: ${RSS_URL}", map[string]any{"feeds": []any{map[string]any{"url": "https://example.com/feed.xml"}}}},
		{"block scalar", "template: |\n  <p>${RSS_TITLE}</p>\n", map[string]any{"template": "<p>News</p>\n"}},
		{"flow sequence", "x: [${FIRST}, ${SECOND}]", map[string]any{"x": []any{"first", "second"}}},
		{"flow mapping", "headers: {Authorization: Bearer ${HA_TOKEN}}", map[string]any{"headers": map[string]any{"Authorization": "Bearer eyJ.token.sig"}}},
		{"lower-case name is left alone", "x: ${not_env}", map[string]any{"x": "${not_env}"}},
		{"unknown type is left alone", "x: ${foo:BAR}", map[string]any{"x": "${foo:BAR}"}},
		{"empty value is null", "x: ${EMPTY}", map[string]any{"x": nil}},
		{"plain scalar is trimmed", "x: ${SPACED}", map[string]any{"x": "padded"}},
		{"quoted scalar keeps spaces", `x: "${SPACED}"`, map[string]any{"x": "  padded "}},
		{"anchor and alias", "a: &v ${FIRST}\nb: *v", map[string]any{"a": "first", "b": "first"}},
		{"key", "${FIRST}: 1", map[string]any{"first": 1}},
		{"run.sh managed block", "config-upload:\n  enabled: ${env:ENABLED}\n  password: ${env:UPLOAD_PASS}", map[string]any{"config-upload": map[string]any{"enabled": true, "password": "correct horse battery"}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := decodeWithVariables(tc.yaml)
			if err != nil {
				t.Fatalf("error: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestConfigVariablesAdjacent(t *testing.T) {
	setTestEnv(t)
	got, err := decodeWithVariables("a: ${FIRST}${SECOND}\nb: https://${FIRST}${SECOND}/x")
	if err != nil {
		t.Fatal(err)
	}
	if got["a"] != "firstsecond" || got["b"] != "https://firstsecond/x" {
		t.Fatalf("got %#v", got)
	}
}

func TestConfigVariablesInCommentsAreIgnored(t *testing.T) {
	setTestEnv(t)
	text := strings.Join([]string{
		"# token: ${DYNGLANCE_TEST_UNSET}",
		"server:",
		"  host: ${HOST} # was ${DYNGLANCE_TEST_UNSET}",
		"  #port: ${DYNGLANCE_TEST_UNSET}",
		`title: "a # ${FIRST}" # ${DYNGLANCE_TEST_UNSET}`,
		"note: Rock 'n roll # ${DYNGLANCE_TEST_UNSET}",
		"body: |",
		"  # ${SECOND} is content here",
	}, "\n")

	got, err := decodeWithVariables(text)
	if err != nil {
		t.Fatalf("a variable inside a comment stopped the config from loading: %v", err)
	}
	want := map[string]any{
		"server": map[string]any{"host": "0.0.0.0"},
		"title":  "a # first",
		"note":   "Rock 'n roll",
		"body":   "# second is content here",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}

	if _, err := decodeWithVariables("token: ${DYNGLANCE_TEST_UNSET}"); err == nil || !strings.Contains(err.Error(), "DYNGLANCE_TEST_UNSET") {
		t.Fatalf("an unset variable outside a comment must still fail, got %v", err)
	}
}

// Values are inserted after YAML is parsed, so they cannot change its structure.
func TestConfigVariableValuesAreLiteral(t *testing.T) {
	values := map[string]string{
		"colon":         "a: b",
		"hash":          "pass #word",
		"leading dq":    `"quoted`,
		"leading sq":    `'quoted`,
		"newline":       "line1\nline2",
		"backslash":     `C:\temp\new`,
		"single quote":  "it's",
		"double quote":  `say "hi"`,
		"flow chars":    "[a, {b}]",
		"key injection": "x\nserver:\n  port: 1",
	}
	forms := map[string]string{
		"plain":         "v: ${VAL}",
		"double quoted": `v: "${VAL}"`,
		"single quoted": `v: '${VAL}'`,
		"literal block": "v: |-\n  ${VAL}",
	}

	for valueName, value := range values {
		for formName, form := range forms {
			t.Run(valueName+"/"+formName, func(t *testing.T) {
				t.Setenv("VAL", value)
				got, err := decodeWithVariables(form)
				if err != nil {
					t.Fatalf("error: %v", err)
				}
				if len(got) != 1 || got["v"] != value {
					t.Fatalf("got %#v, want v=%q", got, value)
				}
			})
		}
	}
}

func TestConfigVariablesDeniedEnvironment(t *testing.T) {
	t.Setenv("SUPERVISOR_TOKEN", "supervisor-secret")
	t.Setenv("HASSIO_TOKEN", "hassio-secret")
	t.Setenv("CONFIG_UPLOAD_PASSWORD", "upload-secret")
	t.Setenv("HA_TOKEN", "ha-token")

	for _, text := range []string{
		"x: ${SUPERVISOR_TOKEN}",
		"x: ${env:SUPERVISOR_TOKEN}",
		`x: "Bearer ${HASSIO_TOKEN}"`,
		"x: ${CONFIG_UPLOAD_PASSWORD}",
		"x: ${readFileFromEnv:SUPERVISOR_TOKEN}",
		"pages:\n  - name: ${CONFIG_UPLOAD_PASSWORD}",
		"config-upload:\n  enabled: ${CONFIG_UPLOAD_PASSWORD}",
		"config-upload:\n  password: &p ${CONFIG_UPLOAD_PASSWORD}\ntitle: *p",
		"config-upload: &c\n  password: ${CONFIG_UPLOAD_PASSWORD}\nother: *c",
		"&r\nconfig-upload:\n  password: ${CONFIG_UPLOAD_PASSWORD}\nother: *r",
	} {
		_, err := decodeWithVariables(text)
		if err == nil {
			t.Errorf("%q: no error", text)
			continue
		}
		if strings.Contains(err.Error(), "secret") {
			t.Errorf("%q: error leaks the value: %v", text, err)
		}
		if !strings.Contains(err.Error(), "_TOKEN") && !strings.Contains(err.Error(), "CONFIG_UPLOAD_PASSWORD") {
			t.Errorf("%q: error does not name the variable: %v", text, err)
		}
	}

	got, err := decodeWithVariables("config-upload:\n  password: ${env:CONFIG_UPLOAD_PASSWORD}\nh: ${HA_TOKEN}")
	if err != nil {
		t.Fatalf("the run.sh managed block and HA_TOKEN must keep working: %v", err)
	}
	if got["h"] != "ha-token" || got["config-upload"].(map[string]any)["password"] != "upload-secret" {
		t.Fatalf("got %#v", got)
	}
}

func TestConfigVariablesTypedStructFields(t *testing.T) {
	t.Setenv("PORT", "9090")
	t.Setenv("ENABLED", "true")
	cfg, err := newConfigFromYAML([]byte("server:\n  port: ${PORT}\n  proxied: ${env:ENABLED}\npages:\n  - name: Home\n    columns:\n      - size: full\n        widgets:\n          - type: clock\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Port != 9090 || !cfg.Server.Proxied {
		t.Fatalf("port %d proxied %v", cfg.Server.Port, cfg.Server.Proxied)
	}
}

func TestConfigVariablesReadFileFromEnv(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("DYNGLANCE_READ_FILE_FROM_ENV_ROOTS is colon-separated, so it cannot hold a Windows path")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "token")
	if err := os.WriteFile(path, []byte("  file-token: #1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DYNGLANCE_READ_FILE_FROM_ENV_ROOTS", dir)
	t.Setenv("TOKEN_FILE", path)

	got, err := decodeWithVariables("token: ${readFileFromEnv:TOKEN_FILE}\nauth: \"Bearer ${readFileFromEnv:TOKEN_FILE}\"")
	if err != nil {
		t.Fatal(err)
	}
	if got["token"] != "file-token: #1" || got["auth"] != "Bearer file-token: #1" {
		t.Fatalf("got %#v", got)
	}
}

func TestConfigVariablesReservedCharacter(t *testing.T) {
	if _, err := decodeWithVariables("x: \uFDD00\uFDD0"); err == nil {
		t.Fatal("text containing the placeholder mark was accepted")
	}
}
