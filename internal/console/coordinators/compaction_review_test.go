package coordinators_test

import (
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

const compactEconomy = `{"coordinator_compact_above_tokens":150000}`

// notices lists what the console sent the coordinator after before messages were pending for alpha.
func (c *compactionRig) notices(before int) []string {
	var out []string
	for _, m := range c.alpha.desiredMessages()[before:] {
		if m.LaneID == c.lead.LaneID {
			out = append(out, m.Body)
		}
	}
	return out
}

// refuse makes atcd refuse the next n command inputs before typing anything, as it does for a prompt that is not empty.
func (c *compactionRig) refuse(n int) {
	c.pane.mu.Lock()
	defer c.pane.mu.Unlock()
	c.pane.commandError, c.pane.commandCode, c.pane.refusals = "refused", protocol.PaneCodeCommandNotTyped, n
}

// A compaction the console queued is not the coordinator's request: when atcd refuses it three times, or the coordinator
// is not idle within the hour, the console drops it and tells the coordinator nothing, since a notice would wake it and
// word an ask it never made (coordinators.md, "Compaction").
func TestSystemCompactionFailureSendsNoNotice(t *testing.T) {
	t.Run("refused three times", func(t *testing.T) {
		c := newCompactionRig(t, store.ProviderClaude, compactEconomy)
		c.context(t, 200000)
		c.done(t)
		c.refuse(3)
		before := len(c.alpha.desiredMessages())
		c.tick(t)
		c.clock.Advance(time.Minute)
		coordinators.TypeSelfCommands(t.Context(), c.coord)
		c.clock.Advance(5 * time.Minute)
		coordinators.TypeSelfCommands(t.Context(), c.coord)
		if rows, err := c.st.ListSelfCommands(t.Context()); err != nil || len(rows) != 0 {
			t.Fatalf("the compaction was not dropped after three refusals: %+v, %v", rows, err)
		}
		if n := len(c.typed()); n != 3 {
			t.Fatalf("attempts = %d, want 3", n)
		}
		if got := c.notices(before); len(got) != 0 {
			t.Fatalf("the coordinator was told of a compaction it did not ask for: %q", got)
		}
	})
	t.Run("not idle within the hour", func(t *testing.T) {
		c := newCompactionRig(t, store.ProviderClaude, compactEconomy)
		c.context(t, 200000)
		c.done(t)
		before := len(c.alpha.desiredMessages())
		coordinators.QueueCompactions(t.Context(), c.coord)
		c.state(c.lead.LaneID, store.StateWorking, "")
		c.clock.Advance(coordinators.SelfCommandTTL + time.Millisecond)
		coordinators.TypeSelfCommands(t.Context(), c.coord)
		if rows, err := c.st.ListSelfCommands(t.Context()); err != nil || len(rows) != 0 {
			t.Fatalf("the compaction was not dropped past the hour: %+v, %v", rows, err)
		}
		if got := c.notices(before); len(got) != 0 {
			t.Fatalf("the coordinator was told of a compaction it did not ask for: %q", got)
		}
	})
}

// The newest usage snapshot can predate a compaction just typed (usage.session comes at most every 60 seconds), so a
// second task boundary inside that lag does not compact the coordinator again; a snapshot taken after the compaction does.
func TestCompactionNeedsASnapshotAfterTheLastOne(t *testing.T) {
	c := newCompactionRig(t, store.ProviderClaude, compactEconomy)
	c.context(t, 200000)
	c.done(t)
	c.tick(t)
	if got := c.typed(); len(got) != 1 {
		t.Fatalf("typed %q, want one compaction", got)
	}
	c.clock.Advance(20 * time.Second)
	if _, _, err := c.st.EndSession(t.Context(), c.worker.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	c.tick(t)
	if got := c.typed(); len(got) != 1 || len(c.queuedEvents(t)) != 1 {
		t.Fatalf("compacted again on the reading that predates the first compaction: %q", got)
	}
	c.context(t, 200000)
	c.tick(t)
	if got := c.typed(); len(got) != 2 || len(c.queuedEvents(t)) != 2 {
		t.Fatalf("not compacted on a reading taken after the last compaction: %q", got)
	}
}

// A compaction that atcd refused waits for its retry. Before it is typed again the console checks what held it back
// at queue time: a message in flight to the coordinator, hands-off, a pending command. A command held back stays
// queued and is typed once the gate clears.
func TestSystemCompactionRetryRechecksItsGates(t *testing.T) {
	t.Run("message in flight", func(t *testing.T) {
		c := newCompactionRig(t, store.ProviderClaude, compactEconomy)
		c.queueRefused(t)
		msg, _, err := c.st.CreateMessage(t.Context(), store.NewMessage{FromKind: store.FromSession, FromID: c.worker.LaneID, SenderSeq: 1,
			Kind: store.MsgAnswer, Address: protocol.AddressLane + c.lead.LaneID, ToLaneID: c.lead.LaneID, Body: "Done."})
		if err != nil {
			t.Fatal(err)
		}
		c.retryHeldBack(t)
		for _, state := range []string{store.MsgAtWorker, store.MsgAdmitted} {
			if _, _, err := c.st.TransitionMessage(t.Context(), msg.ID, state, store.Transition{Actor: store.SystemActor}); err != nil {
				t.Fatal(err)
			}
		}
		c.retryTypes(t)
	})
	t.Run("hands-off turned on", func(t *testing.T) {
		c := newCompactionRig(t, store.ProviderClaude, compactEconomy)
		c.queueRefused(t)
		if err := c.st.SetHandsOff(t.Context(), true, "owner"); err != nil {
			t.Fatal(err)
		}
		c.retryHeldBack(t)
		if err := c.st.SetHandsOff(t.Context(), false, "owner"); err != nil {
			t.Fatal(err)
		}
		c.retryTypes(t)
	})
	t.Run("held back past the hour is dropped", func(t *testing.T) {
		c := newCompactionRig(t, store.ProviderClaude, compactEconomy)
		c.queueRefused(t)
		if err := c.st.SetHandsOff(t.Context(), true, "owner"); err != nil {
			t.Fatal(err)
		}
		before := len(c.alpha.desiredMessages())
		c.clock.Advance(coordinators.SelfCommandTTL + time.Millisecond)
		coordinators.TypeSelfCommands(t.Context(), c.coord)
		if rows, err := c.st.ListSelfCommands(t.Context()); err != nil || len(rows) != 0 {
			t.Fatalf("a compaction held back past the hour stays queued: %+v, %v", rows, err)
		}
		if got := c.notices(before); len(got) != 0 || len(c.typed()) != 1 {
			t.Fatalf("notices %q, typed %q", got, c.typed())
		}
	})
}

// queueRefused queues the compaction and has atcd refuse its first attempt, so it waits a minute for its retry.
func (c *compactionRig) queueRefused(t *testing.T) {
	t.Helper()
	c.context(t, 200000)
	c.done(t)
	c.refuse(1)
	c.tick(t)
	if rows, err := c.st.ListSelfCommands(t.Context()); err != nil || len(rows) != 1 || len(c.typed()) != 1 {
		t.Fatalf("after the refusal: stored %+v, %v; attempts %q", rows, err, c.typed())
	}
}

// retryHeldBack lets the retry come due and checks the compaction was neither typed nor dropped.
func (c *compactionRig) retryHeldBack(t *testing.T) {
	t.Helper()
	c.clock.Advance(time.Minute)
	coordinators.TypeSelfCommands(t.Context(), c.coord)
	if rows, err := c.st.ListSelfCommands(t.Context()); err != nil || len(rows) != 1 || len(c.typed()) != 1 {
		t.Fatalf("typed or dropped while held back: stored %+v, %v; attempts %q", rows, err, c.typed())
	}
}

// retryTypes checks the compaction is typed once nothing holds it back.
func (c *compactionRig) retryTypes(t *testing.T) {
	t.Helper()
	c.clock.Advance(time.Minute)
	coordinators.TypeSelfCommands(t.Context(), c.coord)
	if rows, err := c.st.ListSelfCommands(t.Context()); err != nil || len(rows) != 0 || len(c.typed()) != 2 {
		t.Fatalf("not typed after the gate cleared: stored %+v, %v; attempts %q", rows, err, c.typed())
	}
}
