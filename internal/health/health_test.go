package health_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/bkuberek/codeatc/internal/health"
	"github.com/bkuberek/codeatc/internal/protocol"
)

const (
	gib = int64(1) << 30
	now = int64(1_800_000_000_000)
)

func f(v float64) *float64 { return &v }
func n(v int64) *int64     { return &v }

// share is a fraction of a size, in whole bytes.
func share(fraction float64, of int64) int64 { return int64(fraction * float64(of)) }

// base is a healthy Linux machine whose report was measured at Now.
func base() health.Input {
	return health.Input{
		Status: health.StatusReachable, OS: "linux", Now: now, ReportedAt: n(now),
		Report: &protocol.ResourceReport{
			SessionsRunning: 2,
			Machine: protocol.MachineReport{
				Cores: 16,
				MachineLoad: protocol.MachineLoad{
					Load1: 2, Load5: 1.9, Load15: 1.8, MemoryTotalBytes: 64 * gib, MemoryAvailableBytes: 38 * gib,
					MemoryPressure: protocol.PressureNormal,
				},
				MachineReadings: protocol.MachineReadings{
					MemoryPressureSomeAvg60: f(0.1), CPUUsedPct: f(18.4), SwapTotalBytes: n(8 * gib), SwapUsedBytes: n(gib / 4),
				},
				Volumes: []protocol.Volume{{Path: "/home/user", Roles: []string{"home"}, FreeBytes: 410, TotalBytes: 1000}},
			},
		},
	}
}

// with returns the healthy base after a change.
func with(change func(*health.Input)) health.Input {
	in := base()
	change(&in)
	return in
}

func machine(in *health.Input) *protocol.MachineReport { return &in.Report.Machine }

// memory sets the memory in bytes, so a share is exact.
func memory(total, available int64) func(*health.Input) {
	return func(in *health.Input) {
		machine(in).MemoryTotalBytes, machine(in).MemoryAvailableBytes = total, available
	}
}

// swapOf sets the swap used out of 1000 bytes, and the memory available out of 1000.
func swapOf(used, available int64) func(*health.Input) {
	return func(in *health.Input) {
		memory(1000, available)(in)
		machine(in).SwapTotalBytes, machine(in).SwapUsedBytes = n(1000), n(used)
	}
}

func disk(path string, free int64) protocol.Volume {
	return protocol.Volume{Path: path, Roles: []string{"home"}, FreeBytes: free, TotalBytes: 1000}
}

// minutes returns count one-minute samples with the given use, ending at the minute of Now.
func minutes(count int, pct float64) []health.CPUMinute {
	var out []health.CPUMinute
	end := now / 60_000 * 60_000
	for i := count - 1; i >= 0; i-- {
		out = append(out, health.CPUMinute{T: end - int64(i)*60_000, Pct: f(pct)})
	}
	return out
}

func codes(h health.Health) []string {
	out := []string{}
	for _, r := range h.Reasons {
		out = append(out, r.Code)
	}
	return out
}

func TestEvaluate(t *testing.T) {
	tests := []struct {
		name  string
		in    health.Input
		state string
		codes []string
	}{
		{"healthy", base(), "ok", []string{}},

		{"load 1.5 per core", with(func(in *health.Input) { machine(in).Load5 = 24 }), "ok", []string{}},
		{"load 1.51 per core", with(func(in *health.Input) { machine(in).Load5 = 24.16 }), "warning", []string{"load_high"}},
		{"load 3 per core", with(func(in *health.Input) { machine(in).Load5 = 48 }), "warning", []string{"load_high"}},
		{"load 3.01 per core", with(func(in *health.Input) { machine(in).Load5 = 48.16 }), "critical", []string{"load_high"}},
		{"load of a machine with no cores", with(func(in *health.Input) { machine(in).Cores, machine(in).Load5 = 0, 99 }), "ok", []string{}},

		{"memory available 10%", with(memory(1000, 100)), "ok", []string{}},
		{"memory available 9.9%", with(memory(1000, 99)), "warning", []string{"memory_available_low"}},
		{"memory available 5%", with(memory(1000, 50)), "warning", []string{"memory_available_low"}},
		{"memory available 4.9%", with(memory(1000, 49)), "critical", []string{"memory_available_low"}},
		{"memory total 0", with(memory(0, 0)), "ok", []string{}},

		{"memory pressure 10", with(func(in *health.Input) { machine(in).MemoryPressureSomeAvg60 = f(10) }), "ok", []string{}},
		{"memory pressure 10.1", with(func(in *health.Input) { machine(in).MemoryPressureSomeAvg60 = f(10.1) }), "warning", []string{"memory_pressure_high"}},
		{"memory pressure 25", with(func(in *health.Input) { machine(in).MemoryPressureSomeAvg60 = f(25) }), "warning", []string{"memory_pressure_high"}},
		{"memory pressure 25.1", with(func(in *health.Input) { machine(in).MemoryPressureSomeAvg60 = f(25.1) }), "critical", []string{"memory_pressure_high"}},
		{"level warn without avg60", with(func(in *health.Input) {
			machine(in).MemoryPressureSomeAvg60, machine(in).MemoryPressure = nil, protocol.PressureWarn
		}), "warning", []string{"memory_pressure_high"}},
		{"level critical without avg60", with(func(in *health.Input) {
			machine(in).MemoryPressureSomeAvg60, machine(in).MemoryPressure = nil, protocol.PressureCritical
		}), "critical", []string{"memory_pressure_high"}},
		{"level unknown without avg60", with(func(in *health.Input) {
			machine(in).MemoryPressureSomeAvg60, machine(in).MemoryPressure = nil, protocol.PressureUnknown
		}), "ok", []string{}},
		{"avg60 wins over the level", with(func(in *health.Input) { machine(in).MemoryPressure = protocol.PressureCritical }), "ok", []string{}},

		{"swap 60% with memory 30%", with(swapOf(600, 300)), "ok", []string{}},
		{"swap 60% with memory 15%", with(swapOf(600, 150)), "warning", []string{"swap_used_high"}},
		{"swap 85% with memory 9%", with(swapOf(850, 90)), "critical", []string{"swap_used_high", "memory_available_low"}},
		{"swap 85% with memory 15%", with(swapOf(850, 150)), "warning", []string{"swap_used_high"}},
		{"swap 85% with memory 20%", with(swapOf(850, 200)), "ok", []string{}},
		{"swap 50% with memory 15%", with(swapOf(500, 150)), "ok", []string{}},
		{"swap on darwin", with(func(in *health.Input) { swapOf(850, 90)(in); in.OS = "darwin" }), "warning", []string{"memory_available_low"}},
		{"swap total 0", with(func(in *health.Input) {
			memory(1000, 150)(in)
			machine(in).SwapTotalBytes, machine(in).SwapUsedBytes = n(0), n(0)
		}), "ok", []string{}},
		{"swap used absent", with(func(in *health.Input) { swapOf(850, 150)(in); machine(in).SwapUsedBytes = nil }), "ok", []string{}},

		{"disk 15% free", with(func(in *health.Input) { machine(in).Volumes[0].FreeBytes = 150 }), "ok", []string{}},
		{"disk 14.9% free", with(func(in *health.Input) { machine(in).Volumes[0].FreeBytes = 149 }), "warning", []string{"disk_free_low"}},
		{"disk 5% free", with(func(in *health.Input) { machine(in).Volumes[0].FreeBytes = 50 }), "warning", []string{"disk_free_low"}},
		{"disk 4.9% free", with(func(in *health.Input) { machine(in).Volumes[0].FreeBytes = 49 }), "critical", []string{"disk_free_low"}},
		{"disk of size 0", with(func(in *health.Input) { machine(in).Volumes[0].TotalBytes = 0 }), "ok", []string{}},
		{"two disks failing", with(func(in *health.Input) {
			machine(in).Volumes = []protocol.Volume{disk("/home/user", 100), disk("/srv/src/example-repo", 100), disk("/mnt/data", 600)}
		}), "warning", []string{"disk_free_low", "disk_free_low"}},

		{"cpu 10 minutes at 90", with(func(in *health.Input) { in.CPU = minutes(10, 90) }), "warning", []string{"cpu_busy"}},
		{"cpu 9 minutes at 90", with(func(in *health.Input) { in.CPU = minutes(9, 90) }), "ok", []string{}},
		{"cpu 10 minutes with a gap", with(func(in *health.Input) {
			in.CPU = slices.Delete(minutes(10, 95), 4, 5)
		}), "ok", []string{}},
		{"cpu one minute at 89.9", with(func(in *health.Input) {
			in.CPU = minutes(10, 95)
			in.CPU[3].Pct = f(89.9)
		}), "ok", []string{}},
		{"cpu one minute with no reading", with(func(in *health.Input) {
			in.CPU = minutes(10, 95)
			in.CPU[9].Pct = nil
		}), "ok", []string{}},
		{"cpu 11 minutes, the first quiet", with(func(in *health.Input) {
			in.CPU = minutes(11, 95)
			in.CPU[0].Pct = f(1)
		}), "warning", []string{"cpu_busy"}},

		{"revoked", with(func(in *health.Input) { in.Status = health.StatusRevoked }), "unknown", []string{"revoked"}},
		{"unreachable", with(func(in *health.Input) { in.Status = health.StatusUnreachable }), "unknown", []string{"unreachable"}},
		{"revoked and unreachable", with(func(in *health.Input) { in.Status = health.StatusRevoked; in.ReportedAt = nil }), "unknown", []string{"revoked"}},
		{"no report", with(func(in *health.Input) { in.Report, in.ReportedAt = nil, nil }), "unknown", []string{"no_report"}},
		{"report without cores and memory is a report", with(func(in *health.Input) {
			machine(in).Cores, machine(in).MemoryTotalBytes = 0, 0
		}), "ok", []string{}},
		{"report without cores and memory, with a failing disk", with(func(in *health.Input) {
			machine(in).Cores, machine(in).MemoryTotalBytes, machine(in).MemoryAvailableBytes = 0, 0, 0
			machine(in).Volumes[0].FreeBytes = 10
		}), "critical", []string{"disk_free_low"}},
		{"report never dated", with(func(in *health.Input) { in.ReportedAt = nil }), "unknown", []string{"report_stale"}},
		{"report 30,001 ms old", with(func(in *health.Input) { in.ReportedAt = n(now - 30_001) }), "unknown", []string{"report_stale"}},
		{"report 30,000 ms old", with(func(in *health.Input) { in.ReportedAt = n(now - 30_000) }), "ok", []string{}},
		{"stale report with a bad disk is unknown", with(func(in *health.Input) {
			in.ReportedAt = n(now - 31_000)
			machine(in).Volumes[0].FreeBytes = 1
		}), "unknown", []string{"report_stale"}},

		{"an older atcd", with(func(in *health.Input) {
			machine(in).MachineReadings = protocol.MachineReadings{}
			machine(in).Load5 = 30
			machine(in).MemoryPressure = protocol.PressureWarn
			machine(in).Volumes[0].FreeBytes = 49
		}), "critical", []string{"disk_free_low", "load_high", "memory_pressure_high"}},

		{"critical disk before warning load and memory", with(func(in *health.Input) {
			machine(in).Load5 = 30
			memory(1000, 90)(in)
			machine(in).Volumes[0].FreeBytes = 10
		}), "critical", []string{"disk_free_low", "load_high", "memory_available_low"}},
		{"every rule in order", with(func(in *health.Input) {
			in.CPU = minutes(10, 99)
			machine(in).Load5 = 30
			swapOf(850, 90)(in)
			machine(in).MemoryPressureSomeAvg60 = f(12)
			machine(in).Volumes[0].FreeBytes = 100
		}), "critical", []string{"swap_used_high", "cpu_busy", "load_high", "memory_available_low", "memory_pressure_high", "disk_free_low"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := health.Evaluate(tt.in)
			if got.State != tt.state || !slices.Equal(codes(got), tt.codes) {
				t.Fatalf("health = %s %v, want %s %v (%+v)", got.State, codes(got), tt.state, tt.codes, got.Reasons)
			}
			if got.Reasons == nil {
				t.Fatal("reasons is nil: it is [] while ok")
			}
		})
	}
}

func TestAPartialReportStillEvaluatesItsOwnReadings(t *testing.T) {
	in := with(func(in *health.Input) {
		m := machine(in)
		m.Cores, m.MemoryTotalBytes, m.MemoryAvailableBytes = 0, 0, 0
		m.Volumes = []protocol.Volume{disk("/home/user", 10)}
	})
	got := health.Evaluate(in)
	if got.State != health.StateCritical || len(got.Reasons) != 1 {
		t.Fatalf("health = %s %+v, want critical with the disk reason", got.State, got.Reasons)
	}
	if r := got.Reasons[0]; r.Code != health.CodeDiskFreeLow || r.Path != "/home/user" {
		t.Fatalf("reason = %+v, want disk_free_low at /home/user", r)
	}
	if got.Readings.DiskFreePctMin == nil || *got.Readings.DiskFreePctMin != 1 || got.Readings.LoadPerCore != nil || got.Readings.MemoryUsedPct != nil {
		t.Fatalf("readings = %+v, want the disk only", got.Readings)
	}
}

func TestEvaluateOrdersReasonsByStateThenMetricThenVolume(t *testing.T) {
	in := with(func(in *health.Input) {
		machine(in).Volumes = []protocol.Volume{disk("/a", 100), disk("/b", 10), disk("/c", 100)}
		machine(in).Load5 = 30
	})
	got := health.Evaluate(in)
	var order []string
	for _, r := range got.Reasons {
		order = append(order, r.State+":"+r.Code+":"+r.Path)
	}
	want := []string{"critical:disk_free_low:/b", "warning:load_high:", "warning:disk_free_low:/a", "warning:disk_free_low:/c"}
	if !slices.Equal(order, want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
}

func TestTheTextsOfTheReasons(t *testing.T) {
	text := func(in health.Input, code string) string {
		t.Helper()
		for _, r := range health.Evaluate(in).Reasons {
			if r.Code == code {
				return r.Text
			}
		}
		t.Fatalf("no %s reason in %+v", code, health.Evaluate(in).Reasons)
		return ""
	}
	check := func(got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("text = %q, want %q", got, want)
		}
	}
	check(text(with(func(in *health.Input) { in.CPU = minutes(10, 96) }), "cpu_busy"),
		"CPU at 90% or more for the last 10 minutes (now 96.0%).")
	check(text(with(func(in *health.Input) { machine(in).Cores, machine(in).Load5 = 12, 21.84 }), "load_high"),
		"Load 1.82 per core over 5 minutes (21.8 on 12 cores), above 1.5.")
	check(text(with(func(in *health.Input) { memory(36*gib, share(0.079, 36*gib))(in) }), "memory_available_low"),
		"Memory available 7.9% (2.8 GiB of 36.0 GiB), below 10%.")
	check(text(with(func(in *health.Input) { machine(in).MemoryPressureSomeAvg60 = f(14.2) }), "memory_pressure_high"),
		"Memory pressure 14.2% over the last minute, above 10%.")
	check(text(with(func(in *health.Input) { machine(in).MemoryPressureSomeAvg60 = f(30) }), "memory_pressure_high"),
		"Memory pressure 30.0% over the last minute, above 25%.")
	check(text(with(func(in *health.Input) {
		machine(in).MemoryPressureSomeAvg60, machine(in).MemoryPressure = nil, protocol.PressureWarn
	}), "memory_pressure_high"), "The system reports memory pressure warn.")
	check(text(with(func(in *health.Input) {
		memory(64*gib, share(0.151, 64*gib))(in)
		machine(in).SwapTotalBytes, machine(in).SwapUsedBytes = n(8*gib), n(share(0.62, 8*gib))
	}), "swap_used_high"), "Swap 62.0% used (5.0 GiB of 8.0 GiB) while memory available is 15.1%, above 50%.")
	check(text(with(func(in *health.Input) {
		machine(in).Volumes = []protocol.Volume{{Path: "/home/user", FreeBytes: share(18.6, gib), TotalBytes: 465 * gib}}
	}), "disk_free_low"), "Disk 4.0% free at /home/user (18.6 GiB of 465.0 GiB), below 5%.")
	check(text(with(func(in *health.Input) {
		machine(in).Volumes = []protocol.Volume{{Path: "/srv/src/example-repo", FreeBytes: 100 << 20, TotalBytes: 1000 << 20}}
	}), "disk_free_low"), "Disk 10.0% free at /srv/src/example-repo (100.0 MiB of 1000.0 MiB), below 15%.")
	check(text(with(func(in *health.Input) { in.Status = health.StatusUnreachable }), "unreachable"), "No heartbeat for 30 seconds.")
	check(text(with(func(in *health.Input) { in.Status = health.StatusRevoked }), "revoked"), "The machine is revoked.")
	check(text(with(func(in *health.Input) { in.Report = nil }), "no_report"), "No report from atcd yet.")
	check(text(with(func(in *health.Input) { in.ReportedAt = n(0) }), "report_stale"), "The newest report is more than 30 seconds old.")
}

func TestTheReasonsCarryTheirMetric(t *testing.T) {
	in := with(func(in *health.Input) {
		in.CPU = minutes(10, 99)
		machine(in).Load5 = 30
		swapOf(850, 90)(in)
		machine(in).MemoryPressureSomeAvg60 = f(12)
		machine(in).Volumes[0].FreeBytes = 100
	})
	want := map[string]string{
		"cpu_busy": "cpu", "load_high": "load", "memory_available_low": "memory", "memory_pressure_high": "pressure",
		"swap_used_high": "swap", "disk_free_low": "disk",
	}
	for _, r := range health.Evaluate(in).Reasons {
		if r.Metric != want[r.Code] || (r.Code == "disk_free_low") != (r.Path != "") {
			t.Errorf("reason %+v: metric %q, path only on a disk", r, want[r.Code])
		}
	}
	for _, status := range []string{health.StatusRevoked, health.StatusUnreachable} {
		got := health.Evaluate(with(func(in *health.Input) { in.Status = status }))
		if len(got.Reasons) != 1 || got.Reasons[0].Metric != "heartbeat" || got.Reasons[0].State != "unknown" {
			t.Errorf("%s reasons = %+v", status, got.Reasons)
		}
	}
}

func TestTheReadings(t *testing.T) {
	got := health.Evaluate(base()).Readings
	if got.CPUUsedPct == nil || *got.CPUUsedPct != 18.4 || got.LoadPerCore == nil || *got.LoadPerCore != 0.12 ||
		got.MemoryUsedPct == nil || *got.MemoryUsedPct != 40.6 || got.SwapUsedPct == nil || *got.SwapUsedPct != 3.1 ||
		got.DiskFreePctMin == nil || *got.DiskFreePctMin != 41 {
		t.Fatalf("readings = %+v", got)
	}

	// The lowest share free of the volumes with a size.
	two := health.Evaluate(with(func(in *health.Input) {
		machine(in).Volumes = []protocol.Volume{disk("/a", 410), {Path: "/empty"}, disk("/b", 333)}
	})).Readings
	if two.DiskFreePctMin == nil || *two.DiskFreePctMin != 33.3 {
		t.Fatalf("disk_free_pct_min = %v", two.DiskFreePctMin)
	}

	// An older atcd has no cpu and no swap reading.
	old := health.Evaluate(with(func(in *health.Input) { machine(in).MachineReadings = protocol.MachineReadings{} })).Readings
	if old.CPUUsedPct != nil || old.SwapUsedPct != nil || old.LoadPerCore == nil {
		t.Fatalf("readings of an older atcd = %+v", old)
	}
	// No swap at all is no share.
	none := health.Evaluate(with(func(in *health.Input) { machine(in).SwapTotalBytes, machine(in).SwapUsedBytes = n(0), n(0) })).Readings
	if none.SwapUsedPct != nil {
		t.Fatalf("swap_used_pct of a machine with no swap = %v", *none.SwapUsedPct)
	}
	// A machine without a report has none, and an unknown one keeps the last report's.
	if r := health.Evaluate(with(func(in *health.Input) { in.Report = nil })).Readings; r != (health.Readings{}) {
		t.Fatalf("readings without a report = %+v", r)
	}
	stale := health.Evaluate(with(func(in *health.Input) { in.Status = health.StatusUnreachable }))
	if stale.State != "unknown" || stale.Readings.LoadPerCore == nil || *stale.Readings.LoadPerCore != 0.12 {
		t.Fatalf("an unknown machine's readings = %+v", stale)
	}
}

func TestTheJSONShape(t *testing.T) {
	raw, err := json.Marshal(health.Evaluate(with(func(in *health.Input) { in.OS = "darwin"; machine(in).SwapTotalBytes = nil })))
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"state":"ok","reasons":[],"readings":{"cpu_used_pct":18.4,"load_per_core":0.12,"memory_used_pct":40.6,"swap_used_pct":null,"disk_free_pct_min":41}}`
	if string(raw) != want {
		t.Fatalf("json = %s\nwant   %s", raw, want)
	}
}
