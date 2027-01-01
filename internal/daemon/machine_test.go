package daemon

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

type staticSampler struct{ sample Sample }

func (s *staticSampler) Sample(context.Context) (Sample, error) { return s.sample, nil }

func healthySample() Sample {
	return Sample{
		Cores:   4,
		Load:    protocol.MachineLoad{MemoryTotalBytes: 16 << 30, MemoryAvailableBytes: 8 << 30, MemoryPressure: protocol.PressureNormal},
		Volumes: []protocol.Volume{{Path: "/h", Roles: []string{"home"}, FreeBytes: 100 << 30, TotalBytes: 200 << 30}},
	}
}

// newTestMachine returns a machine with a clock the test moves, whose tmux is installed.
func newTestMachine(t *testing.T, sampler Sampler, clock *time.Time) *Machine {
	t.Helper()
	dir := t.TempDir()
	script(t, dir, "tmux", `echo "tmux 3.8"`)
	return NewMachine(&Prober{Dirs: []string{dir}}, sampler, func() time.Time { return *clock }, slog.New(slog.DiscardHandler))
}

func TestTheReportCarriesTheSamplesReadings(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	cpu, swapTotal, swapUsed, uptime, pressure := 18.4, int64(8<<30), int64(1<<28), int64(1036800000), 1.8
	sample := healthySample()
	sample.Readings = protocol.MachineReadings{
		CPUUsedPct: &cpu, SwapTotalBytes: &swapTotal, SwapUsedBytes: &swapUsed, UptimeMs: &uptime, CPUPressureSomeAvg60: &pressure,
	}
	m := newTestMachine(t, &staticSampler{sample}, &now)
	m.Measure(context.Background(), 10*time.Second, 1)
	report, _ := m.PendingReport()
	if report == nil || !reflect.DeepEqual(report.Machine.MachineReadings, sample.Readings) {
		t.Fatalf("report = %+v, want the sample's readings %+v", report, sample.Readings)
	}
	if err := report.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestReportIsPendingUntilTheConsoleKeepsIt(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	m := newTestMachine(t, &staticSampler{healthySample()}, &now)
	if report, id := m.PendingReport(); report != nil || id != 0 {
		t.Fatal("a report before any measurement")
	}
	m.Measure(context.Background(), 10*time.Second, 3)
	now = now.Add(140 * time.Millisecond)
	report, id := m.PendingReport()
	if report == nil || id == 0 {
		t.Fatal("no report after a measurement")
	}
	if report.AgeMs != 140 || report.IntervalMs != 10_000 || report.SessionsRunning != 3 || report.Machine.Cores != 4 {
		t.Fatalf("report = %+v: its age is how long before the heartbeat it was measured", report)
	}
	if err := report.Validate(); err != nil {
		t.Fatal(err)
	}

	// The heartbeat failed, or the console kept no report: it is still pending, and a day older.
	now = now.Add(time.Minute)
	if again, sameID := m.PendingReport(); again == nil || sameID != id || again.AgeMs != 60_140 {
		t.Fatalf("a report that was not delivered came back as %+v (id %d)", again, sameID)
	}

	// A newer measurement replaces it, and delivering the old one does not clear the new one.
	m.Measure(context.Background(), 10*time.Second, 3)
	_, newID := m.PendingReport()
	m.ReportDelivered(id)
	if report, _ := m.PendingReport(); report == nil {
		t.Fatal("delivering an old report cleared a newer one")
	}
	m.ReportDelivered(newID)
	if report, _ := m.PendingReport(); report != nil {
		t.Fatal("a delivered report is still pending")
	}
}

func TestMeasureSaysWhenAvailabilityChanges(t *testing.T) {
	now := time.Now()
	sampler := &staticSampler{healthySample()}
	m := newTestMachine(t, sampler, &now)
	ctx := context.Background()
	if a := m.Measure(ctx, time.Second, 0); a.Changed || !a.Capacity.Available {
		t.Fatalf("a machine that is available from the start changed: %+v", a)
	}
	if a := m.Measure(ctx, time.Second, 0); a.Changed {
		t.Fatalf("an unchanged machine changed: %+v", a)
	}
	low := healthySample()
	low.Volumes[0].FreeBytes = 1 << 30
	sampler.sample = low
	if a := m.Measure(ctx, time.Second, 0); !a.Changed || a.Capacity.Available || !slices.Equal(a.Capacity.Reasons, []string{protocol.ReasonDiskLow}) {
		t.Fatalf("a machine that ran out of disk: %+v", a)
	}
	if a := m.Measure(ctx, time.Second, 0); a.Changed {
		t.Fatalf("a machine that stays unavailable changed again: %+v", a)
	}
	sampler.sample = healthySample()
	if a := m.Measure(ctx, time.Second, 0); !a.Changed || !a.Capacity.Available {
		t.Fatalf("a machine that recovered: %+v", a)
	}
}

func TestMachineThatStartsUnavailableSaysSo(t *testing.T) {
	now := time.Now()
	low := healthySample()
	low.Load.MemoryAvailableBytes = 1 << 30
	m := newTestMachine(t, &staticSampler{low}, &now)
	if a := m.Measure(context.Background(), time.Second, 0); !a.Changed || a.Capacity.Available {
		t.Fatalf("availability = %+v", a)
	}
}

func TestWarningsAreStableAndValidated(t *testing.T) {
	now := time.Now()
	m := newTestMachine(t, &staticSampler{healthySample()}, &now)
	m.SetWarning(protocol.WarnWatchDegraded, true)
	m.SetWarning(protocol.WarnOTLPUnavailable, true)
	m.SetWarning("Not A Code", true)
	m.SetParseRejects(-5)
	if got := m.Warnings(); !slices.Equal(got, []string{protocol.WarnOTLPUnavailable, protocol.WarnWatchDegraded}) {
		t.Fatalf("warnings = %v: sorted, and the malformed one ignored", got)
	}
	m.SetWarning(protocol.WarnOTLPUnavailable, false)
	m.SetParseRejects(7)
	m.Measure(context.Background(), time.Second, 0)
	report, _ := m.PendingReport()
	if !slices.Equal(report.Warnings, []string{protocol.WarnWatchDegraded}) || report.ParseRejects != 7 {
		t.Fatalf("report warnings %v rejects %d", report.Warnings, report.ParseRejects)
	}
	// A warning raised after the measurement is in the report the heartbeat sends.
	m.SetWarning(protocol.WarnUntestedVersion, true)
	if report, _ := m.PendingReport(); len(report.Warnings) != 2 {
		t.Fatalf("report warnings %v", report.Warnings)
	}
}

func TestProvidersAreProbedAtOpenAndEveryTenMinutes(t *testing.T) {
	dir := t.TempDir()
	script(t, dir, "tmux", `echo "tmux 3.8"`)
	probes := 0
	p := &Prober{Dirs: []string{dir}, Run: func(context.Context, string, ...string) (RunResult, error) {
		probes++
		return RunResult{Output: []byte("tmux 3.8")}, nil
	}}
	now := time.Now()
	m := NewMachine(p, &staticSampler{healthySample()}, func() time.Time { return now }, slog.New(slog.DiscardHandler))
	ctx := context.Background()
	m.Manifest(ctx) // the first session open probes
	opened := probes
	if opened == 0 {
		t.Fatal("the manifest probed nothing")
	}
	now = now.Add(10 * time.Second)
	m.Manifest(ctx) // a session that opens again at once does not start every tool again
	if probes != opened {
		t.Fatal("a second manifest within a minute probed again")
	}
	now = now.Add(9 * time.Minute)
	m.Measure(ctx, time.Second, 0)
	if probes != opened {
		t.Fatal("providers were probed again within ten minutes")
	}
	now = now.Add(2 * time.Minute)
	m.Measure(ctx, time.Second, 0)
	if probes == opened {
		t.Fatal("providers were not probed again after ten minutes")
	}
	again := probes
	now = now.Add(2 * time.Minute)
	m.Manifest(ctx)
	if probes == again {
		t.Fatal("a session that opens after a minute did not probe again")
	}
}

func TestTimingScalesEveryWait(t *testing.T) {
	if got := (Timing{}).D(10 * time.Second); got != 10*time.Second {
		t.Fatalf("the zero Timing changed a duration: %v", got)
	}
	if got := (Timing{Scale: 0.01}).D(10 * time.Second); got != 100*time.Millisecond {
		t.Fatalf("scaled = %v", got)
	}
}

func TestSleptNeedsTheWallClockToRunAheadOfTheMonotonicClock(t *testing.T) {
	const threshold = 30 * time.Second
	for name, tt := range map[string]struct {
		wall, mono time.Duration
		want       bool
	}{
		"an ordinary tick":              {5 * time.Second, 5 * time.Second, false},
		"a tick that ran late":          {9 * time.Second, 9 * time.Second, false},
		"a clock corrected by a second": {6 * time.Second, 5 * time.Second, false},
		"a lid closed for an hour":      {time.Hour + 5*time.Second, 5 * time.Second, true},
		"just under the threshold":      {5*time.Second + threshold, 5 * time.Second, false},
		"just over":                     {5*time.Second + threshold + time.Millisecond, 5 * time.Second, true},
		"a clock set back":              {-time.Hour, 5 * time.Second, false},
	} {
		if got := slept(tt.wall, tt.mono, threshold); got != tt.want {
			t.Errorf("%s: slept = %v, want %v", name, got, tt.want)
		}
	}
}

func TestWatchSleepSignalsOnlyOnAWake(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wake := make(chan struct{}, 1)
	go watchSleep(ctx, Timing{Scale: 0.001}, wake)
	select {
	case <-wake:
		t.Fatal("a machine that did not sleep woke")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestFactsReplaceWhatTheManifestSaysOfTheHost(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	m := newTestMachine(t, &staticSampler{healthySample()}, &now)
	m.facts = &Facts{Hostname: "alpha", OS: "darwin", OSVersion: "15.2", Arch: "arm64"}
	got := m.Manifest(context.Background())
	if got.Hostname != "alpha" || got.OS != "darwin" || got.OSVersion != "15.2" || got.Arch != "arm64" || !got.Tmux.Present {
		t.Fatalf("manifest = %+v", got)
	}
}

// A refused env file is the machine's env_refused warning, raised by the provider probe and by a recheck, and cleared
// once the file is fixed: the sign-in checks and subscription detection stop, and the owner sees why.
func TestARefusedEnvFileIsAMachineWarning(t *testing.T) {
	refused := true
	p := &Prober{Dirs: []string{t.TempDir()}, Env: func(context.Context) ([]string, error) {
		if refused {
			return nil, errors.New("the env file can be read by its group or by others")
		}
		return nil, nil
	}}
	now := time.Now()
	m := NewMachine(p, &staticSampler{healthySample()}, func() time.Time { return now }, slog.New(slog.DiscardHandler))
	m.Manifest(t.Context())
	if !slices.Contains(m.Warnings(), protocol.WarnEnvRefused) {
		t.Fatalf("warnings after the probe = %v", m.Warnings())
	}
	refused = false
	m.Recheck(t.Context())
	if slices.Contains(m.Warnings(), protocol.WarnEnvRefused) {
		t.Fatalf("warnings after the fix = %v", m.Warnings())
	}
	refused = true
	m.Recheck(t.Context())
	m.Measure(t.Context(), 10*time.Second, 0)
	report, _ := m.PendingReport()
	if report == nil || !slices.Contains(report.Warnings, protocol.WarnEnvRefused) {
		t.Fatalf("the report does not carry the warning: %+v", report)
	}
}
