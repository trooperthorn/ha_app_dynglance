package nuglance

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"html/template"
	"iter"
	"log/slog"
	"maps"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"gopkg.in/yaml.v3"
)

const CONFIG_INCLUDE_RECURSION_DEPTH_LIMIT = 20

const (
	configVarTypeEnv         = "env"
	configVarTypeSecret      = "secret"
	configVarTypeFileFromEnv = "readFileFromEnv"
)

type config struct {
	// LinkTarget is the default for pages without their own `link-target`.
	LinkTarget string `yaml:"link-target"`

	Locale localeConfig `yaml:"locale"`
	Server struct {
		Host              string       `yaml:"host"`
		Port              uint16       `yaml:"port"`
		Proxied           bool         `yaml:"proxied"`
		TrustedProxies    []string     `yaml:"trusted-proxies"`
		HTTPS             bool         `yaml:"https"`
		AssetsPath        string       `yaml:"assets-path"`
		CacheDir          string       `yaml:"cache-dir"`
		BaseURL           string       `yaml:"base-url"`
		DBPath            string       `yaml:"db-path"`
		AllowedEmbedHosts []string     `yaml:"allowed-embed-hosts"`
		AllowedHosts      []string     `yaml:"allowed-hosts"`
		trustedProxyNets  []*net.IPNet `yaml:"-"`
	} `yaml:"server"`

	Auth struct {
		SecretKey       string           `yaml:"secret-key"`
		RequireAuth     *bool            `yaml:"require-auth"`
		DisablePassword bool             `yaml:"disable-password"`
		Users           map[string]*user `yaml:"users"`
		OIDC            *oidcConfig      `yaml:"oidc"`

		dummyPasswordHash []byte
	} `yaml:"auth"`

	// ConfigUpload gates /config-upload (replace nuglance.yml or add an $include), independent of viewer auth.
	ConfigUpload struct {
		Enabled            bool   `yaml:"enabled"`
		Password           string `yaml:"password"`
		PasswordHash       []byte `yaml:"-"`
		PasswordHashString string `yaml:"password-hash"`
	} `yaml:"config-upload"`

	Document struct {
		Head template.HTML `yaml:"head"`
	} `yaml:"document"`

	Theme struct {
		themeProperties `yaml:",inline"`
		CustomCSSFile   string     `yaml:"custom-css-file"`
		Auto            *themeAuto `yaml:"auto"`

		DisablePicker bool                                     `yaml:"disable-picker"`
		Presets       orderedYAMLMap[string, *themeProperties] `yaml:"presets"`
	} `yaml:"theme"`

	Branding struct {
		HideFooter                   bool          `yaml:"hide-footer"`
		HideLogo                     bool          `yaml:"hide-logo"`
		CustomFooter                 template.HTML `yaml:"custom-footer"`
		LogoText                     string        `yaml:"logo-text"`
		LogoURL                      string        `yaml:"logo-url"`
		FaviconURL                   string        `yaml:"favicon-url"`
		FaviconType                  string        `yaml:"-"`
		AppName                      string        `yaml:"app-name"`
		AppIconURL                   string        `yaml:"app-icon-url"`
		AppBackgroundColor           string        `yaml:"app-background-color"`
		ShowDesktopNavigationOnHover bool          `yaml:"show-desktop-navigation-on-hover"`
		CenterDesktopNavigation      bool          `yaml:"center-desktop-navigation"`
	} `yaml:"branding"`

	WidgetDefaults struct {
		HideErrors bool `yaml:"hide-errors"`
	} `yaml:"widget-defaults"`

	Pages []page `yaml:"pages"`
}

type oidcConfig struct {
	IssuerURL     string   `yaml:"issuer-url"`
	ClientID      string   `yaml:"client-id"`
	ClientSecret  string   `yaml:"client-secret"`
	RedirectURL   string   `yaml:"redirect-url"`
	Scopes        []string `yaml:"scopes"`
	UsernameClaim string   `yaml:"username-claim"`
	GroupsClaim   string   `yaml:"groups-claim"`
	AllowedGroups []string `yaml:"allowed-groups"`
	AllowedUsers  []string `yaml:"allowed-users"`
}

type user struct {
	Password           string `yaml:"password"`
	PasswordHashString string `yaml:"password-hash"`
	PasswordHash       []byte `yaml:"-"`
	usernameHash       []byte `yaml:"-"`
}

type page struct {
	Title                  string          `yaml:"name"`
	NameIcon               customIconField `yaml:"name-icon"`
	Slug                   string          `yaml:"slug"`
	DynamicUpdates         *bool           `yaml:"dynamic-updates"`
	Width                  string          `yaml:"width"`
	DesktopNavigationWidth string          `yaml:"desktop-navigation-width"`
	ShowMobileHeader       bool            `yaml:"show-mobile-header"`
	HideDesktopNavigation  bool            `yaml:"hide-desktop-navigation"`
	CenterVertically       bool            `yaml:"center-vertically"`
	HideFromNavigation     bool            `yaml:"hide-from-navigation"`
	KeyBind                string          `yaml:"key-bind"`
	PageBackground         string          `yaml:"page-background"`
	GlobalBackground       *bool           `yaml:"global-background"`
	PageBackgroundBlur     int             `yaml:"page-background-blur"`
	PageBackgroundOpacity  *int            `yaml:"page-background-opacity"`
	HeadWidgets            widgets         `yaml:"head-widgets"`
	Columns                []struct {
		Size    string  `yaml:"size"`
		Widgets widgets `yaml:"widgets"`
	} `yaml:"columns"`
	AllowedUsers      []string `yaml:"allowed-users"`
	AllowedGroups     []string `yaml:"allowed-groups"`
	MobileStartColumn *int     `yaml:"mobile-start-column"`
	// LinkTarget is where bookmarks, monitor and docker-containers links open when they don't set
	// same-tab or target themselves.
	LinkTarget         string `yaml:"link-target"`
	PrimaryColumnIndex int8   `yaml:"-"`

	// ManagedBySettings marks pages that came from ui/pages.yml.
	ManagedBySettings bool `yaml:"-"`
}

// MobileLayoutMaxWidth is the widest viewport, in CSS pixels, that shows the page one column at a
// time: narrower than this, a full column would get less than 400px. It stays within 768px (tablet
// portrait) and 1190px (the breakpoint every page used before); see docs/design.md.
func (p *page) MobileLayoutMaxWidth() int {
	const padding, gap, small, minFull = 15, 23, 300, 400
	width := 2*padding + gap*(len(p.Columns)-1)
	for _, column := range p.Columns {
		if column.Size == "small" {
			width += small
		} else {
			width += minFull
		}
	}
	return min(max(width, 768), 1190)
}

func (p *page) GlobalBackgroundEnabled() bool {
	return p.GlobalBackground == nil || *p.GlobalBackground
}

// BackgroundOpacity is the page-background-opacity in percent, 100 when it isn't set.
func (p *page) BackgroundOpacity() int {
	if p.PageBackgroundOpacity == nil {
		return 100
	}
	return *p.PageBackgroundOpacity
}

// BackgroundInset pulls a blurred background past the window's edges, so they don't fade in.
func (p *page) BackgroundInset() int {
	return -2 * p.PageBackgroundBlur
}

func (p *page) DynamicUpdatesEnabled() bool {
	return p.DynamicUpdates == nil || *p.DynamicUpdates
}

func (p *page) normalizeKeyBind() {
	if p.KeyBind == "" {
		return
	}
	if !strings.Contains(p.KeyBind, " ") {
		p.KeyBind = "d " + p.KeyBind
	}
}

func newConfigFromYAML(contents []byte) (*config, error) {
	config := &config{}
	config.Server.Port = 8080

	uiPages, err := decodeConfigText(contents, config)
	if err != nil {
		return nil, mapConfigErrorLines(err, lookupConfigSourceLines(contents))
	}
	for i := len(config.Pages) - uiPages; i >= 0 && i < len(config.Pages); i++ {
		config.Pages[i].ManagedBySettings = true
	}

	// The Home Assistant app's Config Upload options, exported by run.sh. A config-upload:
	// section in the file that sets anything takes precedence; see docs/docs/authentication.md.
	if upload := &config.ConfigUpload; !upload.Enabled && upload.Password == "" && upload.PasswordHashString == "" {
		upload.Enabled = os.Getenv("CONFIG_UPLOAD_ENABLED") == "true"
		if upload.Enabled {
			upload.Password = os.Getenv("CONFIG_UPLOAD_PASSWORD")
		}
	}

	if err := isConfigStateValid(config); err != nil {
		return nil, err
	}

	dynawidgetsCacheDirMu.Lock()
	defer dynawidgetsCacheDirMu.Unlock()
	dynawidgetsCacheDir = config.Server.CacheDir

	for p := range config.Pages {
		linkTarget := cmp.Or(config.Pages[p].LinkTarget, config.LinkTarget)
		for _, w := range config.Pages[p].HeadWidgets {
			applyDefaultLinkTarget(w, linkTarget)
		}
		for _, column := range config.Pages[p].Columns {
			for _, w := range column.Widgets {
				applyDefaultLinkTarget(w, linkTarget)
			}
		}

		for w := range config.Pages[p].HeadWidgets {
			applyLocaleDefaults(config.Pages[p].HeadWidgets[w], config.Locale)
			if err := config.Pages[p].HeadWidgets[w].initialize(); err != nil {
				return nil, fmt.Errorf("page %q, head-widgets: %w", config.Pages[p].Title, formatWidgetInitError(err, config.Pages[p].HeadWidgets[w]))
			}
		}

		for c := range config.Pages[p].Columns {
			for w := range config.Pages[p].Columns[c].Widgets {
				applyLocaleDefaults(config.Pages[p].Columns[c].Widgets[w], config.Locale)
				if err := config.Pages[p].Columns[c].Widgets[w].initialize(); err != nil {
					return nil, fmt.Errorf("page %q, column %d: %w", config.Pages[p].Title, c+1, formatWidgetInitError(err, config.Pages[p].Columns[c].Widgets[w]))
				}
			}
		}

		config.Pages[p].normalizeKeyBind()
	}

	return config, nil
}

var envVariableNamePattern = regexp.MustCompile(`^[A-Z0-9_]+$`)
var configVariablePattern = regexp.MustCompile(`(\\?)\$\{(?:([a-zA-Z]+):)?([a-zA-Z0-9_-]+)\}`)

// U+FDD0 is a Unicode noncharacter, so it does not occur in real config text.
const configVariableMark = '\uFDD0'

var configVariablePlaceholderPattern = regexp.MustCompile(`\x{FDD0}([0-9]+)\x{FDD0}`)

// Environment variables that config text may not read. The app's own run.sh block
// still passes CONFIG_UPLOAD_PASSWORD to config-upload.password, see resolveConfigVariables.
var deniedConfigEnvVariables = map[string]bool{
	"SUPERVISOR_TOKEN":       true,
	"HASSIO_TOKEN":           true,
	"CONFIG_UPLOAD_PASSWORD": true,
}

// parseConfigVariables decodes contents into out, supporting ${API_KEY}, \${escaped},
// ${secret:name} and ${readFileFromEnv:VAR}; see docs/design.md ("Config variable substitution").
// Each variable is swapped for a placeholder before the YAML is parsed and resolved inside
// the parsed scalar, so ${...} in a comment is never read and a value cannot change the
// structure of the YAML around it.
func parseConfigVariables(contents []byte, out any) error {
	_, err := decodeConfigText(contents, out)
	return err
}

// decodeConfigText is parseConfigVariables plus the ui/pages.yml part that
// parseYAMLIncludes appends after uiPagesSeparator. It returns how many pages
// came from that part; they are appended after the hand-written ones.
func decodeConfigText(contents []byte, out any) (int, error) {
	if bytes.ContainsRune(contents, configVariableMark) {
		return 0, errors.New("config contains the reserved character U+FDD0")
	}

	var variables [][]byte
	contents = configVariablePattern.ReplaceAllFunc(contents, func(match []byte) []byte {
		variables = append(variables, match)
		return fmt.Appendf(nil, "%c%d%c", configVariableMark, len(variables)-1, configVariableMark)
	})

	mainText, uiText, hasUI := bytes.Cut(contents, []byte("\n"+uiPagesSeparator+"\n"))

	var root yaml.Node
	if err := yaml.Unmarshal(mainText, &root); err != nil {
		return 0, err
	}
	if root.Kind != 0 {
		if err := resolveConfigVariables(&root, variables); err != nil {
			return 0, fmt.Errorf("parsing variable: %w", err)
		}
	}

	uiPages := 0
	if hasUI {
		// Blank lines in front keep the ui file's line numbers counted from the start of
		// the merged text, which is what mapConfigErrorLines expects.
		padding := bytes.Repeat([]byte("\n"), bytes.Count(mainText, []byte("\n"))+2) // main lines, then the separator
		var uiRoot yaml.Node
		if err := yaml.Unmarshal(append(padding, uiText...), &uiRoot); err != nil {
			return 0, err
		}
		pages, sections, err := uiFileNodes(&uiRoot)
		if err != nil {
			return 0, err
		}
		for _, key := range uiSettingsSections {
			section := sections[key]
			if section == nil {
				continue
			}
			if err := resolveConfigVariables(section, variables); err != nil {
				return 0, fmt.Errorf("parsing variable: %w", err)
			}
			mergeUISection(&root, key, section)
		}
		if pages != nil {
			if err := resolveConfigVariables(pages, variables); err != nil {
				return 0, fmt.Errorf("parsing variable: %w", err)
			}
			if err := appendUIPages(&root, pages); err != nil {
				return 0, err
			}
			uiPages = len(pages.Content)
		}
	}

	if root.Kind == 0 {
		return 0, nil
	}
	return uiPages, root.Decode(out)
}

// uiSettingsSections are the parts of the config ui/pages.yml may hold besides pages:. A key
// the hand-written config sets wins over the same key here; see mergeUISection.
var uiSettingsSections = []string{"theme", "branding", "locale"}

func isYAMLNull(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && n.Tag == "!!null"
}

// uiFileNodes returns the pages sequence and the other sections of ui/pages.yml, each nil
// when it isn't there.
func uiFileNodes(uiRoot *yaml.Node) (*yaml.Node, map[string]*yaml.Node, error) {
	sections := map[string]*yaml.Node{}
	if uiRoot.Kind == 0 || len(uiRoot.Content) == 0 {
		return nil, sections, nil
	}
	doc := uiRoot.Content[0]
	if isYAMLNull(doc) {
		return nil, sections, nil
	}
	if doc.Kind != yaml.MappingNode {
		return nil, nil, fmt.Errorf("line %d: ui/pages.yml must be a mapping with a pages: list", doc.Line)
	}
	var pages *yaml.Node
	for i := 0; i+1 < len(doc.Content); i += 2 {
		key, value := doc.Content[i], doc.Content[i+1]
		switch {
		case key.Value == "pages":
			pages = value
		case slices.Contains(uiSettingsSections, key.Value):
			if isYAMLNull(value) {
				continue
			}
			if value.Kind != yaml.MappingNode {
				return nil, nil, fmt.Errorf("line %d: %s: in ui/pages.yml must be a mapping", value.Line, key.Value)
			}
			sections[key.Value] = value
		default:
			return nil, nil, fmt.Errorf("line %d: ui/pages.yml may only contain pages:, theme:, branding: and locale:, found %q", key.Line, key.Value)
		}
	}
	if pages == nil || isYAMLNull(pages) {
		return nil, sections, nil
	}
	if pages.Kind != yaml.SequenceNode {
		return nil, nil, fmt.Errorf("line %d: pages: in ui/pages.yml must be a list", pages.Line)
	}
	return pages, sections, nil
}

// mergeUISection adds the options of a ui/pages.yml section that the hand-written config
// doesn't set itself.
func mergeUISection(root *yaml.Node, key string, section *yaml.Node) {
	if root.Kind == 0 {
		root.Kind = yaml.DocumentNode
		root.Content = []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}
	}
	doc := root.Content[0]
	if doc.Kind != yaml.MappingNode {
		return // root.Decode reports the type error
	}
	for i := 0; i+1 < len(doc.Content); i += 2 {
		if doc.Content[i].Value != key {
			continue
		}
		existing := doc.Content[i+1]
		if isYAMLNull(existing) {
			doc.Content[i+1] = section
			return
		}
		if existing.Kind != yaml.MappingNode {
			return // root.Decode reports the type error
		}
		for j := 0; j+1 < len(section.Content); j += 2 {
			if yamlMappingValue(existing, section.Content[j].Value) == nil {
				existing.Content = append(existing.Content, section.Content[j], section.Content[j+1])
			}
		}
		return
	}
	doc.Content = append(doc.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, section)
}

func appendUIPages(root *yaml.Node, uiPages *yaml.Node) error {
	if root.Kind == 0 {
		root.Kind = yaml.DocumentNode
		root.Content = []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}
	}
	doc := root.Content[0]
	if doc.Kind != yaml.MappingNode {
		return nil // root.Decode reports the type error
	}
	pages := yamlMappingValue(doc, "pages")
	if pages == nil {
		pages = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		doc.Content = append(doc.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "pages"}, pages)
	} else if pages.Kind == yaml.ScalarNode && pages.Tag == "!!null" {
		// An empty pages: becomes the list, rather than a second pages key.
		*pages = yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	}
	if pages.Kind != yaml.SequenceNode {
		return nil // root.Decode reports the type error
	}
	pages.Content = append(pages.Content, uiPages.Content...)
	return nil
}

func resolveConfigVariables(root *yaml.Node, variables [][]byte) error {
	// An anchor would let the password be aliased into a field that gets rendered.
	var uploadPassword *yaml.Node
	if len(root.Content) == 1 && root.Content[0].Anchor == "" {
		if upload := yamlMappingValue(root.Content[0], "config-upload"); upload != nil && upload.Anchor == "" {
			if password := yamlMappingValue(upload, "password"); password != nil && password.Anchor == "" {
				uploadPassword = password
			}
		}
	}

	var walk func(n *yaml.Node) error
	walk = func(n *yaml.Node) error {
		if n.Kind == yaml.ScalarNode {
			return resolveConfigVariablesInScalar(n, variables, n == uploadPassword)
		}
		for _, child := range n.Content {
			if err := walk(child); err != nil {
				return err
			}
		}
		return nil
	}

	return walk(root)
}

func yamlMappingValue(n *yaml.Node, key string) *yaml.Node {
	if n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Kind == yaml.ScalarNode && n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

func resolveConfigVariablesInScalar(n *yaml.Node, variables [][]byte, isUploadPassword bool) error {
	if !strings.ContainsRune(n.Value, configVariableMark) {
		return nil
	}

	var err error
	value := configVariablePlaceholderPattern.ReplaceAllStringFunc(n.Value, func(placeholder string) string {
		if err != nil {
			return ""
		}

		i, convErr := strconv.Atoi(strings.Trim(placeholder, string(configVariableMark)))
		if convErr != nil || i >= len(variables) {
			err = fmt.Errorf("line %d: invalid variable placeholder", n.Line)
			return ""
		}

		parsed, localErr := resolveConfigVariable(variables[i], isUploadPassword)
		if localErr != nil {
			err = fmt.Errorf("line %d: %w", n.Line, localErr)
			return ""
		}
		return parsed
	})
	if err != nil {
		return err
	}

	// A plain scalar is typed from its text (port: ${PORT} is an int) and cannot start or
	// end with whitespace, as when the value was pasted into the text before parsing.
	if n.Style == 0 {
		value = strings.Trim(value, " \t\r\n")
		n.Tag = ""
	}
	n.Value = value

	return nil
}

func resolveConfigVariable(match []byte, isUploadPassword bool) (string, error) {
	groups := configVariablePattern.FindSubmatch(match)
	if len(groups) != 4 {
		// we can't handle this match, this shouldn't happen unless the number of groups
		// in the regex has been changed without updating the below code
		return string(match), nil
	}

	if len(groups[1]) > 0 {
		return string(match[1:]), nil
	}

	typeAsString, variableName := string(groups[2]), string(groups[3])
	variableType := ternary(typeAsString == "", configVarTypeEnv, typeAsString)

	if (variableType == configVarTypeEnv || variableType == configVarTypeFileFromEnv) && deniedConfigEnvVariables[variableName] &&
		!(isUploadPassword && variableType == configVarTypeEnv && variableName == "CONFIG_UPLOAD_PASSWORD") {
		return "", fmt.Errorf("environment variable %s cannot be used in the config", variableName)
	}

	parsedValue, returnOriginal, err := parseConfigVariableOfType(variableType, variableName)
	if err != nil {
		return "", err
	}

	if returnOriginal {
		return string(match), nil
	}

	return parsedValue, nil
}

// When the bool return value is true, it indicates that the caller should use the original value
func parseConfigVariableOfType(variableType, variableName string) (string, bool, error) {
	switch variableType {
	case configVarTypeEnv:
		if !envVariableNamePattern.MatchString(variableName) {
			return "", true, nil
		}

		v, found := os.LookupEnv(variableName)
		if !found {
			return "", false, fmt.Errorf("environment variable %s not found", variableName)
		}

		return v, false, nil
	case configVarTypeSecret:
		secretPath := filepath.Join(settingsSecretsDir, variableName)
		secret, err := os.ReadFile(secretPath) // #nosec G304 -- variableName is constrained to [a-zA-Z0-9_-] by configVariablePattern, cannot traverse
		if err != nil {
			return "", false, fmt.Errorf("reading secret file: %v", err)
		}

		return strings.TrimSpace(string(secret)), false, nil
	case configVarTypeFileFromEnv:
		if !envVariableNamePattern.MatchString(variableName) {
			return "", true, nil
		}

		filePath, found := os.LookupEnv(variableName)
		if !found {
			return "", false, fmt.Errorf("readFileFromEnv: environment variable %s not found", variableName)
		}

		if !filepath.IsAbs(filePath) {
			return "", false, fmt.Errorf("readFileFromEnv: file path %s is not absolute", filePath)
		}

		cleaned := filepath.Clean(filePath)
		if !isReadFileFromEnvPathAllowed(cleaned) {
			return "", false, fmt.Errorf("readFileFromEnv: file path %s is not within an allowed prefix", filePath)
		}

		fileContents, err := os.ReadFile(cleaned)
		if err != nil {
			return "", false, fmt.Errorf("readFileFromEnv: reading file from %s: %v", variableName, err)
		}

		return strings.TrimSpace(string(fileContents)), false, nil
	default:
		return "", true, nil
	}
}

var defaultReadFileFromEnvPrefixes = []string{
	"/run/secrets/",
	"/etc/nuglance/secrets/",
	"/var/run/secrets/",
}

func isReadFileFromEnvPathAllowed(cleaned string) bool {
	prefixes := defaultReadFileFromEnvPrefixes
	if extra := os.Getenv("NUGLANCE_READ_FILE_FROM_ENV_ROOTS"); extra != "" {
		for _, p := range strings.Split(extra, ":") {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if !strings.HasSuffix(p, "/") {
				p += "/"
			}
			prefixes = append(prefixes, p)
		}
	}

	for _, p := range prefixes {
		if strings.HasPrefix(cleaned, p) {
			return true
		}
	}
	return false
}

func formatWidgetInitError(err error, w widget) error {
	if titled, ok := w.(interface{ getTitle() string }); ok && titled.getTitle() != "" {
		return fmt.Errorf("%s widget %q: %w", w.GetType(), titled.getTitle(), err)
	}
	return fmt.Errorf("%s widget: %w", w.GetType(), err)
}

func (w *widgetBase) getTitle() string {
	return w.Title
}

var configErrorLinePattern = regexp.MustCompile(`\bline ([0-9]+):`)

// mapConfigErrorLines rewrites the "line N:" of YAML and variable errors, which count lines
// of the text after $include splicing, to the file and line they came from.
func mapConfigErrorLines(err error, sources []configSourceLine) error {
	if len(sources) == 0 {
		return err
	}

	message := err.Error()
	mapped := configErrorLinePattern.ReplaceAllStringFunc(message, func(match string) string {
		n, convErr := strconv.Atoi(configErrorLinePattern.FindStringSubmatch(match)[1])
		if convErr != nil || n < 1 || n > len(sources) {
			return match
		}
		return fmt.Sprintf("%s line %d:", sources[n-1].file, sources[n-1].line)
	})
	if mapped == message {
		return err
	}

	return errors.New(mapped)
}

var configIncludePattern = regexp.MustCompile(`(?m)^([ \t]*)(?:-[ \t]*)?(?:!|\$)include:[ \t]*(.+)$`)

type configSourceLine struct {
	file string
	line int
}

// The merged text is passed around on its own (file watcher, Config Upload), so its line map
// is kept here, keyed by a hash of the text, instead of being threaded through every caller.
var configSourceMaps = struct {
	sync.Mutex
	byHash map[[sha256.Size]byte][]configSourceLine
}{byHash: make(map[[sha256.Size]byte][]configSourceLine)}

func rememberConfigSourceLines(contents []byte, sources []configSourceLine) {
	configSourceMaps.Lock()
	defer configSourceMaps.Unlock()
	if len(configSourceMaps.byHash) >= 16 {
		clear(configSourceMaps.byHash)
	}
	configSourceMaps.byHash[sha256.Sum256(contents)] = sources
}

func parseYAMLIncludes(mainFilePath string) ([]byte, map[string]struct{}, error) {
	contents, sources, includes, err := expandConfigFiles(mainFilePath, os.ReadFile)
	if err != nil {
		return nil, nil, err
	}

	rememberConfigSourceLines(contents, sources)
	return contents, includes, nil
}

// uiPagesSeparator divides the hand-written config from ui/pages.yml in the merged text.
const uiPagesSeparator = "# ---- nuglance: pages from ui/pages.yml below ----"

// uiPagesPath is the file Settings writes, next to the main config. It is merged without
// an $include line; see "Settings" in docs/docs/home-assistant.md.
func uiPagesPath(mainFilePath string) (string, error) {
	abs, err := filepath.Abs(mainFilePath)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(abs), "ui", "pages.yml"), nil
}

func expandConfigFiles(mainFilePath string, readFile func(string) ([]byte, error)) ([]byte, []configSourceLine, map[string]struct{}, error) {
	contents, sources, includes, err := recursiveParseYAMLIncludes(mainFilePath, nil, 0, readFile)
	if err != nil {
		return nil, nil, nil, err
	}

	uiPath, err := uiPagesPath(mainFilePath)
	if err != nil {
		return nil, nil, nil, err
	}
	uiContents, err := readFile(uiPath)
	if errors.Is(err, os.ErrNotExist) {
		return contents, sources, includes, nil
	}
	if err != nil {
		return nil, nil, nil, fmt.Errorf("reading %s: %w", uiPath, err)
	}
	includes[uiPath] = struct{}{}

	uiLines := strings.Split(string(uiContents), "\n")
	merged := string(contents) + "\n" + uiPagesSeparator + "\n" + strings.Join(uiLines, "\n")
	sources = append(sources, configSourceLine{uiPath, 0})
	for i := range uiLines {
		sources = append(sources, configSourceLine{uiPath, i + 1})
	}
	return []byte(merged), sources, includes, nil
}

// parseYAMLIncludesWithOverride resolves the config as if overridePath held contents, so an upload can be
// checked as part of the whole config before anything is written.
func parseYAMLIncludesWithOverride(mainFilePath, overridePath string, contents []byte) ([]byte, error) {
	return parseYAMLIncludesWithOverrides(mainFilePath, map[string][]byte{overridePath: contents})
}

// parseYAMLIncludesWithOverrides is parseYAMLIncludesWithOverride for several files at once.
func parseYAMLIncludesWithOverrides(mainFilePath string, overrides map[string][]byte) ([]byte, error) {
	byAbs := make(map[string][]byte, len(overrides))
	for path, contents := range overrides {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		byAbs[abs] = contents
	}

	expanded, sources, _, err := expandConfigFiles(mainFilePath, func(path string) ([]byte, error) {
		if abs, err := filepath.Abs(path); err == nil {
			if contents, ok := byAbs[abs]; ok {
				return contents, nil
			}
		}
		return os.ReadFile(path) // #nosec G304 -- same trust level as parseYAMLIncludes
	})
	if err != nil {
		return nil, err
	}

	rememberConfigSourceLines(expanded, sources)
	return expanded, nil
}

func lookupConfigSourceLines(contents []byte) []configSourceLine {
	configSourceMaps.Lock()
	defer configSourceMaps.Unlock()
	return configSourceMaps.byHash[sha256.Sum256(contents)]
}

func recursiveParseYAMLIncludes(mainFilePath string, includes map[string]struct{}, depth int, readFile func(string) ([]byte, error)) ([]byte, []configSourceLine, map[string]struct{}, error) {
	if depth > CONFIG_INCLUDE_RECURSION_DEPTH_LIMIT {
		return nil, nil, nil, fmt.Errorf("recursion depth limit of %d reached", CONFIG_INCLUDE_RECURSION_DEPTH_LIMIT)
	}

	mainFileContents, err := readFile(mainFilePath) // #nosec G304 G703 -- mainFilePath is the CLI-provided config path or a $include from it; whoever can write nuglance.yml already has full app control, same trust level as Config Upload
	if err != nil {
		return nil, nil, nil, fmt.Errorf("reading %s: %w", mainFilePath, err)
	}

	mainFileAbsPath, err := filepath.Abs(mainFilePath)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("getting absolute path of %s: %w", mainFilePath, err)
	}
	mainFileDir := filepath.Dir(mainFileAbsPath)

	if includes == nil {
		includes = make(map[string]struct{})
	}

	var lines []string
	var sources []configSourceLine

	for i, line := range strings.Split(string(mainFileContents), "\n") {
		matches := configIncludePattern.FindStringSubmatch(line)
		if matches == nil {
			lines = append(lines, line)
			sources = append(sources, configSourceLine{mainFilePath, i + 1})
			continue
		}

		indent := matches[1]
		includeFilePath := strings.TrimSpace(matches[2])
		if !filepath.IsAbs(includeFilePath) {
			includeFilePath = filepath.Join(mainFileDir, includeFilePath)
		}

		includes[includeFilePath] = struct{}{}

		var fileContents []byte
		var fileSources []configSourceLine
		fileContents, fileSources, includes, err = recursiveParseYAMLIncludes(includeFilePath, includes, depth+1, readFile)
		if err != nil {
			return nil, nil, nil, err
		}

		lines = append(lines, strings.Split(prefixStringLines(indent, string(fileContents)), "\n")...)
		sources = append(sources, fileSources...)
	}

	return []byte(strings.Join(lines, "\n")), sources, includes, nil
}

func configFilesWatcher(
	mainFilePath string,
	lastContents []byte,
	lastIncludes map[string]struct{},
	onChange func(newContents []byte),
	onErr func(error),
) (func() error, func(), error) {
	mainFileAbsPath, err := filepath.Abs(mainFilePath)
	if err != nil {
		return nil, nil, fmt.Errorf("getting absolute path of main file: %w", err)
	}

	lastIncludes[mainFileAbsPath] = struct{}{}

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, nil, fmt.Errorf("creating watcher: %w", err)
	}

	updateWatchedFiles := func(previousWatched map[string]struct{}, newWatched map[string]struct{}) {
		for filePath := range previousWatched {
			if _, ok := newWatched[filePath]; !ok {
				watcher.Remove(filePath)
			}
		}

		for filePath := range newWatched {
			if _, ok := previousWatched[filePath]; !ok {
				if err := watcher.Add(filePath); err != nil {
					slog.Warn("Could not add file to watcher, changes to this file will not trigger a reload", "path", filePath, "error", err)
				}
			}
		}
	}

	updateWatchedFiles(nil, lastIncludes)

	// needed for lastContents and lastIncludes because they get updated in multiple goroutines
	mu := sync.Mutex{}

	parseAndCompareBeforeCallback := func() {
		currentContents, currentIncludes, err := parseYAMLIncludes(mainFilePath)
		if err != nil {
			onErr(fmt.Errorf("parsing main file contents for comparison: %w", err))
			return
		}

		currentIncludes[mainFileAbsPath] = struct{}{}

		mu.Lock()
		defer mu.Unlock()

		if !maps.Equal(currentIncludes, lastIncludes) {
			updateWatchedFiles(lastIncludes, currentIncludes)
			lastIncludes = currentIncludes
		}

		if !bytes.Equal(lastContents, currentContents) {
			lastContents = currentContents
			onChange(currentContents)
		}
	}

	const debounceDuration = 500 * time.Millisecond
	var debounceTimer *time.Timer
	debouncedParseAndCompareBeforeCallback := func() {
		if debounceTimer != nil {
			debounceTimer.Stop()
			debounceTimer.Reset(debounceDuration)
		} else {
			debounceTimer = time.AfterFunc(debounceDuration, parseAndCompareBeforeCallback)
		}
	}

	deleteLastInclude := func(filePath string) {
		mu.Lock()
		defer mu.Unlock()
		fileAbsPath, _ := filepath.Abs(filePath)
		delete(lastIncludes, fileAbsPath)
	}

	go func() {
		for {
			select {
			case event, isOpen := <-watcher.Events:
				if !isOpen {
					return
				}
				if event.Has(fsnotify.Write) {
					debouncedParseAndCompareBeforeCallback()
				} else if event.Has(fsnotify.Rename) {
					// Cross-platform rename handling differs; see docs/design.md ("Config file watching").
					deleteLastInclude(event.Name)

					// wait for file to maybe get created again
					// see https://github.com/Panonim/dynacat/pull/358
					for range 10 {
						if _, err := os.Stat(event.Name); err == nil {
							break
						}
						time.Sleep(200 * time.Millisecond)
					}

					debouncedParseAndCompareBeforeCallback()
				} else if event.Has(fsnotify.Remove) {
					deleteLastInclude(event.Name)
					debouncedParseAndCompareBeforeCallback()
				}
			case err, isOpen := <-watcher.Errors:
				if !isOpen {
					return
				}
				onErr(fmt.Errorf("watcher error: %w", err))
			}
		}
	}()

	onChange(lastContents)

	stop := func() error {
		if debounceTimer != nil {
			debounceTimer.Stop()
		}

		return watcher.Close()
	}
	// reload rereads the files now, for a file that was not watched yet, such as a newly
	// created ui/pages.yml. It reloads only when the merged text changed.
	reload := func() {
		time.AfterFunc(debounceDuration, parseAndCompareBeforeCallback)
	}
	return stop, reload, nil
}

// reservedPageSlugs were refused before 2026.12.13. warnPageSlugs collide
// with a built-in route too, but loaded before, so they only warn.
var reservedPageSlugs = []string{"login", "logout", "callback"}
var warnPageSlugs = []string{"config-upload", "settings", "api", "static", "assets", ".cache", "manifest.json"}

func isConfigStateValid(config *config) error {
	if !validLinkTarget(config.LinkTarget) {
		return fmt.Errorf("link-target must be one of _blank, _self, _top or _parent, got %q", config.LinkTarget)
	}
	for _, page := range config.Pages {
		if !validLinkTarget(page.LinkTarget) {
			return fmt.Errorf("page %q: link-target must be one of _blank, _self, _top or _parent, got %q", page.Title, page.LinkTarget)
		}
	}
	if err := config.Locale.validate(); err != nil {
		return err
	}

	if len(config.Pages) == 0 {
		return fmt.Errorf("no pages configured")
	}

	hasAnyAuth := len(config.Auth.Users) > 0 || config.Auth.OIDC != nil
	hasAnyAuthMethod := (len(config.Auth.Users) > 0 && !config.Auth.DisablePassword) || config.Auth.OIDC != nil
	if hasAnyAuth && config.Auth.SecretKey == "" {
		return fmt.Errorf("secret-key must be set when auth is configured")
	}

	if config.Auth.RequireAuth != nil && *config.Auth.RequireAuth && !hasAnyAuthMethod {
		return fmt.Errorf("require-auth cannot be true without a configured auth method")
	}

	if config.Auth.OIDC != nil {
		oidc := config.Auth.OIDC
		if oidc.IssuerURL == "" {
			return fmt.Errorf("oidc: issuer-url is required")
		}
		if oidc.ClientID == "" {
			return fmt.Errorf("oidc: client-id is required")
		}
		if oidc.ClientSecret == "" {
			return fmt.Errorf("oidc: client-secret is required")
		}
		if oidc.RedirectURL == "" {
			return fmt.Errorf("oidc: redirect-url is required")
		}
	}

	if config.Auth.DisablePassword && config.Auth.OIDC == nil {
		return fmt.Errorf("disable-password requires oidc to be configured")
	}

	for username := range config.Auth.Users {
		if username == "" {
			return fmt.Errorf("user has no name")
		}

		if len(username) < 3 {
			return errors.New("usernames must be at least 3 characters")
		}

		user := config.Auth.Users[username]

		if user.Password == "" {
			if user.PasswordHashString == "" {
				return fmt.Errorf("user %s must have a password or a password-hash set", username)
			}
		} else if len(user.Password) < 12 {
			return fmt.Errorf("the password for %s must be at least 12 characters", username)
		}
	}

	if config.Server.AssetsPath != "" {
		if _, err := os.Stat(config.Server.AssetsPath); os.IsNotExist(err) {
			return fmt.Errorf("assets directory does not exist: %s", config.Server.AssetsPath)
		}
	}

	slugs := make(map[string]bool, len(config.Pages))

	for i := range config.Pages {
		page := &config.Pages[i]

		if (len(page.AllowedUsers) > 0 || len(page.AllowedGroups) > 0) && !hasAnyAuthMethod {
			return fmt.Errorf("page %d has allowed-users/allowed-groups but no auth method is configured", i+1)
		}

		if page.Title == "" {
			return fmt.Errorf("page %d has no name", i+1)
		}

		slug := page.Slug
		if slug == "" {
			slug = titleToSlug(page.Title)
		}
		if slices.Contains(reservedPageSlugs, slug) {
			return fmt.Errorf("page %d: slug %q is reserved for a built-in route, set a different slug", i+1, slug)
		}
		if slices.Contains(warnPageSlugs, slug) {
			slog.Warn("Page slug is reserved for a built-in route and may be unreachable now or in a later release; set a different slug",
				"page", i+1, "slug", slug)
		}

		// The first page also answers at "", so a later page must not get an empty slug.
		// A clash used to leave one page unreachable; number the later page instead of
		// refusing the config, so an upgrade never stops the app from starting.
		if (slug == "" && i > 0) || slugs[slug] {
			base := slug
			if base == "" {
				base = "page"
			}
			unique := base
			for n := 2; slugs[unique]; n++ {
				unique = fmt.Sprintf("%s-%d", base, n)
			}
			slog.Warn("Page slug is already used or empty; serving this page under a numbered slug. Set a unique name or slug to choose it",
				"page", i+1, "slug", slug, "served-as", unique)
			slug = unique
			page.Slug = unique
		}

		slugs[slug] = true

		if page.Width != "" && (page.Width != "wide" && page.Width != "slim" && page.Width != "default") {
			return fmt.Errorf("page %d: width can only be either wide or slim", i+1)
		}

		if page.DesktopNavigationWidth != "" {
			if page.DesktopNavigationWidth != "wide" && page.DesktopNavigationWidth != "slim" && page.DesktopNavigationWidth != "default" {
				return fmt.Errorf("page %d: desktop-navigation-width can only be either wide or slim", i+1)
			}
		}

		if len(page.Columns) == 0 {
			return fmt.Errorf("page %d has no columns", i+1)
		}

		if page.Width == "slim" {
			if len(page.Columns) > 2 {
				return fmt.Errorf("page %d is slim and cannot have more than 2 columns", i+1)
			}
		} else {
			if len(page.Columns) > 3 {
				return fmt.Errorf("page %d has more than 3 columns", i+1)
			}
		}

		columnSizesCount := make(map[string]int)

		for j := range page.Columns {
			column := &page.Columns[j]

			if column.Size != "small" && column.Size != "full" {
				return fmt.Errorf("column %d of page %d: size can only be either small or full", j+1, i+1)
			}

			columnSizesCount[page.Columns[j].Size]++
		}

		if page.MobileStartColumn != nil && (*page.MobileStartColumn < 1 || *page.MobileStartColumn > len(page.Columns)) {
			return fmt.Errorf("page %d: mobile-start-column must be a column number from 1 to %d", i+1, len(page.Columns))
		}

		if page.PageBackgroundBlur < 0 || page.PageBackgroundBlur > 50 {
			return fmt.Errorf("page %d: page-background-blur must be from 0 to 50, got %d", i+1, page.PageBackgroundBlur)
		}
		if o := page.PageBackgroundOpacity; o != nil && (*o < 0 || *o > 100) {
			return fmt.Errorf("page %d: page-background-opacity must be from 0 to 100, got %d", i+1, *o)
		}

		full := columnSizesCount["full"]

		if full > 2 || full == 0 {
			return fmt.Errorf("page %d must have either 1 or 2 full width columns", i+1)
		}
	}

	return nil
}

// Read-only way to store ordered maps from a YAML structure
type orderedYAMLMap[K comparable, V any] struct {
	keys []K
	data map[K]V
}

func newOrderedYAMLMap[K comparable, V any](keys []K, values []V) (*orderedYAMLMap[K, V], error) {
	if len(keys) != len(values) {
		return nil, fmt.Errorf("keys and values must have the same length")
	}

	om := &orderedYAMLMap[K, V]{
		keys: make([]K, len(keys)),
		data: make(map[K]V, len(keys)),
	}

	copy(om.keys, keys)

	for i := range keys {
		om.data[keys[i]] = values[i]
	}

	return om, nil
}

func (om *orderedYAMLMap[K, V]) Items() iter.Seq2[K, V] {
	return func(yield func(K, V) bool) {
		for _, key := range om.keys {
			value, ok := om.data[key]
			if !ok {
				continue
			}
			if !yield(key, value) {
				return
			}
		}
	}
}

func (om *orderedYAMLMap[K, V]) Get(key K) (V, bool) {
	value, ok := om.data[key]
	return value, ok
}

func (self *orderedYAMLMap[K, V]) Merge(other *orderedYAMLMap[K, V]) *orderedYAMLMap[K, V] {
	merged := &orderedYAMLMap[K, V]{
		keys: make([]K, 0, len(self.keys)+len(other.keys)),
		data: make(map[K]V, len(self.data)+len(other.data)),
	}

	merged.keys = append(merged.keys, self.keys...)
	maps.Copy(merged.data, self.data)

	for _, key := range other.keys {
		if _, exists := self.data[key]; !exists {
			merged.keys = append(merged.keys, key)
		}
	}
	maps.Copy(merged.data, other.data)

	return merged
}

func (om *orderedYAMLMap[K, V]) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("orderedMap: expected mapping node, got %d", node.Kind)
	}

	if len(node.Content)%2 != 0 {
		return fmt.Errorf("orderedMap: expected even number of content items, got %d", len(node.Content))
	}

	om.keys = make([]K, len(node.Content)/2)
	om.data = make(map[K]V, len(node.Content)/2)

	for i := 0; i < len(node.Content); i += 2 {
		keyNode := node.Content[i]
		valueNode := node.Content[i+1]

		var key K
		if err := keyNode.Decode(&key); err != nil {
			return fmt.Errorf("orderedMap: decoding key: %v", err)
		}

		if _, ok := om.data[key]; ok {
			return fmt.Errorf("orderedMap: duplicate key %v", key)
		}

		var value V
		if err := valueNode.Decode(&value); err != nil {
			return fmt.Errorf("orderedMap: decoding value: %v", err)
		}

		(*om).keys[i/2] = key
		(*om).data[key] = value
	}

	return nil
}
