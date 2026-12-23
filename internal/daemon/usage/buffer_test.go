package usage

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/journal"
	"github.com/bkuberek/codeatc/internal/otel"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// queueHost journals through the daemon's real queue, which validates each event as the console will.
type queueHost struct {
	*fakeHost
	queue *daemon.Queue
}

func (h queueHost) Emit(ctx context.Context, e daemon.EventSpec) (protocol.Event, error) {
	return h.queue.Emit(ctx, e)
}

// bufferRig is a collector whose rollups go to a real journal, with the console unreachable: nothing is
// confirmed.
type bufferRig struct {
	*rig
	journal *journal.Journal
}

func newBufferRig(t *testing.T, maxAge time.Duration, maxBytes int64) *bufferRig {
	t.Helper()
	r := newRig(t)
	j, err := journal.Open(filepath.Join(t.TempDir(), "journal.db"), journal.WithClock(r.clock.Now), journal.WithRollupCap(maxAge, maxBytes))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = j.Close() })
	r.c.Attach(queueHost{fakeHost: r.host, queue: daemon.NewQueue(j, r.clock.Now)}, r.sessions)
	return &bufferRig{rig: r, journal: j}
}

// rollupMinutes sends one minute of Claude telemetry and closes it.
func (b *bufferRig) rollupMinutes(count int) {
	b.t.Helper()
	for i := 0; i < count; i++ {
		b.mustPost(otel.Metrics, metricsBody(claudeResource(),
			metricSpec{Name: otel.MetricClaudeTokenUsage, Value: float64(100 + i), At: b.at(0), Attrs: claudeAttrs(map[string]any{"type": "input"})},
			metricSpec{Name: otel.MetricClaudeCostUsage, Value: 0.01, At: b.at(0), Attrs: claudeAttrs(nil)},
		))
		b.step(MinuteGrace + time.Minute)
	}
}

func (b *bufferRig) pending() []protocol.Event {
	b.t.Helper()
	events, err := b.journal.Pending(context.Background(), 0, 10000, 64<<20)
	if err != nil {
		b.t.Fatal(err)
	}
	return events
}

func TestRollupsAreJournaledInOrderAndValidateAsTheConsoleWillCheckThem(t *testing.T) {
	b := newBufferRig(t, 7*24*time.Hour, 50<<20)
	b.sessions.set(claudeRow(claudeSID, laneA, 1, protocol.StateWorking))
	b.rollupMinutes(5)
	events := b.pending()
	if len(events) != 5 {
		t.Fatalf("events = %d", len(events))
	}
	for i, e := range events {
		if e.Seq != int64(i+1) || e.Type != protocol.EventUsageMinute || string(e.LaneID) != laneA || e.Generation != 1 {
			t.Errorf("event %d = %+v", i, e)
		}
		if err := e.ValidateUpload(); err != nil {
			t.Errorf("event %d: %v", i, err)
		}
	}
}

func TestTheSizeCapDropsTheOldestRollupsAndKeepsTheSequenceGapless(t *testing.T) {
	b := newBufferRig(t, 7*24*time.Hour, 1500)
	b.sessions.set(claudeRow(claudeSID, laneA, 1, protocol.StateWorking))
	b.rollupMinutes(8)
	// A window reading and a machine fact are never dropped by the rollup cap.
	b.c.emitWindows(context.Background(), []Reading{{Window: protocol.UsageWindow{
		Provider: "claude", WindowName: "five_hour", UsedPct: 50, Source: protocol.WindowSourceStatusline,
	}, ObservedAt: b.clock.Now().UnixMilli()}})
	b.rollupMinutes(2)

	dropped, err := b.journal.EnforceRollupCap(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if dropped == 0 || dropped >= 10 {
		t.Fatalf("dropped %d of 10 rollups: the cap must drop some, not all", dropped)
	}
	events := b.pending()
	if len(events) != 11 {
		t.Fatalf("events = %d, want 11 (10 rollups and a window)", len(events))
	}
	markers := 0
	var firstFull int
	for i, e := range events {
		if e.Seq != int64(i+1) {
			t.Fatalf("the sequence has a gap at %d: seq %d", i, e.Seq)
		}
		var u protocol.UsageMinute
		if e.Type == protocol.EventUsageMinute {
			if err := json.Unmarshal(e.Data, &u); err != nil {
				t.Fatal(err)
			}
		}
		switch {
		case e.Type == protocol.EventUsageWindow:
			if firstFull == 0 {
				firstFull = i
			}
		case u.Dropped:
			markers++
			if firstFull != 0 {
				t.Errorf("a marker at %d after a full rollup at %d: the oldest must go first", i, firstFull)
			}
			var keys map[string]any
			if err := json.Unmarshal(e.Data, &keys); err != nil || len(keys) != 2 || keys["dropped"] != true || u.MinuteAt == 0 {
				t.Errorf("marker data = %s: it holds only dropped and minute_at", e.Data)
			}
			if err := e.ValidateUpload(); err != nil {
				t.Errorf("a marker the console would refuse: %v", err)
			}
		default:
			if firstFull == 0 {
				firstFull = i
			}
			if u.InputTokens == 0 {
				t.Errorf("a kept rollup is empty: %s", e.Data)
			}
		}
	}
	if markers != dropped {
		t.Errorf("markers = %d, dropped = %d", markers, dropped)
	}
}

func TestRollupsOlderThanSevenDaysAreDroppedWhateverTheirSize(t *testing.T) {
	b := newBufferRig(t, 7*24*time.Hour, 50<<20)
	b.sessions.set(claudeRow(claudeSID, laneA, 1, protocol.StateWorking))
	b.rollupMinutes(3)
	b.clock.Advance(7*24*time.Hour + time.Hour)
	b.rollupMinutes(1)
	dropped, err := b.journal.EnforceRollupCap(context.Background())
	if err != nil || dropped != 3 {
		t.Fatalf("dropped = %d, err = %v", dropped, err)
	}
	events := b.pending()
	if len(events) != 4 {
		t.Fatalf("events = %d", len(events))
	}
	for i, e := range events {
		var u protocol.UsageMinute
		_ = json.Unmarshal(e.Data, &u)
		if want := i < 3; u.Dropped != want {
			t.Errorf("event %d dropped = %v, want %v", i, u.Dropped, want)
		}
	}
}

func TestRollupsThatTheConsoleConfirmedAreNotDropped(t *testing.T) {
	b := newBufferRig(t, 7*24*time.Hour, 800)
	b.sessions.set(claudeRow(claudeSID, laneA, 1, protocol.StateWorking))
	b.rollupMinutes(6)
	if err := b.journal.Confirm(context.Background(), 6); err != nil {
		t.Fatal(err)
	}
	dropped, err := b.journal.EnforceRollupCap(context.Background())
	if err != nil || dropped != 0 {
		t.Errorf("dropped = %d, err = %v: what the console confirmed is kept for its 24 hours", dropped, err)
	}
}
