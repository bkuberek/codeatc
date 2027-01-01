package delivery_test

import (
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// frozenClock stops the delivery's clock, so the bound on the wait after a command never ends by itself, however
// slow the machine: only the test moves it.
func frozenClock(e *env) *atomic.Int64 {
	var clock atomic.Int64
	clock.Store(time.Now().UnixNano())
	e.now = func() time.Time { return time.Unix(0, clock.Load()) }
	e.d = e.newDelivery()
	return &clock
}

// laterThan is a state_at that discovery dates after the clock's present.
func laterThan(clock *atomic.Int64) int64 { return time.Unix(0, clock.Load()).UnixMilli() + 1 }

// A message held back for a pending /clear waits for the command; the /clear starts the session's next generation,
// which discovery reports by the time the Enter was sent (zero lag here). The message is for the generation the
// /clear ended, so it is refused with generation_ended (messaging.md, "Delivery by provider"); it must never reach
// the new generation through the socket.
func TestAMessageHeldForAClearNeverReachesTheNextGeneration(t *testing.T) {
	e := newEnv(t)
	s := e.claude("worker", inPane, func(r *protocol.SessionRow) { r.State = protocol.StateIdle })
	e.panes.onEnter = func() {
		e.source.change(s.lane, func(r *protocol.SessionRow) { r.Generation, r.State = 2, protocol.StateWorking })
	}
	e.start()
	msg := message(s.lane, "for the context before the clear")
	e.applyAll([]protocol.MessageItem{msg}, command(s.lane, "/clear", time.Now().Add(time.Hour)))

	eventually(t, "the command's report", func() bool { return len(e.typedReports()) == 1 })
	eventually(t, "the message settled", func() bool {
		return len(s.socket.lines()) > 0 || slices.Contains(e.states(msg.ID), protocol.MessageRefused)
	})
	if got := s.socket.lines(); len(got) != 0 {
		t.Fatalf("the generation-1 message went into generation 2 through the socket after the /clear: states %v", e.states(msg.ID))
	}
	if r, ok := e.report(msg.ID, protocol.MessageRefused); !ok || r.Reason != protocol.ReasonGenerationEnded {
		t.Fatalf("refusal = %+v, %v; want generation_ended", r, ok)
	}
}

// Discovery sees a /clear's next generation only at the end of a cycle, half a second or more after the Enter:
// until then its snapshot still shows generation 1, idle, with its socket. The lane's message waits for a row
// discovery observed after the Enter, and is then refused with generation_ended; the stale rows never deliver it.
func TestAMessageHeldForAClearWaitsForDiscoveryToSeeTheClear(t *testing.T) {
	e := newEnv(t)
	clock := frozenClock(e)
	s := e.claude("worker", inPane, func(r *protocol.SessionRow) { r.State = protocol.StateIdle })
	e.panes.onEnter = func() {
		e.source.changeAfter(5, s.lane, func(r *protocol.SessionRow) {
			r.Generation, r.State, r.StateAt = 2, protocol.StateWorking, laterThan(clock)
		})
	}
	e.start()
	msg := message(s.lane, "for the context before the clear")
	e.applyAll([]protocol.MessageItem{msg}, command(s.lane, "/clear", time.Now().Add(time.Hour)))

	eventually(t, "the command's report", func() bool { return len(e.typedReports()) == 1 })
	eventually(t, "the message settled", func() bool {
		return len(s.socket.lines()) > 0 || slices.Contains(e.states(msg.ID), protocol.MessageRefused)
	})
	if got := s.socket.lines(); len(got) != 0 {
		t.Fatalf("the generation-1 message went through the socket from discovery's rows before the /clear: states %v", e.states(msg.ID))
	}
	if r, ok := e.report(msg.ID, protocol.MessageRefused); !ok || r.Reason != protocol.ReasonGenerationEnded {
		t.Fatalf("refusal = %+v, %v; want generation_ended", r, ok)
	}
}

// The tmux route types only into an idle session, with the state read from discovery's snapshot at the moment of
// typing (messaging.md, route 3). A command typed before the lane's message starts a turn, which discovery reports;
// the message must wait for that turn instead of being typed into it from the snapshot read before the command.
func TestAMessageAfterACommandIsNotTypedIntoTheTurnTheCommandStarted(t *testing.T) {
	e := newEnv(t)
	s := e.claude("worker", inPane, func(r *protocol.SessionRow) { r.State, r.Messaging = protocol.StateIdle, nil })
	e.panes.onEnter = func() {
		e.source.change(s.lane, func(r *protocol.SessionRow) { r.State = protocol.StateWorking })
	}
	e.start()
	msg := message(s.lane, "after the compact")
	e.applyAll([]protocol.MessageItem{msg}, command(s.lane, "/compact", time.Now().Add(time.Hour)))

	eventually(t, "the command's report", func() bool { return len(e.typedReports()) == 1 })
	e.passes(20)
	for _, call := range e.panes.all() {
		if strings.Contains(call, msg.ID) {
			t.Fatalf("the message was typed into the session while discovery reports it working: calls %v, states %v",
				joinedCommandCalls(e.panes.all()), e.states(msg.ID))
		}
	}
}

// The same with discovery's lag: the /compact's turn shows in the snapshot only some passes after the Enter, and
// the rows before it still say idle. The message waits for the turn, and is typed once discovery says the turn
// ended.
func TestAMessageAfterACommandWaitsForDiscoveryToSeeTheTurn(t *testing.T) {
	e := newEnv(t)
	clock := frozenClock(e)
	s := e.claude("worker", inPane, func(r *protocol.SessionRow) { r.State, r.Messaging = protocol.StateIdle, nil })
	e.panes.onEnter = func() {
		e.source.changeAfter(5, s.lane, func(r *protocol.SessionRow) {
			r.State, r.StateAt = protocol.StateWorking, laterThan(clock)
		})
	}
	e.start()
	msg := message(s.lane, "after the compact")
	e.applyAll([]protocol.MessageItem{msg}, command(s.lane, "/compact", time.Now().Add(time.Hour)))

	eventually(t, "the command's report", func() bool { return len(e.typedReports()) == 1 })
	e.passes(20)
	for _, call := range e.panes.all() {
		if strings.Contains(call, msg.ID) {
			t.Fatalf("the message was typed into the /compact turn from discovery's rows before it: calls %v, states %v",
				joinedCommandCalls(e.panes.all()), e.states(msg.ID))
		}
	}

	// The turn ends: the message goes.
	clock.Add(int64(time.Second))
	e.source.change(s.lane, func(r *protocol.SessionRow) { r.State, r.StateAt = protocol.StateIdle, laterThan(clock) })
	eventually(t, "handed_off", func() bool { _, ok := e.report(msg.ID, protocol.MessageHandedOff); return ok })
}

// A command whose effect discovery never sees gives it no newer row: a /compact with nothing to compact ends before
// discovery's next cycle, which finds the session idle as before and keeps its state_at. The lane's message waits
// for the bound after the Enter, then goes; the wait does not count toward the 2-minute refusal.
func TestAMessageAfterACommandThatChangesNothingGoesAfterTheBound(t *testing.T) {
	e := newEnv(t)
	clock := frozenClock(e)
	s := e.claude("worker", inPane, func(r *protocol.SessionRow) { r.State = protocol.StateIdle })
	e.start()
	msg := message(s.lane, "after the short compact")
	e.applyAll([]protocol.MessageItem{msg}, command(s.lane, "/compact", time.Now().Add(time.Hour)))

	eventually(t, "the command's report", func() bool { return len(e.typedReports()) == 1 })
	e.passes(20)
	if got := s.socket.lines(); len(got) != 0 {
		t.Fatalf("the message went before discovery showed a row after the command, or the bound: states %v", e.states(msg.ID))
	}

	// Past the bound (30 seconds, scaled to 30 ms) and past the 2 minutes of the refusal: the message goes.
	clock.Add(int64(3 * time.Second))
	eventually(t, "handed_off", func() bool { _, ok := e.report(msg.ID, protocol.MessageHandedOff); return ok })
	if _, ok := e.report(msg.ID, protocol.MessageRefused); ok {
		t.Fatal("the wait after the command counted toward the refusal")
	}
	eventually(t, "the message on the socket", func() bool { return len(s.socket.lines()) == 1 })
}

// After a restart between the typing and the delivery, the journal says when the command was typed, and the same
// rule holds: discovery's rows from before the command never deliver the lane's message.
func TestAMessageAfterACommandTypedBeforeARestartWaitsForDiscovery(t *testing.T) {
	e := newEnv(t)
	clock := frozenClock(e)
	s := e.claude("worker", inPane, func(r *protocol.SessionRow) { r.State = protocol.StateIdle })
	e.start()
	cmd := command(s.lane, "/clear", time.Now().Add(time.Hour))
	e.applyAll(nil, cmd)
	eventually(t, "the command's report", func() bool { return len(e.typedReports()) == 1 })

	e.restart()
	msg := message(s.lane, "for the context before the clear")
	e.applyAll([]protocol.MessageItem{msg})
	e.passes(20)
	if got := s.socket.lines(); len(got) != 0 {
		t.Fatalf("after the restart the message went from discovery's rows before the /clear: states %v", e.states(msg.ID))
	}

	e.source.change(s.lane, func(r *protocol.SessionRow) {
		r.Generation, r.State, r.StateAt = 2, protocol.StateIdle, laterThan(clock)
	})
	eventually(t, "the refusal", func() bool { return slices.Contains(e.states(msg.ID), protocol.MessageRefused) })
	if r, _ := e.report(msg.ID, protocol.MessageRefused); r.Reason != protocol.ReasonGenerationEnded {
		t.Fatalf("refusal reason = %q, want generation_ended", r.Reason)
	}
	if got := s.socket.lines(); len(got) != 0 {
		t.Fatalf("socket lines = %d, want 0", len(got))
	}
}
