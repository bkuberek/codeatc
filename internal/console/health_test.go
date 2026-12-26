package console_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/health"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// The health constants are the strings of the machine view's status.
func TestTheHealthPackageSharesTheStatusStrings(t *testing.T) {
	if health.StatusReachable != console.StatusReachable || health.StatusUnreachable != console.StatusUnreachable ||
		health.StatusRevoked != console.StatusRevoked {
		t.Fatal("internal/health and the machine view name a status differently")
	}
}

// healthyReport is a report with every reading, for a machine at ease.
func healthyReport() *protocol.ResourceReport {
	rep := report()
	cpu, swapTotal, swapUsed, uptime := 18.4, int64(8<<30), int64(1<<28), int64(1_036_800_000)
	pressure := 0.1
	rep.Machine.CPUUsedPct, rep.Machine.SwapTotalBytes, rep.Machine.SwapUsedBytes = &cpu, &swapTotal, &swapUsed
	rep.Machine.UptimeMs, rep.Machine.MemoryPressureSomeAvg60 = &uptime, &pressure
	return rep
}

func machineViews(t *testing.T, o *browser) map[string]console.MachineView {
	t.Helper()
	var list struct {
		Machines []console.MachineView `json:"machines"`
	}
	o.get("/v1/machines").json(t, &list)
	out := map[string]console.MachineView{}
	for _, m := range list.Machines {
		out[m.Name] = m
	}
	return out
}

func reasonCodes(h health.Health) []string {
	codes := []string{}
	for _, r := range h.Reasons {
		codes = append(codes, r.Code)
	}
	return codes
}

// Each machine of the list and of its own route carries its health: alpha at ease, beta with a disk 4% free.
func TestMachinesCarryHealth(t *testing.T) {
	h := newHarness(t)
	o := h.owner()
	alpha, beta := h.joined("alpha"), h.joined("beta")
	alpha.mustBeat(healthyReport(), nil)
	sick := healthyReport()
	sick.Machine.Volumes[0].FreeBytes = sick.Machine.Volumes[0].TotalBytes / 100 * 4
	beta.mustBeat(sick, nil)

	views := machineViews(t, o)
	a, b := views["alpha"].Health, views["beta"].Health
	if a.State != health.StateOK || len(a.Reasons) != 0 || a.Readings.CPUUsedPct == nil || *a.Readings.CPUUsedPct != 18.4 ||
		a.Readings.LoadPerCore == nil || *a.Readings.LoadPerCore != 0 ||
		a.Readings.DiskFreePctMin == nil || *a.Readings.DiskFreePctMin != 50 {
		t.Errorf("alpha's health = %+v", a)
	}
	if b.State != health.StateCritical || !slices.Equal(reasonCodes(b), []string{health.CodeDiskFreeLow}) || b.Reasons[0].Path != "/home/user" ||
		b.Readings.DiskFreePctMin == nil || *b.Readings.DiskFreePctMin != 4 {
		t.Errorf("beta's health = %+v", b)
	}

	var one console.MachineView
	o.get("/v1/machines/"+beta.machineID).json(t, &one)
	if one.Health.State != health.StateCritical || !slices.Equal(reasonCodes(one.Health), []string{health.CodeDiskFreeLow}) {
		t.Errorf("beta's own route health = %+v", one.Health)
	}

	// The JSON has reasons as [] and every reading key, null when unknown.
	var raw struct {
		Machines []struct {
			Health map[string]json.RawMessage `json:"health"`
		} `json:"machines"`
	}
	o.get("/v1/machines").json(t, &raw)
	for _, m := range raw.Machines {
		var readings map[string]json.RawMessage
		if err := json.Unmarshal(m.Health["readings"], &readings); err != nil || len(readings) != 5 {
			t.Errorf("readings = %s (%v)", m.Health["readings"], err)
		}
		if string(m.Health["reasons"]) == "null" {
			t.Error("reasons is null")
		}
	}
}

// A machine that never reported, one whose heartbeat went stale and one whose report is old are unknown, each
// with its reason; the readings stay those of the last report.
func TestHealthIsUnknownWhenStale(t *testing.T) {
	h := newHarness(t)
	o := h.owner()
	alpha, beta := h.joined("alpha"), h.joined("beta")
	if got := machineViews(t, o)["alpha"].Health; got.State != health.StateUnknown || !slices.Equal(reasonCodes(got), []string{health.CodeUnreachable}) {
		t.Errorf("before any heartbeat: %+v", got)
	}
	alpha.mustBeat(nil, nil)
	if got := machineViews(t, o)["alpha"].Health; got.State != health.StateUnknown || !slices.Equal(reasonCodes(got), []string{health.CodeNoReport}) {
		t.Errorf("before any report: %+v", got)
	}
	alpha.mustBeat(healthyReport(), nil)
	beta.mustBeat(healthyReport(), nil)
	if got := machineViews(t, o)["alpha"].Health; got.State != health.StateOK {
		t.Fatalf("a fresh report: %+v", got)
	}

	// No heartbeat for 31 seconds, before and after the sweep marks the machine.
	h.clock.Advance(protocol.MachineStaleAfter + time.Second)
	for _, swept := range []bool{false, true} {
		if swept {
			if err := h.con.Sweep(h.ctx()); err != nil {
				t.Fatal(err)
			}
		}
		got := machineViews(t, o)["alpha"].Health
		code := health.CodeReportStale
		if swept {
			code = health.CodeUnreachable
		}
		if got.State != health.StateUnknown || !slices.Equal(reasonCodes(got), []string{code}) || got.Readings.CPUUsedPct == nil {
			t.Errorf("swept=%v: %+v, want unknown with %s and the last report's readings", swept, got, code)
		}
	}

	// A heartbeat that carries an old report: reachable, and the report is stale.
	old := healthyReport()
	old.AgeMs = 31_000
	beta.mustBeat(old, nil)
	got := machineViews(t, o)["beta"].Health
	if got.State != health.StateUnknown || !slices.Equal(reasonCodes(got), []string{health.CodeReportStale}) {
		t.Errorf("an old report: %+v", got)
	}
	// A report 29 seconds old is evaluated.
	fresh := healthyReport()
	fresh.AgeMs = 29_000
	beta.mustBeat(fresh, nil)
	if got := machineViews(t, o)["beta"].Health; got.State != health.StateOK {
		t.Errorf("a report 29 seconds old: %+v", got)
	}

	// A revoked machine is unknown, with its reason.
	if r := o.post("/v1/machines/"+beta.machineID+"/revoke", nil); r.StatusCode != http.StatusOK {
		t.Fatalf("revoke = %d %s", r.StatusCode, r.Body)
	}
	var revoked console.MachineView
	o.get("/v1/machines/"+beta.machineID).json(t, &revoked)
	if revoked.Health.State != health.StateUnknown || !slices.Equal(reasonCodes(revoked.Health), []string{health.CodeRevoked}) {
		t.Errorf("a revoked machine: %+v", revoked.Health)
	}
}

// Ten minutes of CPU use at 90% or more is a warning, and it holds at the turn of a minute, when the newest sample is
// the previous minute's.
func TestHealthReadsTheCPUOfTheRing(t *testing.T) {
	h := newHarness(t)
	o := h.owner()
	d := h.joined("alpha")
	busy := func() *protocol.ResourceReport {
		rep := healthyReport()
		cpu := 95.0
		rep.Machine.CPUUsedPct = &cpu
		return rep
	}
	for i := range 10 {
		if i > 0 {
			h.clock.Advance(time.Minute)
		}
		d.mustBeat(busy(), nil)
		if got := machineViews(t, o)["alpha"].Health; i < 9 && got.State != health.StateOK {
			t.Fatalf("after %d busy minutes: %+v", i+1, got)
		}
	}
	got := machineViews(t, o)["alpha"].Health
	if got.State != health.StateWarning || !slices.Equal(reasonCodes(got), []string{health.CodeCPUBusy}) {
		t.Fatalf("ten busy minutes: %+v", got)
	}
	// The next heartbeat of the same minute and the first of the next keep the warning.
	h.clock.Advance(10 * time.Second)
	d.mustBeat(busy(), nil)
	if got := machineViews(t, o)["alpha"].Health; got.State != health.StateWarning {
		t.Fatalf("a heartbeat later: %+v", got)
	}
}
