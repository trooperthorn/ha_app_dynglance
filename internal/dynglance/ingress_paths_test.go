package dynglance

import (
	"context"
	"strings"
	"testing"
)

const ingressTestPath = "/api/hassio_ingress/abc123"

func TestAppLocalURL(t *testing.T) {
	cases := []struct{ base, path, want string }{
		{"", "/.cache/x.png", "./.cache/x.png"},
		{"", "/api/image-proxy/h", "./api/image-proxy/h"},
		{"/dash", "/.cache/x.png", "/dash/.cache/x.png"},
	}
	for _, tc := range cases {
		if got := appLocalURL(tc.base, tc.path); got != tc.want {
			t.Errorf("appLocalURL(%q, %q) = %q, want %q", tc.base, tc.path, got, tc.want)
		}
	}
}

// Image URLs are fixed when a widget refreshes, with no request to read X-Ingress-Path from,
// so without a base-url they must be relative to stay under the Ingress path.
func TestImageURLsStayUnderIngressPath(t *testing.T) {
	if got := newImageCache("", t.TempDir()).publicURL("f.png"); got != "./.cache/f.png" {
		t.Errorf("cache URL without base-url = %q", got)
	}
	if got := newImageCache("/dash", t.TempDir()).publicURL("f.png"); got != "/dash/.cache/f.png" {
		t.Errorf("cache URL with base-url = %q", got)
	}

	for base, prefix := range map[string]string{"": "./api/image-proxy/", "/dash": "/dash/api/image-proxy/"} {
		providers := &widgetProviders{baseURL: base}
		got := providers.SecureImageURL(context.Background(), "https://example.com/poster.jpg", false)
		if !strings.HasPrefix(got, prefix) {
			t.Errorf("proxy URL with base %q = %q, want prefix %q", base, got, prefix)
		}
	}
}

func TestAssetIconURLStaysUnderIngressPath(t *testing.T) {
	icon := customIconField{URL: "/assets/icons/nas.png"}
	icon.resolveAssetURL("")
	if icon.URL != "./assets/icons/nas.png" {
		t.Errorf("asset icon URL = %q", icon.URL)
	}
}

func TestManifestPathUnderIngress(t *testing.T) {
	app := &application{}
	got := app.VersionedAssetPath(ingressTestPath, "manifest.json")
	if !strings.HasPrefix(got, ingressTestPath+"/manifest.json?v=") {
		t.Fatalf("manifest path = %q", got)
	}
}

func newIngressTestApp(t *testing.T, branding string) *application {
	t.Helper()
	cfg, err := newConfigFromYAML([]byte(branding + `
pages:
  - name: Home
    columns:
      - size: full
        widgets: []
`))
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	app, err := newApplication(cfg)
	if err != nil {
		t.Fatalf("application: %v", err)
	}
	return app
}

func TestBrandingURLsStayUnderIngressPath(t *testing.T) {
	app := newIngressTestApp(t, "")
	for name, got := range map[string]string{
		"favicon":  app.Config.Branding.FaviconURL,
		"app icon": app.Config.Branding.AppIconURL,
	} {
		if !strings.HasPrefix(got, "./static/") {
			t.Errorf("default %s URL = %q, want a ./static/ relative URL", name, got)
		}
	}

	app = newIngressTestApp(t, `
branding:
  app-icon-url: /assets/icon.png
  logo-url: /assets/logo.svg
`)
	if got := app.Config.Branding.AppIconURL; got != "./assets/icon.png" {
		t.Errorf("custom app icon URL = %q", got)
	}
	if got := app.Config.Branding.LogoURL; got != "./assets/logo.svg" {
		t.Errorf("custom logo URL = %q", got)
	}

	app = newIngressTestApp(t, `
server:
  base-url: /dash
branding:
  app-icon-url: /assets/icon.png
`)
	if got := app.Config.Branding.AppIconURL; got != "/dash/assets/icon.png" {
		t.Errorf("custom app icon URL with base-url = %q", got)
	}
}
