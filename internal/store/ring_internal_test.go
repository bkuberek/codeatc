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
