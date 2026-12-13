package dynglance

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func addRecipe(t *testing.T, app *application, slug string, values map[string]string) (int, recipeResponse) {
	t.Helper()
	body, _ := json.Marshal(recipeRequest{Slug: slug, Values: values})
	r := httptest.NewRequest("POST", "/", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	app.handleSettingsBuilderRecipe(w, r, &settingsEditor{Name: "alice"})
	var resp recipeResponse
	json.Unmarshal(w.Body.Bytes(), &resp)
	return w.Code, resp
}

func TestEveryRecipeIsOfferedAndPassesTheCheck(t *testing.T) {
	recipes, err := widgetRecipes()
	if err != nil {
		t.Fatal(err)
	}
	if len(recipes) != 24 {
		t.Fatalf("recipes = %d, want 24", len(recipes))
	}
	app, _ := newSettingsTestApp(t)
	for _, recipe := range recipes {
		if recipe.Title == "" || recipe.Source == "" || recipe.License != "CC0-1.0" || len(recipe.Variables) == 0 {
			t.Errorf("%s: missing title, source, license or variables: %+v", recipe.Slug, recipe)
		}
		values := map[string]string{}
		for _, v := range recipe.Variables {
			switch name := v.Name; {
			case strings.HasSuffix(name, "_PORT"):
				values[name] = "8080"
			case strings.HasSuffix(name, "_IP"):
				values[name] = "192.0.2.1"
			case strings.Contains(name, "URL") || strings.Contains(name, "HOST"):
				values[name] = "http://192.0.2.1:8080"
			default:
				values[name] = "example"
			}
		}
		status, resp := addRecipe(t, app, recipe.Slug, values)
		if status != 200 || resp.Error != "" {
			t.Errorf("%s: %d %s", recipe.Slug, status, resp.Error)
			continue
		}
		page := builderPage{
			Fields:  []builderField{{K: "name", V: builderValue{S: recipeTestString("Recipes")}}},
			Columns: []builderColumn{{Fields: []builderField{{K: "size", V: builderValue{S: recipeTestString("full")}}}, Widgets: []builderWidget{resp.Widget}}},
		}
		call := callSettings(t, app.handleSettingsBuilderCheck, "POST", "/", builderSaveRequest{Pages: []builderPage{page}}, "")
		if !call.resp.OK {
			t.Errorf("%s: check failed: %s", recipe.Slug, call.resp.Error)
		}
	}
}

// A secret put into a template would be rendered into the page.
func TestRecipeSecretsStayOutOfTemplates(t *testing.T) {
	recipes, _ := widgetRecipes()
	for _, recipe := range recipes {
		var widget map[string]any
		text := recipeVariablePattern.ReplaceAllString(recipe.widget, "VAR__$1")
		if err := yaml.Unmarshal([]byte(text), &widget); err != nil {
			var list []map[string]any
			if err := yaml.Unmarshal([]byte(text), &list); err != nil || len(list) != 1 {
				t.Fatalf("%s: %v", recipe.Slug, err)
			}
			widget = list[0]
		}
		template, _ := widget["template"].(string)
		// Allowed only as a request header built inside the template, which is never printed.
		for _, line := range strings.Split(template, "\n") {
			for _, v := range recipe.Variables {
				if v.Secret && strings.Contains(line, "VAR__"+v.Name) && !strings.Contains(line, "withHeader") {
					t.Errorf("%s: secret %s is used in the template outside withHeader: %s", recipe.Slug, v.Name, strings.TrimSpace(line))
				}
			}
		}
	}
}

func TestRecipeValuesStayInsideTheirScalar(t *testing.T) {
	app, _ := newSettingsTestApp(t)
	status, resp := addRecipe(t, app, "gotify-notifications", map[string]string{
		"SERVER_ADDRESS":      "http://gotify:8070",
		"GOTIFY_CLIENT_TOKEN": "k: v ] , evil: true",
	})
	if status != 200 {
		t.Fatalf("%d %s", status, resp.Error)
	}
	encoded, _ := json.Marshal(resp.Widget)
	if strings.Contains(string(encoded), `"k":"evil"`) {
		t.Error("a value added a key to the widget")
	}
	if !strings.Contains(string(encoded), "http://gotify:8070") || !strings.Contains(string(encoded), "k: v ] , evil: true") {
		t.Errorf("values not filled in as text: %s", encoded)
	}

	for name, value := range map[string]string{"quote": `x" }}{{ .`, "tag": "<img src=x>", "action": "{{ printf 1 }}", "newline": "a\nb"} {
		if status, _ := addRecipe(t, app, "gotify-notifications", map[string]string{"SERVER_ADDRESS": "http://gotify:8070", "GOTIFY_CLIENT_TOKEN": value}); status != 400 {
			t.Errorf("%s: status %d, want 400", name, status)
		}
	}
	if status, _ := addRecipe(t, app, "gotify-notifications", map[string]string{"SERVER_ADDRESS": "http://gotify:8070"}); status != 400 {
		t.Errorf("missing value: status %d, want 400", status)
	}
	if status, _ := addRecipe(t, app, "../config", nil); status != 404 {
		t.Errorf("unknown recipe: status %d, want 404", status)
	}
}

func TestBuilderListsRecipesWithoutTheirYAML(t *testing.T) {
	app, _ := newSettingsTestApp(t)
	w := httptest.NewRecorder()
	app.handleSettingsBuilderGet(w, httptest.NewRequest("GET", "/", nil), &settingsEditor{Name: "alice"})
	var loaded builderResponse
	if err := json.Unmarshal(w.Body.Bytes(), &loaded); err != nil {
		t.Fatal(err)
	}
	if len(loaded.Recipes) != 24 {
		t.Fatalf("recipes = %d", len(loaded.Recipes))
	}
	if strings.Contains(w.Body.String(), "type: custom-api") {
		t.Error("the response carries recipe YAML")
	}
}

func recipeTestString(s string) *string { return &s }

func TestCommentedOutRecipeVariablesAreNotAskedFor(t *testing.T) {
	recipe, err := findRecipe("beszel-server-stats")
	if err != nil || recipe == nil {
		t.Fatal(err)
	}
	for _, v := range recipe.Variables {
		if v.Name == "BESZEL_PASSWORD" || v.Name == "BESZEL_EMAIL" {
			t.Errorf("%s is only in a comment but is asked for", v.Name)
		}
	}
}
