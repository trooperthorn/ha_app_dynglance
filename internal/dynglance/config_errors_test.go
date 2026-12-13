package dynglance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfigFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, contents := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func loadConfigFile(t *testing.T, path string) error {
	t.Helper()
	contents, _, err := parseYAMLIncludes(path)
	if err != nil {
		t.Fatalf("parseYAMLIncludes: %v", err)
	}
	_, err = newConfigFromYAML(contents)
	return err
}

const includingMainConfig = `pages:
  - name: Home
    columns:
      - size: full
        widgets:
          - $include: widgets.yml
  - name: Two
    width: {a: b}
`

func TestConfigErrorsNameIncludedFileAndLine(t *testing.T) {
	dir := writeConfigFiles(t, map[string]string{
		"dynglance.yml": includingMainConfig,
		"widgets.yml":   "- type: clock\n- type: rss\n  limit: abc\n",
	})
	err := loadConfigFile(t, filepath.Join(dir, "dynglance.yml"))
	if err == nil {
		t.Fatal("no error")
	}
	want := filepath.Join(dir, "widgets.yml") + " line 3:"
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("error %q does not contain %q", err, want)
	}
	want = filepath.Join(dir, "dynglance.yml") + " line 8:"
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("error %q does not contain %q", err, want)
	}
}

func TestConfigVariableErrorNamesFileAndLine(t *testing.T) {
	dir := writeConfigFiles(t, map[string]string{
		"dynglance.yml": strings.Replace(includingMainConfig, "width: {a: b}", "width: wide", 1),
		"widgets.yml":   "- type: clock\n- type: iframe\n  source: ${DYNGLANCE_TEST_UNSET}\n",
	})
	err := loadConfigFile(t, filepath.Join(dir, "dynglance.yml"))
	want := filepath.Join(dir, "widgets.yml") + " line 3:"
	if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "DYNGLANCE_TEST_UNSET") {
		t.Fatalf("error %v does not name %q and the variable", err, want)
	}
}

func TestIncludeLineMapWithIndentAndNesting(t *testing.T) {
	dir := writeConfigFiles(t, map[string]string{
		"main.yml":  "a: 1\nb:\n  $include: inner.yml\nc: 3\n",
		"inner.yml": "x: 1\n$include: deep.yml\ny: 2\n",
		"deep.yml":  "z: 1\n",
	})
	main := filepath.Join(dir, "main.yml")
	contents, _, err := parseYAMLIncludes(main)
	if err != nil {
		t.Fatal(err)
	}
	lines := lookupConfigSourceLines(contents)
	inner, deep := filepath.Join(dir, "inner.yml"), filepath.Join(dir, "deep.yml")
	want := []configSourceLine{
		{main, 1}, {main, 2},
		{inner, 1}, {deep, 1}, {deep, 2}, {inner, 3}, {inner, 4},
		{main, 4}, {main, 5},
	}
	if got := strings.Count(string(contents), "\n") + 1; got != len(want) {
		t.Fatalf("merged text has %d lines, want %d:\n%s", got, len(want), contents)
	}
	if len(lines) != len(want) {
		t.Fatalf("got %d mapped lines, want %d: %v", len(lines), len(want), lines)
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Errorf("merged line %d maps to %v, want %v", i+1, lines[i], want[i])
		}
	}
}

func TestWidgetInitErrorNamesPageColumnAndWidget(t *testing.T) {
	cases := map[string]struct{ yaml, want string }{
		"column": {
			"pages:\n  - name: Home\n    columns:\n      - size: small\n        widgets:\n          - type: clock\n      - size: full\n        widgets:\n          - type: iframe\n            title: My frame\n",
			`page "Home", column 2: iframe widget "My frame": source is required`,
		},
		"head widget": {
			"pages:\n  - name: Home\n    head-widgets:\n      - type: iframe\n    columns:\n      - size: full\n        widgets:\n          - type: clock\n",
			`page "Home", head-widgets: iframe widget "IFrame": source is required`,
		},
		"nested": {
			"pages:\n  - name: Home\n    columns:\n      - size: full\n        widgets:\n          - type: group\n            widgets:\n              - type: iframe\n",
			`page "Home", column 1: group widget: iframe widget "IFrame": source is required`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := newConfigFromYAML([]byte(tc.yaml))
			if err == nil || err.Error() != tc.want {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}
