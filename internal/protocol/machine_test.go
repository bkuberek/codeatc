package protocol_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestAReportWithoutReadingsValidatesAndReadsAbsent(t *testing.T) {
	const old = `{"interval_ms":10000,"age_ms":0,"machine":{"cores":4,"load_1":0.5,"load_5":0.4,"load_15":0.3,` +
		`"memory_total_bytes":8589934592,"memory_available_bytes":4294967296,"memory_pressure":"normal",` +
		`"volumes":[{"path":"/home/user","roles":["home","worktrees"],"free_bytes":100,"total_bytes":200}]},` +
		`"providers":[],"sessions_running":0,"capacity":{"available":true,"reasons":[]}}`
	var report protocol.ResourceReport
	decodeStrict(t, []byte(old), &report)
	if err := report.Validate(); err != nil {
		t.Fatalf("a report without readings does not validate: %v", err)
	}
	r := report.Machine.MachineReadings
	if r.CPUUsedPct != nil || r.SwapTotalBytes != nil || r.SwapUsedBytes != nil || r.MemoryPressureSomeAvg60 != nil ||
		r.CPUPressureSomeAvg10 != nil || r.CPUPressureSomeAvg60 != nil || r.IOPressureSomeAvg10 != nil ||
		r.IOPressureSomeAvg60 != nil || r.UptimeMs != nil {
		t.Fatalf("a reading the report lacks decoded as present: %+v", r)
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"cpu_used_pct", "swap_", "_some_avg60", "cpu_pressure", "io_pressure", "uptime_ms"} {
		if strings.Contains(string(raw), key) {
			t.Errorf("the report writes %q again: %s", key, raw)
		}
	}
}

func TestReadingsOutOfRangeDoNotValidate(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	n := func(v int64) *int64 { return &v }
	tests := []struct {
		name    string
		readout protocol.MachineReadings
		ok      bool
	}{
		{"none", protocol.MachineReadings{}, true},
		{"cpu 0", protocol.MachineReadings{CPUUsedPct: f(0)}, true},
		{"cpu 100", protocol.MachineReadings{CPUUsedPct: f(100)}, true},
		{"cpu 100.1", protocol.MachineReadings{CPUUsedPct: f(100.1)}, false},
		{"cpu -0.1", protocol.MachineReadings{CPUUsedPct: f(-0.1)}, false},
		{"memory pressure -1", protocol.MachineReadings{MemoryPressureSomeAvg60: f(-1)}, false},
		{"cpu pressure 101", protocol.MachineReadings{CPUPressureSomeAvg10: f(101)}, false},
		{"cpu pressure 60 101", protocol.MachineReadings{CPUPressureSomeAvg60: f(101)}, false},
		{"io pressure 10 -1", protocol.MachineReadings{IOPressureSomeAvg10: f(-1)}, false},
		{"io pressure 60 101", protocol.MachineReadings{IOPressureSomeAvg60: f(101)}, false},
		{"pressure 100", protocol.MachineReadings{IOPressureSomeAvg60: f(100)}, true},
		{"swap total -1", protocol.MachineReadings{SwapTotalBytes: n(-1)}, false},
		{"swap used -1", protocol.MachineReadings{SwapUsedBytes: n(-1)}, false},
		{"swap 0", protocol.MachineReadings{SwapTotalBytes: n(0), SwapUsedBytes: n(0)}, true},
		{"uptime -1", protocol.MachineReadings{UptimeMs: n(-1)}, false},
		{"uptime 0", protocol.MachineReadings{UptimeMs: n(0)}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := protocol.ResourceReport{Machine: protocol.MachineReport{
				MachineLoad:     protocol.MachineLoad{MemoryPressure: protocol.PressureNormal},
				MachineReadings: tt.readout,
			}}
			if err := report.Validate(); (err == nil) != tt.ok {
				t.Fatalf("Validate = %v, want ok=%v", err, tt.ok)
			}
		})
	}
}

func TestAReportHoldsAtMostEightVolumes(t *testing.T) {
	for _, tt := range []struct {
		count int
		ok    bool
	}{{0, true}, {protocol.MaxVolumes, true}, {protocol.MaxVolumes + 1, false}} {
		report := protocol.ResourceReport{Machine: protocol.MachineReport{
			MachineLoad: protocol.MachineLoad{MemoryPressure: protocol.PressureNormal},
		}}
		for i := range tt.count {
			report.Machine.Volumes = append(report.Machine.Volumes, protocol.Volume{
				Path: "/home/user/v" + string(rune('a'+i)), Roles: []string{protocol.VolumeRoleProjects}, FreeBytes: 1, TotalBytes: 2,
			})
		}
		err := report.Validate()
		if (err == nil) != tt.ok {
			t.Errorf("%d volumes: Validate = %v, want ok=%v", tt.count, err, tt.ok)
		}
	}
	if protocol.MaxVolumes != 8 {
		t.Errorf("MaxVolumes = %d, worker-protocol.md says 8", protocol.MaxVolumes)
	}
}
