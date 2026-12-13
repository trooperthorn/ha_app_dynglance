package sysinfo

import (
	"strings"
	"testing"
)

const nodeExporterSample = `# HELP node_boot_time_seconds Node boot time, in unixtime.
# TYPE node_boot_time_seconds gauge
node_boot_time_seconds 1.7e+09
node_cpu_seconds_total{cpu="0",mode="idle"} 100
node_cpu_seconds_total{cpu="0",mode="user"} 10
node_cpu_seconds_total{cpu="1",mode="idle"} 100
node_load1 1
node_load15 0.5
node_memory_MemTotal_bytes 8.589934592e+09
node_memory_MemAvailable_bytes 2.147483648e+09
node_memory_SwapTotal_bytes 1.073741824e+09
node_memory_SwapFree_bytes 1.073741824e+09
node_uname_info{domainname="(none)",machine="x86_64",nodename="nas",release="6.1",sysname="Linux",version="#1"} 1
node_os_info{id="debian",name="Debian GNU/Linux"} 1
node_hwmon_chip_names{chip="pci0000:00_0000:00:18_3",chip_name="k10temp"} 1
node_hwmon_sensor_label{chip="pci0000:00_0000:00:18_3",label="Tctl",sensor="temp1"} 1
node_hwmon_temp_celsius{chip="pci0000:00_0000:00:18_3",sensor="temp1"} 52.5
node_filesystem_size_bytes{device="/dev/sda1",fstype="ext4",mountpoint="/"} 1.073741824e+11
node_filesystem_free_bytes{device="/dev/sda1",fstype="ext4",mountpoint="/"} 5.36870912e+10
node_filesystem_avail_bytes{device="/dev/sda1",fstype="ext4",mountpoint="/"} 5.36870912e+10
node_filesystem_size_bytes{device="/dev/sdb1",fstype="ext4",mountpoint="/mnt/a \"quoted\""} 1.073741824e+11
node_filesystem_free_bytes{device="/dev/sdb1",fstype="ext4",mountpoint="/mnt/a \"quoted\""} 1.073741824e+10
node_filesystem_avail_bytes{device="/dev/sdb1",fstype="ext4",mountpoint="/mnt/a \"quoted\""} 1.073741824e+10
node_filesystem_size_bytes{device="tmpfs",fstype="tmpfs",mountpoint="/run"} 1e+08
node_filesystem_free_bytes{device="tmpfs",fstype="tmpfs",mountpoint="/run"} 1e+08
node_filesystem_avail_bytes{device="tmpfs",fstype="tmpfs",mountpoint="/run"} 1e+08
node_network_receive_bytes_total{device="eth0"} 123
`

func TestParseNodeExporter(t *testing.T) {
	info, errs := ParseNodeExporter(strings.NewReader(nodeExporterSample), nil)
	if len(errs) != 0 {
		t.Fatal(errs)
	}

	if info.Hostname != "nas" || info.Platform != "debian" || !info.HostInfoIsAvailable {
		t.Errorf("host = %q %q %v", info.Hostname, info.Platform, info.HostInfoIsAvailable)
	}
	if !info.CPU.LoadIsAvailable || info.CPU.Load1Percent != 50 || info.CPU.Load15Percent != 25 {
		t.Errorf("load = %+v", info.CPU)
	}
	if !info.CPU.TemperatureIsAvailable || info.CPU.TemperatureC != 52 {
		t.Errorf("temperature = %+v", info.CPU)
	}
	if info.Memory.TotalMB != 8192 || info.Memory.UsedMB != 6144 || info.Memory.UsedPercent != 75 || info.Memory.SwapUsedPercent != 0 {
		t.Errorf("memory = %+v", info.Memory)
	}

	var paths []string
	for _, mp := range info.Mountpoints {
		paths = append(paths, mp.Path)
	}
	if got := strings.Join(paths, ","); got != `/mnt/a "quoted",/` {
		t.Errorf("mountpoints by usage = %s, want the fuller one first and no tmpfs", got)
	}
}

func TestParseNodeExporterUsesTheRequest(t *testing.T) {
	hide := true
	info, errs := ParseNodeExporter(strings.NewReader(nodeExporterSample), &SystemInfoRequest{
		CPUTempSensor:   "k10temp_tctl",
		MountpointOrder: "path",
		Mountpoints: map[string]MointpointRequest{
			"/run":            {Name: "Run"},
			`/mnt/a "quoted"`: {Hide: &hide},
		},
	})
	if len(errs) != 0 || !info.CPU.TemperatureIsAvailable {
		t.Fatalf("errs %v, temperature %+v", errs, info.CPU)
	}
	if len(info.Mountpoints) != 2 || info.Mountpoints[0].Path != "/" || info.Mountpoints[1].Name != "Run" {
		t.Errorf("mountpoints = %+v; want / then the listed tmpfs, and the hidden one left out", info.Mountpoints)
	}

	_, errs = ParseNodeExporter(strings.NewReader(nodeExporterSample), &SystemInfoRequest{CPUTempSensor: "coretemp"})
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "k10temp_tctl") {
		t.Errorf("missing sensor errors = %v; want one naming the available sensors", errs)
	}
}

func TestApplyMountpointRequest(t *testing.T) {
	hide := true
	info := &SystemInfo{Mountpoints: []MountpointInfo{
		{Path: "/b", UsedPercent: 10},
		{Path: "/a", UsedPercent: 90},
		{Path: "/c", UsedPercent: 50},
	}}
	info.ApplyMountpointRequest(&SystemInfoRequest{
		MountpointOrder: "name",
		Mountpoints:     map[string]MointpointRequest{"/c": {Hide: &hide}, "/b": {Name: "Archive"}},
	})
	if len(info.Mountpoints) != 2 || info.Mountpoints[0].Path != "/a" || info.Mountpoints[1].Name != "Archive" {
		t.Errorf("mountpoints = %+v", info.Mountpoints)
	}
}
