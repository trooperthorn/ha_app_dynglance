package sysinfo

import (
	"cmp"
	"encoding/json"
	"fmt"
	"time"

	"github.com/shirou/gopsutil/v4/sensors"
)

// Glances plugins read for server-stats, each fetched from /api/<version>/<plugin>.
var GlancesPlugins = []string{"system", "load", "mem", "memswap", "fs", "uptime", "sensors"}

type glancesFS struct {
	MntPoint string  `json:"mnt_point"`
	Size     float64 `json:"size"`
	Used     float64 `json:"used"`
	Free     float64 `json:"free"`
}

type glancesSensor struct {
	Label string  `json:"label"`
	Type  string  `json:"type"`
	Unit  string  `json:"unit"`
	Value float64 `json:"value"`
}

// glancesList reads a list plugin: a bare array in older versions, {"data": [...]} in v5.
func glancesList[T any](raw json.RawMessage) ([]T, error) {
	var items []T
	if err := json.Unmarshal(raw, &items); err == nil {
		return items, nil
	}
	var wrapped struct {
		Data []T `json:"data"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, err
	}
	return wrapped.Data, nil
}

// ParseGlances maps Glances plugin answers, keyed by plugin name, onto SystemInfo. A plugin
// that is missing or can't be read leaves its part unavailable and adds an error.
func ParseGlances(plugins map[string]json.RawMessage, req *SystemInfoRequest) (*SystemInfo, []error) {
	if req == nil {
		req = &SystemInfoRequest{}
	}
	info := &SystemInfo{Mountpoints: []MountpointInfo{}}
	var errs []error
	decode := func(name string, into any) bool {
		raw, ok := plugins[name]
		if !ok {
			return false
		}
		if err := json.Unmarshal(raw, into); err != nil {
			errs = append(errs, fmt.Errorf("glances %s: %w", name, err))
			return false
		}
		return true
	}

	var system struct {
		Hostname string `json:"hostname"`
		OSName   string `json:"os_name"`
		HRName   string `json:"hr_name"`
	}
	if decode("system", &system) {
		info.Hostname = system.Hostname
		info.Platform = cmp.Or(system.HRName, system.OSName)
	}

	// v5 answers {"seconds": n}; older versions a text such as "1 day, 2:03:04", which is left out.
	var uptime struct {
		Seconds *float64 `json:"seconds"`
	}
	if raw, ok := plugins["uptime"]; ok && json.Unmarshal(raw, &uptime) == nil && uptime.Seconds != nil {
		info.HostInfoIsAvailable = true
		info.BootTime = timestampJSON{time.Now().Add(-time.Duration(*uptime.Seconds * float64(time.Second)))}
	}

	var load struct {
		CPUCore float64  `json:"cpucore"`
		Min1    *float64 `json:"min1"`
		Min15   *float64 `json:"min15"`
	}
	if decode("load", &load) && load.Min1 != nil && load.Min15 != nil && load.CPUCore > 0 {
		info.CPU.LoadIsAvailable = true
		info.CPU.Load1Percent = percent(*load.Min1, load.CPUCore)
		info.CPU.Load15Percent = percent(*load.Min15, load.CPUCore)
	}

	var mem struct {
		Total float64 `json:"total"`
		Used  float64 `json:"used"`
	}
	if decode("mem", &mem) && mem.Total > 0 {
		info.Memory.IsAvailable = true
		info.Memory.TotalMB = toMB(mem.Total)
		info.Memory.UsedMB = toMB(mem.Used)
		info.Memory.UsedPercent = percent(mem.Used, mem.Total)
	}

	var swap struct {
		Total float64 `json:"total"`
		Used  float64 `json:"used"`
	}
	if decode("memswap", &swap) && swap.Total > 0 {
		info.Memory.SwapIsAvailable = true
		info.Memory.SwapTotalMB = toMB(swap.Total)
		info.Memory.SwapUsedMB = toMB(swap.Used)
		info.Memory.SwapUsedPercent = percent(swap.Used, swap.Total)
	}

	if raw, ok := plugins["fs"]; ok {
		filesystems, err := glancesList[glancesFS](raw)
		if err != nil {
			errs = append(errs, fmt.Errorf("glances fs: %w", err))
		}
		for _, f := range filesystems {
			mpReq := req.Mountpoints[f.MntPoint]
			if f.MntPoint == "" || f.Size <= 0 || req.isMountpointHidden(mpReq) {
				continue
			}
			info.Mountpoints = append(info.Mountpoints, MountpointInfo{
				Path:        f.MntPoint,
				Name:        mpReq.Name,
				TotalMB:     toMB(f.Size),
				UsedMB:      toMB(f.Used),
				UsedPercent: percent(f.Used, f.Used+f.Free),
			})
		}
	}
	info.sortMountpoints(req.MountpointOrder)

	// The docs don't say which Glances sensor is the CPU, so it's shown only when cpu-temp-sensor names one.
	if raw, ok := plugins["sensors"]; ok && req.CPUTempSensor != "" {
		list, err := glancesList[glancesSensor](raw)
		if err != nil {
			errs = append(errs, fmt.Errorf("glances sensors: %w", err))
		}
		var readings []sensors.TemperatureStat
		for _, s := range list {
			switch s.Unit {
			case "C":
				readings = append(readings, sensors.TemperatureStat{SensorKey: s.Label, Temperature: s.Value})
			case "F":
				readings = append(readings, sensors.TemperatureStat{SensorKey: s.Label, Temperature: (s.Value - 32) * 5 / 9})
			}
		}
		if err := info.applyCPUTemp(readings, req.CPUTempSensor); err != nil {
			errs = append(errs, err)
		}
	}

	return info, errs
}
