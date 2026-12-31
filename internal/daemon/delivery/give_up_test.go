package delivery_test

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// A message that waits for an idle session is not refused for waiting (messaging.md, "Delivery by provider"): the
// 2 minutes after which a failing route refuses a message are 2 minutes of failing, not of waiting. One failed try,
// then a long wait while the session works, then one more failed try once it is idle, must not refuse the message:
// the route failed for a moment twice, it did not keep failing for 2 minutes.
func TestAWaitForAnIdleSessionDoesNotCountTowardsTheRefusal(t *testing.T) {
	e := newEnv(t)
	var clock atomic.Int64
	clock.Store(time.Now().UnixNano())
	e.now = func() time.Time { return time.Unix(0, clock.Load()) }
	e.d = e.newDelivery()
	s := e.claude("worker", managedOnTheConsole("/tmp/tmux-1000/codeatc"))
	// The lane's tmux session is being renamed: the listing does not have it for a moment.
	msg := message(s.lane, "when you are free")
	e.start()
	e.apply(msg)
	eventually(t, "the first failed try", func() bool { return e.panes.listed() == 1 })

	// The session starts a turn and works for ten minutes (well past the 2 minutes, scaled to 120 ms).
	e.source.change(s.lane, func(r *protocol.SessionRow) { r.State = protocol.StateWorking })
	clock.Add(int64(10 * time.Second))
	e.passes(5)
	if _, ok := e.report(msg.ID, protocol.MessageRefused); ok {
		t.Fatal("refused while it waited for the session")
	}

	// Idle again; one more try fails for a moment.
	e.source.change(s.lane, func(r *protocol.SessionRow) { r.State = protocol.StateIdle })
	clock.Add(int64(4 * time.Millisecond))
	eventually(t, "the second failed try", func() bool { return e.panes.listed() == 2 })
	e.passes(3)
	if r, ok := e.report(msg.ID, protocol.MessageRefused); ok {
		t.Fatalf("refused %q at the first failed try after the wait: the wait for the idle session counted as failing", r.Reason)
	}

	// The listing has the session again: the message goes.
	e.panes.mu.Lock()
	e.panes.listing = []tmux.PaneInfo{{Session: "lab-renamed", SessionID: "$7", PaneID: "%7", Lane: s.lane}}
	e.panes.mu.Unlock()
	clock.Add(int64(4 * time.Millisecond))
	eventually(t, "handed_off", func() bool { _, ok := e.report(msg.ID, protocol.MessageHandedOff); return ok })
}
