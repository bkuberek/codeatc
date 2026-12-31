package store_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// Migration 0042 gives each unrequested-end notice already in the owner's inbox the worker its text names, so the
// owner can reply to it, and leaves every other message, and a notice whose worker is gone, without a session.
func TestMigration0042LinksUnrequestedEndNoticesToTheirWorker(t *testing.T) {
	clock := storetest.NewClock(t0)
	st := storetest.OpenUnmigrated(t, store.WithClock(clock.Now))
	migrations, err := store.EmbeddedMigrations()
	if strings.HasPrefix(st.DatabaseURL(), "sqlite:") {
		migrations, err = store.EmbeddedSQLiteMigrations()
	}
	if err != nil {
		t.Fatal(err)
	}
	split := 0
	for i, m := range migrations {
		if m.Version() == 42 {
			split = i
			break
		}
	}
	if split == 0 {
		t.Fatal("migration 0042 missing")
	}
	if err := st.MigrateWith(t.Context(), migrations[:split]); err != nil {
		t.Fatal(err)
	}
	if err := st.RawExec(t.Context(), "ALTER TABLE machines ADD COLUMN worktree_root TEXT"); err != nil {
		t.Fatal(err)
	}
	// The columns later migrations add, which the project queries read (0049, 0051).
	addLaterProjectColumns(t, st)
	if err := st.RawExec(t.Context(), "ALTER TABLE sessions ADD COLUMN subagent_list JSONB NOT NULL DEFAULT '[]'"); err != nil {
		t.Fatal(err)
	}
	laterStreamColumns(t, st, true)
	f := &fixture{Store: st, clock: clock, ctx: t.Context()}
	m := f.machine(t, "alpha")
	p := f.project(t, "example")
	worker := f.started(t, m.ID, p.ID, 41)
	other := f.started(t, m.ID, p.ID, 42)
	gone := "01JZZZZZZZZZZZZZZZZZZZZZZZ"
	ended := "Worker example-worker-1 (lane:" + worker.LaneID + ") on alpha ended without a stop request: exited, exit status 1. It had no worktree to clean."
	rows := []struct{ id, from, to, address, kind, body string }{
		{"01JA0000000000000000000001", "system", "", "owner", "notice", ended},
		{"01JA0000000000000000000002", "system", "", "owner", "notice", "Worker example-worker-9 (lane:" + gone + ") on alpha ended without a stop request: exited."},
		{"01JA0000000000000000000003", "system", "", "owner", "notice", "Session x (lane:" + other.LaneID + ") reached its limit of owner requests: wait."},
		{"01JA0000000000000000000004", "session", "", "owner", "notice", ended},
		{"01JA0000000000000000000005", "system", other.LaneID, "lane:" + other.LaneID, "notice", ended},
		{"01JA0000000000000000000006", "system", "", "owner", "notice", "Worker example-worker-1 (lane:" + worker.LaneID + "x on alpha ended without a stop request"},
	}
	for i, r := range rows {
		from, to := "console", any(nil)
		if r.from == "session" {
			from = worker.LaneID
		}
		if r.to != "" {
			to = r.to
		}
		if err := st.RawExec(t.Context(), `INSERT INTO messages (id, address, to_lane_id, thread_id, from_kind, from_id, sender_seq, kind,
  body, created_at, stale_at, expires_at, state, updated_at) VALUES ($1, $2, $3, $1, $4, $5, $6, $7, $8, 1, 1, 1, 'admitted', 1)`,
			r.id, r.address, to, r.from, from, i+1, r.kind, r.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.RawExec(t.Context(), `INSERT INTO idle_worker_watches
(lane_id, generation, coordinator_generation, state_at, activity_at, idle_since, notice_id)
VALUES ($1, 1, 1, 1, 1, 1, $2)`, worker.LaneID, rows[4].id); err != nil {
		t.Fatal(err)
	}
	if err := st.RawExec(t.Context(), "ALTER TABLE machines DROP COLUMN worktree_root"); err != nil {
		t.Fatal(err)
	}
	dropLaterProjectColumns(t, st)
	if err := st.RawExec(t.Context(), "ALTER TABLE sessions DROP COLUMN subagent_list"); err != nil {
		t.Fatal(err)
	}
	laterStreamColumns(t, st, false)
	if err := st.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	for i, r := range rows {
		got, err := st.GetMessage(t.Context(), r.id)
		if err != nil {
			t.Fatal(err)
		}
		wantKind := ""
		if i == 4 {
			wantKind = store.NoticeAcknowledgement
		}
		if got.NoticeKind != wantKind {
			t.Errorf("message %d notice kind = %q; want %q", i+1, got.NoticeKind, wantKind)
		}
		if i == 0 {
			if got.AboutLaneID == nil || *got.AboutLaneID != worker.LaneID {
				t.Errorf("the unrequested-end notice is about %v, want %s", got.AboutLaneID, worker.LaneID)
			}
			continue
		}
		if got.AboutLaneID != nil {
			t.Errorf("message %d (%q) is about %s, want no session", i+1, r.body, *got.AboutLaneID)
		}
	}
}
