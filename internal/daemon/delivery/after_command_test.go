package delivery_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// A message held back for a pending /clear waits for the command; the /clear starts the session's next generation,
// which discovery reports by the time the command's typing is over (atcd watches the screen for seconds after the
// Enter). The message is for the generation the /clear ended, so it is refused with generation_ended
// (messaging.md, "Delivery by provider"); it must never reach the new generation through the socket.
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
