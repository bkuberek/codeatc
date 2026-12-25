package store_test

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// db copy names every table of the schema but the bookkeeping one.
func TestCopyOrderNamesEveryTable(t *testing.T) {
	want := slices.DeleteFunc(slices.Clone(wantTables), func(s string) bool { return s == "schema_migrations" })
	got := slices.Sorted(slices.Values(store.CopyOrder))
	if !slices.Equal(got, want) {
		t.Fatalf("copy order = %v, want the tables %v", got, want)
	}
}

// A database of the run's backend copies to SQLite and back with every row, the references no order satisfies, the
// event revisions and the counters; a destination with rows is refused (data-model.md, Moving between backends).
func TestCopyBetweenBackends(t *testing.T) {
	f := newFixture(t)
	f.zone(t, "Europe/Paris")
	m := f.machine(t, "alpha")
	p := f.project(t, "demo")
	coord := f.startedAs(t, m.ID, p.ID, store.RoleCoordinator, "", 101)
	f.startedAs(t, m.ID, p.ID, store.RoleWorker, coord.LaneID, 102)
	child, _, err := f.DiscoverSession(f.ctx, store.Discovered{MachineID: m.ID, ProjectID: p.ID, ParentLaneID: coord.LaneID, Provider: store.ProviderClaude, State: store.StateIdle})
	if err != nil {
		t.Fatal(err)
	}
	f.statMinute(t, m.ID, store.ProviderClaude, "demo", f.ms()-f.ms()%60000, 42, nil)
	if _, err := f.RollupUsageDaily(f.ctx); err != nil {
		t.Fatal(err)
	}
	for i, reply := range []any{nil, "M1"} {
		id := []string{"M1", "M2"}[i]
		if err := f.RawExec(f.ctx, `INSERT INTO messages (id, address, thread_id, from_kind, from_id, sender_seq, reply_to, kind,
  body, created_at, stale_at, expires_at, state, updated_at) VALUES ($1, 'owner', 'T1', 'owner', 'o', $2, $3, 'notice', 'hi',
  1, 2, 3, 'admitted', 1)`, id, i+1, reply); err != nil {
			t.Fatal(err)
		}
	}

	lite := storetest.NewSQLite(t)
	counts, err := store.Copy(f.ctx, f.Store, lite)
	if err != nil {
		t.Fatal(err)
	}
	back := storetest.New(t)
	if _, err := store.Copy(f.ctx, lite, back); err != nil {
		t.Fatalf("copy back: %v", err)
	}
	for _, s := range []*store.Store{lite, back} {
		for _, table := range store.CopyOrder {
			n, err := s.RawCount(f.ctx, table, "")
			if err != nil || int64(n) != counts[table] {
				t.Errorf("%s on %s: %d rows, %v; the source has %d", table, s.Backend(), n, err, counts[table])
			}
		}
		got, err := s.GetProject(f.ctx, p.ID)
		if err != nil || !reflect.DeepEqual(got, p) {
			t.Errorf("project on %s = %+v, %v; want %+v", s.Backend(), got, err, p)
		}
		worker, err := s.ListSessions(f.ctx, store.SessionFilter{})
		if err != nil || len(worker) != 3 {
			t.Fatalf("sessions on %s: %d, %v", s.Backend(), len(worker), err)
		}
		nested, err := s.GetSession(f.ctx, child.LaneID)
		if err != nil || nested.ParentLaneID == nil || *nested.ParentLaneID != coord.LaneID {
			t.Fatalf("nested parent on %s was lost: %v", s.Backend(), err)
		}
		days, err := s.ListUsageDaily(f.ctx, store.UsageDailyFilter{})
		want, _ := f.ListUsageDaily(f.ctx, store.UsageDailyFilter{})
		if err != nil || !reflect.DeepEqual(days, want) {
			t.Errorf("usage days on %s = %+v, %v; want %+v", s.Backend(), days, err, want)
		}
		var reply *string
		if err := s.RawQueryRow(f.ctx, "SELECT reply_to FROM messages WHERE id = 'M2'").Scan(&reply); err != nil || reply == nil || *reply != "M1" {
			t.Errorf("reply_to on %s = %v, %v", s.Backend(), reply, err)
		}
		// New events and revisions go past the copied ones.
		ev, err := s.AppendEvent(f.ctx, store.NewEvent{Type: "console.test", Actor: store.SystemActor,
			Subject: store.Subject{Kind: store.SubjectConsole, ID: store.ConsoleSubjectID}})
		if err != nil || ev.Rev <= counts["events"] {
			t.Errorf("a new event on %s has rev %d, %v, after %d copied", s.Backend(), ev.Rev, err, counts["events"])
		}
	}
	if _, err := store.Copy(f.ctx, f.Store, lite); !errors.Is(err, store.ErrNotEmpty) {
		t.Fatalf("a copy to a database with rows = %v, want ErrNotEmpty", err)
	}
}
