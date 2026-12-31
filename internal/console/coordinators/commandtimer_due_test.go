package coordinators_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Two workers' commands queued a millisecond apart (a coordinator's parallel tool calls) expire a millisecond apart.
// The expiry timer fires at the first; the store's read finds only that one, and the clock moves on while the
// expiry's transaction runs, as a real clock does. The second command must still expire: the module keeps it, and
// its timer, because the read compared against an earlier time (coordinators.md, "Commands when idle").
func TestCommandDueWhileTheExpiryRunsStillExpires(t *testing.T) {
	var advance atomic.Pointer[func()]
	r := newRigWithStore(t, []store.Option{store.WithQueryHook(func(_ context.Context, query string, _ []any) {
		if strings.Contains(query, "DELETE FROM pending_commands WHERE lane_id") {
			if f := advance.Swap(nil); f != nil {
				(*f)()
			}
		}
	})})
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/zeta"}},
		"autonomy": "autonomous", "max_workers": 6})
	coord := r.coordinator(alpha, p.ID)
	var workers []store.Session
	for range 2 {
		launched, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "work"})
		if err != nil {
			t.Fatal(err)
		}
		workers = append(workers, r.started(launched, store.StateWorking, ""))
	}
	first, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: workers[0].LaneID, Command: "/compact", WhenIdle: true, TimeoutMs: time.Minute.Milliseconds()})
	if err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(time.Millisecond)
	second, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: workers[1].LaneID, Command: "/compact", WhenIdle: true, TimeoutMs: time.Minute.Milliseconds()})
	if err != nil {
		t.Fatal(err)
	}
	if second.ExpiresAt != first.ExpiresAt+1 {
		t.Fatalf("expiries %d and %d, want a millisecond apart", first.ExpiresAt, second.ExpiresAt)
	}

	// The clock reaches the first expiry; the expiry's transaction takes a millisecond.
	r.clock.Set(time.UnixMilli(first.ExpiresAt))
	tick := func() { r.clock.Advance(time.Millisecond) }
	advance.Store(&tick)
	coordinators.FireCommandTimer(r.coord)
	// The pass is over once the module's memory let go of the first command.
	eventually(t, "the expiry pass", func() bool { return coordinators.CommandsHeld(r.coord) < 2 })
	if _, err := r.st.GetPendingCommand(t.Context(), workers[0].LaneID); err == nil {
		t.Fatal("the first command did not expire")
	}
	// The module lets go of a command only after its row is gone, so memory read first and a row read after it that
	// still finds the command mean nothing will expire it.
	held := coordinators.CommandsHeld(r.coord)
	if pc, err := r.st.GetPendingCommand(t.Context(), workers[1].LaneID); err == nil && held == 0 {
		evs, _ := r.st.EventsOfType(t.Context(), protocol.EventSessionCommandExpired, 0, 10)
		t.Fatalf("the second command (expires_at %d, now %d) is still in pending_commands, but the module holds %d commands, "+
			"so no timer will ever expire it (session.command_expired written %d times, for the first only)",
			pc.ExpiresAt, r.clock.Now().UnixMilli(), held, len(evs))
	}
	// The module kept the second, and its timer, already due, expires it.
	eventually(t, "the second command's expiry", func() bool {
		_, err := r.st.GetPendingCommand(t.Context(), workers[1].LaneID)
		evs, _ := r.st.EventsOfType(t.Context(), protocol.EventSessionCommandExpired, 0, 10)
		return err != nil && len(evs) == 2 && coordinators.CommandsHeld(r.coord) == 0
	})
}
