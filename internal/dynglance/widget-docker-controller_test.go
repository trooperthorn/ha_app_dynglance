package dynglance

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
)

func TestDockerControllerRemoteSource(t *testing.T) {
	containerID := strings.Repeat("b", 64)

	var mu sync.Mutex
	var actions []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/containers/json":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Id": containerID, "Names": []string{"/web"}, "Image": "nginx:latest", "State": "running", "Status": "Up 2 minutes (unhealthy)"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/images/json":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Id": "sha256:" + strings.Repeat("c", 64), "RepoTags": []string{"nginx:latest"}, "Size": 1 << 20},
			})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/containers/"):
			mu.Lock()
			actions = append(actions, r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	for _, source := range []string{server.URL, strings.Replace(server.URL, "http://", "tcp://", 1)} {
		t.Run(source, func(t *testing.T) {
			widget := &dockerControllerWidget{SockPath: source}
			if err := widget.initialize(); err != nil {
				t.Fatalf("initialize() returned an error: %v", err)
			}

			widget.update(t.Context())
			if widget.Error != nil {
				t.Fatalf("update() set an error: %v", widget.Error)
			}
			if len(widget.Containers) != 1 || widget.Containers[0].Name != "web" {
				t.Fatalf("expected one container named web, got %+v", widget.Containers)
			}
			if widget.Containers[0].StateIcon != dockerContainerStateIconWarn {
				t.Errorf("unhealthy container state icon = %q, want %q", widget.Containers[0].StateIcon, dockerContainerStateIconWarn)
			}
			if len(widget.Images) != 1 {
				t.Fatalf("expected one image, got %+v", widget.Images)
			}

			request := httptest.NewRequest(http.MethodPost, "/", nil)
			request.SetPathValue("action", "containers/"+containerID[:12]+"/restart")
			recorder := httptest.NewRecorder()
			widget.handleRequest(recorder, request)
			if recorder.Code != http.StatusNoContent {
				t.Fatalf("restart returned %d: %s", recorder.Code, recorder.Body.String())
			}
		})
	}

	mu.Lock()
	defer mu.Unlock()
	if len(actions) != 2 || actions[0] != "/containers/"+containerID[:12]+"/restart" {
		t.Errorf("expected two restart requests at the remote source, got %v", actions)
	}
}

func TestDockerControllerRejectsBadRemoteSource(t *testing.T) {
	widget := &dockerControllerWidget{SockPath: "tcp://"}
	if err := widget.initialize(); err != nil {
		t.Fatalf("initialize() returned an error: %v", err)
	}

	widget.update(t.Context())
	if widget.Error == nil {
		t.Fatal("expected update() to report an error for a source without a host")
	}

	request := httptest.NewRequest(http.MethodPost, "/", nil)
	request.SetPathValue("action", "containers/"+strings.Repeat("b", 12)+"/stop")
	recorder := httptest.NewRecorder()
	widget.handleRequest(recorder, request)
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 for an unusable source, got %d", recorder.Code)
	}
}

func TestDockerControllerTemplateRendersStartingIcon(t *testing.T) {
	widget := &dockerControllerWidget{Show: "containers"}
	widget.ContentAvailable = true
	widget.Containers = []dockerCtrlContainer{{ID: "abc", Name: "web", State: "running", StateIcon: dockerContainerStateIconStarting}}

	html := string(widget.Render())
	greyTriangle := regexp.MustCompile(`fill="var\(--color-text-base\)"[^>]*>\s*<path[^>]*d="M8\.485 2\.495`)
	if !greyTriangle.MatchString(html) {
		t.Fatalf("expected the starting state to render the grey warning triangle:\n%s", html)
	}
}
