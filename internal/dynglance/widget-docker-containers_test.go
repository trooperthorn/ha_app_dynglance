package dynglance

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDockerContainersRemoteSourceURL(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   string
	}{
		{
			name:   "IPv4 address",
			source: "tcp://127.0.0.1:2375",
			want:   "http://127.0.0.1:2375",
		},
		{
			name:   "hostname",
			source: "tcp://docker.example.com:2375",
			want:   "http://docker.example.com:2375",
		},
		{
			name:   "IPv6 address",
			source: "tcp://[::1]:2375",
			want:   "http://[::1]:2375",
		},
		{
			name:   "http without port",
			source: "http://docker-proxy",
			want:   "http://docker-proxy:80",
		},
		{
			name:   "https keeps its scheme and defaults to 443",
			source: "https://docker.example.com",
			want:   "https://docker.example.com:443",
		},
		{
			name:   "https with port",
			source: "https://docker.example.com:2376",
			want:   "https://docker.example.com:2376",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := dockerContainersRemoteSourceURL(tt.source)
			if err != nil {
				t.Fatalf("dockerContainersRemoteSourceURL() returned an error: %v", err)
			}

			if got != tt.want {
				t.Errorf("dockerContainersRemoteSourceURL() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDockerContainersRemoteSourceURLRejectsMissingHost(t *testing.T) {
	if got, err := dockerContainersRemoteSourceURL("tcp://"); err == nil {
		t.Fatalf("expected an error for a source without a host, got %q", got)
	}
}

func TestNewDockerAPIClientSelectsTransport(t *testing.T) {
	tests := []struct {
		source  string
		baseURL string
	}{
		{"/var/run/docker.sock", "http://docker"},
		{"tcp://docker-proxy:2375", "http://docker-proxy:2375"},
		{"http://docker-proxy:2375", "http://docker-proxy:2375"},
		{"https://docker.example.com", "https://docker.example.com:443"},
	}

	for _, tt := range tests {
		_, baseURL, err := newDockerAPIClient(tt.source)
		if err != nil {
			t.Fatalf("newDockerAPIClient(%q) returned an error: %v", tt.source, err)
		}
		if baseURL != tt.baseURL {
			t.Errorf("newDockerAPIClient(%q) base URL = %q, want %q", tt.source, baseURL, tt.baseURL)
		}
	}
}

func TestDockerContainerStateToStateIconHealth(t *testing.T) {
	tests := []struct {
		state  string
		status string
		want   string
	}{
		{"running", "Up 3 hours", dockerContainerStateIconOK},
		{"running", "Up 3 hours (healthy)", dockerContainerStateIconOK},
		{"running", "Up 3 hours (unhealthy)", dockerContainerStateIconWarn},
		{"running", "Up 10 seconds (health: starting)", dockerContainerStateIconStarting},
		{"Running", "Up 3 hours (Unhealthy)", dockerContainerStateIconWarn},
		{"paused", "Up 3 hours (Paused)", dockerContainerStateIconPaused},
		{"exited", "Exited (1) 2 minutes ago", dockerContainerStateIconWarn},
		{"dead", "Dead", dockerContainerStateIconWarn},
		{"created", "Created", dockerContainerStateIconOther},
	}

	for _, tt := range tests {
		if got := dockerContainerStateToStateIcon(tt.state, tt.status); got != tt.want {
			t.Errorf("dockerContainerStateToStateIcon(%q, %q) = %q, want %q", tt.state, tt.status, got, tt.want)
		}
	}
}

func newDockerAPITestServer(t *testing.T, containers []map[string]any) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/containers/json" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(containers)
	}))
	t.Cleanup(server.Close)

	return server
}

func dockerTestContainer(name, state, status string, labels map[string]string) map[string]any {
	return map[string]any{
		"Id":     strings.Repeat("a", 64),
		"Names":  []string{"/" + name},
		"Image":  name + ":latest",
		"State":  state,
		"Status": status,
		"Labels": labels,
	}
}

func TestFetchDockerContainersHealthAndParentPropagation(t *testing.T) {
	server := newDockerAPITestServer(t, []map[string]any{
		dockerTestContainer("sick", "running", "Up 1 hour (unhealthy)", nil),
		dockerTestContainer("booting", "running", "Up 5 seconds (health: starting)", nil),
		dockerTestContainer("app", "running", "Up 1 hour (healthy)", map[string]string{"dynglance.id": "app"}),
		dockerTestContainer("app-db", "running", "Up 5 seconds (health: starting)", map[string]string{"dynglance.parent": "app"}),
		dockerTestContainer("stack", "running", "Up 1 hour", map[string]string{"dynglance.id": "stack"}),
		dockerTestContainer("stack-db", "running", "Up 1 hour (unhealthy)", map[string]string{"dynglance.parent": "stack"}),
		dockerTestContainer("stack-cache", "running", "Up 5 seconds (health: starting)", map[string]string{"dynglance.parent": "stack"}),
		dockerTestContainer("down", "exited", "Exited (1) 2 minutes ago", map[string]string{"dynglance.id": "down"}),
		dockerTestContainer("down-db", "running", "Up 5 seconds (health: starting)", map[string]string{"dynglance.parent": "down"}),
		dockerTestContainer("nap", "paused", "Up 1 hour (Paused)", map[string]string{"dynglance.id": "nap"}),
		dockerTestContainer("nap-db", "running", "Up 5 seconds (health: starting)", map[string]string{"dynglance.parent": "nap"}),
	})

	containers, err := fetchDockerContainers(dockerSource{Address: server.URL}, false, "", false, false, nil)
	if err != nil {
		t.Fatalf("fetchDockerContainers() returned an error: %v", err)
	}

	got := map[string]string{}
	for _, c := range containers {
		got[c.Name] = c.StateIcon
	}

	want := map[string]string{
		"sick":    dockerContainerStateIconWarn,
		"booting": dockerContainerStateIconStarting,
		"app":     dockerContainerStateIconStarting,
		"stack":   dockerContainerStateIconWarn,
		"down":    dockerContainerStateIconWarn,
		"nap":     dockerContainerStateIconPaused,
	}
	for name, icon := range want {
		if got[name] != icon {
			t.Errorf("container %q state icon = %q, want %q (all: %v)", name, got[name], icon, got)
		}
	}

	containers.sortByStateIconThenName()
	if containers[0].StateIcon != dockerContainerStateIconWarn || containers[len(containers)-1].StateIcon != dockerContainerStateIconPaused {
		t.Errorf("expected errors first and paused last among these, got %v", containers)
	}
}

func TestFetchDockerContainersDropsUnsafeLinks(t *testing.T) {
	server := newDockerAPITestServer(t, []map[string]any{
		dockerTestContainer("js", "running", "Up", map[string]string{"dynglance.url": "javascript:alert(1)"}),
		dockerTestContainer("js-upper", "running", "Up", map[string]string{"glance.url": " JavaScript:alert(1)"}),
		dockerTestContainer("data", "running", "Up", map[string]string{"dynacat.url": "data:text/html,<script>alert(1)</script>"}),
		dockerTestContainer("vbscript", "running", "Up", map[string]string{"dynglance.url": "vbscript:msgbox(1)"}),
		dockerTestContainer("https", "running", "Up", map[string]string{"dynglance.url": "https://jellyfin.example.com"}),
		dockerTestContainer("http", "running", "Up", map[string]string{"dynglance.url": "http://192.168.1.10:8096/web"}),
		dockerTestContainer("relative", "running", "Up", map[string]string{"dynglance.url": "/media"}),
	})

	containers, err := fetchDockerContainers(dockerSource{Address: server.URL}, false, "", false, false, nil)
	if err != nil {
		t.Fatalf("fetchDockerContainers() returned an error: %v", err)
	}

	got := map[string]string{}
	for _, c := range containers {
		got[c.Name] = c.URL
	}

	want := map[string]string{
		"js":       "",
		"js-upper": "",
		"data":     "",
		"vbscript": "",
		"https":    "https://jellyfin.example.com",
		"http":     "http://192.168.1.10:8096/web",
		"relative": "/media",
	}
	for name, url := range want {
		if got[name] != url {
			t.Errorf("container %q URL = %q, want %q", name, got[name], url)
		}
	}
}

func TestDockerContainersTemplateEscapesUnsafeLink(t *testing.T) {
	widget := &dockerContainersWidget{}
	widget.ContentAvailable = true
	widget.Containers = dockerContainerList{{Name: "x", URL: "javascript:alert(1)", StateIcon: dockerContainerStateIconStarting}}

	html := string(widget.Render())
	if strings.Contains(html, "javascript:") {
		t.Fatalf("rendered template contains a javascript: link:\n%s", html)
	}
	if !strings.Contains(html, "var(--color-text-base)") || !strings.Contains(html, "M8.485 2.495") {
		t.Fatalf("expected the starting state to render the warning triangle:\n%s", html)
	}
}
