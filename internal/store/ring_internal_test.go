package store

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// refusingDB fails the test on any query: the ring reads and writes nothing in the database.
type refusingDB struct{ t *testing.T }

func (d refusingDB) Exec(context.Context, string, ...any) (execResult, error) {
	d.t.Fatal("the ring ran a statement")
	return execResult{}, nil
}

func (d refusingDB) Query(context.Context, string, ...any) (*rows, error) {
	d.t.Fatal("the ring ran a query")
	return nil, nil
}

func (d refusingDB) QueryRow(context.Context, string, ...any) row {
	d.t.Fatal("the ring ran a query")
	return row{}
}

func reportJSON(t *testing.T, load, avg10 float64, available int64, pressure string, running int) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(protocol.ResourceReport{
		Machine: protocol.MachineReport{Cores: 16, MachineLoad: protocol.MachineLoad{
			Load1: load, Load5: load / 2, Load15: load / 4, MemoryTotalBytes: 64 << 30, MemoryAvailableBytes: available,
			MemoryPressure: pressure, MemoryPressureSomeAvg10: &avg10,
		}},
		SessionsRunning: running,
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func ringQueries(t *testing.T, now *time.Time) *Queries {
	return &Queries{stats: newStatsState(), db: refusingDB{t}, now: func() time.Time { return *now }}
}

// Six reports in a minute make one sample: the last values, the largest load, the smallest memory, the worst pressure
// and the most sessions. A minute with no report is absent, an old report sent again changes nothing, a sample older
// than 24 hours is gone, five-minute steps fold their minutes, and revoking drops the ring; nothing reads the database.
func TestTheResourceRing(t *testing.T) {
	now := time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC)
	q := ringQueries(t, &now)
	ring := q.stats.ring
	feed := func(at time.Time, load, avg10 float64, available int64, pressure string, running int) {
		t.Helper()
		s, ok := sampleOf(reportJSON(t, load, avg10, available, pressure, running))
		if !ok {
			t.Fatal("a report with a machine section gave no sample")
		}
		ring.add("m", at.UnixMilli(), s)
	}
	start := now.Add(-10 * time.Minute)
	pressures := []string{"normal", "critical", "warn", "normal", "normal", "normal"}
	for i := range 6 {
		feed(start.Add(time.Duration(i)*10*time.Second), float64(i+1), float64(i%3), int64(40-i%4)<<30, pressures[i], i%3)
	}
	feed(start.Add(2*time.Minute), 9, 0, 30<<30, "normal", 1)  // the minute between is absent
	feed(start.Add(30*time.Second), 99, 99, 1, "critical", 99) // before the newest sample's minute: ignored

	got := q.ResourceSamples("m", StepMinute)
	if len(got) != 2 {
		t.Fatalf("samples = %+v", got)
	}
	s := got[0]
	if s.T != start.UnixMilli() || s.Load1 != 6 || s.Load1Max != 6 || s.Load5 != 3 || s.MemoryAvailableBytes != 39<<30 ||
		s.MemoryAvailableMinBytes != 37<<30 || s.MemoryPressure != "critical" || s.SessionsRunningMax != 2 ||
		s.MemoryPressureSomeAvg10Max == nil || *s.MemoryPressureSomeAvg10Max != 2 || s.Cores != 16 {
		t.Fatalf("the minute = %+v", s)
	}
	if got[1].T != start.Add(2*time.Minute).UnixMilli() {
		t.Fatalf("the second sample = %+v", got[1])
	}

	five := q.ResourceSamples("m", Step5Min)
	if len(five) != 1 || five[0].T != start.UnixMilli() || five[0].Load1 != 9 || five[0].Load1Max != 9 ||
		five[0].MemoryAvailableMinBytes != 30<<30 || five[0].MemoryPressure != "critical" {
		t.Fatalf("five-minute steps = %+v", five)
	}

	now = now.Add(24*time.Hour - 9*time.Minute)
	if got := q.ResourceSamples("m", StepMinute); len(got) != 1 {
		t.Fatalf("after a day, samples = %+v", got)
	}
	// A minute a day later reuses the slot of the minute a day before.
	feed(now, 1, 0, 1<<30, "normal", 0)
	if got := q.ResourceSamples("m", StepMinute); len(got) != 2 || got[1].Load1Max != 1 {
		t.Fatalf("after reusing a slot = %+v", got)
	}
	ring.drop("m")
	if got := q.ResourceSamples("m", StepMinute); len(got) != 0 {
		t.Fatalf("after revoking = %+v", got)
	}
	if _, ok := sampleOf(json.RawMessage(`{"sessions_running":2}`)); ok {
		t.Fatal("a report with no machine section gave a sample")
	}
}

// readingsReport is a report with the readings of machine health set by the caller.
func readingsReport(t *testing.T, set func(*protocol.MachineReadings)) json.RawMessage {
	t.Helper()
	report := protocol.ResourceReport{Machine: protocol.MachineReport{
		Cores:       4,
		MachineLoad: protocol.MachineLoad{MemoryTotalBytes: 8 << 30, MemoryAvailableBytes: 4 << 30, MemoryPressure: protocol.PressureNormal},
	}}
	set(&report.Machine.MachineReadings)
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// Six reports in a minute make one sample of the readings too: the last and the largest CPU use, the last swap, the
// largest pressures; a reading only the earlier reports had keeps its last value, and one no report had stays nil.
func TestTheRingKeepsTheReadingsOfAMinute(t *testing.T) {
	now := time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC)
	q := ringQueries(t, &now)
	start := now.Add(-10 * time.Minute)
	cpus := []float64{10, 37, 20, 5, 12, 18.4}
	for i, cpu := range cpus {
		raw := readingsReport(t, func(r *protocol.MachineReadings) {
			r.CPUUsedPct = &cpu
			swapTotal, swapUsed := int64(8<<30), int64(i)<<20
			r.SwapTotalBytes, r.SwapUsedBytes = &swapTotal, &swapUsed
			cpuP, memP := float64(i), 0.1
			r.CPUPressureSomeAvg60, r.MemoryPressureSomeAvg60 = &cpuP, &memP
			if i < 3 { // only the first three reports have an io pressure
				io := float64(10 * (i + 1))
				r.IOPressureSomeAvg60 = &io
			}
		})
		s, ok := sampleOf(raw)
		if !ok {
			t.Fatal("no sample")
		}
		q.stats.ring.add("m", start.Add(time.Duration(i)*10*time.Second).UnixMilli(), s)
	}
	got := q.ResourceSamples("m", StepMinute)
	if len(got) != 1 {
		t.Fatalf("samples = %+v", got)
	}
	s := got[0]
	if s.CPUUsedPct == nil || *s.CPUUsedPct != 18.4 || s.CPUUsedPctMax == nil || *s.CPUUsedPctMax != 37 {
		t.Errorf("cpu = %v, max %v: want the last 18.4 and the largest 37", s.CPUUsedPct, s.CPUUsedPctMax)
	}
	if s.SwapTotalBytes == nil || *s.SwapTotalBytes != 8<<30 || s.SwapUsedBytes == nil || *s.SwapUsedBytes != 5<<20 {
		t.Errorf("swap = %v of %v: want the last", s.SwapUsedBytes, s.SwapTotalBytes)
	}
	if s.CPUPressureSomeAvg60Max == nil || *s.CPUPressureSomeAvg60Max != 5 || s.MemoryPressureSomeAvg60Max == nil || *s.MemoryPressureSomeAvg60Max != 0.1 {
		t.Errorf("pressures = cpu %v memory %v", s.CPUPressureSomeAvg60Max, s.MemoryPressureSomeAvg60Max)
	}
	if s.IOPressureSomeAvg60Max == nil || *s.IOPressureSomeAvg60Max != 30 {
		t.Errorf("io pressure = %v: the largest of the reports that had one", s.IOPressureSomeAvg60Max)
	}

	// A minute whose reports had none of the readings has none, and the sample does not share the report's pointers.
	raw := readingsReport(t, func(*protocol.MachineReadings) {})
	bare, _ := sampleOf(raw)
	q.stats.ring.add("m", now.Add(-5*time.Minute).UnixMilli(), bare)
	got = q.ResourceSamples("m", StepMinute)
	if len(got) != 2 || got[1].CPUUsedPct != nil || got[1].CPUUsedPctMax != nil || got[1].SwapTotalBytes != nil ||
		got[1].CPUPressureSomeAvg60Max != nil || got[1].MemoryPressureSomeAvg60Max != nil || got[1].IOPressureSomeAvg60Max != nil {
		t.Fatalf("a minute without readings = %+v", got)
	}
	cpu := 40.0
	shared := protocol.MachineReport{Cores: 1, MachineLoad: protocol.MachineLoad{MemoryTotalBytes: 1}, MachineReadings: protocol.MachineReadings{CPUUsedPct: &cpu}}
	rawShared, _ := json.Marshal(protocol.ResourceReport{Machine: shared})
	a, _ := sampleOf(rawShared)
	*a.CPUUsedPct = 1
	if cpu != 40 {
		t.Fatal("a sample shares the report's pointer")
	}

	// The five-minute step folds the same way: the last of the lasts, the largest of the largests; the minute
	// without readings changes none of them.
	five := q.ResourceSamples("m", Step5Min)
	if len(five) < 1 || five[0].CPUUsedPct == nil {
		t.Fatalf("five-minute steps = %+v", five)
	}
	var withCPU *ResourceSample
	for i := range five {
		if five[i].CPUUsedPctMax != nil {
			withCPU = &five[i]
		}
	}
	if withCPU == nil || *withCPU.CPUUsedPctMax != 37 || withCPU.IOPressureSomeAvg60Max == nil || *withCPU.IOPressureSomeAvg60Max != 30 {
		t.Fatalf("five-minute steps = %+v", five)
	}
}

// LatestResourceSamples answers only the newest minutes asked for, oldest first, and fewer when minutes are missing.
func TestLatestResourceSamplesAnswersTheMinutesAskedFor(t *testing.T) {
	now := time.Date(2026, 12, 13, 15, 0, 30, 0, time.UTC)
	q := ringQueries(t, &now)
	bare := readingsReport(t, func(*protocol.MachineReadings) {})
	for i := 30; i >= 0; i-- {
		s, _ := sampleOf(bare)
		s.Load1 = float64(i)
		q.stats.ring.add("m", now.Add(-time.Duration(i)*time.Minute).UnixMilli(), s)
	}
	got := q.LatestResourceSamples("m", 10)
	if len(got) != 10 {
		t.Fatalf("%d samples, want the last 10", len(got))
	}
	for i, s := range got {
		if want := float64(9 - i); s.Load1 != want {
			t.Errorf("sample %d has load %v, want %v: oldest first, the newest minute last", i, s.Load1, want)
		}
	}
	if got := q.LatestResourceSamples("m", 0); len(got) != 0 {
		t.Errorf("0 minutes gave %d samples", len(got))
	}
	if got := q.LatestResourceSamples("nobody", 10); len(got) != 0 {
		t.Errorf("an unknown machine gave %d samples", len(got))
	}

	// Minutes without a report are missing from the answer, not zero.
	q2 := ringQueries(t, &now)
	for _, i := range []int{5, 1, 0} {
		s, _ := sampleOf(bare)
		q2.stats.ring.add("m", now.Add(-time.Duration(i)*time.Minute).UnixMilli(), s)
	}
	if got := q2.LatestResourceSamples("m", 10); len(got) != 3 {
		t.Fatalf("%d samples, want 3 with the gaps absent", len(got))
	}
	if got := q2.LatestResourceSamples("m", 3); len(got) != 2 {
		t.Fatalf("%d samples in the last 3 minutes, want 2", len(got))
	}
}
