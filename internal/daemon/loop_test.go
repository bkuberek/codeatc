package daemon_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/fakeconsole"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	fakeconsole.Eventually(t, wait, what, condition)
}

// lanes returns n lane IDs.
func lanes(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = protocol.NewULID()
	}
	return out
}

// emitStopped journals n valid events and returns them in the order of their sequence.
func emitStopped(t *testing.T, host daemon.Host, n int) []protocol.Event {
	t.Helper()
	var events []protocol.Event
	for _, lane := range lanes(n) {
		event, err := host.Emit(context.Background(), stopped(lane))
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	return events
}

// assertStoredInOrder checks what the console stored: every sequence number from 1 to n once, in order, with the
// IDs and types of the events that were emitted.
func assertStoredInOrder(t *testing.T, c *fakeconsole.Console, want []protocol.Event) {
	t.Helper()
	got := c.Events()
	if len(got) != len(want) {
		t.Fatalf("the console stored %d events, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Seq != want[i].Seq || got[i].ID != want[i].ID || got[i].Type != want[i].Type {
			t.Fatalf("stored event %d is seq %d id %s, want seq %d id %s", i, got[i].Seq, got[i].ID, want[i].Seq, want[i].ID)
		}
		if i > 0 && got[i].Seq != got[i-1].Seq+1 {
			t.Fatalf("the sequence has a gap between %d and %d", got[i-1].Seq, got[i].Seq)
		}
	}
}

func TestOpensASessionAndHeartbeats(t *testing.T) {
	r := newRig(t)
	r.start()
	eventually(t, "two heartbeats", func() bool { return len(r.console.Heartbeats()) >= 2 })

	sessions := r.console.Sessions()
	if len(sessions) != 1 {
		t.Fatalf("atcd opened %d sessions, want 1", len(sessions))
	}
	session := sessions[0]
	if session.Protocol != protocol.Version || session.LabdVersion != "0.0.0-test" {
		t.Fatalf("session request = %s", mustJSON(session))
	}
	// It names the features it has built, and no other (worker-protocol.md, "Open a session and negotiate").
	wantFeatures := []string{
		protocol.FeatureHandles,
		protocol.FeatureLaunchOptions,
		protocol.FeatureTerminals,
		protocol.FeatureTmuxRename,
		protocol.FeatureIdleWorkerStops,
		protocol.FeatureOwnerOverride,
		protocol.FeatureWork,
		protocol.FeatureFolders,
		protocol.FeatureFiles,
		protocol.FeatureRoles,
		protocol.FeatureTerminalFiles,
		protocol.FeatureLaunchEffort,
		protocol.FeatureProviderLogin,
		protocol.FeatureCheckouts,
		protocol.FeatureAllPermissionModes,
		protocol.FeatureCommandEnter,
	}
	if !slices.Equal(session.Features, wantFeatures) {
		t.Fatalf("features = %v, want %v", session.Features, wantFeatures)
	}
	manifest := session.Manifest
	if manifest.Hostname == "" || manifest.OS == "" || manifest.Arch == "" || !manifest.Tmux.Present || manifest.Tmux.Version != "3.8" {
		t.Fatalf("manifest = %s", mustJSON(manifest))
	}
	if len(manifest.Providers) != 2 || manifest.Providers[0].Provider != protocol.ProviderClaude || !manifest.Providers[0].Present ||
		manifest.Providers[0].Version != "2.1.300" {
		t.Fatalf("providers = %s", mustJSON(manifest.Providers))
	}

	beats := r.console.Heartbeats()
	first := beats[0]
	if first.Epoch != r.console.Epoch() || first.Protocol != protocol.Version || !protocol.ValidULID(first.Nonce) {
		t.Fatalf("first heartbeat = %s", mustJSON(first))
	}
	if first.Report == nil || first.Report.Machine.Cores != 8 || !first.Report.Capacity.Available || first.Report.IntervalMs != 1000 {
		t.Fatalf("the first heartbeat's report = %s", mustJSON(first.Report))
	}
	if first.Snapshot != nil {
		t.Fatal("a daemon with no discovery sent a snapshot: the console would end every lane of the machine")
	}
	if beats[0].Nonce == beats[1].Nonce {
		t.Fatal("two heartbeats share a nonce")
	}
}

func TestUploadsEventsInOrderOnce(t *testing.T) {
	r := newRig(t)
	r.start()
	host := r.source.Host(t)
	events := emitStopped(t, host, 25)
	eventually(t, "all events stored", func() bool { return r.console.HighWater() == 25 })
	assertStoredInOrder(t, r.console, events)
	if r.console.Duplicates() != 0 {
		t.Fatalf("%d events were sent again though no answer was lost", r.console.Duplicates())
	}
}

func TestHeartbeatCarriesWhatTheConsoleHasConfirmed(t *testing.T) {
	r := newRig(t)
	r.start()
	host := r.source.Host(t)
	emitStopped(t, host, 3)
	eventually(t, "events stored", func() bool { return r.console.HighWater() == 3 })
	eventually(t, "a heartbeat that says so", func() bool {
		beat, ok := lastBeat(r.console)
		return ok && beat.EventsThrough == 3
	})
}

func TestNewJournalNumbersItsEventsAboveTheConsolesHighWater(t *testing.T) {
	r := newRig(t)
	// A state directory that was wiped, for a machine whose console holds 9311 events.
	r.console.SetHighWater(9311)
	r.console.SetDown(true)
	r.start()
	host := r.source.Host(t)
	// Discovery starts before the link does: these events are journaled before any session opens, and the console
	// would skip them as already processed if they kept the numbers 1 to 3.
	before := emitStopped(t, host, 3)
	r.console.SetDown(false)
	eventually(t, "the events stored", func() bool { return r.console.HighWater() == 9314 })
	stored := r.console.Events()
	if len(stored) != 3 {
		t.Fatalf("the console stored %d events, want the 3 of before the session", len(stored))
	}
	for i, event := range stored {
		if event.Seq != int64(9312+i) || event.ID != before[i].ID {
			t.Fatalf("stored event %d is seq %d id %s, want seq %d id %s", i, event.Seq, event.ID, 9312+i, before[i].ID)
		}
	}
	// And the events after the session carry on from there.
	after := emitStopped(t, host, 1)
	if after[0].Seq != 9315 {
		t.Fatalf("the next event is %d, want 9315", after[0].Seq)
	}
	eventually(t, "the next event stored", func() bool { return r.console.HighWater() == 9315 })
}

func TestJournalBehindTheConsolesHighWaterIsMovedUp(t *testing.T) {
	r := newRig(t)
	// A journal that had sessions, and was restored from a copy older than what the console holds.
	seedJournal(t, r, 40, 2)
	r.console.SetHighWater(500)
	r.start()
	host := r.source.Host(t)
	eventually(t, "a session", func() bool { return len(r.console.Heartbeats()) > 0 })
	events := emitStopped(t, host, 2)
	if events[0].Seq != 501 {
		t.Fatalf("the next event is %d, want 501", events[0].Seq)
	}
	eventually(t, "the events stored", func() bool { return r.console.HighWater() == 502 })
}

func TestEventsQueueWhileTheConsoleIsAwayAndReplayInOrder(t *testing.T) {
	r := newRig(t)
	r.start()
	host := r.source.Host(t)
	first := emitStopped(t, host, 2)
	eventually(t, "the first events stored", func() bool { return r.console.HighWater() == 2 })

	r.console.SetDown(true)
	var queued []protocol.Event
	for range 6 {
		tried := r.console.Calls(fakeconsole.RouteEvents)
		queued = append(queued, emitStopped(t, host, 3)...)
		// atcd tries to send them, and the console is away.
		eventually(t, "an upload while the console is away", func() bool { return r.console.Calls(fakeconsole.RouteEvents) > tried })
	}
	if got := r.console.HighWater(); got != 2 {
		t.Fatalf("the console stored events while it was away: high-water mark %d", got)
	}

	r.console.SetDown(false)
	eventually(t, "the backlog stored", func() bool { return r.console.HighWater() == int64(2+len(queued)) })
	assertStoredInOrder(t, r.console, append(first, queued...))
	if r.console.Duplicates() != 0 {
		t.Fatalf("a backlog sent %d events twice", r.console.Duplicates())
	}
}

// backoffStep returns the bounds of the nth wait of the backoff (counted from 1), as atcd scales it: one second
// doubling to the 60-second cap, each within the jitter.
func backoffStep(n int) (low, high time.Duration) {
	step := link.BackoffBase
	for range n - 1 {
		step = min(2*step, link.BackoffMax)
	}
	timing := daemon.Timing{Scale: scale}
	// A microsecond either side absorbs the rounding of the two multiplications.
	return timing.D(time.Duration(float64(step)*(1-link.BackoffJitter))) - time.Microsecond,
		timing.D(time.Duration(float64(step)*(1+link.BackoffJitter))) + time.Microsecond
}

func TestAbsentConsoleIsRetriedWithGrowingBackoff(t *testing.T) {
	r := newRig(t)
	clock := newFakeClock()
	r.console.SetDown(true)
	r.start(func(c *daemon.Config) { c.Timing = c.Timing.WithTimer(clock.timer) })
	// Nine failures take the backoff past its cap: each attempt waits the next step, and tries once when it ends.
	const failures = 9
	for attempt := 1; attempt <= failures; attempt++ {
		wait := clock.timerMade(t, attempt)
		if calls := r.console.Calls(fakeconsole.RouteSessions); calls != attempt {
			t.Fatalf("atcd tried %d times before its wait number %d", calls, attempt)
		}
		if low, high := backoffStep(attempt); wait < low || wait > high {
			t.Fatalf("wait %d is %v, want %v to %v", attempt, wait, low, high)
		}
		clock.Advance(wait)
	}
	// The tenth attempt fails as well; the console is back for the eleventh.
	last := clock.timerMade(t, failures+1)
	r.console.SetDown(false)
	clock.Advance(last)
	eventually(t, "a session once the console is back", func() bool { return len(r.console.Sessions()) == 1 })
}

func TestLostUploadAnswerIsResentWithoutDuplicates(t *testing.T) {
	r := newRig(t)
	// The console stores the first upload, and the answer never arrives.
	r.console.Fault(fakeconsole.RouteEvents, func(call int) *fakeconsole.Fault {
		if call == 1 {
			return &fakeconsole.Fault{DropReply: true}
		}
		return nil
	})
	r.start()
	host := r.source.Host(t)
	events := emitStopped(t, host, 3)
	eventually(t, "the events confirmed", func() bool {
		beat, ok := lastBeat(r.console)
		return ok && beat.EventsThrough == 3
	})
	assertStoredInOrder(t, r.console, events)
	if r.console.Duplicates() == 0 {
		t.Fatal("the upload was never sent again, so the test did not test a lost answer")
	}
}

func TestConsoleThatLostEventsGetsThemAgainFromItsHighWater(t *testing.T) {
	r := newRig(t)
	r.start()
	host := r.source.Host(t)
	first := emitStopped(t, host, 5)
	eventually(t, "five stored", func() bool { return r.console.HighWater() == 5 })

	// The console is restored from a backup that holds two of them.
	r.console.SetHighWater(2)
	sixth := emitStopped(t, host, 1)
	eventually(t, "the console caught up", func() bool { return r.console.HighWater() == 6 })

	var resent []int64
	for _, upload := range r.console.Uploads() {
		if upload[0] == 3 {
			resent = upload
		}
	}
	if len(resent) < 4 || resent[len(resent)-1] != 6 {
		t.Fatalf("atcd did not send 3 to 6 after the seq_gap: uploads %v", r.console.Uploads())
	}
	assertStoredInOrder(t, r.console, append(first, sixth...))
}

func TestJournalThatLostEventsFillsTheGapWithMarkers(t *testing.T) {
	r := newRig(t)
	// A journal that was pruned past what a restored console holds: it starts at 6, the console has 0.
	seedJournal(t, r, 5, 1)
	r.start()
	eventually(t, "the console caught up", func() bool { return r.console.HighWater() == 6 })
	events := r.console.Events()
	if len(events) != 6 {
		t.Fatalf("the console stored %d events, want 6", len(events))
	}
	for i, event := range events[:5] {
		if event.Type != protocol.EventUsageMinute || !strings.Contains(string(event.Data), `"dropped":true`) {
			t.Fatalf("event %d is %s %s, want a marker", i+1, event.Type, event.Data)
		}
	}
	if events[5].Type != protocol.EventSessionStopped {
		t.Fatalf("event 6 is %s", events[5].Type)
	}
	if len(r.console.Rejected()) != 0 {
		t.Fatalf("the console rejected %v", r.console.Rejected())
	}
}

func TestSmallBatchesWhenTheConsoleFindsOneTooLarge(t *testing.T) {
	r := newRig(t)
	r.console.SetMaxBatch(3)
	r.console.SetDown(true)
	r.start()
	host := r.source.Host(t)
	events := emitStopped(t, host, 20)
	r.console.SetDown(false)
	eventually(t, "all stored", func() bool { return r.console.HighWater() == 20 })
	assertStoredInOrder(t, r.console, events)
	for _, upload := range r.console.Uploads() {
		if len(upload) > 3 {
			t.Fatalf("an upload of %d events reached the console, which takes 3", len(upload))
		}
	}
}

func TestEventNoBatchSizeCanSendIsReplacedByAMarker(t *testing.T) {
	r := newRig(t)
	r.console.SetMaxEventBytes(300)
	r.start()
	host := r.source.Host(t)
	before := emitStopped(t, host, 2)
	huge := daemon.EventSpec{
		Type: protocol.EventUsageMinute, At: time.Now(),
		Data: protocol.UsageMinute{
			MinuteAt: time.Now().Truncate(time.Minute).UnixMilli(), Provider: protocol.ProviderCodex, Model: strings.Repeat("m", 600),
		},
	}
	hugeEvent, err := host.Emit(context.Background(), huge)
	if err != nil {
		t.Fatal(err)
	}
	after := emitStopped(t, host, 2)
	eventually(t, "everything stored", func() bool { return r.console.HighWater() == 5 })

	stored := r.console.Events()
	if len(stored) != 5 {
		t.Fatalf("stored %d events, want 5", len(stored))
	}
	if stored[2].Seq != hugeEvent.Seq || stored[2].ID != hugeEvent.ID || !strings.Contains(string(stored[2].Data), `"dropped":true`) {
		t.Fatalf("the oversized event is %s %s, want a marker with its seq and ID", stored[2].Type, stored[2].Data)
	}
	if stored[0].ID != before[0].ID || stored[4].ID != after[1].ID {
		t.Fatal("the events around it were lost")
	}
}

func TestRollupsAreCappedWhileTheConsoleIsAway(t *testing.T) {
	r := newRig(t)
	r.console.SetDown(true)
	r.start(func(c *daemon.Config) {
		c.JournalOptions = []journalOption{withRollupCap(time.Hour, 900)}
	})
	host := r.source.Host(t)
	minute := time.Now().Truncate(time.Minute)
	var rollups []protocol.Event
	for i := range 12 {
		spec := usageMinute(minute.Add(time.Duration(i) * time.Minute))
		spec.Data = protocol.UsageMinute{
			MinuteAt: minute.Add(time.Duration(i) * time.Minute).UnixMilli(), Provider: protocol.ProviderClaude,
			Model: strings.Repeat("x", 100), InputTokens: int64(i + 1),
		}
		event, err := host.Emit(context.Background(), spec)
		if err != nil {
			t.Fatal(err)
		}
		rollups = append(rollups, event)
	}
	// The cap is applied every minute of the spec, which is 600 ms here.
	eventually(t, "the cap to apply", func() bool { return journalRollupBytes(t, r) <= 900 })

	r.console.SetDown(false)
	eventually(t, "the backlog stored", func() bool { return r.console.HighWater() == 12 })
	stored := r.console.Events()
	markers := 0
	for i, event := range stored {
		if event.Seq != rollups[i].Seq || event.ID != rollups[i].ID {
			t.Fatalf("event %d lost its seq or ID to the cap", i)
		}
		if strings.Contains(string(event.Data), `"dropped":true`) {
			markers++
			if markers != i+1 {
				t.Fatalf("a marker at position %d follows a rollup: the oldest must go first", i+1)
			}
		}
	}
	if markers == 0 || markers == len(stored) {
		t.Fatalf("%d of %d rollups were dropped", markers, len(stored))
	}
	if len(r.console.Rejected()) != 0 {
		t.Fatalf("the console rejected %v", r.console.Rejected())
	}
}

func TestRestartKeepsTheJournalAndTheSequence(t *testing.T) {
	r := newRig(t)
	r.console.SetDown(true)
	first := r.start()
	host := r.source.Host(t)
	events := emitStopped(t, host, 4)
	if err := first.Stop(); err != nil {
		t.Fatal(err)
	}

	// A new atcd process finds the events on disk, and the console takes them in order.
	r.console.SetDown(false)
	r.start()
	host = r.source.Host(t)
	eventually(t, "the events journaled before the restart", func() bool { return r.console.HighWater() == 4 })
	more := emitStopped(t, host, 2)
	if more[0].Seq != 5 {
		t.Fatalf("the sequence restarted at %d after a restart, want 5", more[0].Seq)
	}
	eventually(t, "the new events", func() bool { return r.console.HighWater() == 6 })
	assertStoredInOrder(t, r.console, append(events, more...))
}

func TestEachProcessStartOpensAnEpoch(t *testing.T) {
	r := newRig(t)
	first := r.start()
	eventually(t, "the first epoch", func() bool { return r.console.Epoch() == 1 && len(r.console.Heartbeats()) > 0 })
	if err := first.Stop(); err != nil {
		t.Fatal(err)
	}
	r.start()
	eventually(t, "the second epoch", func() bool { return r.console.Epoch() == 2 })
	eventually(t, "heartbeats of the second epoch", func() bool {
		beat, ok := lastBeat(r.console)
		return ok && beat.Epoch == 2
	})
}

func TestEventsThatTheConsoleWouldRejectAreRefusedAtTheSource(t *testing.T) {
	r := newRig(t)
	r.start()
	host := r.source.Host(t)
	for name, spec := range map[string]daemon.EventSpec{
		"unknown type":            {Type: "session.bogus", Data: struct{}{}},
		"type the console writes": {Type: protocol.EventSessionStateChanged, LaneID: protocol.NewULID(), Generation: 1, Data: protocol.StateChanged{}},
		"payload that fails":      {Type: protocol.EventSessionStopped, LaneID: protocol.NewULID(), Generation: 1, Data: protocol.SessionStopped{Mode: "nope"}},
		"lane without generation": {Type: protocol.EventSessionStopped, LaneID: protocol.NewULID(), Data: protocol.SessionStopped{Mode: "graceful", EndReason: "stopped"}},
	} {
		if _, err := host.Emit(context.Background(), spec); err == nil {
			t.Errorf("%s was journaled", name)
		}
	}
	// A valid event after them: the journal keeps its order, so anything refused that was journaled anyway would
	// reach the console before it.
	valid := emitStopped(t, host, 1)
	eventually(t, "the valid event stored", func() bool { return r.console.HighWater() == valid[0].Seq })
	if stored := r.console.Events(); len(stored) != 1 || stored[0].ID != valid[0].ID {
		t.Fatalf("the console stored %s though every emit before the valid one was refused", mustJSON(stored))
	}
}

func TestConcurrentEmittersKeepTheSequenceGapless(t *testing.T) {
	r := newRig(t)
	r.start()
	host := r.source.Host(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				if _, err := host.Emit(context.Background(), stopped(protocol.NewULID())); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	eventually(t, "80 events", func() bool { return r.console.HighWater() == 80 })
	events := r.console.Events()
	for i, event := range events {
		if event.Seq != int64(i+1) {
			t.Fatalf("event %d is seq %d", i, event.Seq)
		}
	}
}
