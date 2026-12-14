package nuglance

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/oauth2"
)

var (
	pageTemplate        = mustParseTemplate("page.html", "document.html", "footer.html", "config-problem.html")
	pageContentTemplate = mustParseTemplate("page-content.html")
)

const STATIC_ASSETS_CACHE_DURATION = 24 * time.Hour
const REMOTE_IMAGE_CACHE_DURATION = 7 * 24 * time.Hour

type imageProxyInfo struct {
	URL           string
	AllowInsecure bool
	AllowPrivate  bool
}

type application struct {
	Version   string
	CreatedAt time.Time
	Config    config

	parsedManifest []byte

	globalBackground *page

	slugToPage   map[string]*page
	widgetByID   map[uint64]widget
	widgetSlots  map[uint64]*widgetSlot // by the ID of any widget, the slot of its top-level widget
	widgetToPage map[uint64]*page

	RequiresAuth           bool
	OIDCEnabled            bool
	PasswordEnabled        bool
	authSecretKey          []byte
	usernameHashToUsername map[string]string
	authAttemptsMu         sync.Mutex
	failedAuthAttempts     map[string]*failedAuthAttempt

	oidcProvider *gooidc.Provider
	oidcVerifier *gooidc.IDTokenVerifier
	oauth2Config *oauth2.Config
	oidcSessions *sessionStore

	todoStorage       *todoStorage
	todoListIDToPages map[string][]*page

	sseMu                sync.RWMutex
	sseClients           map[*sseClient]struct{}
	DynamicUpdateEnabled bool

	imageProxyMu   sync.RWMutex
	imageProxyURLs map[string]imageProxyInfo

	imageCache *imageCache

	allowedHostNames map[string]struct{}
	allowAnyHost     bool
	rejectedHostsMu  sync.Mutex
	rejectedHosts    map[string]struct{}

	// ConfigPath is the file actually loaded at startup (after resolveConfigPath's
	// legacy-name fallback); config-upload reads/overwrites it and resolves relative $include from it.
	ConfigPath               string
	ConfigUploadEnabled      bool
	configUploadPasswordHash []byte

	// Set by serveApp; see settings.go.
	ingress      ingressSettings
	configStatus *configLoadStatus
	// reloadConfig asks the file watcher to reread the config; false when there is no watcher.
	reloadConfig func() bool
}

func newApplication(c *config) (*application, error) {
	app := &application{
		Version:            resolveVersion(),
		CreatedAt:          time.Now(),
		Config:             *c,
		slugToPage:         make(map[string]*page),
		widgetByID:         make(map[uint64]widget),
		widgetSlots:        make(map[uint64]*widgetSlot),
		widgetToPage:       make(map[uint64]*page),
		sseClients:         make(map[*sseClient]struct{}),
		imageProxyURLs:     make(map[string]imageProxyInfo),
		todoListIDToPages:  make(map[string][]*page),
		failedAuthAttempts: make(map[string]*failedAuthAttempt),
	}
	config := &app.Config

	//
	// Init auth
	//

	hasAnyAuth := len(config.Auth.Users) > 0 || config.Auth.OIDC != nil
	if hasAnyAuth {
		secretBytes, err := base64.StdEncoding.DecodeString(config.Auth.SecretKey)
		if err != nil {
			return nil, fmt.Errorf("decoding secret-key: %v", err)
		}

		if len(secretBytes) != AUTH_SECRET_KEY_LENGTH {
			return nil, fmt.Errorf("secret-key must be exactly %d bytes", AUTH_SECRET_KEY_LENGTH)
		}

		app.authSecretKey = secretBytes

		requireAuth := true
		if config.Auth.RequireAuth != nil {
			requireAuth = *config.Auth.RequireAuth
		}
		app.RequiresAuth = requireAuth
	}

	if len(config.Auth.Users) > 0 && !config.Auth.DisablePassword {
		app.PasswordEnabled = true
		app.usernameHashToUsername = make(map[string]string)

		// Unknown usernames are checked against a dummy hash of the slowest configured cost.
		dummyCost := 0

		for username := range config.Auth.Users {
			user := config.Auth.Users[username]

			credential := user.PasswordHashString
			if credential == "" {
				credential = user.Password
			}

			usernameHash, err := computeUsernameHash(username, credential, app.authSecretKey)
			if err != nil {
				return nil, fmt.Errorf("computing username hash for user %s: %v", username, err)
			}
			user.usernameHash = usernameHash
			app.usernameHashToUsername[string(usernameHash)] = username

			if user.PasswordHashString != "" {
				user.PasswordHash = []byte(user.PasswordHashString)
				user.PasswordHashString = ""
			} else {
				hashedPassword, err := bcrypt.GenerateFromPassword([]byte(user.Password), bcrypt.DefaultCost)
				if err != nil {
					return nil, fmt.Errorf("hashing password for user %s: %v", username, err)
				}

				user.Password = ""
				user.PasswordHash = hashedPassword
			}

			if cost, err := bcrypt.Cost(user.PasswordHash); err == nil && cost > dummyCost {
				dummyCost = cost
			}
		}

		dummyPasswordHash, err := bcrypt.GenerateFromPassword([]byte("dummy"), ternary(dummyCost > 0, dummyCost, bcrypt.DefaultCost))
		if err != nil {
			return nil, fmt.Errorf("hashing dummy password: %v", err)
		}
		config.Auth.dummyPasswordHash = dummyPasswordHash
	}

	if config.ConfigUpload.Enabled {
		if config.ConfigUpload.PasswordHashString == "" && config.ConfigUpload.Password == "" {
			return nil, fmt.Errorf("config-upload.enabled is true but neither config-upload.password nor config-upload.password-hash is set")
		}

		if config.ConfigUpload.PasswordHashString != "" {
			config.ConfigUpload.PasswordHash = []byte(config.ConfigUpload.PasswordHashString)
			config.ConfigUpload.PasswordHashString = ""
		} else {
			if len(config.ConfigUpload.Password) < 12 {
				return nil, fmt.Errorf("config-upload.password must be at least 12 characters long")
			}

			hashedPassword, err := bcrypt.GenerateFromPassword([]byte(config.ConfigUpload.Password), bcrypt.DefaultCost)
			if err != nil {
				return nil, fmt.Errorf("hashing config-upload password: %v", err)
			}

			config.ConfigUpload.Password = ""
			config.ConfigUpload.PasswordHash = hashedPassword
		}

		app.ConfigUploadEnabled = true
		app.configUploadPasswordHash = config.ConfigUpload.PasswordHash
	}

	if config.Auth.OIDC != nil {
		provider, verifier, oauth2Cfg, err := initOIDCProvider(config.Auth.OIDC)
		if err != nil {
			return nil, fmt.Errorf("initializing OIDC: %v", err)
		}
		app.oidcProvider = provider
		app.oidcVerifier = verifier
		app.oauth2Config = oauth2Cfg
		app.oidcSessions = oidcSessionStoreFor(config.Auth.OIDC)
		app.OIDCEnabled = true
	}

	//
	// Init themes
	//

	if !config.Theme.DisablePicker || config.Theme.Auto != nil {
		themeKeys := make([]string, 0, 2)
		themeProps := make([]*themeProperties, 0, 2)

		defaultDarkTheme, ok := config.Theme.Presets.Get("default-dark")
		if ok && !config.Theme.SameAs(defaultDarkTheme) || !config.Theme.SameAs(&themeProperties{}) {
			themeKeys = append(themeKeys, "default-dark")
			themeProps = append(themeProps, &themeProperties{})
		}

		themeKeys = append(themeKeys, "default-light")
		themeProps = append(themeProps, &themeProperties{
			Light:                    true,
			BackgroundColor:          &hslColorField{240, 13, 95},
			PrimaryColor:             &hslColorField{230, 100, 30},
			NegativeColor:            &hslColorField{0, 70, 50},
			ContrastMultiplier:       1.3,
			TextSaturationMultiplier: 0.5,
		})

		themePresets, err := newOrderedYAMLMap(themeKeys, themeProps)
		if err != nil {
			return nil, fmt.Errorf("creating theme presets: %v", err)
		}
		config.Theme.Presets = *themePresets.Merge(&config.Theme.Presets)

		for key, properties := range config.Theme.Presets.Items() {
			properties.Key = key
			if err := properties.init(); err != nil {
				return nil, fmt.Errorf("initializing preset theme %s: %v", key, err)
			}
		}
	}

	config.Theme.Key = "default"
	if err := config.Theme.init(); err != nil {
		return nil, fmt.Errorf("initializing default theme: %v", err)
	}

	if config.Theme.Auto != nil {
		if err := config.Theme.Auto.init(&config.Theme.themeProperties, &config.Theme.Presets); err != nil {
			return nil, fmt.Errorf("theme auto: %v", err)
		}
	}

	config.Server.BaseURL = strings.TrimRight(config.Server.BaseURL, "/")
	if err := prepareCacheDir(config); err != nil {
		return nil, err
	}

	for _, cidr := range config.Server.TrustedProxies {
		cidr = strings.TrimSpace(cidr)
		if cidr == "" {
			continue
		}
		if !strings.Contains(cidr, "/") {
			if ip := net.ParseIP(cidr); ip != nil {
				if ip.To4() != nil {
					cidr = cidr + "/32"
				} else {
					cidr = cidr + "/128"
				}
			}
		}
		_, ipnet, err := net.ParseCIDR(cidr)
		if err != nil {
			return nil, fmt.Errorf("invalid trusted-proxies entry %q: %v", cidr, err)
		}
		config.Server.trustedProxyNets = append(config.Server.trustedProxyNets, ipnet)
	}

	if err := app.initAllowedHosts(); err != nil {
		return nil, err
	}

	//
	// Init pages
	//

	app.slugToPage[""] = &config.Pages[0]

	dynamicUpdateEnabled := true
	if v := os.Getenv("ENABLE_DYNAMIC_UPDATE"); v == "false" || v == "0" || v == "f" {
		dynamicUpdateEnabled = false
	}

	app.DynamicUpdateEnabled = dynamicUpdateEnabled

	app.imageCache = newImageCache(config.Server.BaseURL, config.Server.CacheDir)

	providers := &widgetProviders{
		// Resolved once per refresh with no request in scope, so it uses appLocalURL; see docs/design.md.
		assetResolver: func(asset string) string {
			return appLocalURL(config.Server.BaseURL, app.StaticAssetPath("", asset))
		},
		imageCache:           app.imageCache,
		baseURL:              config.Server.BaseURL,
		DynamicUpdateEnabled: dynamicUpdateEnabled,
		app:                  app,
	}

	for p := range config.Pages {
		page := &config.Pages[p]
		page.PrimaryColumnIndex = -1

		if page.Slug == "" {
			page.Slug = titleToSlug(page.Title)
		}

		page.NameIcon.prepare(providers)

		app.slugToPage[page.Slug] = page

		page.PageBackground = app.resolveUserDefinedAssetPath(page.PageBackground)
		if app.globalBackground == nil && page.PageBackground != "" && page.GlobalBackgroundEnabled() {
			app.globalBackground = page
		}

		if page.Width == "default" {
			page.Width = ""
		}

		if page.DesktopNavigationWidth == "" && page.DesktopNavigationWidth != "default" {
			page.DesktopNavigationWidth = page.Width
		}

		var collectTodoListIDs func(ws widgets)
		collectTodoListIDs = func(ws widgets) {
			for _, w := range ws {
				switch v := w.(type) {
				case *todoWidget:
					if v.Storage == "server" && v.TodoID != "" {
						app.todoListIDToPages[v.TodoID] = append(app.todoListIDToPages[v.TodoID], page)
					}
				case *groupWidget:
					collectTodoListIDs(v.Widgets)
				case *splitColumnWidget:
					collectTodoListIDs(v.Widgets)
				}
			}
		}

		var registerWidget func(widget widget, slot *widgetSlot)
		registerWidget = func(widget widget, slot *widgetSlot) {
			if slot == nil {
				slot = &widgetSlot{root: widget}
			}
			app.widgetByID[widget.GetID()] = widget
			app.widgetToPage[widget.GetID()] = page
			app.widgetSlots[widget.GetID()] = slot
			widget.setProviders(providers)
			if slot.root == widget {
				slot.placeholder = widget.renderPlaceholder()
			}

			switch v := widget.(type) {
			case *groupWidget:
				for i := range v.Widgets {
					registerWidget(v.Widgets[i], slot)
				}
			case *splitColumnWidget:
				for i := range v.Widgets {
					registerWidget(v.Widgets[i], slot)
				}
			}
		}

		for i := range page.HeadWidgets {
			registerWidget(page.HeadWidgets[i], nil)
		}
		collectTodoListIDs(page.HeadWidgets)

		for c := range page.Columns {
			column := &page.Columns[c]

			if page.PrimaryColumnIndex == -1 && column.Size == "full" {
				page.PrimaryColumnIndex = int8(c)
			}

			for w := range column.Widgets {
				registerWidget(column.Widgets[w], nil)
			}
			collectTodoListIDs(column.Widgets)
		}
		if page.MobileStartColumn != nil {
			page.PrimaryColumnIndex = int8(*page.MobileStartColumn - 1) // #nosec G115 -- validated to 1..3
		}
	}

	config.Theme.CustomCSSFile = app.resolveUserDefinedAssetPath(config.Theme.CustomCSSFile)
	config.Branding.LogoURL = app.resolveUserDefinedAssetPath(config.Branding.LogoURL)

	config.Branding.FaviconURL = ternary(
		config.Branding.FaviconURL == "",
		appLocalURL(config.Server.BaseURL, app.StaticAssetPath("", "favicon.svg")),
		app.resolveUserDefinedAssetPath(config.Branding.FaviconURL),
	)

	config.Branding.FaviconType = ternary(
		strings.HasSuffix(config.Branding.FaviconURL, ".svg"),
		"image/svg+xml",
		"image/png",
	)

	if config.Branding.AppName == "" {
		config.Branding.AppName = "NuGlance"
	}

	customAppIcon := config.Branding.AppIconURL != ""
	if !customAppIcon {
		// iOS ignores SVG touch icons; the manifest also lists the SVG.
		config.Branding.AppIconURL = appLocalURL(config.Server.BaseURL, app.StaticAssetPath("", "app-icon-512.png"))
	} else {
		config.Branding.AppIconURL = app.resolveUserDefinedAssetPath(config.Branding.AppIconURL)
	}

	if config.Branding.AppBackgroundColor == "" {
		config.Branding.AppBackgroundColor = config.Theme.BackgroundColorAsHex
	}

	manifest, err := app.buildManifest(customAppIcon)
	if err != nil {
		return nil, fmt.Errorf("building manifest.json: %v", err)
	}
	app.parsedManifest = manifest

	//
	// Init todo storage
	//

	// collectTodoListIDs walks groups and split-columns, so nested lists count too.
	if len(app.todoListIDToPages) > 0 {
		dbPath := config.Server.DBPath
		if dbPath == "" {
			dbDir := "/app/assets"
			if dataDir := os.Getenv("NUGLANCE_DATA_DIR"); dataDir != "" {
				dbDir = dataDir
			}
			dbPath = defaultTodoDBPath(dbDir)
		}
		app.todoStorage = newTodoStorage(dbPath)
	}

	setNumberLanguage(c.Locale.Language)

	return app, nil
}

func (a *application) sseRegisterClient(c *sseClient) {
	a.sseMu.Lock()
	a.sseClients[c] = struct{}{}
	a.sseMu.Unlock()
}

func (a *application) sseUnregisterClient(c *sseClient) {
	a.sseMu.Lock()
	delete(a.sseClients, c)
	a.sseMu.Unlock()
}

func (p *page) GetMinUpdateInterval() int64 {
	if !p.DynamicUpdatesEnabled() {
		return 0
	}

	min, found := getMinUpdateIntervalForWidgets(p.HeadWidgets)

	for c := range p.Columns {
		m, f := getMinUpdateIntervalForWidgets(p.Columns[c].Widgets)
		if f {
			if !found || m < min {
				min = m
				found = true
			}
		}
	}

	if !found {
		return 0
	}

	return min.Milliseconds()
}

func getMinUpdateIntervalForWidgets(ws widgets) (time.Duration, bool) {
	min := 1 * time.Second
	found := false

	for _, w := range ws {
		var interval time.Duration
		widgetFound := false

		if cw, ok := w.(*customAPIWidget); ok {
			// Only include custom-api widgets in global polling if they don't have update-interval set
			// Widgets with update-interval will poll independently on the client side
			if cw.UpdateInterval == nil {
				widgetFound = true
				interval = 1 * time.Second
			}
		} else if group, ok := w.(*groupWidget); ok {
			interval, widgetFound = getMinUpdateIntervalForWidgets(group.Widgets)
		} else if sc, ok := w.(*splitColumnWidget); ok {
			interval, widgetFound = getMinUpdateIntervalForWidgets(sc.Widgets)
		}

		if widgetFound {
			if !found || interval < min {
				min = interval
			}
			found = true
		}
	}

	return min, found
}

func (a *application) resolveUserDefinedAssetPath(path string) string {
	if strings.HasPrefix(path, "/assets/") {
		return appLocalURL(a.Config.Server.BaseURL, path)
	}

	return path
}

// BackgroundFor is the page whose background p shows: p itself, or the first page with a global background.
func (a *application) BackgroundFor(p *page) *page {
	if p != nil && p.PageBackground != "" {
		return p
	}
	return a.globalBackground
}

type templateRequestData struct {
	Theme     *themeProperties
	AutoTheme bool
	BaseURL   string
}

// ingressPathHeader is the Supervisor-set Ingress path prefix header; see docs/docs/home-assistant.md.
const ingressPathHeader = "X-Ingress-Path"

// effectiveBaseURL prefers the Ingress path when present, else the static
// server.base-url. The header is validated with isSafeLocalPath (same check
// used for post-login redirect targets) rather than trusted unconditionally:
// Supervisor's Ingress proxy sets it safely, but the app also accepts direct
// port access and ships as a standalone Docker image with no Supervisor in
// front of it, so in those modes a forged header could otherwise turn every
// baseURL-prefixed redirect into an open redirect. See docs/decisions.md.
func (a *application) effectiveBaseURL(r *http.Request) string {
	if ingressPath := strings.TrimRight(r.Header.Get(ingressPathHeader), "/"); ingressPath != "" && isSafeLocalPath(ingressPath) {
		return ingressPath
	}
	return a.Config.Server.BaseURL
}

// appLocalURL links to one of the app's own routes from code that runs outside a request
// (widget refreshes, startup), where the Ingress path is unknown. Without a base-url the
// link is relative: every HTML page is served one level below the base, so "./" resolves
// to the app root under Ingress as well as on the direct port.
func appLocalURL(baseURL, path string) string {
	if baseURL == "" {
		return "." + path
	}
	return baseURL + path
}

type templateData struct {
	App             *application
	Page            *page
	Request         templateRequestData
	AuthUser        *authenticatedUser
	AccessiblePages []*page
	OIDCError       string

	// Signed in, or a Home Assistant user through Ingress; others see control widgets read-only.
	CanControl bool

	// Last rendered HTML (or a placeholder) of the page's top-level widgets, by widget ID, and the
	// comma-separated IDs still loading, which the browser fetches itself (page content only).
	WidgetHTML     map[uint64]template.HTML
	PendingWidgets string

	// Set only for HA users on settings_editors, on the Ingress port.
	SettingsEditor *settingsEditor
	ConfigStatus   configStatusView
}

func (a *application) populateTemplateRequestData(data *templateRequestData, r *http.Request) {
	data.Theme, data.AutoTheme = a.selectedTheme(r)
	data.BaseURL = a.effectiveBaseURL(r)
}

func (a *application) getAccessiblePages(user *authenticatedUser) []*page {
	pages := make([]*page, 0, len(a.Config.Pages))
	for i := range a.Config.Pages {
		p := &a.Config.Pages[i]
		if user == nil {
			// Unauthenticated: only pages with no restrictions (when RequireAuth is false)
			if len(p.AllowedUsers) == 0 && len(p.AllowedGroups) == 0 {
				pages = append(pages, p)
			}
		} else {
			if a.isUserAllowedOnPage(user, p) {
				pages = append(pages, p)
			}
		}
	}
	return pages
}

func (a *application) handlePageRequest(w http.ResponseWriter, r *http.Request) {
	page, exists := a.slugToPage[r.PathValue("page")]
	if !exists {
		a.handleNotFound(w, r)
		return
	}

	if a.handleAccessControl(w, r, page, redirectToLogin) {
		return
	}

	user := a.getAuthenticatedUser(w, r)
	data := templateData{
		Page:            page,
		App:             a,
		AuthUser:        user,
		AccessiblePages: a.getAccessiblePages(user),
	}
	a.populateTemplateRequestData(&data.Request, r)
	data.CanControl = a.canControl(w, r)
	if data.SettingsEditor = a.settingsEditorFor(r); data.SettingsEditor != nil {
		data.ConfigStatus = a.configStatus.view()
	}

	var responseBytes bytes.Buffer
	err := pageTemplate.Execute(&responseBytes, data)
	if err != nil {
		slog.Error("Rendering page template failed", "error", err)
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte("internal server error"))
		return
	}

	w.Write(responseBytes.Bytes())
}

func (a *application) handlePageContentRequest(w http.ResponseWriter, r *http.Request) {
	page, exists := a.slugToPage[r.PathValue("page")]
	if !exists {
		a.handleNotFound(w, r)
		return
	}

	if a.handleAccessControl(w, r, page, showUnauthorizedJSON) {
		return
	}

	widgetHTML, pending, _ := a.pageWidgets(page)
	pageData := templateData{
		Page:           page,
		WidgetHTML:     widgetHTML,
		PendingWidgets: joinIDs(pending),
	}

	// Determine cache-build status after widgets have had a chance to queue
	// image fetches to avoid missing the initial "building cache" response.
	isCacheBuilding := a.imageCache != nil && a.imageCache.IsBuildingCache()

	var responseBytes bytes.Buffer
	err := pageContentTemplate.Execute(&responseBytes, pageData)

	w.Header().Set("X-NuGlance-Cache-Building", strconv.FormatBool(isCacheBuilding))
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")

	if err != nil {
		slog.Error("Rendering page content template failed", "error", err)
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte("internal server error"))
		return
	}

	w.Write(responseBytes.Bytes())
}

func remoteAddrWithoutPort(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func (a *application) ipIsTrustedProxy(ipStr string) bool {
	ip := net.ParseIP(strings.TrimSpace(ipStr))
	if ip == nil {
		return false
	}
	for _, n := range a.Config.Server.trustedProxyNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// Without trusted-proxies there is nothing to check the peer against.
func (a *application) requestCameThroughTrustedProxy(r *http.Request) bool {
	return len(a.Config.Server.trustedProxyNets) == 0 || a.ipIsTrustedProxy(remoteAddrWithoutPort(r))
}

// Without a trusted-proxies allow-list, honoring XFF would let clients spoof.
func (a *application) addressOfRequest(r *http.Request) string {
	remote := remoteAddrWithoutPort(r)

	if !a.Config.Server.Proxied || len(a.Config.Server.trustedProxyNets) == 0 {
		return remote
	}

	if !a.ipIsTrustedProxy(remote) {
		return remote
	}

	forwardedFor := r.Header.Get("X-Forwarded-For")
	if forwardedFor == "" {
		return remote
	}

	ips := strings.Split(forwardedFor, ",")
	// Walk right-to-left, skipping trusted proxies; return the first untrusted hop.
	for i := len(ips) - 1; i >= 0; i-- {
		candidate := strings.TrimSpace(ips[i])
		if candidate == "" {
			continue
		}
		if a.ipIsTrustedProxy(candidate) {
			continue
		}
		return candidate
	}

	return remote
}

func (a *application) handleNotFound(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNotFound)
	w.Write([]byte("Page not found"))
}

func (a *application) handleWidgetContentRequest(w http.ResponseWriter, r *http.Request) {
	if a.handleUnauthorizedResponse(w, r, showUnauthorizedJSON) {
		return
	}

	widgetValue := r.PathValue("widget")
	widgetID, err := strconv.ParseUint(widgetValue, 10, 64)
	if err != nil {
		a.handleNotFound(w, r)
		return
	}

	widget, exists := a.widgetByID[widgetID]
	if !exists {
		a.handleNotFound(w, r)
		return
	}

	page, exists := a.widgetToPage[widgetID]
	if !exists {
		a.handleNotFound(w, r)
		return
	}

	if a.handleAccessControl(w, r, page, showUnauthorizedJSON) {
		return
	}

	var html template.HTML
	a.withWidget(widgetID, func() {
		// Only refresh when the widget is due (or still lazy), so callers can't force upstream fetches.
		if now := time.Now(); widget.requiresUpdate(&now) || widget.IsLazyLoad() {
			updateWidget(widget)
		}
		html = widget.Render()
	})

	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(html))
}

func (a *application) handleWidgetActionRequest(w http.ResponseWriter, r *http.Request) {
	if a.handleUnauthorizedResponse(w, r, showUnauthorizedJSON) {
		return
	}

	widgetID, err := strconv.ParseUint(r.PathValue("widget"), 10, 64)
	if err != nil {
		http.Error(w, "invalid widget", http.StatusBadRequest)
		return
	}

	widget, exists := a.widgetByID[widgetID]
	if !exists {
		a.handleNotFound(w, r)
		return
	}

	page, exists := a.widgetToPage[widgetID]
	if !exists {
		a.handleNotFound(w, r)
		return
	}

	if a.handleAccessControl(w, r, page, showUnauthorizedJSON) {
		return
	}

	if _, controls := widget.(controlWidget); controls && !a.canControl(w, r) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"ok": false, "error": "Sign in to use this"}`))
		return
	}

	a.withWidget(widgetID, func() { widget.handleRequest(w, r) })
}

// controlWidget marks widgets whose requests change things (Home Assistant services, Docker
// containers). Anyone who may open the page sees them; only signed-in users may use them.
type controlWidget interface {
	changesThings()
}

func (*actionsWidget) changesThings()          {}
func (*dockerControllerWidget) changesThings() {}

// canControl: signed in to NuGlance, or a Home Assistant user coming through the sidebar (Ingress).
func (a *application) canControl(w http.ResponseWriter, r *http.Request) bool {
	return a.getAuthenticatedUser(w, r) != nil || ingressUser(r) != nil
}

// Snapshots are fetched without the page lock, so a slow camera doesn't hold up the page.
func (a *application) handleWidgetCameraRequest(w http.ResponseWriter, r *http.Request) {
	if a.handleUnauthorizedResponse(w, r, showUnauthorizedJSON) {
		return
	}

	widgetID, err := strconv.ParseUint(r.PathValue("widget"), 10, 64)
	if err != nil {
		a.handleNotFound(w, r)
		return
	}

	widget, exists := a.widgetByID[widgetID]
	server, isCamera := widget.(cameraSnapshotServer)
	page, onPage := a.widgetToPage[widgetID]
	if !exists || !isCamera || !onPage {
		a.handleNotFound(w, r)
		return
	}

	if a.handleAccessControl(w, r, page, showUnauthorizedJSON) {
		return
	}

	server.serveSnapshot(w, r, r.PathValue("index"))
}

// StaticAssetPath: baseURL must be the page's effective base URL (.Request.BaseURL), not server.base-url; see docs/design.md.
func (a *application) StaticAssetPath(baseURL, asset string) string {
	return baseURL + "/static/" + getStaticFSHash() + "/" + asset
}

// VersionedAssetPath is like StaticAssetPath but for non-embedded, top-level
// routes (e.g. manifest.json) that are cache-busted with a query string
// instead of a content hash in the path.
func (a *application) VersionedAssetPath(baseURL, asset string) string {
	return baseURL + "/" + asset +
		"?v=" + strconv.FormatInt(a.CreatedAt.Unix(), 10)
}

const todoMaxBodyBytes = 1 << 20 // 1 MiB

func (a *application) authorizeTodoRequest(w http.ResponseWriter, r *http.Request) (string, bool) {
	listID := r.PathValue("listID")
	pages, exists := a.todoListIDToPages[listID]
	if !exists {
		a.handleNotFound(w, r)
		return "", false
	}
	// A list shared by several pages is only reachable by users allowed on all of them.
	for _, pg := range pages {
		if a.handleAccessControl(w, r, pg, showUnauthorizedJSON) {
			return "", false
		}
	}
	return listID, true
}

func (a *application) handleTodoLoad(w http.ResponseWriter, r *http.Request) {
	listID, ok := a.authorizeTodoRequest(w, r)
	if !ok {
		return
	}

	tasks, err := a.todoStorage.loadTasks(listID)
	if err != nil {
		slog.Error("Todo load failed", "list_id", listID, "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(tasks)
}

func (a *application) handleTodoSave(w http.ResponseWriter, r *http.Request) {
	listID, ok := a.authorizeTodoRequest(w, r)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, todoMaxBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}

	var tasks []todoTask
	if err := json.Unmarshal(body, &tasks); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}

	if err := a.todoStorage.saveTasks(listID, tasks); err != nil {
		slog.Error("Todo save failed", "list_id", listID, "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (a *application) securityHeadersMiddleware(next http.Handler) http.Handler {
	frameAncestors := "'self'"
	if len(a.Config.Server.AllowedEmbedHosts) > 0 {
		frameAncestors = "'self' " + strings.Join(a.Config.Server.AllowedEmbedHosts, " ")
	}
	csp := "default-src 'self'; " +
		"img-src 'self' data: blob: https: http:; " +
		"media-src 'self' data: blob: https: http:; " +
		"style-src 'self' 'unsafe-inline'; " +
		"script-src 'self' 'unsafe-inline'; " +
		"font-src 'self' data:; " +
		"connect-src 'self' https: http:; " +
		"frame-src *; " +
		"frame-ancestors " + frameAncestors + "; " +
		"base-uri 'self'; " +
		"form-action 'self'"

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		// Only the default case is expressible in this header, embed hosts are covered by frame-ancestors.
		if len(a.Config.Server.AllowedEmbedHosts) == 0 {
			h.Set("X-Frame-Options", "SAMEORIGIN")
		}
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", csp)
		if a.Config.Server.HTTPS || a.isRequestHTTPS(r) {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

// Blocks cross-site writes such as a form POST to a widget action from another website. Browsers
// always send Origin on unsafe methods; a request with neither Origin nor cookies is an API client.
// Under HA Ingress the Supervisor proxy rewrites Host to the add-on's own address and carries the
// browser-facing host in X-Forwarded-Host, so that value is accepted too. A cross-site page can't set
// that header on a form or simple fetch, so accepting it doesn't reopen CSRF; see docs/decisions.md.
func (a *application) sameOriginMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if !requestIsSameOrigin(r) {
				http.Error(w, "cross-origin request rejected", http.StatusForbidden)
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}

func requestIsSameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		// No Origin and no cookies means an API client, not a browser.
		return len(r.Cookies()) == 0
	}

	host := originHost(origin)
	if host == "" {
		return false
	}
	if strings.EqualFold(host, r.Host) {
		return true
	}

	forwardedHost, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Host"), ",")
	forwardedHost = strings.TrimSpace(forwardedHost)
	return forwardedHost != "" && strings.EqualFold(host, forwardedHost)
}

// The Origin check above can't stop DNS rebinding: a page on an attacker's name that now resolves to
// this server sends that name in both Origin and Host. The attacker needs a public name to do this, so
// IP literals, single-label names and the private-use suffixes below are allowed without configuration.
var localHostSuffixes = []string{".local", ".lan", ".home.arpa", ".internal"}

const (
	haIngressProxyAddr     = "172.30.32.2"
	maxLoggedRejectedHosts = 100
)

func (a *application) initAllowedHosts() error {
	a.allowedHostNames = map[string]struct{}{}
	for _, host := range a.Config.Server.AllowedHosts {
		host = strings.TrimSpace(host)
		if host == "*" {
			a.allowAnyHost = true
			continue
		}
		if host == "" {
			continue
		}
		if strings.Contains(host, "/") {
			return fmt.Errorf("invalid allowed-hosts entry %q: use a host name such as dash.example.com, not a URL", host)
		}
		a.allowedHostNames[normalizeHostName(host)] = struct{}{}
	}
	ownURLs := []string{a.Config.Server.BaseURL}
	if a.Config.Auth.OIDC != nil {
		ownURLs = append(ownURLs, a.Config.Auth.OIDC.RedirectURL)
	}
	for _, ownURL := range ownURLs {
		if parsed, err := url.Parse(ownURL); err == nil && parsed.Hostname() != "" {
			a.allowedHostNames[normalizeHostName(parsed.Hostname())] = struct{}{}
		}
	}
	return nil
}

func (a *application) hostAllowlistMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := normalizeHostName(r.Host)
		if a.hostIsAllowed(host) || requestIsFromIngress(r) {
			next.ServeHTTP(w, r)
			return
		}

		a.logRejectedHost(host)
		http.Error(w, fmt.Sprintf(
			"NuGlance does not answer to the host name %q.\n"+
				"If this is the address you use for the dashboard, add it to server.allowed-hosts in nuglance.yml:\n\n"+
				"server:\n  allowed-hosts:\n    - %s",
			host, host,
		), http.StatusMisdirectedRequest)
	})
}

func (a *application) hostIsAllowed(host string) bool {
	// An empty Host only comes from HTTP/1.0 clients, never from a browser.
	if a.allowAnyHost || host == "" || !strings.Contains(host, ".") {
		return true
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	for _, suffix := range localHostSuffixes {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	_, ok := a.allowedHostNames[host]
	return ok
}

// Supervisor's Ingress proxy has a fixed address and always sets X-Ingress-Path.
func requestIsFromIngress(r *http.Request) bool {
	return remoteAddrWithoutPort(r) == haIngressProxyAddr && r.Header.Get(ingressPathHeader) != ""
}

// Ports are ignored: a rebinding attacker controls the name, not the port the server listens on.
func normalizeHostName(host string) string {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

func (a *application) logRejectedHost(host string) {
	a.rejectedHostsMu.Lock()
	defer a.rejectedHostsMu.Unlock()

	if _, seen := a.rejectedHosts[host]; seen || len(a.rejectedHosts) >= maxLoggedRejectedHosts {
		return
	}
	if a.rejectedHosts == nil {
		a.rejectedHosts = make(map[string]struct{})
	}
	a.rejectedHosts[host] = struct{}{}
	slog.Warn("Refused a request for an unknown host name; if this is your address for the dashboard, add it to server.allowed-hosts", "host", host)
	if len(a.rejectedHosts) == maxLoggedRejectedHosts {
		slog.Warn("Refused too many different host names; new ones are no longer logged")
	}
}

func originHost(origin string) string {
	parsed, err := url.Parse(origin)
	if err != nil {
		return ""
	}

	return parsed.Host
}

func (a *application) isRequestHTTPS(r *http.Request) bool {
	if a.Config.Server.HTTPS {
		return true
	}
	if r.TLS != nil {
		return true
	}
	if a.Config.Server.Proxied && a.requestCameThroughTrustedProxy(r) {
		return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	}
	return false
}

func (a *application) requestGuards(next http.Handler) http.Handler {
	return a.securityHeadersMiddleware(a.hostAllowlistMiddleware(a.sameOriginMiddleware(next)))
}

func (a *application) server() (func() error, func() error) {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /{$}", a.handlePageRequest)
	mux.HandleFunc("GET /{page}", a.handlePageRequest)

	mux.HandleFunc("GET /api/pages/{page}/content/{$}", a.handlePageContentRequest)

	if !a.Config.Theme.DisablePicker {
		mux.HandleFunc("POST /api/set-theme/{key}", a.handleThemeChangeRequest)
	}

	mux.HandleFunc("GET /api/widgets/{widget}/content/{$}", a.handleWidgetContentRequest)
	mux.HandleFunc("POST /api/widgets/{widget}/action/{action...}", a.handleWidgetActionRequest)
	mux.HandleFunc("GET /api/widgets/{widget}/camera/{index}", a.handleWidgetCameraRequest)
	mux.HandleFunc("GET /api/sse/updates", a.handleSSEUpdates)
	mux.HandleFunc("GET /api/image-proxy/{hash}", a.handleImageProxyRequest)
	mux.HandleFunc("GET /api/search/autocomplete", a.handleSearchAutocompleteRequest)
	mux.HandleFunc("GET /api/quick-launch", a.handleQuickLaunchRequest)
	mux.HandleFunc("GET /api/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	if a.AnyAuthEnabled() {
		mux.HandleFunc("GET /login", a.handleLoginPageRequest)
		mux.HandleFunc("POST /logout", a.handleLogoutRequest)
	}

	if a.PasswordEnabled {
		mux.HandleFunc("POST /api/authenticate", a.handleAuthenticationAttempt)
	}

	if a.OIDCEnabled {
		mux.HandleFunc("GET /api/oidc/login", a.handleOIDCLogin)
		mux.HandleFunc("GET /api/oidc/callback", a.handleOIDCCallback)
	}

	if a.todoStorage != nil {
		mux.HandleFunc("GET /api/todo/{listID}", a.handleTodoLoad)
		mux.HandleFunc("PUT /api/todo/{listID}", a.handleTodoSave)
	}

	if a.ConfigUploadEnabled {
		mux.HandleFunc("GET /config-upload", a.handleConfigUploadPageRequest)
		mux.HandleFunc("POST /api/config-upload", a.handleConfigUploadSubmit)
	}

	mux.Handle(
		fmt.Sprintf("GET /static/%s/{path...}", getStaticFSHash()),
		http.StripPrefix(
			"/static/"+getStaticFSHash(),
			fileServerWithCache(http.FS(staticFS), STATIC_ASSETS_CACHE_DURATION),
		),
	)

	if a.Config.Server.CacheDir != "" {
		// Cached files are fetched from remote widget content and an SVG among them would
		// otherwise run scripts on this origin when opened directly.
		cacheHandler := sandboxedHandler(http.StripPrefix(
			"/.cache",
			a.imageCache.trackUse(fileServerWithCache(http.Dir(a.Config.Server.CacheDir), REMOTE_IMAGE_CACHE_DURATION)),
		))

		if a.RequiresAuth {
			mux.Handle("GET /.cache/{path...}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if a.handleUnauthorizedResponse(w, r, showUnauthorizedJSON) {
					return
				}

				cacheHandler.ServeHTTP(w, r)
			}))
		} else {
			mux.Handle("GET /.cache/{path...}", cacheHandler)
		}
	}

	assetCacheControlValue := fmt.Sprintf(
		"public, max-age=%d",
		int(STATIC_ASSETS_CACHE_DURATION.Seconds()),
	)

	mux.HandleFunc(fmt.Sprintf("GET /static/%s/css/bundle.css", getStaticFSHash()), func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Cache-Control", assetCacheControlValue)
		w.Header().Add("Content-Type", "text/css; charset=utf-8")
		w.Write(bundledCSSContents)
	})

	mux.HandleFunc("GET /manifest.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Cache-Control", assetCacheControlValue)
		w.Header().Add("Content-Type", "application/json")
		w.Write(a.parsedManifest)
	})

	assetsPath := a.Config.Server.AssetsPath
	if assetsPath == "" {
		assetsPath = "/app/assets"
	}

	absAssetsPath, _ := filepath.Abs(assetsPath)
	assetsFS := fileServerWithCache(http.Dir(assetsPath), 2*time.Hour)
	assetsHandler := http.StripPrefix("/assets/", assetsFS)
	if a.RequiresAuth {
		mux.Handle("/assets/{path...}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if a.handleUnauthorizedResponse(w, r, showUnauthorizedJSON) {
				return
			}

			assetsHandler.ServeHTTP(w, r)
		}))
	} else {
		mux.Handle("/assets/{path...}", assetsHandler)
	}

	server := http.Server{
		Addr:              fmt.Sprintf("%s:%d", a.Config.Server.Host, a.Config.Server.Port),
		Handler:           a.requestGuards(mux),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	var ingressServer *http.Server
	if a.ingress.port > 0 {
		ingressServer = a.ingressServer(mux)
	}

	start := func() error {
		if ingressServer != nil {
			slog.Info("Starting Ingress server", "port", a.ingress.port, "settings_editors", len(a.ingress.editors))
			go func() {
				if err := ingressServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
					slog.Error("Ingress server stopped", "port", a.ingress.port, "error", err)
				}
			}()
		}

		slog.Info("Starting server", "host", a.Config.Server.Host, "port", a.Config.Server.Port, "base_url", a.Config.Server.BaseURL, "assets_path", absAssetsPath)

		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			return err
		}

		return nil
	}

	ctx, cancelCtx := context.WithCancel(context.Background())
	go a.sseUpdateLoop(ctx)
	go a.prewarmWidgets()
	if a.oidcSessions != nil {
		go a.oidcSessions.runSweeper(ctx, 15*time.Minute, OIDC_SESSION_VALID_PERIOD)
	}

	stop := func() error {
		cancelCtx()
		if ingressServer != nil {
			if err := ingressServer.Close(); err != nil {
				slog.Error("Error while stopping the Ingress server", "error", err)
			}
		}
		return server.Close()
	}

	return start, stop
}

func (a *application) prewarmWidgets() {
	var wg sync.WaitGroup
	for p := range a.Config.Pages {
		page := &a.Config.Pages[p]
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, loads := a.pageWidgets(page)
			loads.Wait()
		}()
	}
	wg.Wait()
}

// defaultTodoDBPath keeps using a to-do database from before the rename to NuGlance.
func defaultTodoDBPath(dir string) string {
	path := filepath.Join(dir, "nuglance.db")
	if _, err := os.Stat(path); err != nil { // #nosec G703 -- dir is /app/assets or NUGLANCE_DATA_DIR, set by the app's run.sh
		if _, err := os.Stat(filepath.Join(dir, "dynglance.db")); err == nil { // #nosec G703 -- as above
			return filepath.Join(dir, "dynglance.db")
		}
	}
	return path
}

// prepareCacheDir makes config.Server.CacheDir absolute and creates it. The config upload check
// calls it too, so an upload is refused when the reload would fail here.
func prepareCacheDir(config *config) error {
	if config.Server.CacheDir == "" {
		config.Server.CacheDir = ".cache"
		if dataDir := os.Getenv("NUGLANCE_DATA_DIR"); dataDir != "" {
			config.Server.CacheDir = filepath.Join(dataDir, "cache")
		}
	}
	cacheDir := config.Server.CacheDir
	if !filepath.IsAbs(cacheDir) {
		absCacheDir, err := filepath.Abs(cacheDir)
		if err != nil {
			return fmt.Errorf("resolving cache-dir: %v", err)
		}
		cacheDir = absCacheDir
	}
	if err := os.MkdirAll(cacheDir, 0o750); err != nil {
		return fmt.Errorf("creating cache-dir: %v", err)
	}
	config.Server.CacheDir = cacheDir
	return nil
}
