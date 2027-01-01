package usage

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// journalHost applies what atcd's Emit does before it journals a usage event: the hold, then the tag.
type journalHost struct {
	*fakeHost
	c *Collector
}

func (h journalHost) Emit(ctx context.Context, e daemon.EventSpec) (protocol.Event, error) {
	if h.c.HoldUsage(e) {
		return protocol.Event{}, nil
	}
	return h.fakeHost.Emit(ctx, h.c.TagUsage(e))
}

// statuslineRig is a collector that has just started, with a status line drop file that was written before.
type statuslineRig struct {
	*emailRig
	dir string
}

func newStatuslineRig(t *testing.T) *statuslineRig {
	t.Helper()
	e := newEmailRig(t)
	e.c.Attach(journalHost{e.host, e.c}, e.sessions)
	return &statuslineRig{emailRig: e, dir: filepath.Join(e.stateDir, LimitsDirName)}
}

// write puts the session's status line file down as it was written at the given time.
func (s *statuslineRig) write(t *testing.T, pct float64, at time.Time) {
	t.Helper()
	drop(t, s.dir, dropSID, func(b map[string]any) {
		b["written_at"] = float64(at.Unix())
		b["rate_limits"] = map[string]any{"seven_day": map[string]any{"used_percentage": pct, "resets_at": s.clock.Now().Add(48 * time.Hour).Unix()}}
	})
}

// firstPass is what happens after atcd starts: the window reader runs first, then the first detection pass, and the
// held readings are released.
func (s *statuslineRig) firstPass() {
	s.c.pollLimits(context.Background())
	s.clock.Advance(10 * time.Second)
	s.poll()
	s.c.releaseWindows(context.Background())
}

func (s *statuslineRig) windows(t *testing.T) []protocol.UsageWindow {
	t.Helper()
	var out []protocol.UsageWindow
	for _, ev := range s.host.ofType(protocol.EventUsageWindow) {
		w, ok := ev.Data.(protocol.UsageWindow)
		if !ok {
			t.Fatalf("window data is %T", ev.Data)
		}
		out = append(out, w)
	}
	return out
}

// X134: atcd forgets what it reported when it restarts, so it reads the newest reading of each window again. A
// reading that was written long before the first detection cannot be told from one of another login, so it went out
// unattributed; the console, which had dropped its first copy as too close to another reading, stored it as a row
// with no subscription. A machine that has a key does not report it.
func TestARestartDoesNotReplayAnOldStatuslineReadingUnattributed(t *testing.T) {
	s := newStatuslineRig(t)
	s.write(t, 5, s.clock.Now().Add(-10*time.Minute))
	s.firstPass()
	if key := s.c.subscription(protocol.ProviderClaude).SubscriptionKey; key == "" {
		t.Fatal("no Claude detection")
	}
	if got := s.windows(t); len(got) != 0 {
		t.Fatalf("the restart replayed %+v", got)
	}

	// The status line writes again, and that reading carries the key.
	s.clock.Advance(time.Minute)
	s.write(t, 6, s.clock.Now())
	s.c.pollLimits(context.Background())
	got := s.windows(t)
	if len(got) != 1 || got[0].UsedPct != 6 || got[0].SubscriptionKey != s.c.subscription(protocol.ProviderClaude).SubscriptionKey {
		t.Fatalf("a new reading was reported as %+v", got)
	}
}

// A reading written in the minute before the first detection is the login's: it is kept, with the key.
func TestARestartKeepsAFreshStatuslineReading(t *testing.T) {
	s := newStatuslineRig(t)
	s.write(t, 5, s.clock.Now().Add(-20*time.Second))
	s.firstPass()
	got := s.windows(t)
	if len(got) != 1 || got[0].SubscriptionKey == "" {
		t.Fatalf("a fresh reading was reported as %+v", got)
	}
}

// With no key to attribute it to, an old reading is still reported, unattributed: the machine's own readings are all
// its usage view has.
func TestARestartReportsAnOldStatuslineReadingWhenTheMachineHasNoKey(t *testing.T) {
	s := newStatuslineRig(t)
	s.claude.set([]byte(`{"loggedIn": false}`), nil)
	s.write(t, 5, s.clock.Now().Add(-10*time.Minute))
	s.firstPass()
	got := s.windows(t)
	if len(got) != 1 || got[0].SubscriptionKey != "" {
		t.Fatalf("an old reading with no detected key was reported as %+v", got)
	}
}

// Only the first detection after the start sets the line: a reading that predates a later change of login, which
// the same run has seen, is left unattributed as before.
func TestAReadingBeforeALaterLoginChangeIsStillReportedUnattributed(t *testing.T) {
	s := newStatuslineRig(t)
	s.firstPass()
	s.clock.Advance(10 * time.Minute)
	s.write(t, 5, s.clock.Now())
	s.clock.Advance(10 * time.Minute)
	s.claude.set(liveStatus(t, otherOrg, "beta@example.com"), nil)
	s.c.WakeSubscriptions()
	s.poll()
	s.c.pollLimits(context.Background())
	got := s.windows(t)
	if len(got) != 1 || got[0].SubscriptionKey != "" {
		t.Fatalf("a reading of the earlier login was reported as %+v", got)
	}
}
