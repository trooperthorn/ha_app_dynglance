package sysinfo

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/sensors"
)

type timestampJSON struct {
	time.Time
}

func (t timestampJSON) MarshalJSON() ([]byte, error) {
	return []byte(strconv.FormatInt(t.Unix(), 10)), nil
}

func (t *timestampJSON) UnmarshalJSON(data []byte) error {
	i, err := strconv.ParseInt(string(data), 10, 64)
	if err != nil {
		return err
	}

	t.Time = time.Unix(i, 0)
	return nil
}

type SystemInfo struct {
	HostInfoIsAvailable bool          `json:"host_info_is_available"`
	BootTime            timestampJSON `json:"boot_time"`
	Hostname            string        `json:"hostname"`
	Platform            string        `json:"platform"`

	CPU struct {
		LoadIsAvailable bool  `json:"load_is_available"`
		Load1Percent    uint8 `json:"load1_percent"`
		Load15Percent   uint8 `json:"load15_percent"`

		TemperatureIsAvailable bool  `json:"temperature_is_available"`
		TemperatureC           uint8 `json:"temperature_c"`
	} `json:"cpu"`

	Memory struct {
		IsAvailable bool   `json:"memory_is_available"`
		TotalMB     uint64 `json:"total_mb"`
		UsedMB      uint64 `json:"used_mb"`
		UsedPercent uint8  `json:"used_percent"`

		SwapIsAvailable bool   `json:"swap_is_available"`
		SwapTotalMB     uint64 `json:"swap_total_mb"`
		SwapUsedMB      uint64 `json:"swap_used_mb"`
		SwapUsedPercent uint8  `json:"swap_used_percent"`
	} `json:"memory"`

	Mountpoints []MountpointInfo `json:"mountpoints"`
}

type MountpointInfo struct {
	Path        string `json:"path"`
	Name        string `json:"name"`
	TotalMB     uint64 `json:"total_mb"`
	UsedMB      uint64 `json:"used_mb"`
	UsedPercent uint8  `json:"used_percent"`
}

func (mp MountpointInfo) displayName() string {
	if mp.Name != "" {
		return mp.Name
	}

	return mp.Path
}

type SystemInfoRequest struct {
	CPUTempSensor            string                       `yaml:"cpu-temp-sensor"`
	HideMountpointsByDefault bool                         `yaml:"hide-mountpoints-by-default"`
	MountpointOrder          string                       `yaml:"mountpoint-order"`
	Mountpoints              map[string]MointpointRequest `yaml:"mountpoints"`
}

type MointpointRequest struct {
	Name string `yaml:"name"`
	Hide *bool  `yaml:"hide"`
}

// Currently caches hostname indefinitely which isn't ideal
// Potential issue with caching boot time as it may not initially get reported correctly:
// https://github.com/shirou/gopsutil/issues/842#issuecomment-1908972344
type cacheableHostInfo struct {
	available bool
	hostname  string
	platform  string
	bootTime  timestampJSON
}

var cachedHostInfo cacheableHostInfo

func getHostInfo() (cacheableHostInfo, error) {
	var err error
	info := cacheableHostInfo{}

	info.hostname, err = os.Hostname()
	if err != nil {
		return info, err
	}

	info.platform, _, _, err = host.PlatformInformation()
	if err != nil {
		return info, err
	}

	bootTime, err := host.BootTime()
	if err != nil {
		return info, err
	}

	info.bootTime = timestampJSON{time.Unix(int64(bootTime), 0)} // #nosec G115 -- boot-time unix seconds cannot approach int64's range
	info.available = true

	return info, nil
}

func Collect(req *SystemInfoRequest) (*SystemInfo, []error) {
	if req == nil {
		req = &SystemInfoRequest{}
	}

	var errs []error

	addErr := func(err error) {
		errs = append(errs, err)
	}

	info := &SystemInfo{
		Mountpoints: []MountpointInfo{},
	}

	applyCachedHostInfo := func() {
		info.HostInfoIsAvailable = true
		info.BootTime = cachedHostInfo.bootTime
		info.Hostname = cachedHostInfo.hostname
		info.Platform = cachedHostInfo.platform
	}

	if cachedHostInfo.available {
		applyCachedHostInfo()
	} else {
		hostInfo, err := getHostInfo()
		if err == nil {
			cachedHostInfo = hostInfo
			applyCachedHostInfo()
		} else {
			addErr(fmt.Errorf("getting host info: %v", err))
		}
	}

	coreCount, err := cpu.Counts(true)
	if err == nil {
		loadAvg, err := load.Avg()
		if err == nil {
			info.CPU.LoadIsAvailable = true
			if runtime.GOOS == "windows" {
				// Windows load values are unreliable and not divided by core count; unverified, see docs/design.md.
				info.CPU.Load1Percent = uint8(math.Min(loadAvg.Load1*100, 100))
				info.CPU.Load15Percent = uint8(math.Min(loadAvg.Load15*100, 100))
			} else {
				info.CPU.Load1Percent = uint8(math.Min((loadAvg.Load1/float64(coreCount))*100, 100))
				info.CPU.Load15Percent = uint8(math.Min((loadAvg.Load15/float64(coreCount))*100, 100))
			}
		} else {
			addErr(fmt.Errorf("getting load avg: %v", err))
		}
	} else {
		addErr(fmt.Errorf("getting core count: %v", err))
	}

	memory, err := mem.VirtualMemory()
	if err == nil {
		info.Memory.IsAvailable = true
		info.Memory.TotalMB = memory.Total / 1024 / 1024
		info.Memory.UsedMB = memory.Used / 1024 / 1024
		info.Memory.UsedPercent = uint8(math.Min(memory.UsedPercent, 100))
	} else {
		addErr(fmt.Errorf("getting memory info: %v", err))
	}

	swapMemory, err := mem.SwapMemory()
	if err == nil {
		info.Memory.SwapIsAvailable = true
		info.Memory.SwapTotalMB = swapMemory.Total / 1024 / 1024
		info.Memory.SwapUsedMB = swapMemory.Used / 1024 / 1024
		info.Memory.SwapUsedPercent = uint8(math.Min(swapMemory.UsedPercent, 100))
	} else {
		addErr(fmt.Errorf("getting swap memory info: %v", err))
	}

	// Disabled on Windows (unreliable sensor, unverified, see docs/design.md) and the BSDs (unimplemented in go-psutil).
	if runtime.GOOS != "windows" && runtime.GOOS != "openbsd" && runtime.GOOS != "netbsd" && runtime.GOOS != "freebsd" {
		sensorReadings, err := sensors.SensorsTemperatures()
		_, errIsWarning := err.(*sensors.Warnings)
		if err == nil || errIsWarning {
			if err := info.applyCPUTemp(sensorReadings, req.CPUTempSensor); err != nil {
				addErr(err)
			}
		} else {
			addErr(fmt.Errorf("getting sensor readings: %v", err))
		}
	}

	addedMountpoints := map[string]struct{}{}
	addMountpointInfo := func(requestedPath string, mpReq MointpointRequest) {
		if _, exists := addedMountpoints[requestedPath]; exists {
			return
		}

		if req.isMountpointHidden(mpReq) {
			return
		}

		usage, err := disk.Usage(requestedPath)
		if err == nil {
			totalMB := usage.Total / 1024 / 1024
			usedMB := usage.Used / 1024 / 1024
			usedPercent := uint8(math.Min(usage.UsedPercent, 100))

			// ZFS pool roots return Used=0 via statfs(2) when data is stored in child
			// datasets (e.g. TrueNAS SCALE). Override with accurate values from `zfs list`.
			if usage.Fstype == "zfs" {
				if zfsTotal, zfsUsed, zfsErr := getZFSUsage(requestedPath); zfsErr == nil {
					totalMB = zfsTotal / 1024 / 1024
					usedMB = zfsUsed / 1024 / 1024
					if zfsTotal > 0 {
						usedPercent = uint8(math.Min(float64(zfsUsed)/float64(zfsTotal)*100, 100))
					}
				}
			}

			mpInfo := MountpointInfo{
				Path:        requestedPath,
				Name:        mpReq.Name,
				TotalMB:     totalMB,
				UsedMB:      usedMB,
				UsedPercent: usedPercent,
			}

			info.Mountpoints = append(info.Mountpoints, mpInfo)
			addedMountpoints[requestedPath] = struct{}{}
		} else {
			addErr(fmt.Errorf("getting filesystem usage for %s: %v", requestedPath, err))
		}
	}

	if !req.HideMountpointsByDefault {
		filesystems, err := disk.Partitions(false)
		if err == nil {
			for _, fs := range filesystems {
				addMountpointInfo(fs.Mountpoint, req.Mountpoints[fs.Mountpoint])
			}
		} else {
			addErr(fmt.Errorf("getting filesystems: %v", err))
		}

		// Falls back to "/" when no /dev/-prefixed mountpoints are found (container overlay root); see docs/decisions.md.
		if len(addedMountpoints) == 0 {
			addMountpointInfo("/", req.Mountpoints["/"])
		}
	}

	for mountpoint, mpReq := range req.Mountpoints {
		addMountpointInfo(mountpoint, mpReq)
	}

	info.sortMountpoints(req.MountpointOrder)

	return info, errs
}

func (req *SystemInfoRequest) isMountpointHidden(mpReq MointpointRequest) bool {
	if mpReq.Hide != nil {
		return *mpReq.Hide
	}

	return req.HideMountpointsByDefault
}

// ApplyMountpointRequest applies the hide, name and order options to mountpoints that came from
// a remote agent, which reports all of them.
func (info *SystemInfo) ApplyMountpointRequest(req *SystemInfoRequest) {
	if req == nil {
		return
	}

	visible := info.Mountpoints[:0]
	for _, mp := range info.Mountpoints {
		mpReq := req.Mountpoints[mp.Path]
		if req.isMountpointHidden(mpReq) {
			continue
		}
		if mpReq.Name != "" {
			mp.Name = mpReq.Name
		}
		visible = append(visible, mp)
	}

	info.Mountpoints = visible
	info.sortMountpoints(req.MountpointOrder)
}

// sortMountpoints orders by `mountpoint-order`: usage (fullest first, the default), name or path.
func (info *SystemInfo) sortMountpoints(order string) {
	sort.Slice(info.Mountpoints, func(a, b int) bool {
		mpA, mpB := info.Mountpoints[a], info.Mountpoints[b]

		switch order {
		case "name":
			return mpA.displayName() < mpB.displayName()
		case "path":
			return mpA.Path < mpB.Path
		default:
			if mpA.UsedPercent != mpB.UsedPercent {
				return mpA.UsedPercent > mpB.UsedPercent
			}
			return mpA.Path < mpB.Path
		}
	})
}

// applyCPUTemp sets the CPU temperature from the named sensor, or the inferred one when none is named.
func (info *SystemInfo) applyCPUTemp(readings []sensors.TemperatureStat, wantSensor string) error {
	var sensor *sensors.TemperatureStat

	if wantSensor != "" {
		for i := range readings {
			if readings[i].SensorKey == wantSensor {
				sensor = &readings[i]
				break
			}
		}
		if sensor == nil {
			return fmt.Errorf("CPU temperature sensor %s not found, available sensors: %s", wantSensor, strings.Join(sensorKeys(readings), ", "))
		}
	} else if sensor = inferCPUTempSensor(readings); sensor == nil {
		return nil
	}

	info.CPU.TemperatureIsAvailable = true
	info.CPU.TemperatureC = uint8(sensor.Temperature)

	return nil
}

func sensorKeys(readings []sensors.TemperatureStat) []string {
	keys := make([]string, len(readings))
	for i := range readings {
		keys[i] = readings[i].SensorKey
	}

	return keys
}

// getZFSUsage shells out to `zfs list` because statfs(2) reports Used=0 on a ZFS pool root; see docs/decisions.md.
func getZFSUsage(mountpoint string) (totalBytes, usedBytes uint64, err error) {
	cmd := exec.Command("zfs", "list", "-H", "-p", "-o", "used,available,mountpoint")
	out, err := cmd.Output()
	if err != nil {
		return 0, 0, fmt.Errorf("zfs list: %w", err)
	}

	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[2] != mountpoint {
			continue
		}
		used, err1 := strconv.ParseUint(fields[0], 10, 64)
		avail, err2 := strconv.ParseUint(fields[1], 10, 64)
		if err1 != nil || err2 != nil {
			return 0, 0, fmt.Errorf("parsing zfs list output for %s", mountpoint)
		}
		return used + avail, used, nil
	}

	return 0, 0, fmt.Errorf("no ZFS dataset found for mountpoint %s", mountpoint)
}

// Chips that expose a CPU temperature, in the order they should be preferred. Readings are
// keyed as "<chip>" or "<chip>_<label>", so these are matched as chip prefixes.
var cpuTempChips = []string{
	"coretemp",    // intel / linux
	"k10temp",     // amd / linux
	"zenpower",    // amd / linux
	"cpu_thermal", // raspberry pi / linux
}

// Labels preferred when a chip reports several temperatures, e.g. k10temp exposes Tctl
// alongside a per-die Tccd1 and Tccd2. Tdie comes before Tctl because when both exist,
// Tctl carries a fixed offset over the real die temperature.
var cpuTempLabels = []string{"package_id_0", "tdie", "tctl", "cpu"}

func inferCPUTempSensor(readings []sensors.TemperatureStat) *sensors.TemperatureStat {
	for _, chip := range cpuTempChips {
		if sensor := sensorForChip(readings, chip); sensor != nil {
			return sensor
		}
	}

	return nil
}

func sensorForChip(readings []sensors.TemperatureStat, chip string) *sensors.TemperatureStat {
	var matches []int

	for i := range readings {
		key := readings[i].SensorKey
		if readings[i].Temperature > 0 && (key == chip || strings.HasPrefix(key, chip+"_")) {
			matches = append(matches, i)
		}
	}

	if len(matches) == 0 {
		return nil
	}

	for _, preferred := range append([]string{""}, cpuTempLabels...) {
		want := chip
		if preferred != "" {
			want = chip + "_" + preferred
		}

		for _, i := range matches {
			if readings[i].SensorKey == want {
				return &readings[i]
			}
		}
	}

	return &readings[matches[0]]
}
