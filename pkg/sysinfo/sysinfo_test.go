package sysinfo

import (
	"testing"

	"github.com/shirou/gopsutil/v4/sensors"
)

func TestInferCPUTempSensor(t *testing.T) {
	tests := []struct {
		name     string
		readings []sensors.TemperatureStat
		want     string
	}{
		{
			name: "amd k10temp reports Tctl and per-die readings",
			readings: []sensors.TemperatureStat{
				{SensorKey: "nvme_composite", Temperature: 38},
				{SensorKey: "k10temp_tccd1", Temperature: 51},
				{SensorKey: "k10temp_tctl", Temperature: 55},
			},
			want: "k10temp_tctl",
		},
		{
			name: "intel coretemp prefers the package over a core",
			readings: []sensors.TemperatureStat{
				{SensorKey: "coretemp_core_0", Temperature: 44},
				{SensorKey: "coretemp_package_id_0", Temperature: 47},
			},
			want: "coretemp_package_id_0",
		},
		{
			// Tctl carries a fixed offset on these CPUs (10C on a 2700X, 27C on
			// Threadripper 1000/2000); Tdie is the real die temperature.
			name: "amd k10temp reports Tdie alongside an offset Tctl",
			readings: []sensors.TemperatureStat{
				{SensorKey: "k10temp_tctl", Temperature: 70},
				{SensorKey: "k10temp_tdie", Temperature: 60},
			},
			want: "k10temp_tdie",
		},
		{
			name: "zenpower reports Tctl and Tdie",
			readings: []sensors.TemperatureStat{
				{SensorKey: "zenpower_tctl", Temperature: 70},
				{SensorKey: "zenpower_tdie", Temperature: 60},
			},
			want: "zenpower_tdie",
		},
		{
			name: "zenpower reports Tdie",
			readings: []sensors.TemperatureStat{
				{SensorKey: "zenpower_tdie", Temperature: 60},
			},
			want: "zenpower_tdie",
		},
		{
			name: "chip without a label",
			readings: []sensors.TemperatureStat{
				{SensorKey: "cpu_thermal", Temperature: 49},
			},
			want: "cpu_thermal",
		},
		{
			name: "no cpu chip",
			readings: []sensors.TemperatureStat{
				{SensorKey: "nvme_composite", Temperature: 38},
				{SensorKey: "acpitz", Temperature: 27},
			},
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ""
			if sensor := inferCPUTempSensor(tt.readings); sensor != nil {
				got = sensor.SensorKey
			}
			if got != tt.want {
				t.Errorf("inferCPUTempSensor() = %q, want %q", got, tt.want)
			}
		})
	}
}
