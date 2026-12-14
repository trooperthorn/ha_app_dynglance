package nuglance

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/trooperthorn/ha_app_nuglance/pkg/sysinfo"
	"gopkg.in/yaml.v3"
)

const nodeExporterMetrics = `node_uname_info{nodename="nas",sysname="Linux"} 1
node_filesystem_size_bytes{fstype="ext4",mountpoint="/"} 1.073741824e+11
node_filesystem_free_bytes{fstype="ext4",mountpoint="/"} 5.36870912e+10
node_filesystem_avail_bytes{fstype="ext4",mountpoint="/"} 5.36870912e+10
`

func TestNodeExporterServer(t *testing.T) {
	var queries []string
	var gotHeader string
	rejectFilter := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		gotHeader = r.Header.Get("CF-Access-Client-Id")
		if r.URL.Path != "/metrics" {
			http.NotFound(w, r)
			return
		}
		if rejectFilter && r.URL.Query().Has("collect[]") {
			http.Error(w, "collector disabled", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(nodeExporterMetrics))
	}))
	defer server.Close()

	widget := &serverStatsWidget{}
	if err := yaml.Unmarshal([]byte(`
servers:
  - type: node-exporter
    url: `+server.URL+`/metrics/
    headers:
      CF-Access-Client-Id: id
`), widget); err != nil {
		t.Fatal(err)
	}
	if err := widget.initialize(); err != nil {
		t.Fatal(err)
	}
	widget.update(context.Background())

	serv := widget.Servers[0]
	if !serv.IsReachable || serv.Info.Hostname != "nas" || len(serv.Info.Mountpoints) != 1 {
		t.Fatalf("reachable %v, info %+v", serv.IsReachable, serv.Info)
	}
	if gotHeader != "id" {
		t.Errorf("headers not sent")
	}
	if len(queries) != 2 || !strings.Contains(queries[0], "collect%5B%5D=cpu") || queries[1] != "" {
		t.Errorf("queries = %q; want the collector filter, then the full page after a 400", queries)
	}

	queries = nil
	widget.update(context.Background())
	if len(queries) != 1 || queries[0] != "" {
		t.Errorf("second update queries = %q; want the full page straight away", queries)
	}
	if html := string(widget.Render()); !strings.Contains(html, "nas") {
		t.Error("hostname not rendered")
	}
}

func TestServerStatsMountpointOrder(t *testing.T) {
	widget := &serverStatsWidget{}
	if err := yaml.Unmarshal([]byte("servers:\n  - type: local\n    mountpoint-order: size\n"), widget); err != nil {
		t.Fatal(err)
	}
	if err := widget.initialize(); err == nil || !strings.Contains(err.Error(), "mountpoint-order") {
		t.Errorf("initialize = %v; want a mountpoint-order error", err)
	}

	// The second disk bar shows the second fullest disk, whatever order the list is in.
	serv := serverStatsRequest{Info: &sysinfo.SystemInfo{Mountpoints: []sysinfo.MountpointInfo{
		{Path: "/a", UsedPercent: 20}, {Path: "/b", UsedPercent: 90}, {Path: "/c", UsedPercent: 60},
	}}}
	if got := serv.SecondFullestDiskPercent(); got != 60 {
		t.Errorf("second fullest = %d, want 60", got)
	}
}

func TestRemoteAgentMountpointsFollowTheRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"hostname":"remote","mountpoints":[{"path":"/b","used_percent":90},{"path":"/a","used_percent":10},{"path":"/tmp","used_percent":50}]}`))
	}))
	defer server.Close()

	hide := true
	info, err := fetchRemoteServerInfo(&serverStatsRequest{
		URL:     server.URL,
		Timeout: durationField(time.Second),
		SystemInfoRequest: &sysinfo.SystemInfoRequest{
			MountpointOrder: "path",
			Mountpoints:     map[string]sysinfo.MointpointRequest{"/tmp": {Hide: &hide}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Mountpoints) != 2 || info.Mountpoints[0].Path != "/a" {
		t.Errorf("mountpoints = %+v", info.Mountpoints)
	}
}
