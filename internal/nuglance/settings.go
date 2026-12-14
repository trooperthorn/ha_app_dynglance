package nuglance

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The HA app sets these from its options in run.sh. Outside the app they are unset,
// which leaves the Ingress listener and Settings off. See "Settings" in
// docs/docs/home-assistant.md.
const (
	ingressPortEnv     = "NUGLANCE_INGRESS_PORT"
	settingsEditorsEnv = "NUGLANCE_SETTINGS_EDITORS"
)

// Set by the Supervisor on Ingress requests, after it strips any copy the browser sent.
const (
	remoteUserIDHeader          = "X-Remote-User-Id"
	remoteUserNameHeader        = "X-Remote-User-Name"
	remoteUserDisplayNameHeader = "X-Remote-User-Display-Name"
)

// ingressProxyAddr is a variable only so tests can stand in for the Supervisor.
var ingressProxyAddr = haIngressProxyAddr

type ingressSettings struct {
	port    int
	editors map[string]struct{}
}

func ingressSettingsFromEnv() (ingressSettings, error) {
	settings := ingressSettings{editors: map[string]struct{}{}}

	if raw := strings.TrimSpace(os.Getenv(ingressPortEnv)); raw != "" {
		port, err := strconv.Atoi(raw)
		if err != nil || port < 1 || port > 65535 {
			return settings, fmt.Errorf("%s must be a port number, got %q", ingressPortEnv, raw)
		}
		settings.port = port
	}

	for _, name := range strings.Split(os.Getenv(settingsEditorsEnv), "\n") {
		if name = strings.ToLower(strings.TrimSpace(name)); name != "" {
			settings.editors[name] = struct{}{}
		}
	}

	return settings, nil
}

type settingsEditor struct {
	ID          string
	Name        string
	DisplayName string
}

type ingressListenerKey struct{}

// onlyFromIngressProxy guards the Ingress listener: the Supervisor is the only client
// that should reach it, and only its requests carry trustworthy user headers.
func onlyFromIngressProxy(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if remoteAddrWithoutPort(r) != ingressProxyAddr {
			http.Error(w, "This port only answers Home Assistant Ingress.", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ingressListenerKey{}, true)))
	})
}

// editorFor returns the HA user behind r when that user may use Settings, otherwise nil.
// It fails closed: no editors configured, another listener, another peer or missing
// user headers all mean no.
// ingressUser returns the Home Assistant user of a request that came through the Ingress
// listener from the Supervisor's proxy, or nil. The Supervisor sets these headers and strips
// copies sent by clients; requests without them are treated as unknown.
func ingressUser(r *http.Request) *settingsEditor {
	if viaIngress, _ := r.Context().Value(ingressListenerKey{}).(bool); !viaIngress {
		return nil
	}
	if remoteAddrWithoutPort(r) != ingressProxyAddr {
		return nil
	}

	id := strings.TrimSpace(r.Header.Get(remoteUserIDHeader))
	name := strings.TrimSpace(r.Header.Get(remoteUserNameHeader))
	if id == "" || name == "" {
		return nil
	}
	return &settingsEditor{ID: id, Name: name, DisplayName: r.Header.Get(remoteUserDisplayNameHeader)}
}

func (s ingressSettings) editorFor(r *http.Request) *settingsEditor {
	if len(s.editors) == 0 {
		return nil
	}
	user := ingressUser(r)
	if user == nil {
		return nil
	}
	if _, ok := s.editors[strings.ToLower(user.Name)]; !ok {
		return nil
	}
	return user
}

// refusedSettingsUsers keeps the refusal log to one line per HA user.
var refusedSettingsUsers = struct {
	sync.Mutex
	seen map[string]struct{}
}{seen: map[string]struct{}{}}

func logRefusedSettingsRequest(s ingressSettings, r *http.Request) {
	if len(s.editors) == 0 {
		return
	}
	if viaIngress, _ := r.Context().Value(ingressListenerKey{}).(bool); !viaIngress {
		return
	}

	id := r.Header.Get(remoteUserIDHeader)
	name := r.Header.Get(remoteUserNameHeader)
	key := id + "\n" + name

	refusedSettingsUsers.Lock()
	defer refusedSettingsUsers.Unlock()
	if _, seen := refusedSettingsUsers.seen[key]; seen || len(refusedSettingsUsers.seen) >= maxLoggedRejectedHosts {
		return
	}
	refusedSettingsUsers.seen[key] = struct{}{}

	if id == "" || name == "" {
		slog.Warn("Refused Settings: Home Assistant did not say who the user is", "user_id", id, "user", name)
		return
	}
	slog.Warn("Refused Settings: this Home Assistant user is not on settings_editors", "user", name, "user_id", id)
}

// configLoadStatus outlives each application, so a failed reload can be shown while the
// previous config keeps serving.
type configLoadStatus struct {
	mu       sync.Mutex
	loadedAt time.Time
	failedAt time.Time
	failure  string
}

type configStatusView struct {
	LoadedAt time.Time
	FailedAt time.Time
	Failure  string
}

func (s *configLoadStatus) loaded(at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadedAt = at
	s.failedAt = time.Time{}
	s.failure = ""
}

func (s *configLoadStatus) failed(at time.Time, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failedAt = at
	s.failure = err.Error()
}

func (s *configLoadStatus) view() configStatusView {
	if s == nil {
		return configStatusView{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return configStatusView{LoadedAt: s.loadedAt, FailedAt: s.failedAt, Failure: s.failure}
}

func (v configStatusView) HasFailure() bool {
	return v.Failure != ""
}

func (v configStatusView) LoadedAtText() string {
	return formatStatusTime(v.LoadedAt)
}

func (v configStatusView) FailedAtText() string {
	return formatStatusTime(v.FailedAt)
}

func formatStatusTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	if now := time.Now(); t.YearDay() == now.YearDay() && t.Year() == now.Year() {
		return t.Format("15:04:05")
	}
	return t.Format("2006-01-02 15:04:05")
}

func (a *application) settingsEditorFor(r *http.Request) *settingsEditor {
	return a.ingress.editorFor(r)
}

func (a *application) requireSettingsEditor(handler func(http.ResponseWriter, *http.Request, *settingsEditor)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		editor := a.settingsEditorFor(r)
		if editor == nil {
			logRefusedSettingsRequest(a.ingress, r)
			a.handleNotFound(w, r)
			return
		}
		handler(w, r, editor)
	}
}

var settingsStatusTemplate = mustParseTemplate("settings-status.html", "document.html", "footer.html", "config-problem.html")

func (a *application) handleSettingsStatus(w http.ResponseWriter, r *http.Request, editor *settingsEditor) {
	data := templateData{
		App:            a,
		SettingsEditor: editor,
		ConfigStatus:   a.configStatus.view(),
	}
	a.populateTemplateRequestData(&data.Request, r)

	var body bytes.Buffer
	if err := settingsStatusTemplate.Execute(&body, data); err != nil {
		slog.Error("Rendering Settings page failed", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Write(body.Bytes())
}

// ingressServer serves the dashboard routes and, for editors, Settings on the Ingress
// port. The direct port never registers Settings routes.
func (a *application) ingressServer(dashboardMux http.Handler) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /settings", a.requireSettingsEditor(a.handleSettingsStatus))
	mux.HandleFunc("GET /api/settings/status", a.requireSettingsEditor(a.handleSettingsStatusJSON))
	mux.HandleFunc("GET /api/settings/ui-pages", a.requireSettingsEditor(a.handleSettingsUIPagesGet))
	mux.HandleFunc("POST /api/settings/ui-pages", a.requireSettingsEditor(a.handleSettingsUIPagesSave))
	mux.HandleFunc("POST /api/settings/ui-pages/check", a.requireSettingsEditor(a.handleSettingsUIPagesCheck))
	mux.HandleFunc("GET /api/settings/history", a.requireSettingsEditor(a.handleSettingsHistoryList))
	mux.HandleFunc("GET /api/settings/history/{id}", a.requireSettingsEditor(a.handleSettingsHistoryEntry))
	mux.HandleFunc("POST /api/settings/history/{id}/restore", a.requireSettingsEditor(a.handleSettingsHistoryRestore))
	mux.HandleFunc("GET /api/settings/builder", a.requireSettingsEditor(a.handleSettingsBuilderGet))
	mux.HandleFunc("POST /api/settings/builder", a.requireSettingsEditor(a.handleSettingsBuilderSave))
	mux.HandleFunc("POST /api/settings/builder/check", a.requireSettingsEditor(a.handleSettingsBuilderCheck))
	mux.HandleFunc("POST /api/settings/builder/move", a.requireSettingsEditor(a.handleSettingsBuilderMove))
	mux.HandleFunc("POST /api/settings/builder/test", a.requireSettingsEditor(a.handleSettingsWidgetTest))
	mux.HandleFunc("POST /api/settings/builder/ha-locale", a.requireSettingsEditor(a.handleSettingsHomeAssistantLocale))
	mux.HandleFunc("GET /api/settings/builder/apps", a.requireSettingsEditor(a.handleSettingsAppsList))
	mux.HandleFunc("POST /api/settings/builder/apps", a.requireSettingsEditor(a.handleSettingsAppsAdd))
	mux.HandleFunc("POST /api/settings/builder/recipe", a.requireSettingsEditor(a.handleSettingsBuilderRecipe))
	mux.Handle("/", dashboardMux)

	return &http.Server{
		Addr:              fmt.Sprintf(":%d", a.ingress.port),
		Handler:           onlyFromIngressProxy(a.requestGuards(mux)),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

var recoveryTemplate = template.Must(template.New("recovery.html").ParseFS(templateFS, "recovery.html"))

type recoveryData struct {
	Editor       *settingsEditor
	ConfigStatus configStatusView
	CanReload    bool
	EditorsSet   bool
}

// recoveryServer answers on the Ingress port when the config could not be loaded at
// startup, so the error is visible in Home Assistant instead of the app stopping.
func recoveryServer(settings ingressSettings, status *configLoadStatus, canReload bool) *http.Server {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data := recoveryData{
			Editor:       settings.editorFor(r),
			ConfigStatus: status.view(),
			CanReload:    canReload,
			EditorsSet:   len(settings.editors) > 0,
		}
		if data.Editor == nil {
			logRefusedSettingsRequest(settings, r)
		}

		var body bytes.Buffer
		if err := recoveryTemplate.Execute(&body, data); err != nil {
			slog.Error("Rendering recovery page failed", "error", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'self'")
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write(body.Bytes())
	})

	return &http.Server{
		Addr:              fmt.Sprintf(":%d", settings.port),
		Handler:           onlyFromIngressProxy(handler),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}
