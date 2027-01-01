package console_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// G43: a working session that starts compacting keeps its state, and the console keeps the reason as a state
// change (worker-protocol.md, row rules), so the radar draws the compaction; its end is kept the same way.
func TestRowCompactionIsKeptAsAStateChange(t *testing.T) {
	h := newHarness(t)
	d := h.joined("alpha")
	s, row := startedClaude(h, d)
	beat := func(reason string, at int64) store.Session {
		t.Helper()
		row.StateReason, row.StateSource, row.StateAt = reason, protocol.SourceProcess, at
		if reply := d.upload(d.event(protocol.EventSessionUpdated, s.LaneID, 1, row)); len(reply.Rejected) != 0 {
			t.Fatalf("rejected %+v", reply.Rejected)
		}
		got, err := h.st.GetSession(h.ctx(), s.LaneID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := beat(protocol.StateReasonCompacting, s.StateAt+10); got.State != store.StateWorking || deref(got.StateReason) != protocol.StateReasonCompacting || got.StateAt != s.StateAt+10 {
		t.Fatalf("compacting: state=%s reason=%q at=%d", got.State, deref(got.StateReason), got.StateAt)
	}
	if got := beat("turn_started", s.StateAt+20); deref(got.StateReason) != "turn_started" {
		t.Fatalf("after the compaction: reason=%q", deref(got.StateReason))
	}
	// An older row moves nothing back.
	if got := beat(protocol.StateReasonCompacting, s.StateAt+15); deref(got.StateReason) != "turn_started" {
		t.Fatalf("an older compacting row: reason=%q", deref(got.StateReason))
	}
}
