package dynglance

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
	"page":    {"width": {"default", "wide", "slim"}, "desktop-navigation-width": {"default", "wide", "slim"}},
	"column":  {"size": {"full", "small"}},
	"weather": {"units": {"metric", "imperial"}, "hour-format": {"12h", "24h"}},
	"clock":   {"hour-format": {"12h", "24h"}},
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
	Page    []formField            `json:"page"`
	Column  []formField            `json:"column"`
	Widgets map[string][]formField `json:"widgets"`
	Types   []string               `json:"types"`
}

func buildFormSchemas() (builderSchemas, error) {
	schemas := builderSchemas{
		Page:    withSelectOptions("page", structFormFields(reflect.TypeFor[page](), false, map[string]bool{"columns": true})),
		Column:  []formField{{Key: "size", Kind: "select", Options: formSelectOptions["column"]["size"]}},
		Widgets: map[string][]formField{},
		Types:   widgetTypeNames,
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

// uiPagesToBuilder reads the raw text of ui/pages.yml, before any ${...} substitution.
func uiPagesToBuilder(raw []byte) ([]builderPage, error) {
	pages := []builderPage{}
	var root yaml.Node
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return nil, fmt.Errorf("ui/pages.yml is not valid YAML (%w); use the text editor below", err)
	}
	if root.Kind == 0 {
		return pages, nil
	}
	if usesAnchors(&root) {
		return nil, errors.New("ui/pages.yml uses YAML anchors, which the page builder can't keep; use the text editor below")
	}
	pagesNode, err := uiPagesNode(&root)
	if err != nil {
		return nil, fmt.Errorf("%w; use the text editor below", err)
	}
	if pagesNode == nil {
		return pages, nil
	}

	for _, pageNode := range pagesNode.Content {
		page, err := pageToBuilder(pageNode)
		if err != nil {
			return nil, err
		}
		pages = append(pages, page)
	}
	return pages, nil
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
func builderToUIPages(pages []builderPage) ([]byte, error) {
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

	doc := &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{
		Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{yamlString("pages"), pagesNode},
	}}}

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
	// Pages of the hand-written config, for copying into ui/pages.yml.
	CopyablePages []builderPage `json:"copyablePages"`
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

	response := builderResponse{
		Version:    contentVersion(raw, exists),
		Pages:      []builderPage{},
		Comments:   bytes.Contains(raw, []byte("#")),
		Schemas:    schemas,
		Secrets:    settingsSecretNames(),
		ReadyPages: ready,
	}
	if copyable, err := handWrittenPagesToBuilder(a.ConfigPath); err != nil {
		slog.Warn("Reading the hand-written pages for copying failed", "error", err)
	} else {
		response.CopyablePages = copyable
	}
	if pages, err := uiPagesToBuilder(raw); err != nil {
		response.Problem = err.Error()
	} else {
		response.Pages = pages
	}
	writeSettingsJSON(w, http.StatusOK, response)
}

type builderSaveRequest struct {
	Pages       []builderPage `json:"pages"`
	BaseVersion string        `json:"baseVersion"`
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
	contents, err := builderToUIPages(req.Pages)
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
	contents, err := builderToUIPages(req.Pages)
	if err != nil {
		writeSettingsJSON(w, http.StatusUnprocessableEntity, settingsJSONResponse{Error: err.Error()})
		return
	}
	a.saveUIPages(w, editor, contents, req.BaseVersion, "page builder")
}
