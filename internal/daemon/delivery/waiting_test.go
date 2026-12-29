package delivery_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon/delivery"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// A message waits for its session from the moment atcd has it until a turn admits it: before the session is found,
// and after `codex queue` took it. A notice names each message once, and the list without notice names every
// message still waiting. Another lane's messages, and another generation's, are not listed.
func TestWaitingListsWhatNoTurnTookAndNoticesEachMessageOnce(t *testing.T) {
	e := newEnv(t)
	s := e.codex()
	early := message(s.lane, "first")
	other := message(protocol.NewULID(), "not yours")
	e.apply(early, other)

	got := e.d.Waiting(s.lane, 1, false)
	if len(got) != 1 || got[0].ID != early.ID || got[0].Body != early.Body || got[0].HandedOff || got[0].Kind != protocol.MessageInstruction ||
		got[0].From != "coordinator:ropeshift (Codex on alpha)" {
		t.Fatalf("before the handoff: %+v", got)
	}
	if got := e.d.Waiting(s.lane, 2, false); len(got) != 0 {
		t.Fatalf("another generation: %+v", got)
	}
	if got := e.d.Waiting(s.lane, 1, true); len(got) != 1 || got[0].ID != early.ID {
		t.Fatalf("the first notice: %+v", got)
	}
	if got := e.d.Waiting(s.lane, 1, true); len(got) != 0 {
		t.Fatalf("a second notice named the message again: %+v", got)
	}

	e.start()
	eventually(t, "handed_off", func() bool { _, ok := e.report(early.ID, "handed_off"); return ok })
	late := message(s.lane, "second")
	e.apply(late)
	eventually(t, "the second handed_off", func() bool { _, ok := e.report(late.ID, "handed_off"); return ok })

	got = e.d.Waiting(s.lane, 1, false)
	if len(got) != 2 || got[0].ID != early.ID || got[1].ID != late.ID || !got[0].HandedOff || !got[1].HandedOff || got[0].Body != early.Body || got[1].Body != late.Body ||
		got[1].From != "coordinator:ropeshift (Codex on alpha)" {
		t.Fatalf("after the handoff: %+v", got)
	}
	// The first message was named before its handoff, and stays named after it.
	if got := e.d.Waiting(s.lane, 1, true); len(got) != 1 || got[0].ID != late.ID {
		t.Fatalf("the notice after the handoff: %+v", got)
	}

	appendLine(t, s.rollout, codexUserMessage(t, delivery.Wrap(early)))
	eventually(t, "admitted", func() bool { _, ok := e.report(early.ID, "admitted"); return ok })
	// atcd reports the outcome before it forgets the message, so the list catches up a moment later.
	eventually(t, "the admitted message leaves the list", func() bool {
		got := e.d.Waiting(s.lane, 1, false)
		return len(got) == 1 && got[0].ID == late.ID
	})
}
