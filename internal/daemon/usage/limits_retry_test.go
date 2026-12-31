package usage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestFailedWindowJournalIsRetried(t *testing.T) {
	for _, stage := range []string{"initial", "changed", "refresh"} {
		t.Run(stage, func(t *testing.T) {
			r := newRig(t)
			dir := filepath.Join(r.stateDir, LimitsDirName)
			drop(t, dir, dropSID, nil)
			if stage != "initial" {
				if got := r.c.pollLimits(t.Context()); got != 2 {
					t.Fatalf("initial emitted %d", got)
				}
				r.clock.Advance(WindowRefresh)
				drop(t, dir, dropSID, func(b map[string]any) {
					b["written_at"] = float64(r.clock.Now().Unix())
					if stage == "changed" {
						b["rate_limits"].(map[string]any)["five_hour"].(map[string]any)["used_percentage"] = 90.0
					}
				})
			}
			r.host.failEmit = errors.New("synthetic journal unavailable")
			if got := r.c.pollLimits(t.Context()); got != 0 {
				t.Fatalf("failed journal emitted %d", got)
			}
			r.host.failEmit = nil
			// Recovery needs neither a rewritten file nor another refresh interval.
			if got := r.c.pollLimits(t.Context()); got != 2 {
				t.Fatalf("recovered journal emitted %d; want both windows", got)
			}
			r.clock.Advance(WindowRefresh + time.Minute)
			if got := r.c.pollLimits(t.Context()); got != 0 {
				t.Fatalf("unchanged drop emitted %d duplicates", got)
			}
		})
	}
}

type failingWindowHost struct {
	*fakeHost
	failed string
}

func (h *failingWindowHost) Emit(ctx context.Context, e daemon.EventSpec) (protocol.Event, error) {
	if w, ok := e.Data.(protocol.UsageWindow); ok && w.WindowName == h.failed {
		return protocol.Event{}, errors.New("synthetic window journal failure")
	}
	return h.fakeHost.Emit(ctx, e)
}

func TestFailedWindowRetriesWithoutRepeatingSuccessfulWindow(t *testing.T) {
	for _, failed := range []string{"five_hour", "weekly"} {
		t.Run(failed, func(t *testing.T) {
			r := newRig(t)
			host := &failingWindowHost{fakeHost: r.host, failed: failed}
			r.c.Attach(host, r.sessions)
			drop(t, filepath.Join(r.stateDir, LimitsDirName), dropSID, nil)
			if got := r.c.pollLimits(t.Context()); got != 1 {
				t.Fatalf("partial write emitted %d", got)
			}
			host.failed = ""
			if got := r.c.pollLimits(t.Context()); got != 1 {
				t.Fatalf("retry emitted %d; want only failed window", got)
			}
			events := r.host.ofType(protocol.EventUsageWindow)
			if len(events) != 2 || events[0].Data.(protocol.UsageWindow).WindowName == events[1].Data.(protocol.UsageWindow).WindowName {
				t.Fatalf("expected each window once, got %+v", events)
			}
		})
	}
}
