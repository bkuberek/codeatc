package store_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// A closed approval still owes its notice only when its old inbox copy still waits.
func TestMigration0062BackfillsOnlyNoticesAlreadySettled(t *testing.T) {
	clock := storetest.NewClock(t0)
	st := storetest.OpenAt(t, 62, store.WithClock(clock.Now))
	f := &fixture{Store: st, clock: clock, ctx: t.Context()}
	rig := newRequestRig(t, f)
	ids := map[string]string{}
	for i, state := range []string{"admitted", "replied", "deleted", "pending"} {
		a := newApproval(t, f, rig.p, "launch-"+state, rig.coordinator.LaneID)
		ids[state] = a.ID
		if _, _, err := st.CreateMessage(f.ctx, store.NewMessage{ID: a.ID, Address: "owner", FromKind: store.FromSession, FromID: rig.coordinator.LaneID, SenderSeq: int64(i + 1), Kind: store.MsgInstruction, Body: "Pending launch"}); err != nil {
			t.Fatal(err)
		}
		if state == "deleted" {
			if err := st.RawExec(f.ctx, "DELETE FROM messages WHERE id = $1", a.ID); err != nil {
				t.Fatal(err)
			}
		}
		if state == "replied" {
			if _, _, err := st.TransitionMessage(f.ctx, a.ID, store.MsgReplied, store.Transition{Reply: "Denied", Actor: store.SystemActor}); err != nil {
				t.Fatal(err)
			}
		}
		if state != "pending" {
			if _, _, err := st.DecideApproval(f.ctx, a.ID, store.Decision{Approve: false, By: owner}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := st.Migrate(f.ctx); err != nil {
		t.Fatal(err)
	}
	for state, id := range ids {
		var noticed *int64
		if err := st.RawQueryRow(f.ctx, "SELECT noticed_at FROM approvals WHERE id = $1", id).Scan(&noticed); err != nil {
			t.Fatal(err)
		}
		want := state == "replied" || state == "deleted"
		if (noticed != nil) != want {
			t.Errorf("%s: noticed = %v, want set %v", state, noticed, want)
		}
		if noticed != nil && *noticed != clock.Now().UnixMilli() {
			t.Errorf("%s: noticed = %d", state, *noticed)
		}
	}
}
