package dynglance

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// Shapes from the Glances REST API page: flat objects with a _levels key, and fs and sensors
// wrapped in {"_key", "data": [...]} in v5. Older versions answer fs and sensors with a bare list.
var glancesV5 = map[string]string{
	"system":  `{"_levels":{},"hostname":"nas","os_name":"Linux","platform":"64bit","hr_name":"Ubuntu 26.04 64bit / Linux 7.0.0-44-generic"}`,
	"load":    `{"_levels":{},"cpucore":4,"min1":2.0,"min5":1.5,"min15":1.0}`,
	"mem":     `{"_levels":{},"total":8589934592,"used":4294967296,"available":4294967296,"percent":50.0}`,
	"memswap": `{"total":2147483648,"used":536870912,"free":1610612736,"percent":25.0}`,
	"fs":      `{"_key":"mnt_point","_levels":{},"data":[{"mnt_point":"/","device_name":"/dev/sda1","fs_type":"ext4","size":107374182400,"used":53687091200,"free":53687091200,"percent":50.0},{"mnt_point":"/boot/efi","device_name":"/dev/sda2","fs_type":"vfat","size":536870912,"used":5368709,"free":531502203,"percent":1.0}]}`,
	"uptime":  `{"_levels":{},"seconds":3600,"time_since_update":1.3}`,
	"sensors": `{"_key":"label","data":[{"label":"Package id 0","type":"temperature_core","unit":"C","value":55},{"label":"Ambient (mean)","type":"temperature_core","unit":"C","value":36}]}`,
}

func newGlancesTestServer(t *testing.T, version string, responses map[string]string, wantAuth bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prefix := "/api/" + version + "/"
		if !strings.HasPrefix(r.URL.Path, prefix) {
			http.NotFound(w, r)
			return
		}
		if wantAuth {
			if user, pass, ok := r.BasicAuth(); !ok || user != "glances" || pass != "secret" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		body, ok := responses[strings.TrimPrefix(r.URL.Path, prefix)]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(body))
	}))
}

func glancesTestServer(t *testing.T, config string) *serverStatsWidget {
	t.Helper()
	var widget serverStatsWidget
	if err := yaml.Unmarshal([]byte(config), &widget); err != nil {
		t.Fatal(err)
	}
	if err := widget.initialize(); err != nil {
		t.Fatal(err)
	}
	return &widget
}

func TestGlancesServerV5(t *testing.T) {
	server := newGlancesTestServer(t, "5", glancesV5, true)
	defer server.Close()

	widget := glancesTestServer(t, "servers:\n  - type: glances\n    url: "+server.URL+"\n    password: secret\n    cpu-temp-sensor: Package id 0\n    mountpoints:\n      /boot/efi:\n        hide: true\n")
	info, err := fetchGlancesInfo(&widget.Servers[0])
	if err != nil {
		t.Fatal(err)
	}
	if info.Hostname != "nas" || info.Platform != "Ubuntu 26.04 64bit / Linux 7.0.0-44-generic" || !info.HostInfoIsAvailable {
		t.Errorf("host = %q %q %v", info.Hostname, info.Platform, info.HostInfoIsAvailable)
	}
	if since := time.Since(info.BootTime.Time); since < 59*time.Minute || since > 61*time.Minute {
		t.Errorf("boot time %v ago, want about an hour", since)
	}
	if !info.CPU.LoadIsAvailable || info.CPU.Load1Percent != 50 || info.CPU.Load15Percent != 25 {
		t.Errorf("load = %+v", info.CPU)
	}
	if !info.CPU.TemperatureIsAvailable || info.CPU.TemperatureC != 55 {
		t.Errorf("temperature = %+v", info.CPU)
	}
	if info.Memory.TotalMB != 8192 || info.Memory.UsedMB != 4096 || info.Memory.UsedPercent != 50 {
		t.Errorf("memory = %+v", info.Memory)
	}
	if !info.Memory.SwapIsAvailable || info.Memory.SwapUsedPercent != 25 {
		t.Errorf("swap = %+v", info.Memory)
	}
	if len(info.Mountpoints) != 1 || info.Mountpoints[0].Path != "/" || info.Mountpoints[0].UsedPercent != 50 {
		t.Errorf("mountpoints = %+v, want / only", info.Mountpoints)
	}

	widget.Servers[0].Password = "wrong"
	if _, err := fetchGlancesInfo(&widget.Servers[0]); err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("wrong password error = %v", err)
	}
}

func TestGlancesServerFallsBackToV4(t *testing.T) {
	v4 := map[string]string{}
	for k, v := range glancesV5 {
		v4[k] = v
	}
	v4["fs"] = `[{"mnt_point":"/","device_name":"/dev/sda1","fs_type":"ext4","size":107374182400,"used":53687091200,"free":53687091200,"percent":50.0}]`
	v4["uptime"] = `"1:00:00"`
	v4["sensors"] = `[]`
	server := newGlancesTestServer(t, "4", v4, false)
	defer server.Close()

	widget := glancesTestServer(t, "servers:\n  - type: glances\n    url: "+server.URL+"/\n")
	info, err := fetchGlancesInfo(&widget.Servers[0])
	if err != nil {
		t.Fatal(err)
	}
	if info.Hostname != "nas" || len(info.Mountpoints) != 1 || info.HostInfoIsAvailable {
		t.Errorf("info = %+v, want hostname, one mountpoint and no boot time from a text uptime", info)
	}
	if widget.Servers[0].glancesAPI != "4" {
		t.Errorf("api = %q, want 4 remembered", widget.Servers[0].glancesAPI)
	}
}

func TestGlancesUnknownSensorNamesTheOthers(t *testing.T) {
	server := newGlancesTestServer(t, "5", glancesV5, false)
	defer server.Close()

	widget := glancesTestServer(t, "servers:\n  - type: glances\n    url: "+server.URL+"\n    cpu-temp-sensor: cpu\n")
	info, err := fetchGlancesInfo(&widget.Servers[0])
	if err != nil {
		t.Fatal(err)
	}
	if info.CPU.TemperatureIsAvailable {
		t.Error("temperature shown for a sensor that doesn't exist")
	}
}
