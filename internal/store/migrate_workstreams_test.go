package store_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// The workstreams migration keeps every project and session row as it was: the projects take the stream settings'
// defaults, the sessions no stream, and the workstreams table starts empty (data-model.md, "Workstreams").
func TestTheWorkstreamsMigrationKeepsProjectsAndSessions(t *testing.T) {
	clock := storetest.NewClock(t0)
	st := storetest.OpenUnmigrated(t, store.WithClock(clock.Now))
	migrations, err := store.EmbeddedMigrations()
	if st.Backend() == "sqlite" {
		migrations, err = store.EmbeddedSQLiteMigrations()
	}
	if err != nil {
		t.Fatal(err)
	}
	split := -1
	for i, m := range migrations {
		if strings.HasSuffix(m.Name(), "workstreams") {
			split = i
			break
		}
	}
	if split <= 0 {
		t.Fatal("the workstreams migration is missing")
	}
	if err := st.MigrateWith(t.Context(), migrations[:split]); err != nil {
		t.Fatal(err)
	}
	// The project queries read the stream settings: add them for the rows, and drop them before the migration.
	laterStreamColumns(t, st, true)
	laterColumnsAfterStreams(t, st, true)
	f := &fixture{Store: st, clock: clock, ctx: t.Context()}
	m := f.machine(t, "alpha")
	p := f.project(t, "example")
	color, workers := "#336699", 4
	p, err = st.UpdateProject(t.Context(), p.ID, store.ProjectUpdate{Color: &color, MaxWorkers: &workers}, owner)
	if err != nil {
		t.Fatal(err)
	}
	other := f.project(t, "beta")
	worker := f.started(t, m.ID, p.ID, 41)
	ended := f.started(t, m.ID, other.ID, 42)
	if err := st.RawExec(t.Context(), "UPDATE sessions SET state = 'ended' WHERE lane_id = $1", ended.LaneID); err != nil {
		t.Fatal(err)
	}
	var before []any
	for _, id := range []string{p.ID, other.ID} {
		got, err := st.GetProject(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		before = append(before, got)
	}
	for _, id := range []string{worker.LaneID, ended.LaneID} {
		got, err := st.GetSession(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		before = append(before, got)
	}
	laterStreamColumns(t, st, false)
	laterColumnsAfterStreams(t, st, false)
	if err := st.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}

	for i, id := range []string{p.ID, other.ID} {
		got, err := st.GetProject(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, before[i]) {
			t.Errorf("project %s changed:\n got %+v\nwant %+v", id, got, before[i])
		}
		if got.StreamsFromTracker != protocol.StreamsPropose || len(got.StreamSkip) != 0 || !got.LeadsAllowed || got.LeadDepth != 2 ||
			got.MaxLeads != 3 || got.MaxLeadsPerStream != 1 || !got.StandingLeadsAllowed {
			t.Errorf("project %s stream settings = %+v", id, got)
		}
	}
	for i, id := range []string{worker.LaneID, ended.LaneID} {
		got, err := st.GetSession(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, before[2+i]) {
			t.Errorf("session %s changed:\n got %+v\nwant %+v", id, got, before[2+i])
		}
		var stream *string
		if err := st.RawQueryRow(t.Context(), "SELECT stream_id FROM sessions WHERE lane_id = $1", id).Scan(&stream); err != nil || stream != nil {
			t.Errorf("session %s stream_id = %v, %v", id, stream, err)
		}
	}
	var n int
	if err := st.RawQueryRow(t.Context(), "SELECT count(*) FROM workstreams").Scan(&n); err != nil || n != 0 {
		t.Errorf("workstreams rows = %d, %v", n, err)
	}
	// The migrated schema takes a stream.
	if _, err := st.CreateStream(t.Context(), p.ID, store.NewStream{Name: "Web", Paths: []string{"services/web/"}}, store.OwnerActor(owner)); err != nil {
		t.Fatal(err)
	}
}
