package nuglance

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// The page builder edits ui/pages.yml as an ordered list of keys and values, so options the
// forms don't know and the order of keys survive a save. Forms come from the widget structs'
// yaml tags, so a new widget option shows up without a hand-kept list. See "Settings" in
// docs/docs/home-assistant.md.

// widgetTypeNames lists the types newWidget accepts. A test checks it against newWidget.
var widgetTypeNames = []string{
	"actions", "bookmarks", "calendar", "camera", "change-detection", "clock", "custom-api", "dns-stats",
	"docker-containers", "docker-controller", "dynawidgets", "extension", "group",
	"hacker-news", "home-assistant", "html", "iframe", "latest-media", "lobsters",
	"markets", "monitor", "playing", "reddit", "releases", "repository", "rss", "search",
	"server-stats", "speedtest", "split-column", "stocks", "stopwatch", "to-do", "torrenting",
	"twitch-channels", "twitch-top-games", "videos", "weather",
}

type formField struct {
	Key     string   `json:"key"`
	Kind    string   `json:"kind"` // text, textarea, secret, number, bool, list, select, yaml
	Common  bool     `json:"common,omitempty"`
	Options []string `json:"options,omitempty"`
}

var (
	secretFieldPattern   = regexp.MustCompile(`(^|-)(token|password|secret|api-key|apikey|pass)($|-)`)
	textareaFieldKeys    = map[string]bool{"source": true, "template": true}
	yamlUnmarshalerType  = reflect.TypeFor[yaml.Unmarshaler]()
	templateHTMLType     = reflect.TypeFor[template.HTML]()
	builderKeyPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	builderSecretPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
)

// formSelectOptions turns known text fields into choices. A test checks every key exists.
var formSelectOptions = map[string]map[string][]string{
	"page":      {"width": {"default", "wide", "slim"}, "desktop-navigation-width": {"default", "wide", "slim"}, "link-target": {"_blank", "_self", "_top", "_parent"}},
	"column":    {"size": {"full", "small"}},
	"weather":   {"units": {"metric", "imperial"}, "hour-format": {"12h", "24h"}},
	"clock":     {"hour-format": {"12h", "24h"}},
	"bookmarks": {"style": {"grid"}},
	"locale":    {"hour-format": {"12h", "24h"}, "units": {"metric", "imperial"}},
}

// structFormFields lists the yaml options of a struct type, inlined structs included.
func structFormFields(t reflect.Type, common bool, skip map[string]bool) []formField {
	var fields []formField
	for i := range t.NumField() {
		field := t.Field(i)
		tag := field.Tag.Get("yaml")
		name, options, _ := strings.Cut(tag, ",")
		if name == "-" {
			continue
		}
		if options == "inline" {
			inner := field.Type
			if inner.Kind() == reflect.Pointer {
				inner = inner.Elem()
			}
			fields = append(fields, structFormFields(inner, common || inner == reflect.TypeFor[widgetBase](), skip)...)
			continue
		}
		if !field.IsExported() || name == "" || skip[name] {
			continue
		}
		fields = append(fields, formField{Key: name, Kind: formFieldKind(name, field.Type), Common: common})
	}
	return fields
}

func formFieldKind(key string, t reflect.Type) string {
	base := t
	if base.Kind() == reflect.Pointer {
		base = base.Elem()
	}

	if reflect.PointerTo(base).Implements(yamlUnmarshalerType) || base.Implements(yamlUnmarshalerType) {
		switch base.Kind() {
		case reflect.Slice, reflect.Array, reflect.Map:
			return "yaml"
		}
		return "text"
	}

	switch base.Kind() {
	case reflect.String:
		if base == templateHTMLType || textareaFieldKeys[key] {
			return "textarea"
		}
		if secretFieldPattern.MatchString(key) {
			return "secret"
		}
		return "text"
	case reflect.Bool:
		return "bool"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return "number"
	case reflect.Slice:
		if base.Elem().Kind() == reflect.String {
			return "list"
		}
	}
	return "yaml"
}

func withSelectOptions(scope string, fields []formField) []formField {
	for i := range fields {
		if options, ok := formSelectOptions[scope][fields[i].Key]; ok {
			fields[i].Kind = "select"
			fields[i].Options = options
		}
	}
	return fields
}

func widgetFormFields(widgetType string) ([]formField, error) {
	w, err := newWidget(widgetType)
	if err != nil {
		return nil, err
	}
	t := reflect.TypeOf(w).Elem()
	fields := structFormFields(t, false, map[string]bool{"type": true})
	// Widget options first, then the ones every widget has.
	sort.SliceStable(fields, func(i, j int) bool { return !fields[i].Common && fields[j].Common })
	return withSelectOptions(widgetType, fields), nil
}

type builderSchemas struct {
	Page     []formField            `json:"page"`
	Column   []formField            `json:"column"`
	Widgets  map[string][]formField `json:"widgets"`
	Types    []string               `json:"types"`
	Theme    []formField            `json:"theme"`
	Branding []formField            `json:"branding"`
	Locale   []formField            `json:"locale"`
}

// The theme form shows auto: as two preset choices; the handler fills in their options,
// which depend on the config's presets.
const (
	themeAutoLightField = "auto-light"
	themeAutoDarkField  = "auto-dark"
)

func configSectionType(name string) reflect.Type {
	field, _ := reflect.TypeFor[config]().FieldByName(name)
	return field.Type
}

func buildFormSchemas() (builderSchemas, error) {
	schemas := builderSchemas{
		Page:    withSelectOptions("page", structFormFields(reflect.TypeFor[page](), false, map[string]bool{"columns": true})),
		Column:  []formField{{Key: "size", Kind: "select", Options: formSelectOptions["column"]["size"]}},
		Widgets: map[string][]formField{},
		Types:   widgetTypeNames,
		Theme: append(structFormFields(configSectionType("Theme"), false, map[string]bool{"auto": true}),
			formField{Key: themeAutoLightField, Kind: "select"}, formField{Key: themeAutoDarkField, Kind: "select"}),
		Branding: structFormFields(configSectionType("Branding"), false, nil),
		Locale:   withSelectOptions("locale", structFormFields(configSectionType("Locale"), false, nil)),
	}
	for _, name := range widgetTypeNames {
		fields, err := widgetFormFields(name)
		if err != nil {
			return schemas, fmt.Errorf("widget %s: %w", name, err)
		}
		schemas.Widgets[name] = fields
	}
	return schemas, nil
}

// builderValue is one value: a scalar (S with its type T), a list of strings (L), or any
// other YAML as text (Y).
type builderValue struct {
	S *string   `json:"s,omitempty"`
	T string    `json:"t,omitempty"`
	L *[]string `json:"l,omitempty"`
	Y *string   `json:"y,omitempty"`
}

type builderField struct {
	K string       `json:"k"`
	V builderValue `json:"v"`
}

type builderWidget struct {
	Fields []builderField `json:"fields"`
}

type builderColumn struct {
	Fields  []builderField  `json:"fields"`
	Widgets []builderWidget `json:"widgets"`
}

type builderPage struct {
	Fields  []builderField  `json:"fields"`
	Columns []builderColumn `json:"columns"`
}

var errBuilderShape = errors.New("ui/pages.yml has a shape the page builder can't edit; use the text editor below")

// builderUIFile is ui/pages.yml as the page builder edits it.
type builderUIFile struct {
	Pages    []builderPage
	Theme    []builderField
	Branding []builderField
	Locale   []builderField
}

// uiPagesToBuilder reads the pages of ui/pages.yml; see uiFileToBuilder.
func uiPagesToBuilder(raw []byte) ([]builderPage, error) {
	file, err := uiFileToBuilder(raw)
	return file.Pages, err
}

// sectionToBuilder lists a theme: or branding: mapping, with theme's auto: as two fields
// when it holds only the light and dark preset names.
func sectionToBuilder(section *yaml.Node, key string) []builderField {
	fields := []builderField{}
	if section == nil {
		return fields
	}
	for i := 0; i+1 < len(section.Content); i += 2 {
		k, v := section.Content[i].Value, section.Content[i+1]
		if key == "theme" && k == "auto" && isPresetPair(v) {
			for j := 0; j+1 < len(v.Content); j += 2 {
				fields = append(fields, builderField{K: "auto-" + v.Content[j].Value, V: nodeToBuilderValue(v.Content[j+1])})
			}
			continue
		}
		fields = append(fields, builderField{K: k, V: nodeToBuilderValue(v)})
	}
	return fields
}

func isPresetPair(n *yaml.Node) bool {
	if n.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if k := n.Content[i].Value; (k != "light" && k != "dark") || n.Content[i+1].Kind != yaml.ScalarNode {
			return false
		}
	}
	return true
}

// uiFileToBuilder reads the raw text of ui/pages.yml, before any ${...} substitution.
func uiFileToBuilder(raw []byte) (builderUIFile, error) {
	pages := []builderPage{}
	file := builderUIFile{Pages: pages, Theme: []builderField{}, Branding: []builderField{}, Locale: []builderField{}}
	var root yaml.Node
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return file, fmt.Errorf("ui/pages.yml is not valid YAML (%w); use the text editor below", err)
	}
	if root.Kind == 0 {
		return file, nil
	}
	if usesAnchors(&root) {
		return file, errors.New("ui/pages.yml uses YAML anchors, which the page builder can't keep; use the text editor below")
	}
	pagesNode, sections, err := uiFileNodes(&root)
	if err != nil {
		return file, fmt.Errorf("%w; use the text editor below", err)
	}
	file.Theme = sectionToBuilder(sections["theme"], "theme")
	file.Branding = sectionToBuilder(sections["branding"], "branding")
	file.Locale = sectionToBuilder(sections["locale"], "locale")
	if pagesNode == nil {
		return file, nil
	}

	for _, pageNode := range pagesNode.Content {
		page, err := pageToBuilder(pageNode)
		if err != nil {
			return file, err
		}
		pages = append(pages, page)
	}
	file.Pages = pages
	return file, nil
}

func pageToBuilder(pageNode *yaml.Node) (builderPage, error) {
	page := builderPage{Columns: []builderColumn{}}
	if pageNode.Kind != yaml.MappingNode {
		return page, errBuilderShape
	}
	for i := 0; i+1 < len(pageNode.Content); i += 2 {
		key, value := pageNode.Content[i], pageNode.Content[i+1]
		if key.Value != "columns" {
			page.Fields = append(page.Fields, builderField{K: key.Value, V: nodeToBuilderValue(value)})
			continue
		}
		if value.Kind != yaml.SequenceNode {
			return page, errBuilderShape
		}
		for _, columnNode := range value.Content {
			column, err := columnToBuilder(columnNode)
			if err != nil {
				return page, err
			}
			page.Columns = append(page.Columns, column)
		}
	}
	return page, nil
}

// handWrittenPagesToBuilder lists the pages of the hand-written config as the builder edits
// them, from the raw text, so ${...} references stay references. Pages it can't keep as they
// are, such as ones using YAML anchors, are left out.
func handWrittenPagesToBuilder(mainPath string) ([]builderPage, error) {
	pages := []builderPage{}
	contents, _, _, err := recursiveParseYAMLIncludes(mainPath, nil, 0, os.ReadFile)
	if err != nil {
		return pages, err
	}
	var root yaml.Node
	if err := yaml.Unmarshal(contents, &root); err != nil || root.Kind == 0 || root.Content[0].Kind != yaml.MappingNode {
		return pages, err
	}
	pagesNode := yamlMappingValue(root.Content[0], "pages")
	if pagesNode == nil || pagesNode.Kind != yaml.SequenceNode {
		return pages, nil
	}
	for _, pageNode := range pagesNode.Content {
		if usesAnchors(pageNode) {
			continue
		}
		if page, err := pageToBuilder(pageNode); err == nil {
			pages = append(pages, page)
		}
	}
	return pages, nil
}

func columnToBuilder(n *yaml.Node) (builderColumn, error) {
	column := builderColumn{Widgets: []builderWidget{}}
	if n.Kind != yaml.MappingNode {
		return column, errBuilderShape
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
		if key.Value != "widgets" {
			column.Fields = append(column.Fields, builderField{K: key.Value, V: nodeToBuilderValue(value)})
			continue
		}
		if value.Kind == yaml.ScalarNode && value.Tag == "!!null" {
			continue
		}
		if value.Kind != yaml.SequenceNode {
			return column, errBuilderShape
		}
		for _, widgetNode := range value.Content {
			if widgetNode.Kind != yaml.MappingNode {
				return column, errBuilderShape
			}
			var widget builderWidget
			for j := 0; j+1 < len(widgetNode.Content); j += 2 {
				widget.Fields = append(widget.Fields, builderField{K: widgetNode.Content[j].Value, V: nodeToBuilderValue(widgetNode.Content[j+1])})
			}
			column.Widgets = append(column.Widgets, widget)
		}
	}
	return column, nil
}

func usesAnchors(n *yaml.Node) bool {
	if n.Anchor != "" || n.Kind == yaml.AliasNode {
		return true
	}
	for _, child := range n.Content {
		if usesAnchors(child) {
			return true
		}
	}
	return false
}

func nodeToBuilderValue(n *yaml.Node) builderValue {
	switch n.Kind {
	case yaml.ScalarNode:
		value := n.Value
		kind := strings.TrimPrefix(n.Tag, "!!")
		switch kind {
		case "int", "float", "bool", "null":
		default:
			kind = "str"
		}
		return builderValue{S: &value, T: kind}
	case yaml.SequenceNode:
		list := []string{}
		for _, item := range n.Content {
			if item.Kind != yaml.ScalarNode || item.Tag != "!!str" {
				return yamlBuilderValue(n)
			}
			list = append(list, item.Value)
		}
		return builderValue{L: &list}
	}
	return yamlBuilderValue(n)
}

func yamlBuilderValue(n *yaml.Node) builderValue {
	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	encoder.Encode(n)
	encoder.Close()
	text := out.String()
	return builderValue{Y: &text}
}

// builderToUIPages writes the builder model as the text of ui/pages.yml.
// themeToMapping turns the theme form back into a theme: mapping, its two preset fields into auto:.
func themeToMapping(fields []builderField) (*yaml.Node, error) {
	var rest []builderField
	auto := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for _, field := range fields {
		if field.K != themeAutoLightField && field.K != themeAutoDarkField {
			rest = append(rest, field)
			continue
		}
		if field.V.S == nil || *field.V.S == "" {
			continue
		}
		auto.Content = append(auto.Content, yamlString(strings.TrimPrefix(field.K, "auto-")), yamlString(*field.V.S))
	}
	mapping, err := builderFieldsToMapping(rest, "theme")
	if err != nil {
		return nil, err
	}
	if len(auto.Content) > 0 {
		if yamlMappingValue(mapping, "auto") != nil {
			return nil, errors.New("theme: auto is set twice")
		}
		mapping.Content = append(mapping.Content, yamlString("auto"), auto)
	}
	return mapping, nil
}

func builderToUIPages(pages []builderPage, sections ...[]builderField) ([]byte, error) {
	pagesNode := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for p, page := range pages {
		where := fmt.Sprintf("page %d", p+1)
		pageNode, err := builderFieldsToMapping(page.Fields, where, "columns")
		if err != nil {
			return nil, err
		}
		columnsNode := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for c, column := range page.Columns {
			where := fmt.Sprintf("%s, column %d", where, c+1)
			columnNode, err := builderFieldsToMapping(column.Fields, where, "widgets")
			if err != nil {
				return nil, err
			}
			widgetsNode := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			for w, widget := range column.Widgets {
				widgetNode, err := builderFieldsToMapping(widget.Fields, fmt.Sprintf("%s, widget %d", where, w+1))
				if err != nil {
					return nil, err
				}
				widgetsNode.Content = append(widgetsNode.Content, widgetNode)
			}
			columnNode.Content = append(columnNode.Content, yamlString("widgets"), widgetsNode)
			columnsNode.Content = append(columnsNode.Content, columnNode)
		}
		pageNode.Content = append(pageNode.Content, yamlString("columns"), columnsNode)
		pagesNode.Content = append(pagesNode.Content, pageNode)
	}

	top := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for i, fields := range sections {
		key := uiSettingsSections[i]
		var mapping *yaml.Node
		var err error
		if key == "theme" {
			mapping, err = themeToMapping(fields)
		} else {
			mapping, err = builderFieldsToMapping(fields, key)
		}
		if err != nil {
			return nil, err
		}
		if len(mapping.Content) > 0 {
			top.Content = append(top.Content, yamlString(key), mapping)
		}
	}
	top.Content = append(top.Content, yamlString("pages"), pagesNode)
	doc := &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{top}}

	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := encoder.Encode(doc); err != nil {
		return nil, err
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func yamlString(value string) *yaml.Node {
	node := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
	// References are always written quoted, so a resolved value can't change the YAML.
	if strings.Contains(value, "${") {
		node.Style = yaml.DoubleQuotedStyle
	}
	return node
}

func builderFieldsToMapping(fields []builderField, where string, reserved ...string) (*yaml.Node, error) {
	mapping := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	seen := map[string]bool{}
	for _, field := range fields {
		if !builderKeyPattern.MatchString(field.K) {
			return nil, fmt.Errorf("%s: %q is not a valid option name", where, field.K)
		}
		if seen[field.K] || slices.Contains(reserved, field.K) {
			return nil, fmt.Errorf("%s: %s is set twice", where, field.K)
		}
		seen[field.K] = true

		value, err := builderValueToNode(field.V)
		if err != nil {
			return nil, fmt.Errorf("%s, %s: %w", where, field.K, err)
		}
		if value == nil {
			continue
		}
		mapping.Content = append(mapping.Content, yamlString(field.K), value)
	}
	return mapping, nil
}

// builderValueToNode returns nil for an empty YAML box, which leaves the option out.
func builderValueToNode(v builderValue) (*yaml.Node, error) {
	switch {
	case v.S != nil:
		value := *v.S
		switch v.T {
		case "", "str":
			return yamlString(value), nil
		case "int":
			if _, err := strconv.ParseInt(value, 10, 64); err != nil {
				return nil, fmt.Errorf("%q is not a whole number", value)
			}
		case "float":
			if _, err := strconv.ParseFloat(value, 64); err != nil {
				return nil, fmt.Errorf("%q is not a number", value)
			}
		case "bool":
			if value != "true" && value != "false" {
				return nil, fmt.Errorf("%q is not true or false", value)
			}
		case "null":
			value = "null"
		default:
			return nil, fmt.Errorf("unknown value type %q", v.T)
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!" + v.T, Value: value}, nil
	case v.L != nil:
		list := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for _, item := range *v.L {
			list.Content = append(list.Content, yamlString(item))
		}
		return list, nil
	case v.Y != nil:
		if strings.TrimSpace(*v.Y) == "" {
			return nil, nil
		}
		var root yaml.Node
		if err := yaml.Unmarshal([]byte(*v.Y), &root); err != nil {
			return nil, err
		}
		if usesAnchors(&root) {
			return nil, errors.New("YAML anchors can't be used here")
		}
		if root.Kind == 0 || len(root.Content) == 0 {
			return nil, nil
		}
		return root.Content[0], nil
	}
	return nil, errors.New("empty value")
}

// settingsSecretNames lists the names in the secrets folder, never the values.
func settingsSecretNames() []string {
	names := []string{}
	entries, err := os.ReadDir(settingsSecretsDir)
	if err != nil {
		return names
	}
	for _, entry := range entries {
		if !entry.IsDir() && builderSecretPattern.MatchString(entry.Name()) {
			names = append(names, entry.Name())
		}
	}
	return names
}

// settingsSecretsDir is where ${secret:name} reads from (config.go); a variable so tests can point elsewhere.
var settingsSecretsDir = "/run/secrets"

type builderResponse struct {
	Version  string         `json:"version"`
	Pages    []builderPage  `json:"pages"`
	Problem  string         `json:"problem,omitempty"`
	Comments bool           `json:"comments"`
	Schemas  builderSchemas `json:"schemas"`
	Secrets  []string       `json:"secrets"`
	// Pages the builder can insert; see settings_ready_pages.go.
	ReadyPages []readyPage `json:"readyPages"`
	// Widgets the builder can insert; see settings_recipes.go.
	Recipes []widgetRecipe `json:"recipes"`
	// Pages of the hand-written config, for copying into ui/pages.yml.
	CopyablePages []builderPage `json:"copyablePages"`
	// Pages that Move to Settings can take out of nuglance.yml; see settings_move.go.
	MovablePages []movablePage `json:"movablePages"`

	Theme    []builderField `json:"theme"`
	Branding []builderField `json:"branding"`
	Locale   []builderField `json:"locale"`
	// Options of theme:, branding: and locale: set in the hand-written config, which win over the form.
	MainTheme    []string `json:"mainTheme"`
	MainBranding []string `json:"mainBranding"`
	MainLocale   []string `json:"mainLocale"`
	ThemePresets []string `json:"themePresets"`
}

// handWrittenSectionKeys lists the theme:, branding: and locale: options the hand-written config sets.
func handWrittenSectionKeys(mainPath string) (map[string][]string, error) {
	keys := map[string][]string{}
	contents, _, _, err := recursiveParseYAMLIncludes(mainPath, nil, 0, os.ReadFile)
	if err != nil {
		return keys, err
	}
	contents = configVariablePattern.ReplaceAll(contents, []byte("x"))
	var root yaml.Node
	if err := yaml.Unmarshal(contents, &root); err != nil || root.Kind == 0 || root.Content[0].Kind != yaml.MappingNode {
		return keys, err
	}
	for _, section := range uiSettingsSections {
		keys[section] = []string{}
		if mapping := yamlMappingValue(root.Content[0], section); mapping != nil && mapping.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(mapping.Content); i += 2 {
				keys[section] = append(keys[section], mapping.Content[i].Value)
			}
		}
	}
	return keys, nil
}

func (a *application) themePresetNames() []string {
	names := []string{"default"}
	for name := range a.Config.Theme.Presets.Items() {
		names = append(names, name)
	}
	return names
}

// themeSchemas is the cached form list with the preset choices of this config.
func (a *application) themeSchemas(schemas builderSchemas) builderSchemas {
	presets := a.themePresetNames()
	schemas.Theme = slices.Clone(schemas.Theme)
	for i := range schemas.Theme {
		if key := schemas.Theme[i].Key; key == themeAutoLightField || key == themeAutoDarkField {
			schemas.Theme[i].Options = presets
		}
	}
	return schemas
}

var formSchemas = sync.OnceValues(buildFormSchemas)

func (a *application) handleSettingsBuilderGet(w http.ResponseWriter, _ *http.Request, _ *settingsEditor) {
	schemas, err := formSchemas()
	if err != nil {
		slog.Error("Building the Settings forms failed", "error", err)
		writeSettingsJSON(w, http.StatusInternalServerError, settingsJSONResponse{Error: "Could not build the forms"})
		return
	}
	ready, err := readyPages()
	if err != nil {
		slog.Error("Loading the ready-made pages failed", "error", err)
		writeSettingsJSON(w, http.StatusInternalServerError, settingsJSONResponse{Error: "Could not load the ready-made pages"})
		return
	}
	recipes, err := widgetRecipes()
	if err != nil {
		slog.Error("Loading the widget recipes failed", "error", err)
		writeSettingsJSON(w, http.StatusInternalServerError, settingsJSONResponse{Error: "Could not load the widget recipes"})
		return
	}
	path, _, err := a.uiPagesFiles()
	if err != nil {
		writeSettingsJSON(w, http.StatusInternalServerError, settingsJSONResponse{Error: err.Error()})
		return
	}
	raw, exists, err := readOptionalFile(path)
	if err != nil {
		writeSettingsJSON(w, http.StatusInternalServerError, settingsJSONResponse{Error: "Could not read ui/pages.yml"})
		return
	}

	mainKeys, err := handWrittenSectionKeys(a.ConfigPath)
	if err != nil {
		slog.Warn("Reading the hand-written theme and branding options failed", "error", err)
	}

	response := builderResponse{
		Version:      contentVersion(raw, exists),
		Pages:        []builderPage{},
		Comments:     bytes.Contains(raw, []byte("#")),
		Schemas:      a.themeSchemas(schemas),
		Secrets:      settingsSecretNames(),
		ReadyPages:   ready,
		Theme:        []builderField{},
		Branding:     []builderField{},
		MainTheme:    mainKeys["theme"],
		MainBranding: mainKeys["branding"],
		Locale:       []builderField{},
		MainLocale:   mainKeys["locale"],
		ThemePresets: a.themePresetNames(),
		Recipes:      recipes,
	}
	if copyable, err := handWrittenPagesToBuilder(a.ConfigPath); err != nil {
		slog.Warn("Reading the hand-written pages for copying failed", "error", err)
	} else {
		response.CopyablePages = copyable
	}
	if sources, _, err := movablePageSources(a.ConfigPath); err != nil {
		slog.Warn("Listing the pages Settings can move failed", "error", err)
	} else {
		response.MovablePages = make([]movablePage, len(sources))
		for i, source := range sources {
			response.MovablePages[i] = source.movablePage
		}
	}
	if file, err := uiFileToBuilder(raw); err != nil {
		response.Problem = err.Error()
	} else {
		response.Pages, response.Theme, response.Branding, response.Locale = file.Pages, file.Theme, file.Branding, file.Locale
	}
	writeSettingsJSON(w, http.StatusOK, response)
}

type builderSaveRequest struct {
	Pages       []builderPage  `json:"pages"`
	Theme       []builderField `json:"theme"`
	Branding    []builderField `json:"branding"`
	Locale      []builderField `json:"locale"`
	BaseVersion string         `json:"baseVersion"`
}

type builderCheckResponse struct {
	settingsJSONResponse
	YAML string `json:"yaml,omitempty"`
}

func (a *application) handleSettingsBuilderCheck(w http.ResponseWriter, r *http.Request, _ *settingsEditor) {
	var req builderSaveRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	contents, err := builderToUIPages(req.Pages, req.Theme, req.Branding, req.Locale)
	if err != nil {
		writeSettingsJSON(w, http.StatusOK, builderCheckResponse{settingsJSONResponse: settingsJSONResponse{Error: err.Error()}})
		return
	}
	path, _, err := a.uiPagesFiles()
	if err != nil {
		writeSettingsJSON(w, http.StatusInternalServerError, settingsJSONResponse{Error: err.Error()})
		return
	}
	response := builderCheckResponse{YAML: string(contents)}
	if err := a.validateConfigUpload(path, contents); err != nil {
		response.Error = err.Error()
	} else {
		response.OK = true
		response.Message = "No problems found."
	}
	writeSettingsJSON(w, http.StatusOK, response)
}

func (a *application) handleSettingsBuilderSave(w http.ResponseWriter, r *http.Request, editor *settingsEditor) {
	var req builderSaveRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	contents, err := builderToUIPages(req.Pages, req.Theme, req.Branding, req.Locale)
	if err != nil {
		writeSettingsJSON(w, http.StatusUnprocessableEntity, settingsJSONResponse{Error: err.Error()})
		return
	}
	a.saveUIPages(w, editor, contents, req.BaseVersion, "page builder")
}
