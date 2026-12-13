package dynglance

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var cameraWidgetTemplate = mustParseTemplate("camera.html", "widget-base.html")

const (
	cameraDefaultRefresh = 10 * time.Second
	cameraMinRefresh     = 2 * time.Second
	// Snapshots this fresh are reused, so many open dashboards cost Home Assistant one request.
	cameraSnapshotReuse = 2 * time.Second
	cameraMaxSnapshot   = 10 << 20
)

// SVG can carry script when opened on its own, so only raster types are passed through.
var cameraImageTypes = map[string]bool{"image/jpeg": true, "image/png": true, "image/webp": true, "image/gif": true}

// The camera widget shows Home Assistant camera snapshots. The browser asks the app, which asks
// Home Assistant's camera_proxy with the token, so the token never reaches the browser.
type cameraWidget struct {
	widgetBase    `yaml:",inline"`
	Frameless     bool              `yaml:"frameless"`
	URL           string            `yaml:"url"`
	Token         string            `yaml:"token"`
	AllowInsecure bool              `yaml:"allow-insecure"`
	Refresh       durationField     `yaml:"refresh"`
	Columns       int               `yaml:"columns"`
	Cameras       []cameraWidgetCam `yaml:"cameras"`
	RefreshMillis int64             `yaml:"-"`
	tokenRejected atomic.Bool
}

type cameraWidgetCam struct {
	Entity      string `yaml:"entity"`
	Name        string `yaml:"name"`
	DisplayName string `yaml:"-"`
	mu          sync.Mutex
	snapshot    []byte
	contentType string
	fetchedAt   time.Time
}

func (widget *cameraWidget) initialize() error {
	widget.withTitle("Cameras").withError(nil)

	parsed, err := url.Parse(widget.URL)
	if widget.URL == "" || err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return errors.New("url is required and must be an http or https address, e.g. http://homeassistant:8123")
	}
	if strings.HasSuffix(strings.TrimRight(parsed.Path, "/"), "/api") {
		return errors.New("url must be the Home Assistant address without /api, e.g. http://homeassistant:8123")
	}
	widget.URL = strings.TrimRight(widget.URL, "/")

	if widget.Token == "" {
		widget.Token = os.Getenv("HA_TOKEN")
	}
	if widget.Token == "" {
		return errors.New("token is required: set token, or the HA_TOKEN environment variable (the app's home_assistant_token option)")
	}

	refresh := cmp.Or(time.Duration(widget.Refresh), cameraDefaultRefresh)
	if refresh < cameraMinRefresh {
		return fmt.Errorf("refresh must be at least %s", cameraMinRefresh)
	}
	widget.RefreshMillis = refresh.Milliseconds()

	if widget.Columns < 0 || widget.Columns > 4 {
		return errors.New("columns must be between 1 and 4")
	}
	widget.Columns = cmp.Or(widget.Columns, 1)

	if len(widget.Cameras) == 0 {
		return errors.New("at least one camera is required")
	}
	for i := range widget.Cameras {
		camera := &widget.Cameras[i]
		if !homeAssistantEntityIDPattern.MatchString(camera.Entity) || !strings.HasPrefix(camera.Entity, "camera.") {
			return fmt.Errorf("invalid camera entity %q, e.g. camera.front_door", camera.Entity)
		}
		camera.DisplayName = cmp.Or(camera.Name, camera.Entity)
	}

	return nil
}

// SnapshotURL is the app's own address for a camera's snapshot.
func (widget *cameraWidget) SnapshotURL(index int) string {
	return appLocalURL(widget.GetBaseURL(), "/api/widgets/"+strconv.FormatUint(widget.ID, 10)+"/camera/"+strconv.Itoa(index))
}

func (widget *cameraWidget) Render() template.HTML {
	return widget.renderTemplate(widget, cameraWidgetTemplate)
}

func (widget *cameraWidget) serveSnapshot(w http.ResponseWriter, r *http.Request, index string) {
	i, err := strconv.Atoi(index)
	if err != nil || i < 0 || i >= len(widget.Cameras) {
		http.Error(w, "no such camera", http.StatusNotFound)
		return
	}
	camera := &widget.Cameras[i]

	// Home Assistant counts every 401 as a failed login and may ban the app's address,
	// so a rejected token stops all requests until the config is reloaded.
	if widget.tokenRejected.Load() {
		http.Error(w, "home assistant rejected the token", http.StatusBadGateway)
		return
	}

	camera.mu.Lock()
	defer camera.mu.Unlock()

	if camera.snapshot == nil || time.Since(camera.fetchedAt) > cameraSnapshotReuse {
		snapshot, contentType, err := widget.fetchSnapshot(r.Context(), camera.Entity)
		if err != nil {
			slog.Warn("Camera snapshot failed", "entity", camera.Entity, "error", err)
			http.Error(w, "snapshot unavailable", http.StatusBadGateway)
			return
		}
		camera.snapshot, camera.contentType, camera.fetchedAt = snapshot, contentType, time.Now()
	}

	w.Header().Set("Content-Type", camera.contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Write(camera.snapshot)
}

func (widget *cameraWidget) fetchSnapshot(ctx context.Context, entity string) ([]byte, string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, widget.URL+"/api/camera_proxy/"+entity, nil)
	if err != nil {
		return nil, "", err
	}
	request.Header.Set("Authorization", "Bearer "+widget.Token)

	client := ternary(widget.AllowInsecure, defaultInsecureHTTPClient, defaultHTTPClient)
	response, err := client.Do(request)
	if err != nil {
		return nil, "", err
	}
	defer response.Body.Close()

	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		widget.tokenRejected.Store(true)
		return nil, "", errHomeAssistantUnauthorized
	default:
		return nil, "", fmt.Errorf("unexpected status code %d", response.StatusCode)
	}

	contentType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if !cameraImageTypes[contentType] {
		return nil, "", fmt.Errorf("unexpected content type %q", contentType)
	}

	body, err := io.ReadAll(io.LimitReader(response.Body, cameraMaxSnapshot+1))
	if err != nil {
		return nil, "", err
	}
	if len(body) > cameraMaxSnapshot {
		return nil, "", errors.New("snapshot is larger than 10MB")
	}
	return body, contentType, nil
}

// cameraSnapshotServer is implemented by widgets that serve camera snapshots.
type cameraSnapshotServer interface {
	serveSnapshot(w http.ResponseWriter, r *http.Request, index string)
}
