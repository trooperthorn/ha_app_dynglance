package dynglance

import (
	"embed"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// Widget recipes from glanceapp/community-widgets (CC0-1.0), imported at a pinned commit by
// scripts/import_recipes.py and reviewed before they were added. The page builder offers them
// as ready-made widgets; see "Bundled widget recipes" in docs/decisions.md.
//
//go:embed recipes/*.yml
var recipeFiles embed.FS

type recipeVariable struct {
	Name        string `yaml:"name" json:"name"`
	Description string `yaml:"description" json:"description"`
	Secret      bool   `yaml:"secret" json:"secret"`
}

type widgetRecipe struct {
	Slug        string           `yaml:"-" json:"slug"`
	Title       string           `yaml:"title" json:"title"`
	Description string           `yaml:"description" json:"description"`
	Author      string           `yaml:"author" json:"author"`
	Source      string           `yaml:"source" json:"source"`
	License     string           `yaml:"license" json:"license"`
	Variables   []recipeVariable `yaml:"variables" json:"variables"`
	widget      string
}

var recipeVariablePattern = regexp.MustCompile(`\$\{([A-Z][A-Z0-9_]*)\}`)

var widgetRecipes = sync.OnceValues(func() ([]widgetRecipe, error) {
	entries, err := recipeFiles.ReadDir("recipes")
	if err != nil {
		return nil, err
	}
	recipes := make([]widgetRecipe, 0, len(entries))
	for _, entry := range entries {
		raw, err := recipeFiles.ReadFile("recipes/" + entry.Name())
		if err != nil {
			return nil, err
		}
		var recipe widgetRecipe
		var file struct {
			Widget string `yaml:"widget"`
		}
		if err := yaml.Unmarshal(raw, &recipe); err != nil {
			return nil, fmt.Errorf("recipe %s: %w", entry.Name(), err)
		}
		if err := yaml.Unmarshal(raw, &file); err != nil {
			return nil, fmt.Errorf("recipe %s: %w", entry.Name(), err)
		}
		recipe.Slug = strings.TrimSuffix(entry.Name(), ".yml")
		recipe.widget = file.Widget
		// Only variables used in values are asked for; one in a commented-out line is not.
		used, err := recipeVariablesInValues(recipe.widget)
		if err != nil {
			return nil, fmt.Errorf("recipe %s: %w", entry.Name(), err)
		}
		variables := recipe.Variables[:0]
		for _, v := range recipe.Variables {
			if used[v.Name] {
				variables = append(variables, v)
			}
		}
		recipe.Variables = variables
		recipes = append(recipes, recipe)
	}
	sort.Slice(recipes, func(i, j int) bool { return strings.ToLower(recipes[i].Title) < strings.ToLower(recipes[j].Title) })
	return recipes, nil
})

func recipeVariablesInValues(widget string) (map[string]bool, error) {
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(recipeVariablePattern.ReplaceAllString(widget, "VAR__${1}__")), &root); err != nil {
		return nil, err
	}
	used := map[string]bool{}
	pattern := regexp.MustCompile(`VAR__([A-Z][A-Z0-9_]*?)__`)
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if n.Kind == yaml.ScalarNode {
			for _, m := range pattern.FindAllStringSubmatch(n.Value, -1) {
				used[m[1]] = true
			}
		}
		for _, child := range n.Content {
			walk(child)
		}
	}
	walk(&root)
	return used, nil
}

// Some recipes put values into template source, so characters a URL, token or name never
// needs are refused: they could change the template or the HTML around the value.
var recipeValueForbidden = regexp.MustCompile("[\"`<>\r\n]|\\{\\{|\\}\\}")

func findRecipe(slug string) (*widgetRecipe, error) {
	recipes, err := widgetRecipes()
	if err != nil {
		return nil, err
	}
	for i := range recipes {
		if recipes[i].Slug == slug {
			return &recipes[i], nil
		}
	}
	return nil, nil
}

// fillRecipe parses the recipe's widget with its ${VARIABLES} swapped for placeholders, then
// puts each value into the scalars that held them, so a value can't change the YAML around it.
func fillRecipe(recipe *widgetRecipe, values map[string]string) (builderWidget, error) {
	var names []string
	text := recipeVariablePattern.ReplaceAllStringFunc(recipe.widget, func(match string) string {
		names = append(names, recipeVariablePattern.FindStringSubmatch(match)[1])
		return fmt.Sprintf("%c%d%c", configVariableMark, len(names)-1, configVariableMark)
	})
	for _, v := range recipe.Variables {
		value := values[v.Name]
		if strings.TrimSpace(value) == "" {
			return builderWidget{}, fmt.Errorf("fill in %s", v.Name)
		}
		if recipeValueForbidden.MatchString(value) {
			return builderWidget{}, fmt.Errorf("%s can't contain quotes, backticks, < >, {{ }} or line breaks", v.Name)
		}
	}

	var root yaml.Node
	if err := yaml.Unmarshal([]byte(text), &root); err != nil || root.Kind == 0 {
		return builderWidget{}, fmt.Errorf("recipe %s can't be read: %v", recipe.Slug, err)
	}
	node := root.Content[0]
	if node.Kind == yaml.SequenceNode && len(node.Content) == 1 {
		node = node.Content[0]
	}
	if node.Kind != yaml.MappingNode || usesAnchors(node) {
		return builderWidget{}, fmt.Errorf("recipe %s isn't a single widget", recipe.Slug)
	}

	// Comments aren't read as config, so a variable in one goes back to its original text.
	restore := func(comment string) string {
		return configVariablePlaceholderPattern.ReplaceAllStringFunc(comment, func(placeholder string) string {
			var i int
			fmt.Sscanf(strings.Trim(placeholder, string(configVariableMark)), "%d", &i)
			return "${" + names[i] + "}"
		})
	}
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		n.HeadComment, n.LineComment, n.FootComment = restore(n.HeadComment), restore(n.LineComment), restore(n.FootComment)
		if n.Kind == yaml.ScalarNode {
			n.Value = configVariablePlaceholderPattern.ReplaceAllStringFunc(n.Value, func(placeholder string) string {
				var i int
				fmt.Sscanf(strings.Trim(placeholder, string(configVariableMark)), "%d", &i)
				return values[names[i]]
			})
			n.Style &^= yaml.TaggedStyle
			return
		}
		for _, child := range n.Content {
			walk(child)
		}
	}
	walk(node)

	var widget builderWidget
	for i := 0; i+1 < len(node.Content); i += 2 {
		widget.Fields = append(widget.Fields, builderField{K: node.Content[i].Value, V: nodeToBuilderValue(node.Content[i+1])})
	}
	return widget, nil
}

type recipeRequest struct {
	Slug   string            `json:"slug"`
	Values map[string]string `json:"values"`
}

type recipeResponse struct {
	Widget builderWidget `json:"widget"`
	Error  string        `json:"error,omitempty"`
}

func (a *application) handleSettingsBuilderRecipe(w http.ResponseWriter, r *http.Request, editor *settingsEditor) {
	var req recipeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeRecipeJSON(w, http.StatusBadRequest, recipeResponse{Error: "Bad request"})
		return
	}
	recipe, err := findRecipe(req.Slug)
	if err != nil {
		slog.Error("Loading the widget recipes failed", "error", err)
		writeRecipeJSON(w, http.StatusInternalServerError, recipeResponse{Error: "Could not load the recipes"})
		return
	}
	if recipe == nil {
		writeRecipeJSON(w, http.StatusNotFound, recipeResponse{Error: "No such recipe"})
		return
	}
	widget, err := fillRecipe(recipe, req.Values)
	if err != nil {
		writeRecipeJSON(w, http.StatusBadRequest, recipeResponse{Error: err.Error()})
		return
	}
	slog.Info("Settings added a widget recipe", "user", editor.Name, "recipe", recipe.Slug)
	writeRecipeJSON(w, http.StatusOK, recipeResponse{Widget: widget})
}

func writeRecipeJSON(w http.ResponseWriter, status int, body recipeResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}
