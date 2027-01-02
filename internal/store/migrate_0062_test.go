package store_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// A closed approval still owes its notice only when its old inbox copy still waits. The fixtures are raw rows of
// schema 61: a test that stops at an old schema must not call store code that writes later columns.
func TestMigration0062BackfillsOnlyNoticesAlreadySettled(t *testing.T) {
	clock := storetest.NewClock(t0)
	st := storetest.OpenAt(t, 62, store.WithClock(clock.Now))
	ctx := t.Context()
	now := clock.Now().UnixMilli()
	if err := st.RawExec(ctx, "INSERT INTO projects (id, slug, name, created_at, updated_at) VALUES ($1, 'lab', 'Lab', $2, $2)", "01JE000000000000000000000A", now); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for i, state := range []string{"admitted", "replied", "deleted", "pending"} {
		id := "01JE00000000000000000APR" + string(rune('A'+i))
		ids[state] = id
		approval, decidedAt := "pending", (*int64)(nil)
		if state != "pending" {
			approval, decidedAt = "denied", &now
		}
		if err := st.RawExec(ctx, `INSERT INTO approvals (id, project_id, kind, launch_id, request, state, decided_by, decided_at, created_at, expires_at)
			VALUES ($1, $2, 'launch', $3, '{}', $4, 'owner', $5, $6, $7)`, id, "01JE000000000000000000000A", "launch-"+state, approval, decidedAt, now, now+3600000); err != nil {
			t.Fatal(err)
		}
		if state == "deleted" {
			continue // the owner's copy is gone
		}
		msg := "admitted"
		if state == "replied" {
			msg = "replied"
		}
		if err := st.RawExec(ctx, `INSERT INTO messages (id, address, thread_id, from_kind, from_id, sender_seq, kind, body, created_at, stale_at, expires_at, state, updated_at)
			VALUES ($1, 'owner', $1, 'session', 'lane-coordinator', $2, 'instruction', 'Pending launch', $3, $3, $4, $5, $3)`, id, int64(i+1), now, now+3600000, msg); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for state, id := range ids {
		var noticed *int64
		if err := st.RawQueryRow(ctx, "SELECT noticed_at FROM approvals WHERE id = $1", id).Scan(&noticed); err != nil {
			t.Fatal(err)
		}
		want := state == "replied" || state == "deleted"
		if (noticed != nil) != want {
			t.Errorf("%s: noticed = %v, want set %v", state, noticed, want)
		}
		if noticed != nil && *noticed != now {
			t.Errorf("%s: noticed = %d", state, *noticed)
		}
	}
}
