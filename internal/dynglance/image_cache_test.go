package dynglance

import (
	"context"
	"errors"
	"html/template"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var testPNG = []byte("\x89PNG\x0D\x0A\x1A\x0A\x00\x00\x00\x0DIHDR")

func serveBytes(t *testing.T, contentType string, body *[]byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if *body == nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Write(*body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The guard itself refuses httptest's loopback servers, so content and expiry tests fetch without it.
func newUnguardedImageCache(t *testing.T) (*imageCache, string) {
	t.Helper()
	dir := t.TempDir()
	c := newImageCache("", dir)
	c.fetch = func(ctx context.Context, rawURL string, _ bool, _ bool) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		return http.DefaultClient.Do(req)
	}
	return c, dir
}

func TestFetchAddressPolicy(t *testing.T) {
	alwaysBlocked := []string{"127.0.0.1", "::1", "169.254.169.254", "fe80::1", "fd00:ec2::254", "0.0.0.0", "::", "224.0.0.1"}
	for _, addr := range alwaysBlocked {
		if err := checkFetchIP(net.ParseIP(addr), true); !errors.Is(err, errDisallowedAddress) {
			t.Errorf("%s allowed for a configured host: %v", addr, err)
		}
	}

	private := []string{"192.168.1.5", "10.0.0.1", "172.30.32.1", "100.100.1.1", "fd12::1"}
	for _, addr := range private {
		if err := checkFetchIP(net.ParseIP(addr), false); !errors.Is(err, errDisallowedAddress) {
			t.Errorf("%s allowed for remote content: %v", addr, err)
		}
		if err := checkFetchIP(net.ParseIP(addr), true); err != nil {
			t.Errorf("%s refused for a configured host: %v", addr, err)
		}
	}

	if err := checkFetchIP(net.ParseIP("8.8.8.8"), false); err != nil {
		t.Errorf("public address refused: %v", err)
	}
}

func TestOnConfiguredHost(t *testing.T) {
	configured := []string{"http://192.168.1.5:8096", "https://NAS.lan"}
	cases := map[string]bool{
		"http://192.168.1.5:8096/Items/1/Images/Primary": true,
		"http://192.168.1.5:8097/a.png":                  false,
		"http://192.168.1.6:8096/a.png":                  false,
		"https://nas.lan/a.png":                          true,
		"https://nas.lan:443/a.png":                      true,
		"http://nas.lan/a.png":                           false,
		"not a url":                                      false,
	}
	for rawURL, want := range cases {
		if got := onConfiguredHost(rawURL, configured); got != want {
			t.Errorf("onConfiguredHost(%q) = %v, want %v", rawURL, got, want)
		}
	}
}

func TestGuardedDialChecksAddressAtConnect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	srvURL, _ := url.Parse(srv.URL)

	// RoundTrip skips the resolution-time check, so only the dial guard can refuse these.
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	if resp, err := publicOnlyHTTPClient.Transport.RoundTrip(req); !errors.Is(err, errDisallowedAddress) {
		if resp != nil {
			resp.Body.Close()
		}
		t.Fatalf("public-only transport reached loopback: %v", err)
	}

	ctx := context.WithValue(context.Background(), privateAuthorityKey{}, urlAuthority(srvURL))
	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	if resp, err := privateHTTPClient.Transport.RoundTrip(req); !errors.Is(err, errDisallowedAddress) {
		if resp != nil {
			resp.Body.Close()
		}
		t.Fatalf("private transport reached loopback: %v", err)
	}
}

func TestGuardedDialAllowsPrivateOnlyForAuthorizedHost(t *testing.T) {
	// Nothing needs to listen: a refused dial fails before connecting, an allowed one times out or is unreachable.
	const addr = "10.255.255.1:9"
	dial := func(authorized string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		if authorized != "" {
			ctx = context.WithValue(ctx, privateAuthorityKey{}, authorized)
		}
		conn, err := guardedDialContext(ctx, "tcp", addr)
		if conn != nil {
			conn.Close()
		}
		return err
	}

	if err := dial(""); !errors.Is(err, errDisallowedAddress) {
		t.Errorf("private address dialed without authorization: %v", err)
	}
	if err := dial("nas.lan:8096"); !errors.Is(err, errDisallowedAddress) {
		t.Errorf("private address dialed under another host's authorization: %v", err)
	}
	if err := dial(addr); errors.Is(err, errDisallowedAddress) {
		t.Errorf("authorized private address refused: %v", err)
	}
}

func TestSecureImageURLAllowsPrivateOnlyForConfiguredHosts(t *testing.T) {
	var gotPrivate []bool
	c := newImageCache("", t.TempDir())
	c.fetch = func(_ context.Context, _ string, _ bool, allowPrivate bool) (*http.Response, error) {
		gotPrivate = append(gotPrivate, allowPrivate)
		return nil, errors.New("not fetched in this test")
	}
	app := &application{imageProxyURLs: make(map[string]imageProxyInfo)}
	providers := &widgetProviders{imageCache: c, app: app}

	const poster = "http://192.168.1.5:8096/Items/1/Images/Primary.jpg"
	providers.SecureImageURL(context.Background(), poster, false)
	providers.SecureImageURL(context.Background(), poster, false, "http://192.168.1.5:8097")
	providers.SecureImageURL(context.Background(), poster, false, "http://192.168.1.5:8096")

	if want := []bool{false, false, true}; len(gotPrivate) != 3 || gotPrivate[0] != want[0] || gotPrivate[1] != want[1] || gotPrivate[2] != want[2] {
		t.Fatalf("allowPrivate per fetch = %v, want %v", gotPrivate, want)
	}

	public, ok := app.getImageProxyInfo(hashString(imageCacheKey(poster, false)))
	if !ok || public.AllowPrivate {
		t.Errorf("remote-content proxy entry = %+v, %v", public, ok)
	}
	private, ok := app.getImageProxyInfo(hashString(imageCacheKey(poster, true)))
	if !ok || !private.AllowPrivate {
		t.Errorf("configured-host proxy entry = %+v, %v", private, ok)
	}
}

func TestImageCacheRefusesLoopback(t *testing.T) {
	body := testPNG
	srv := serveBytes(t, "image/png", &body)

	c := newImageCache("", t.TempDir())
	if got, err := c.CacheURLWithClient(context.Background(), srv.URL+"/a.png", false, true); err == nil {
		t.Fatalf("loopback image was cached as %q", got)
	}
	if got, err := c.CacheURL(context.Background(), srv.URL+"/icon.png"); err == nil {
		t.Fatalf("loopback icon was cached as %q", got)
	}
}

func TestImageProxyRefusesLoopback(t *testing.T) {
	body := testPNG
	srv := serveBytes(t, "image/png", &body)

	app := &application{imageProxyURLs: make(map[string]imageProxyInfo)}
	app.registerImageProxy("h", srv.URL+"/a.png", false, true)

	req := httptest.NewRequest(http.MethodGet, "/api/image-proxy/h", nil)
	req.SetPathValue("hash", "h")
	rec := httptest.NewRecorder()
	app.handleImageProxyRequest(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("proxy status = %d, want 403", rec.Code)
	}
}

func TestImageCacheStoresOnlyImages(t *testing.T) {
	cases := []struct {
		name, contentType, path, body, wantExt string
	}{
		{"html labelled png", "image/png", "/a.png", "<html><script>alert(1)</script></html>", ""},
		{"text labelled svg", "image/svg+xml", "/a", "<html><body>hi</body></html>", ""},
		{"svg", "image/svg+xml", "/a", `<?xml version="1.0"?><!-- icon --><svg xmlns="http://www.w3.org/2000/svg"></svg>`, ".svg"},
		{"png named svg", "image/svg+xml", "/a.svg", string(testPNG), ".png"},
		{"png", "image/png", "/a", string(testPNG), ".png"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(tc.body)
			srv := serveBytes(t, tc.contentType, &body)
			c, _ := newUnguardedImageCache(t)

			got, err := c.CacheURLWithClient(context.Background(), srv.URL+tc.path, false, false)
			if tc.wantExt == "" {
				if err == nil {
					t.Fatalf("non-image cached as %q", got)
				}
				return
			}
			if err != nil || !strings.HasSuffix(got, tc.wantExt) {
				t.Fatalf("cached as %q, %v; want suffix %s", got, err, tc.wantExt)
			}
		})
	}
}

func TestImageCacheRefetchesStaleFile(t *testing.T) {
	body := testPNG
	srv := serveBytes(t, "image/png", &body)
	c, dir := newUnguardedImageCache(t)
	ctx := context.Background()

	first, err := c.CacheURLWithClient(ctx, srv.URL+"/a.png", false, false)
	if err != nil {
		t.Fatalf("first fetch: %v", err)
	}
	path := filepath.Join(dir, strings.TrimPrefix(first, "./.cache/"))
	makeOld := func() {
		old := time.Now().Add(-imageCacheMaxAge - time.Hour)
		os.Chtimes(path, old, old)
	}

	body = append(append([]byte{}, testPNG...), "fresh"...)
	if _, err := c.CacheURLWithClient(ctx, srv.URL+"/a.png", false, false); err != nil {
		t.Fatalf("second fetch: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != string(testPNG) {
		t.Fatal("fresh cached image was fetched again")
	}

	makeOld()
	if _, err := c.CacheURLWithClient(ctx, srv.URL+"/a.png", false, false); err != nil {
		t.Fatalf("refetch: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != string(body) {
		t.Fatal("stale cached image was not fetched again")
	}

	makeOld()
	body = nil
	if got, err := c.CacheURLWithClient(ctx, srv.URL+"/a.png", false, false); err != nil || got != first {
		t.Fatalf("failed refetch returned %q, %v; want the old file", got, err)
	}
}

func TestImageCacheRemovesIdleFiles(t *testing.T) {
	body := testPNG
	srv := serveBytes(t, "image/png", &body)
	c, dir := newUnguardedImageCache(t)
	ctx := context.Background()

	icon, err := c.CacheURL(ctx, srv.URL+"/icon.png")
	if err != nil {
		t.Fatalf("icon: %v", err)
	}
	iconPath := filepath.Join(dir, strings.TrimPrefix(icon, "./.cache/"))
	idle := filepath.Join(dir, strings.Repeat("a", 64)+".jpg")
	unrelated := filepath.Join(dir, "notes.txt")
	for _, path := range []string{idle, unrelated} {
		if err := os.WriteFile(path, testPNG, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-imageCacheMaxIdle - time.Hour)
	for _, path := range []string{iconPath, idle, unrelated} {
		os.Chtimes(path, old, old)
	}

	imageCacheUsage.Lock()
	delete(imageCacheUsage.lastUsed, iconPath)
	delete(imageCacheUsage.lastSweep, dir)
	imageCacheUsage.Unlock()

	if _, err := c.CacheURLWithClient(ctx, srv.URL+"/new.png", false, false); err != nil {
		t.Fatalf("write: %v", err)
	}

	if fileExists(idle) {
		t.Error("idle cached file was not removed")
	}
	if !fileExists(iconPath) {
		t.Error("pinned icon was removed")
	}
	if !fileExists(unrelated) {
		t.Error("file the cache did not write was removed")
	}
}

func TestImageCacheServingCountsAsUse(t *testing.T) {
	dir := t.TempDir()
	c := newImageCache("", dir)
	name := strings.Repeat("b", 64) + ".png"
	if err := os.WriteFile(filepath.Join(dir, name), testPNG, 0o600); err != nil {
		t.Fatal(err)
	}

	handler := c.trackUse(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	for _, path := range []string{"/" + name, "/" + strings.Repeat("c", 64) + ".png", "/../" + name} {
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "http://x"+path, nil))
	}

	imageCacheUsage.Lock()
	defer imageCacheUsage.Unlock()
	if _, ok := imageCacheUsage.lastUsed[filepath.Join(dir, name)]; !ok {
		t.Error("served file was not marked as used")
	}
	if _, ok := imageCacheUsage.lastUsed[filepath.Join(dir, strings.Repeat("c", 64)+".png")]; ok {
		t.Error("missing file was marked as used")
	}
}

func TestImageCacheKeepsHTMLWidgetImages(t *testing.T) {
	body := testPNG
	srv := serveBytes(t, "image/png", &body)
	c, dir := newUnguardedImageCache(t)

	// The html widget rewrites its images once per config load, so only a browser request marks them as used.
	widget := &htmlWidget{Source: `<img src="` + template.HTML(srv.URL) + `/floorplan.png">`}
	widget.setProviders(&widgetProviders{imageCache: c})
	name := regexp.MustCompile(`\./\.cache/([0-9a-f]{64}\.png)`).FindStringSubmatch(string(widget.Render()))
	if name == nil {
		t.Fatalf("image was not cached: %s", widget.Render())
	}
	path := filepath.Join(dir, name[1])

	old := time.Now().Add(-imageCacheMaxIdle - time.Hour)
	os.Chtimes(path, old, old)
	imageCacheUsage.Lock()
	delete(imageCacheUsage.lastUsed, path)
	delete(imageCacheUsage.lastSweep, dir)
	imageCacheUsage.Unlock()

	if _, err := c.CacheURLWithClient(context.Background(), srv.URL+"/new.png", false, false); err != nil {
		t.Fatalf("write: %v", err)
	}
	if !fileExists(path) {
		t.Error("html widget image was removed while the widget still shows it")
	}
}

func TestImageProxyServesOnlyImages(t *testing.T) {
	cases := []struct {
		name, contentType, body, wantType string
		wantCode                          int
	}{
		{"html labelled png", "image/png", "<html><script>alert(1)</script></html>", "", http.StatusUnsupportedMediaType},
		{"png labelled jpeg", "image/jpeg", string(testPNG), "image/png", http.StatusOK},
		{"svg", "image/svg+xml", `<svg xmlns="http://www.w3.org/2000/svg"></svg>`, "image/svg+xml", http.StatusOK},
		{"png labelled html", "text/html", string(testPNG), "", http.StatusUnsupportedMediaType},
	}

	defer func(original func(context.Context, string, bool, bool) (*http.Response, error)) {
		imageProxyFetch = original
	}(imageProxyFetch)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(tc.body)
			srv := serveBytes(t, tc.contentType, &body)
			c, _ := newUnguardedImageCache(t)
			imageProxyFetch = c.fetch

			app := &application{imageProxyURLs: make(map[string]imageProxyInfo)}
			app.registerImageProxy("h", srv.URL+"/a", false, false)
			req := httptest.NewRequest(http.MethodGet, "/api/image-proxy/h", nil)
			req.SetPathValue("hash", "h")
			rec := httptest.NewRecorder()
			app.handleImageProxyRequest(rec, req)

			if rec.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantCode)
			}
			if tc.wantCode != http.StatusOK {
				return
			}
			if got := rec.Header().Get("Content-Type"); got != tc.wantType {
				t.Errorf("Content-Type = %q, want %q", got, tc.wantType)
			}
			if got := rec.Header().Get("Content-Security-Policy"); got != "sandbox" {
				t.Errorf("Content-Security-Policy = %q, want sandbox", got)
			}
			if rec.Body.String() != tc.body {
				t.Error("body was not passed through unchanged")
			}
		})
	}
}
