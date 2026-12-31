package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/fakeconsole"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// snapshots records the desired states a handler is given.
type snapshots struct {
	mu   sync.Mutex
	got  []protocol.DesiredState
	fail atomic.Int32 // the number of calls to refuse
}

func (s *snapshots) Apply(_ context.Context, d protocol.DesiredState) error {
	if s.fail.Add(-1) >= 0 {
		return errors.New("not now")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, d)
	return nil
}

func (s *snapshots) all() []protocol.DesiredState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]protocol.DesiredState(nil), s.got...)
}

func (s *snapshots) last() (protocol.DesiredState, bool) {
	all := s.all()
	if len(all) == 0 {
		return protocol.DesiredState{}, false
	}
	return all[len(all)-1], true
}

// specDesired returns the desired state of the spec's example, which holds every kind of item.
func specDesired(t *testing.T) protocol.DesiredState {
	t.Helper()
	raw, err := os.ReadFile("../protocol/testdata/desired.json")
	if err != nil {
		t.Fatal(err)
	}
	var d protocol.DesiredState
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	if err := d.Validate(); err != nil {
		t.Fatalf("the spec's example does not validate: %v", err)
	}
	return d
}

func TestDesiredStateIsReadAtStartAndOnEveryHint(t *testing.T) {
	r := newRig(t)
	handler := &snapshots{}
	r.start(func(c *daemon.Config) { c.Handler = handler })
	eventually(t, "the first snapshot", func() bool { _, ok := handler.last(); return ok })

	rev := r.console.SetDesired(specDesired(t))
	eventually(t, "the hinted snapshot", func() bool {
		got, ok := handler.last()
		return ok && got.Rev == rev
	})
	got, _ := handler.last()
	if len(got.Launches) == 0 || len(got.Stops) == 0 || len(got.Messages) == 0 || len(got.Relays) == 0 || len(got.WorktreeRemovals) == 0 {
		t.Fatalf("the handler got an incomplete snapshot: %s", mustJSON(got))
	}
	// The heartbeat tells the console which revision atcd holds.
	eventually(t, "a heartbeat with the held revision", func() bool {
		beat, ok := lastBeat(r.console)
		return ok && beat.DesiredRev == rev
	})
	// An unchanged answer reaches the handler never: atcd holds the revision.
	// Each heartbeat brings the console's revision: five more of them, with no new one, read nothing again.
	before, reads, beats := len(handler.all()), r.console.Calls(fakeconsole.RouteDesired), len(r.console.Heartbeats())
	eventually(t, "five more heartbeats", func() bool { return len(r.console.Heartbeats()) >= beats+5 })
	if after := len(handler.all()); after != before {
		t.Fatalf("the handler was called %d more times with no new revision", after-before)
	}
	if after := r.console.Calls(fakeconsole.RouteDesired); after != reads {
		t.Fatalf("atcd read desired state %d more times with no new revision", after-reads)
	}
}

func TestMalformedItemIsDroppedAndTheRestIsApplied(t *testing.T) {
	r := newRig(t)
	handler := &snapshots{}
	r.start(func(c *daemon.Config) { c.Handler = handler })
	eventually(t, "the first snapshot", func() bool { _, ok := handler.last(); return ok })

	d := specDesired(t)
	broken := d.Launches[0]
	broken.Generation = 0 // one malformed launch
	d.Launches = append([]protocol.LaunchItem{broken}, d.Launches...)
	rev := r.console.SetDesired(d)
	eventually(t, "the snapshot", func() bool {
		got, ok := handler.last()
		return ok && got.Rev == rev
	})
	got, _ := handler.last()
	if len(got.Launches) != len(d.Launches)-1 {
		t.Fatalf("the handler got %d launches of %d: the malformed one must go and the valid one stay", len(got.Launches), len(d.Launches))
	}
	if len(got.Stops) != len(d.Stops) || len(got.Messages) != len(d.Messages) {
		t.Fatal("a malformed launch held back the stops and messages beside it")
	}
}

func TestLostHintIsCaughtByTheHeartbeat(t *testing.T) {
	r := newRig(t)
	handler := &snapshots{}
	r.start(func(c *daemon.Config) { c.Handler = handler })
	eventually(t, "the first snapshot", func() bool { _, ok := handler.last(); return ok })
	rev := r.console.SetDesiredQuietly(specDesired(t))
	eventually(t, "the snapshot with no hint", func() bool {
		got, ok := handler.last()
		return ok && got.Rev == rev
	})
}

func TestHandlerThatFailsIsAskedAgain(t *testing.T) {
	r := newRig(t)
	handler := &snapshots{}
	handler.fail.Store(3)
	r.start(func(c *daemon.Config) { c.Handler = handler })
	eventually(t, "the snapshot to be applied after three refusals", func() bool { _, ok := handler.last(); return ok })
	if got, _ := handler.last(); got.Rev != 1 {
		t.Fatalf("rev = %d", got.Rev)
	}
}

func TestHandlersApplyInTurnAndStopAtTheFirstError(t *testing.T) {
	var calls []string
	record := func(name string, err error) daemon.DesiredHandler {
		return daemon.DesiredFunc(func(context.Context, protocol.DesiredState) error {
			calls = append(calls, name)
			return err
		})
	}
	boom := errors.New("boom")
	err := daemon.Handlers{record("a", nil), record("b", boom), record("c", nil)}.Apply(context.Background(), protocol.DesiredState{})
	if !errors.Is(err, boom) || len(calls) != 2 {
		t.Fatalf("err = %v, calls = %v", err, calls)
	}
}

func TestProjectsOfDesiredStateReachTheSource(t *testing.T) {
	r := newRig(t)
	r.start()
	host := r.source.Host(t)
	if len(host.Projects()) != 0 {
		t.Fatal("projects before any desired state")
	}
	d := specDesired(t)
	r.console.SetDesired(d)
	eventually(t, "the registry", func() bool { return len(host.Projects()) == len(d.Projects) })
}

// The worktree root of desired state reaches the host as the console names it: a path, "" for none, which atcd never
// replaces with the default root, and the default root below the home only when the console names no root at all.
func TestWorktreeRootOfDesiredStateReachesTheHost(t *testing.T) {
	r := newRig(t)
	home := shortDir(t)
	r.start(func(c *daemon.Config) { c.Home = home })
	roots := r.source.Host(t).(interface{ WorktreeRoot() string })
	for _, c := range []struct {
		sent *string
		want string
	}{
		{new("/srv/worktrees"), "/srv/worktrees"},
		{new(""), ""},
		{nil, filepath.Join(home, "development", ".worktrees")},
		{new(""), ""},
	} {
		// Each case names another root than the one before, so the host's answer shows the snapshot was applied.
		d := specDesired(t)
		d.WorktreeRoot = c.sent
		r.console.SetDesired(d)
		eventually(t, "the worktree root "+c.want, func() bool { return roots.WorktreeRoot() == c.want })
	}
}

func TestWatchStreamThatGoesQuietIsReconnected(t *testing.T) {
	r := newRig(t)
	r.start(func(c *daemon.Config) {
		c.Dial = func(identity daemon.Identity, credential string) (link.Link, error) {
			client, err := link.New(link.ServerLink{URL: identity.ConsoleURL}, link.WithWatchIdle(150*time.Millisecond))
			if err != nil {
				return nil, err
			}
			return client.WithIdentity(identity.MachineID, credential), nil
		}
	})
	eventually(t, "the watch stream", func() bool { return r.console.WatchOpens() == 1 })
	// The stream stops sending even its keepalives: three of them missed is a dead stream.
	r.console.SilenceWatch(true)
	eventually(t, "a second stream", func() bool { return r.console.WatchOpens() >= 2 })
	r.console.SilenceWatch(false)
	// The session was never reopened for it.
	if n := len(r.console.Sessions()); n != 1 {
		t.Fatalf("%d sessions: a dead watch stream does not end the epoch", n)
	}
}

func TestWatchFailuresDoNotStopTheHeartbeat(t *testing.T) {
	r := newRig(t)
	r.console.FailEvery(fakeconsole.RouteWatch, protocol.NewError(protocol.CodeUnavailable, "no streams today"))
	r.start()
	eventually(t, "heartbeats", func() bool { return len(r.console.Heartbeats()) >= 5 })
	eventually(t, "the watch stream to be tried again", func() bool { return r.console.Calls(fakeconsole.RouteWatch) >= 2 })
}

func TestWakeFromSleepReconnectsWatchAndHeartbeatsAtOnce(t *testing.T) {
	r := newRig(t)
	// A heartbeat every 10 s of the spec, which is 1 s here: far longer than the checks below take.
	r.console.SetHeartbeatMs(100_000)
	r.start()
	eventually(t, "the first heartbeat and stream", func() bool { return len(r.console.Heartbeats()) == 1 && r.console.WatchOpens() == 1 })

	r.wake <- struct{}{}
	eventually(t, "a heartbeat at once", func() bool { return len(r.console.Heartbeats()) == 2 })
	eventually(t, "the watch stream again", func() bool { return r.console.WatchOpens() == 2 })
	if n := len(r.console.Sessions()); n != 1 {
		t.Fatalf("%d sessions: a wake does not reopen the epoch", n)
	}
}

func TestWakeResetsTheBackoffOfAnAbsentConsole(t *testing.T) {
	r := newRig(t)
	clock := newFakeClock()
	r.console.SetDown(true)
	r.start(func(c *daemon.Config) { c.Timing = c.Timing.WithTimer(clock.timer) })
	// Let the backoff grow to its cap of 60 s of the spec.
	capLow, _ := backoffStep(100)
	failures := 1
	for wait := clock.timerMade(t, failures); wait < capLow; wait = clock.timerMade(t, failures) {
		clock.Advance(wait)
		failures++
	}
	// The machine wakes while atcd waits the longest: it tries again at once, and the wait after that starts over.
	r.wake <- struct{}{}
	reset := clock.timerMade(t, failures+1)
	if calls := r.console.Calls(fakeconsole.RouteSessions); calls != failures+1 {
		t.Fatalf("atcd tried %d times, want %d: the wake did not end the wait", calls, failures+1)
	}
	if low, high := backoffStep(1); reset < low || reset > high {
		t.Fatalf("the wait after the wake is %v, want %v to %v: the backoff was not reset", reset, low, high)
	}
	r.console.SetDown(false)
	clock.Advance(reset)
	eventually(t, "a session", func() bool { return len(r.console.Sessions()) == 1 })
}

func TestRetryAfterReplacesTheBackoff(t *testing.T) {
	r := newRig(t)
	// A 503 that asks for 10 s of the spec, which is 100 ms here, on every heartbeat.
	r.console.FailEvery(fakeconsole.RouteHeartbeat, protocol.NewError(protocol.CodeUnavailable, "the database is away").WaitFor(10*time.Second))
	r.start()
	eventually(t, "five heartbeat attempts", func() bool { return r.console.Calls(fakeconsole.RouteHeartbeat) >= 5 })
	times := r.console.CallTimes(fakeconsole.RouteHeartbeat)
	for i := 1; i < len(times) && i < 5; i++ {
		// The backoff alone would wait 10, 20, 40 and 80 ms; the 503 asked for 100 ms each time.
		if gap := times[i].Sub(times[i-1]); gap < 80*time.Millisecond || gap > time.Second {
			t.Fatalf("attempt %d came %v after the one before: the 503 asked for 100 ms", i, gap)
		}
	}
}

func TestHeartbeatWithAnotherNonceCountsAsFailed(t *testing.T) {
	r := newRig(t)
	// A console that answers every heartbeat with someone else's nonce proves nothing: the link never counts as up.
	r.console.SetWrongNonce(true)
	r.start()
	eventually(t, "several attempts", func() bool { return r.console.Calls(fakeconsole.RouteHeartbeat) >= 3 })
	status, err := localStatus(t, r)
	if err != nil {
		t.Fatal(err)
	}
	if status.Console.State == "connected" {
		t.Fatal("a heartbeat answered with another nonce was taken for a working link")
	}
}
