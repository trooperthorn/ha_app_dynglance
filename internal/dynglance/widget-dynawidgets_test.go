package dynglance

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	dynawidgetsTestSlug     = "daily-chess-puzzle"
	dynawidgetsTestRaw      = "https://raw.githubusercontent.com/Panonim/dynawidgets/"
	dynawidgetsTestTemplate = "<p>{{ .JSON.String \"x\" }}</p>\n\nrequired: |\n  url: https://example.invalid/api\n"
	dynawidgetsTestList     = `[{"title":"Daily Chess Puzzle","slug":"daily-chess-puzzle",` +
		`"template":"https://raw.githubusercontent.com/Panonim/dynawidgets/refs/heads/main/widgets/daily-chess-puzzle/template.txt"}]`
)

// dynawidgetsFakeTransport serves only the URLs in files; anything else fails as if offline.
type dynawidgetsFakeTransport struct {
	files    map[string]string
	requests []string
}

func (f *dynawidgetsFakeTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	f.requests = append(f.requests, r.URL.String())
	body, ok := f.files[r.URL.String()]
	if !ok {
		return nil, errors.New("network disabled in test")
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    r,
	}, nil
}

func useDynawidgetsFakeNetwork(t *testing.T, files map[string]string) *dynawidgetsFakeTransport {
	t.Helper()
	fake := &dynawidgetsFakeTransport{files: files}
	prev := defaultHTTPClient
	defaultHTTPClient = &http.Client{Transport: fake}
	t.Cleanup(func() { defaultHTTPClient = prev })
	return fake
}

func captureDynawidgetsLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func newDynawidgetsTestConfig(cacheDir, extra string) (*config, error) {
	return newConfigFromYAML([]byte(`
server:
  cache-dir: '` + filepath.ToSlash(cacheDir) + `'
pages:
  - name: Home
    columns:
      - size: full
        widgets:
          - type: dynawidgets
            widget: ` + dynawidgetsTestSlug + `
` + extra))
}

func TestDynawidgetsCachedTemplateNeedsNoNetwork(t *testing.T) {
	cacheDir := t.TempDir()
	cached := filepath.Join(cacheDir, "dynawidgets", dynawidgetsPinnedRef, dynawidgetsTestSlug+".txt")
	if err := os.MkdirAll(filepath.Dir(cached), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cached, []byte(dynawidgetsTestTemplate), 0o600); err != nil {
		t.Fatal(err)
	}
	fake := useDynawidgetsFakeNetwork(t, nil)

	cfg, err := newDynawidgetsTestConfig(cacheDir, "")
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	if len(fake.requests) != 0 {
		t.Errorf("network was used: %v", fake.requests)
	}
	widget := cfg.Pages[0].Columns[0].Widgets[0].(*dynawidgetsWidget)
	if widget.CustomAPIRequest == nil || widget.CustomAPIRequest.URL != "https://example.invalid/api" {
		t.Errorf("required url from the cached template was not applied")
	}
}

func TestDynawidgetsDefaultFetchIsPinnedAndCachedInCacheDir(t *testing.T) {
	cacheDir := t.TempDir()
	base := dynawidgetsTestRaw + dynawidgetsPinnedRef + "/"
	fake := useDynawidgetsFakeNetwork(t, map[string]string{
		base + "database/list-d.json":                             dynawidgetsTestList,
		base + "widgets/" + dynawidgetsTestSlug + "/template.txt": dynawidgetsTestTemplate,
	})
	logs := captureDynawidgetsLog(t)

	cfg, err := newDynawidgetsTestConfig(cacheDir, "")
	if err != nil {
		t.Fatalf("config: %v (requests: %v)", err, fake.requests)
	}
	for _, u := range fake.requests {
		if !strings.HasPrefix(u, base) {
			t.Errorf("request %q is not pinned to %s", u, dynawidgetsPinnedRef)
		}
	}
	if strings.Contains(logs.String(), "level=WARN") {
		t.Errorf("pinned fetch logged a warning: %s", logs)
	}
	if cfg.Pages[0].Columns[0].Widgets[0].(*dynawidgetsWidget).CustomAPIRequest == nil {
		t.Errorf("required url from the fetched template was not applied")
	}
	cached := filepath.Join(cacheDir, "dynawidgets", dynawidgetsPinnedRef, dynawidgetsTestSlug+".txt")
	if data, err := os.ReadFile(cached); err != nil || string(data) != dynawidgetsTestTemplate {
		t.Errorf("template not cached under server.cache-dir: %v", err)
	}
}

func TestDynawidgetsBranchLogsWarning(t *testing.T) {
	fake := useDynawidgetsFakeNetwork(t, nil)
	logs := captureDynawidgetsLog(t)

	_, _ = newDynawidgetsTestConfig(t.TempDir(), "            repo: testing\n")

	if len(fake.requests) == 0 || !strings.HasPrefix(fake.requests[0], dynawidgetsTestRaw+"refs/heads/testing/") {
		t.Errorf("branch was not fetched: %v", fake.requests)
	}
	out := logs.String()
	if !strings.Contains(out, "level=WARN") || !strings.Contains(out, "repo=testing") {
		t.Errorf("following a branch did not log a warning: %s", out)
	}
}

func TestDynawidgetsWithoutCacheDirUsesAssetsDir(t *testing.T) {
	assetsDir := t.TempDir()
	prev := dynawidgetsAssetsDir
	dynawidgetsAssetsDir = assetsDir
	t.Cleanup(func() { dynawidgetsAssetsDir = prev })
	cached := filepath.Join(assetsDir, dynawidgetsPinnedRef, dynawidgetsTestSlug+".txt")
	if err := os.MkdirAll(filepath.Dir(cached), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cached, []byte(dynawidgetsTestTemplate), 0o600); err != nil {
		t.Fatal(err)
	}
	fake := useDynawidgetsFakeNetwork(t, nil)

	if _, err := newDynawidgetsTestConfig("", ""); err != nil {
		t.Fatalf("config: %v", err)
	}
	if len(fake.requests) != 0 {
		t.Errorf("template under %s was not used: %v", assetsDir, fake.requests)
	}
}
