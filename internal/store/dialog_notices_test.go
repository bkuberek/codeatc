package store_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
)

// The sweep's read leaves out a session whose owner is settled, on both backends (the JSON flag reads as 1 on SQLite
// and as 'true' on Postgres), and keeps one the owner is still owed a notice about.
func TestDialogNoticeSessionsLeaveSettledOnesOut(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p := f.project(t, "example")
	owed, settled, untold := f.launch(t, m.ID, p.ID), f.launch(t, m.ID, p.ID), f.launch(t, m.ID, p.ID)
	for _, s := range []store.Session{owed, settled} {
		if first, err := f.ClaimDialogNotice(f.ctx, s.LaneID, s.Generation); err != nil || !first {
			t.Fatalf("claim %s: first=%v err=%v", s.LaneID, first, err)
		}
		n := store.DialogNotice{Generation: s.Generation, Dialog: "auto_mode", Cause: "unanswered", At: f.ms(), OwnerSettled: s.LaneID == settled.LaneID}
		if err := f.SetDialogNotice(f.ctx, s.LaneID, n); err != nil {
			t.Fatalf("set notice %s: %v", s.LaneID, err)
		}
	}
	got, err := f.DialogNoticeSessions(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].LaneID != owed.LaneID {
		lanes := make([]string, len(got))
		for i, s := range got {
			lanes[i] = s.LaneID
		}
		t.Fatalf("sessions = %v, want only %s (settled %s, untold %s)", lanes, owed.LaneID, settled.LaneID, untold.LaneID)
	}
	if n, ok := store.SessionDialogNotice(got[0]); !ok || n.OwnerSettled {
		t.Errorf("notice = %+v, %v", n, ok)
	}
}
