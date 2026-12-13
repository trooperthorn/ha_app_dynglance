package dynglance

import (
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func pageLayoutConfig(columns string, extra string) []byte {
	yaml := "pages:\n  - name: Home\n" + extra + "    columns:\n"
	for _, size := range strings.Fields(columns) {
		yaml += "      - size: " + size + "\n        widgets:\n          - type: clock\n"
	}
	return []byte(yaml)
}

// The one-column layout starts where a full column would get narrower than it can use, never
// above the 1190px every page used before and never below tablet width.
func TestMobileLayoutMaxWidth(t *testing.T) {
	for columns, want := range map[string]int{
		"small full small": 1076,
		"full small":       768,
		"full":             768,
		"full full":        853,
		"small full full":  1176,
	} {
		cfg, err := newConfigFromYAML(pageLayoutConfig(columns, ""))
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.Pages[0].MobileLayoutMaxWidth(); got != want {
			t.Errorf("%s: %d, want %d", columns, got, want)
		}
	}
}

func TestMobileStartColumn(t *testing.T) {
	cfg, err := newConfigFromYAML(pageLayoutConfig("small full small", "    mobile-start-column: 3\n"))
	if err != nil {
		t.Fatal(err)
	}
	app, err := newApplication(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := app.Config.Pages[0].PrimaryColumnIndex; got != 2 {
		t.Errorf("PrimaryColumnIndex = %d, want 2", got)
	}

	r := httptest.NewRequest("GET", "/home", nil)
	r.SetPathValue("page", "home")
	w := httptest.NewRecorder()
	app.handlePageRequest(w, r)
	body := w.Body.String()
	if !strings.Contains(body, `value="2" autocomplete="off" checked`) {
		t.Errorf("the third column isn't the one shown first")
	}
	if !regexp.MustCompile(`below = \s*1076\s*;`).MatchString(body) {
		t.Errorf("the page doesn't carry its mobile layout width")
	}

	for _, bad := range []string{"0", "4", "-1"} {
		if _, err := newConfigFromYAML(pageLayoutConfig("small full small", "    mobile-start-column: "+bad+"\n")); err == nil || !strings.Contains(err.Error(), "mobile-start-column") {
			t.Errorf("mobile-start-column %s: %v", bad, err)
		}
	}
}
