package dynglance

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestDockerContainersThroughPortainer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/portainer/api/endpoints/3/docker/containers/json" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("X-API-Key") != "ptr_key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("all") != "true" {
			http.Error(w, "want all=true", http.StatusBadRequest)
			return
		}
		w.Write([]byte(`[{"Names":["/jellyfin"],"Image":"jellyfin/jellyfin","State":"running","Status":"Up 2 hours","Labels":{}}]`))
	}))
	defer server.Close()

	var widget dockerContainersWidget
	config := "portainer:\n  url: " + server.URL + "/portainer/\n  api-key: ptr_key\n  environment: 3\n"
	if err := yaml.Unmarshal([]byte(config), &widget); err != nil {
		t.Fatal(err)
	}
	if err := widget.initialize(); err != nil {
		t.Fatal(err)
	}
	containers, err := fetchDockerContainers(widget.source(), false, "", false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(containers) != 1 || containers[0].Name != "jellyfin" {
		t.Fatalf("containers = %+v", containers)
	}

	widget.Portainer.APIKey = "wrong"
	if _, err := fetchDockerContainers(widget.source(), false, "", false, false, nil); err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("wrong key error = %v, want the 401", err)
	}
}

func TestDockerPortainerOptionRules(t *testing.T) {
	cases := map[string]string{
		"no api key":         "portainer:\n  url: http://p:9000\n  environment: 1\n",
		"no environment":     "portainer:\n  url: http://p:9000\n  api-key: k\n",
		"not http":           "portainer:\n  url: ftp://p\n  api-key: k\n  environment: 1\n",
		"with sock-path too": "sock-path: /var/run/docker.sock\nportainer:\n  url: http://p:9000\n  api-key: k\n  environment: 1\n",
	}
	for name, config := range cases {
		var widget dockerContainersWidget
		if err := yaml.Unmarshal([]byte(config), &widget); err != nil {
			t.Fatal(err)
		}
		if err := widget.initialize(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
