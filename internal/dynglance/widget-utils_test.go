package dynglance

import (
	"context"
	"html/template"
	"strings"
	"testing"
)

// Templates escape & in attributes, so the src must be unescaped before it is fetched,
// otherwise HA camera_proxy and Plex URLs arrive with "amp;" in their query parameter names.
func TestRewriteImgSrcsUnescapesURL(t *testing.T) {
	const rawURL = "http://homeassistant.local:8123/api/camera_proxy/camera.door?token=abc&width=320"
	in := template.HTML(`<img class="x" src="http://homeassistant.local:8123/api/camera_proxy/camera.door?token=abc&amp;width=320" alt="door">`)

	got := string(rewriteImgSrcs(context.Background(), in, &widgetProviders{}))

	if want := `src="./api/image-proxy/` + hashString(imageCacheKey(rawURL, false)) + `"`; !strings.Contains(got, want) {
		t.Fatalf("want %s in %s", want, got)
	}
	if want := `data-fallback-src="http://homeassistant.local:8123/api/camera_proxy/camera.door?token=abc&amp;width=320"`; !strings.Contains(got, want) {
		t.Fatalf("want %s in %s", want, got)
	}
}

// Raw user HTML may carry a bare & before a parameter whose name starts with a legacy entity
// name (&times, &reg, &para); browsers leave those alone in attributes, so must we.
func TestRewriteImgSrcsKeepsBareAmpersands(t *testing.T) {
	const rawURL = "http://cam.local/snap.jpg?a=1&timestamp=123&region=eu"
	in := template.HTML(`<img src="` + rawURL + `">`)

	got := string(rewriteImgSrcs(context.Background(), in, &widgetProviders{}))

	if want := `src="./api/image-proxy/` + hashString(imageCacheKey(rawURL, false)) + `"`; !strings.Contains(got, want) {
		t.Fatalf("want %s in %s", want, got)
	}
	if want := `data-fallback-src="http://cam.local/snap.jpg?a=1&amp;timestamp=123&amp;region=eu"`; !strings.Contains(got, want) {
		t.Fatalf("want %s in %s", want, got)
	}
}
