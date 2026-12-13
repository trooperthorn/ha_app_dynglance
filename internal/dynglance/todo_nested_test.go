package dynglance

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// A server-side to-do nested in a group or split-column must get a database and its API routes.
func TestNestedServerTodoIsSaved(t *testing.T) {
	cases := map[string]string{
		"group": `
          - type: group
            widgets:
              - type: to-do
                storage: server
                id: nested`,
		"split-column": `
          - type: split-column
            widgets:
              - type: to-do
                storage: server
                id: nested`,
	}

	for name, widgetsYAML := range cases {
		t.Run(name, func(t *testing.T) {
			dbPath := filepath.ToSlash(filepath.Join(t.TempDir(), "todo.db"))
			cfg, err := newConfigFromYAML([]byte(`
server:
  db-path: ` + dbPath + `
pages:
  - name: Home
    columns:
      - size: full
        widgets:` + widgetsYAML + `
`))
			if err != nil {
				t.Fatalf("config: %v", err)
			}
			app, err := newApplication(cfg)
			if err != nil {
				t.Fatalf("application: %v", err)
			}
			if app.todoStorage == nil {
				t.Fatal("no todo storage opened for a nested server-side to-do")
			}
			t.Cleanup(func() {
				if app.todoStorage.db != nil {
					app.todoStorage.db.Close()
				}
			})

			r := httptest.NewRequest(http.MethodPut, "/api/todo/nested", strings.NewReader(`[{"text":"milk","checked":false}]`))
			r.SetPathValue("listID", "nested")
			w := httptest.NewRecorder()
			app.handleTodoSave(w, r)
			if w.Code != http.StatusNoContent {
				t.Fatalf("save status = %d, body %q", w.Code, w.Body.String())
			}

			r = httptest.NewRequest(http.MethodGet, "/api/todo/nested", nil)
			r.SetPathValue("listID", "nested")
			w = httptest.NewRecorder()
			app.handleTodoLoad(w, r)
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "milk") {
				t.Fatalf("load status = %d, body %q", w.Code, w.Body.String())
			}
		})
	}
}
