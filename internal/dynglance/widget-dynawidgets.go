package dynglance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

// Panonim/dynawidgets has no license, so its templates are fetched rather than
// embedded. Fetching from a commit keeps them fixed; this commit's templates were
// reviewed for script on 2026-12-13. A branch is fetched only when repo names one.
const dynawidgetsPinnedRef = "4970a4d4dd5602bf275cba37de1ece4322f71e0f"
const dynawidgetsBaseURL = "https://raw.githubusercontent.com/Panonim/dynawidgets/"

var dynawidgetsSlugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
var dynawidgetsRepoPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
var dynawidgetsCommitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Widgets initialize while the config is parsed, before the application exists,
// so newConfigFromYAML passes server.cache-dir to them through here. It holds the
// lock while its widgets initialize because a config upload and a reload can parse
// at the same time.
var dynawidgetsCacheDirMu sync.Mutex
var dynawidgetsCacheDir string

// Used when server.cache-dir is unset: Docker installs mount /app/assets, so the
// cache stays where earlier releases kept it and persists.
var dynawidgetsAssetsDir = "/app/assets/dynawidgets"

type dynawidgetsWidget struct {
	widgetBase        `yaml:",inline"`
	Widget            string `yaml:"widget"`
	Repo              string `yaml:"repo"`
	*CustomAPIRequest `yaml:",inline"`
	Subrequests       map[string]*CustomAPIRequest `yaml:"subrequests"`
	Options           customAPIOptions             `yaml:"options"`
	Frameless         bool                         `yaml:"frameless"`
	templateContent   string                       `yaml:"-"`
	compiledTemplate  *template.Template           `yaml:"-"`
	CompiledHTML      template.HTML                `yaml:"-"`
}

type dynawidgetsListEntry struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Author      string `json:"author"`
	Slug        string `json:"slug"`
	Template    string `json:"template"`
}

type dynawidgetsRequired struct {
	URL         string                       `yaml:"url"`
	Subrequests map[string]*CustomAPIRequest `yaml:"subrequests"`
}

func (widget *dynawidgetsWidget) initialize() error {
	widget.withTitle("Dynawidgets").withCacheDuration(1 * time.Minute)
	widget.widgetBase.WIP = true

	if widget.Widget == "" {
		return errors.New("widget (slug) is required")
	}

	slug := strings.ToLower(widget.Widget)
	if !dynawidgetsSlugPattern.MatchString(slug) {
		return fmt.Errorf("widget slug %q is invalid; must match %s", slug, dynawidgetsSlugPattern)
	}
	repo := widget.Repo
	if repo == "" {
		repo = dynawidgetsPinnedRef
	}
	if !dynawidgetsRepoPattern.MatchString(repo) {
		return fmt.Errorf("repo %q is invalid", repo)
	}
	if !dynawidgetsCommitPattern.MatchString(repo) {
		slog.Warn("Dynawidget template comes from a branch, not a pinned commit; it was not reviewed and runs on the dashboard", "widget", slug, "repo", repo)
	}
	cacheDir := dynawidgetsAssetsDir
	if dynawidgetsCacheDir != "" {
		cacheDir = filepath.Join(dynawidgetsCacheDir, "dynawidgets")
	}
	templateContent, title, required, err := dynawidgetsResolveTemplate(cacheDir, slug, repo)
	if err != nil {
		return fmt.Errorf("resolving dynawidget template: %w", err)
	}
	widget.templateContent = templateContent

	if widget.Title == "" && title != "" {
		widget.Title = title
	}

	// Apply required defaults if user hasn't specified them
	if required != nil {
		if required.URL != "" {
			if widget.CustomAPIRequest == nil {
				widget.CustomAPIRequest = &CustomAPIRequest{}
			}
			if widget.CustomAPIRequest.URL == "" {
				widget.CustomAPIRequest.URL = required.URL
			}
		}

		// A template's default subrequest only fills in one the user hasn't
		// defined, or an empty URL on one they have; user config always wins.
		for key, req := range required.Subrequests {
			if req == nil {
				continue
			}
			if widget.Subrequests == nil {
				widget.Subrequests = make(map[string]*CustomAPIRequest)
			}
			existing, ok := widget.Subrequests[key]
			if !ok || existing == nil {
				widget.Subrequests[key] = req
			} else if existing.URL == "" {
				existing.URL = req.URL
			}
		}
	}

	compiledTemplate, err := template.New("").Funcs(customAPITemplateFuncs(nil)).Parse(templateContent)
	if err != nil {
		return fmt.Errorf("parsing template: %w", err)
	}
	widget.compiledTemplate = compiledTemplate

	if widget.CustomAPIRequest != nil {
		if err := widget.CustomAPIRequest.initialize(); err != nil {
			return fmt.Errorf("initializing primary request: %v", err)
		}
	}

	for key := range widget.Subrequests {
		if err := widget.Subrequests[key].initialize(); err != nil {
			return fmt.Errorf("initializing subrequest %q: %v", key, err)
		}
	}

	if widget.UpdateInterval == nil {
		interval := updateIntervalField(10 * time.Second)
		widget.UpdateInterval = &interval
	}

	if *widget.UpdateInterval <= 0 {
		return errors.New("update-interval must be greater than 0")
	}

	return nil
}

func (widget *dynawidgetsWidget) update(ctx context.Context) {
	widget.Hidden = false
	compiledHTML, hidden, err := fetchAndRenderCustomAPIRequest(
		widget.CustomAPIRequest, widget.Subrequests, widget.Options, widget.compiledTemplate,
	)
	if !widget.canContinueUpdateAfterHandlingErr(err) {
		return
	}

	widget.Hidden = hidden
	widget.CompiledHTML = rewriteImgSrcs(ctx, compiledHTML, widget.Providers, customAPIRequestURLs(widget.CustomAPIRequest, widget.Subrequests)...)
}

func (widget *dynawidgetsWidget) setProviders(providers *widgetProviders) {
	widget.widgetBase.setProviders(providers)
	if widget.templateContent == "" {
		return
	}

	compiledTemplate, err := template.New("").Funcs(customAPITemplateFuncs(providers, customAPIRequestURLs(widget.CustomAPIRequest, widget.Subrequests)...)).Parse(widget.templateContent)
	if err != nil {
		slog.Error("Failed to recompile dynawidget template", "error", err)
		return
	}

	widget.compiledTemplate = compiledTemplate
}

func (widget *dynawidgetsWidget) Render() template.HTML {
	return widget.renderTemplate(widget, customAPIWidgetTemplate)
}

// dynawidgetsParseTemplate splits a template file into the template content
// and the required section. The required section starts with "required: |"
// on its own line at the bottom of the file.
func dynawidgetsParseTemplate(raw string) (templateContent string, required *dynawidgetsRequired) {
	const separator = "required: |"

	idx := strings.LastIndex(raw, separator)
	if idx == -1 {
		return raw, nil
	}

	templateContent = strings.TrimRight(raw[:idx], "\n\r ")
	requiredRaw := dedentYAMLBlock(raw[idx+len(separator):])

	if requiredRaw == "" {
		return templateContent, nil
	}

	// Deliberately not run through parseConfigVariables: this block comes from a remote
	// template, and expanding ${...} there would hand it the host's env vars and secret files.
	required = &dynawidgetsRequired{}
	if err := yaml.Unmarshal([]byte(requiredRaw), required); err != nil {
		slog.Error("Failed to parse dynawidget required section", "error", err)
		return templateContent, nil
	}

	return templateContent, required
}

// dedentYAMLBlock strips the common leading indentation from the "required: |"
// block, keeping nested keys aligned.
func dedentYAMLBlock(raw string) string {
	lines := strings.Split(raw, "\n")

	minIndent := -1
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if minIndent == -1 || indent < minIndent {
			minIndent = indent
		}
	}

	if minIndent <= 0 {
		return strings.TrimSpace(raw)
	}

	for i, line := range lines {
		if len(line) >= minIndent {
			lines[i] = line[minIndent:]
		} else {
			lines[i] = strings.TrimLeft(line, " \t")
		}
	}

	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// dynawidgetsResolveTemplate checks for a cached template on disk, or fetches
// it from the dynawidgets repository at repo (a commit SHA or a branch name).
// Returns the template content, the widget title (empty if loaded from cache),
// and parsed required config.
func dynawidgetsResolveTemplate(cacheDir string, slug string, repo string) (templateContent string, title string, required *dynawidgetsRequired, err error) {
	if !dynawidgetsSlugPattern.MatchString(slug) {
		return "", "", nil, fmt.Errorf("invalid slug %q", slug)
	}
	if !dynawidgetsRepoPattern.MatchString(repo) {
		return "", "", nil, fmt.Errorf("invalid repo %q", repo)
	}
	refDir := filepath.Join(cacheDir, repo)
	templatePath := filepath.Join(refDir, slug+".txt")
	if absDir, aerr := filepath.Abs(refDir); aerr == nil {
		if absTemplate, terr := filepath.Abs(templatePath); terr != nil || !strings.HasPrefix(absTemplate, absDir+string(filepath.Separator)) {
			return "", "", nil, fmt.Errorf("refusing to resolve template outside cache dir")
		}
	}

	// Check if template already exists on disk
	if data, readErr := os.ReadFile(templatePath); readErr == nil { // #nosec G304 -- templatePath is contained by the filepath.Abs/HasPrefix check above
		slog.Info("Using cached dynawidget template", "slug", slug, "path", templatePath)
		content, req := dynawidgetsParseTemplate(string(data))
		return content, "", req, nil
	}

	baseURL := dynawidgetsBaseURL + repo
	if !dynawidgetsCommitPattern.MatchString(repo) {
		baseURL = dynawidgetsBaseURL + "refs/heads/" + repo
	}

	// Fetch the list index for the first letter of the slug
	listURL := fmt.Sprintf("%s/database/list-%s.json", baseURL, slug[:1])
	slog.Info("Fetching dynawidgets list", "url", listURL)

	listBody, err := dynawidgetsFetch(listURL)
	if err != nil {
		return "", "", nil, fmt.Errorf("fetching widget list: %w", err)
	}

	var entries []dynawidgetsListEntry
	if err := json.Unmarshal(listBody, &entries); err != nil {
		return "", "", nil, fmt.Errorf("decoding widget list: %w", err)
	}

	// Find the matching slug
	var entry *dynawidgetsListEntry
	for i := range entries {
		if entries[i].Slug == slug {
			entry = &entries[i]
			break
		}
	}

	if entry == nil {
		return "", "", nil, fmt.Errorf("widget %q not found in dynawidgets list", slug)
	}

	// The list's template URLs always name the main branch, so the URL is built
	// from the requested ref instead of trusting the list.
	templateURL := fmt.Sprintf("%s/widgets/%s/template.txt", baseURL, slug)
	slog.Info("Fetching dynawidget template", "slug", slug, "url", templateURL)

	bodyBytes, err := dynawidgetsFetch(templateURL)
	if err != nil {
		return "", "", nil, fmt.Errorf("fetching template: %w", err)
	}

	// Save to disk for future use
	if err := os.MkdirAll(refDir, 0750); err != nil {
		slog.Error("Failed to create dynawidgets cache directory", "error", err)
	} else if err := os.WriteFile(templatePath, bodyBytes, 0600); err != nil {
		slog.Error("Failed to cache dynawidget template", "error", err, "path", templatePath)
	} else {
		slog.Info("Cached dynawidget template", "slug", slug, "path", templatePath)
	}

	templateContent, required = dynawidgetsParseTemplate(string(bodyBytes))
	return templateContent, entry.Title, required, nil
}

func dynawidgetsFetch(url string) ([]byte, error) {
	resp, err := defaultHTTPClient.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}

	return readLimited(resp.Body)
}
