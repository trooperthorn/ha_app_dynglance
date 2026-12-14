package nuglance

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

// A cache-dir the app can't create stops the config from loading, so the upload must refuse it
// instead of writing it and failing at the reload.
func TestConfigUploadRefusesUncreatableCacheDir(t *testing.T) {
	a, dir := newUploadTestApp(t)
	blocker := filepath.Join(dir, "not-a-dir")
	writeTestFile(t, blocker, "")
	before := readTestFile(t, a.ConfigPath)

	content := "server:\n  cache-dir: " + filepath.ToSlash(filepath.Join(blocker, "cache")) + "\npages:\n  - $include: uploads/pages.yml\n"
	code, resp := runConfigUpload(t, a, configUploadRequest{Mode: "replace", Content: content})
	if code == http.StatusOK || resp.OK || !strings.Contains(resp.Error, "cache-dir") {
		t.Errorf("got %d %+v, want the upload refused for cache-dir", code, resp)
	}
	if got := readTestFile(t, a.ConfigPath); got != before {
		t.Errorf("nuglance.yml was replaced:\n%s", got)
	}
}
