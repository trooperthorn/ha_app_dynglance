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

	if want := `src="./api/image-proxy/` + hashString(rawURL) + `"`; !strings.Contains(got, want) {
		t.Fatalf("want %s in %s", want, got)
	}
	if want := `data-fallback-src="http://homeassistant.local:8123/api/camera_proxy/camera.door?token=abc&amp;width=320"`; !strings.Contains(got, want) {
		t.Fatalf("want %s in %s", want, got)
	}
}
