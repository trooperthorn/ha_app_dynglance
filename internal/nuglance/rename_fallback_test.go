package nuglance

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveConfigPathFallsBackToDynGlance(t *testing.T) {
	dir := t.TempDir()
	primary := filepath.Join(dir, "nuglance.yml")
	for _, name := range []string{"dynglance.yml", "dynacat.yml"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("pages: []\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := resolveConfigPath(primary); got != filepath.Join(dir, "dynglance.yml") {
		t.Errorf("got %q, want dynglance.yml before older names", got)
	}
	if err := os.WriteFile(primary, []byte("pages: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := resolveConfigPath(primary); got != primary {
		t.Errorf("got %q, want nuglance.yml once it exists", got)
	}
}

func TestDockerLabelsFallBackToDynGlance(t *testing.T) {
	labels := dockerContainerLabels{"dynglance.name": "old", "glance.name": "older"}
	if got := labels.getOrDefault(dockerContainerLabelName, ""); got != "old" {
		t.Errorf("got %q, want the dynglance.name label", got)
	}
	labels["nuglance.name"] = "new"
	if got := labels.getOrDefault(dockerContainerLabelName, ""); got != "new" {
		t.Errorf("got %q, want the nuglance.name label first", got)
	}
}

func TestDefaultTodoDBPathKeepsDynGlanceFile(t *testing.T) {
	dir := t.TempDir()
	if got := defaultTodoDBPath(dir); got != filepath.Join(dir, "nuglance.db") {
		t.Errorf("fresh: got %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "dynglance.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := defaultTodoDBPath(dir); got != filepath.Join(dir, "dynglance.db") {
		t.Errorf("with only the old file: got %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "nuglance.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := defaultTodoDBPath(dir); got != filepath.Join(dir, "nuglance.db") {
		t.Errorf("with both: got %q", got)
	}
}
