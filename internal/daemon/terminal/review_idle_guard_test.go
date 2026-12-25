package terminal_test

import (
	"context"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func (h *fakeHost) IdleStopAllowed(context.Context, string, int, int64) bool {
	return h.idleGuard != nil && h.idleGuard()
}
func (h *fakeHost) WithIdleStop(ctx context.Context, lane string, generation int, at int64, signal func() error) (bool, error) {
	if !h.IdleStopAllowed(ctx, lane, generation, at) {
		return false, nil
	}
	return true, signal()
}

func TestReviewAutomaticStopRechecksBeforeSignalling(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("example")
	item := r.launchItem(rp)
	started := r.launched(item)
	var checks atomic.Int32
	refused := make(chan struct{})
	r.host.idleGuard = func() bool {
		if checks.Add(1) < 3 {
			return true
		}
		close(refused)
		return false
	}
	stop := stopItem(item, started, protocol.StopGraceful)
	stop.IdleStateAt = 1
	r.applyStop(stop)
	select {
	case <-refused:
	case <-time.After(3 * time.Second):
		t.Fatal("automatic stop skipped its final guard")
	}
	if err := syscall.Kill(started.PID, 0); err != nil {
		t.Fatalf("newly active worker was signalled: %v", err)
	}
	if len(r.events.ofType(protocol.EventSessionStopped)) != 0 {
		t.Fatal("refused automatic stop reported success")
	}
	// An explicit owner stop remains unconditional, including after a refusal.
	waitFor(t, "explicit stop after automatic refusal", func() bool {
		r.applyStop(stopItem(item, started, protocol.StopGraceful))
		return len(r.events.ofType(protocol.EventSessionStopped)) > 0
	})
}
