package store_test

import (
	"reflect"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// X166: migration 0056 keeps only max_workers >= 0 on projects and workstreams, on a database that holds rows, and
// keeps every row, column, other constraint and reference to the two tables as it was (data-model.md, "Projects").
func TestMigration0056DropsTheWorkerCapBoundAndKeepsTheRows(t *testing.T) {
	clock := storetest.NewClock(t0)
	st := storetest.OpenAt(t, 56, store.WithClock(clock.Now))
	// The store reads columns that migrations after 0056 add; they are dropped again before the migration runs.
	laterColumnsAfterStreams(t, st, true)
	if err := st.RawExec(t.Context(), "ALTER TABLE sessions ADD COLUMN lead SMALLINT NOT NULL DEFAULT 0"); err != nil { // 0060
		t.Fatal(err)
	}
	ctx := t.Context()
	f := &fixture{Store: st, clock: clock, ctx: ctx}
	m := f.machine(t, "alpha")
	p := f.linearProject(t, "example")
	p, err := st.UpdateProject(ctx, p.ID, store.ProjectUpdate{
		Color: ptr("#336699"), MaxWorkers: ptr(20), LaunchesPerHour: ptr(7), StopIdleWorkersAfterMinutes: ptr(45), DoneKeepDays: ptr(3),
		DoneMaxItems: ptr(9), LeadDepth: ptr(3), MaxLeads: ptr(5), TrustOwnWorktrees: ptr(false),
		StreamSkip: ptr([]string{searchUUID}), AllowedMachineIDs: ptr([]string{m.ID}), WorkerPrompt: ptr("Be brief."),
	}, owner)
	if err != nil {
		t.Fatal(err)
	}
	by := store.OwnerActor(owner)
	stream, err := st.CreateStream(ctx, p.ID, store.NewStream{Name: "Billing", ScopeKind: protocol.StreamScopeTrackerProject, ScopeRef: billingUUID,
		Paths: []string{"services/billing/"}, MaxWorkers: ptr(20), Lead: protocol.StreamLeadNone}, by)
	if err != nil {
		t.Fatal(err)
	}
	open, err := st.CreateStream(ctx, p.ID, store.NewStream{Name: "Web", Paths: []string{"services/web/"}}, by)
	if err != nil {
		t.Fatal(err)
	}
	worker := f.started(t, m.ID, p.ID, 41)
	if err := st.RawExec(ctx, "UPDATE sessions SET stream_id = $1 WHERE lane_id = $2", stream.ID, worker.LaneID); err != nil {
		t.Fatal(err)
	}
	// The schema before 0056 holds the bound of 20 itself.
	if err := st.RawExec(ctx, "UPDATE projects SET max_workers = 21 WHERE id = $1", p.ID); err == nil {
		t.Fatal("the schema before 0056 took a project cap of 21")
	}
	if err := st.RawExec(ctx, "UPDATE workstreams SET max_workers = 21 WHERE id = $1", stream.ID); err == nil {
		t.Fatal("the schema before 0056 took a stream cap of 21")
	}
	beforeProject, err := st.GetProject(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	beforeStreams, err := st.ListStreams(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	beforeSession, err := st.GetSession(ctx, worker.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	beforeRepos, err := st.ListRepositories(ctx, p.ID)
	if err != nil || len(beforeRepos) != 1 {
		t.Fatalf("repositories = %v, %v", beforeRepos, err)
	}

	laterColumnsAfterStreams(t, st, false)
	if err := st.RawExec(ctx, "ALTER TABLE sessions DROP COLUMN lead"); err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	if got, err := st.GetProject(ctx, p.ID); err != nil || !reflect.DeepEqual(got, beforeProject) {
		t.Fatalf("project changed: %v\n got %+v\nwant %+v", err, got, beforeProject)
	}
	if got, err := st.ListStreams(ctx, p.ID); err != nil || !reflect.DeepEqual(got, beforeStreams) {
		t.Fatalf("streams changed: %v\n got %+v\nwant %+v", err, got, beforeStreams)
	}
	if got, err := st.GetSession(ctx, worker.LaneID); err != nil || !reflect.DeepEqual(got, beforeSession) {
		t.Fatalf("session changed: %v\n got %+v\nwant %+v", err, got, beforeSession)
	}
	if got, err := st.ListRepositories(ctx, p.ID); err != nil || !reflect.DeepEqual(got, beforeRepos) {
		t.Fatalf("repositories changed: %v\n got %+v\nwant %+v", err, got, beforeRepos)
	}
	var streamID *string
	if err := st.RawQueryRow(ctx, "SELECT stream_id FROM sessions WHERE lane_id = $1", worker.LaneID).Scan(&streamID); err != nil || streamID == nil || *streamID != stream.ID {
		t.Fatalf("session stream_id = %v, %v", streamID, err)
	}

	// The bound is gone; the floor stays.
	for _, n := range []int{50, 1000} {
		if err := st.RawExec(ctx, "UPDATE projects SET max_workers = $1 WHERE id = $2", n, p.ID); err != nil {
			t.Fatalf("project cap %d: %v", n, err)
		}
		if err := st.RawExec(ctx, "UPDATE workstreams SET max_workers = $1 WHERE id = $2", n, stream.ID); err != nil {
			t.Fatalf("stream cap %d: %v", n, err)
		}
	}
	if got, _ := st.GetProject(ctx, p.ID); got.MaxWorkers != 1000 {
		t.Fatalf("project cap = %d, want 1000", got.MaxWorkers)
	}
	if err := st.RawExec(ctx, "UPDATE projects SET max_workers = -1 WHERE id = $1", p.ID); err == nil {
		t.Fatal("a project cap of -1 was taken")
	}
	if err := st.RawExec(ctx, "UPDATE workstreams SET max_workers = -1 WHERE id = $1", stream.ID); err == nil {
		t.Fatal("a stream cap of -1 was taken")
	}
	if err := st.RawExec(ctx, "UPDATE workstreams SET max_workers = NULL WHERE id = $1", stream.ID); err != nil {
		t.Fatalf("a stream with no cap: %v", err)
	}
	// The other constraints stay.
	for _, bad := range []string{
		"UPDATE projects SET lead_depth = 5 WHERE id = $1",
		"UPDATE projects SET autonomy = 'reckless' WHERE id = $1",
		"UPDATE projects SET done_max_items = 1001 WHERE id = $1",
	} {
		if err := st.RawExec(ctx, bad, p.ID); err == nil {
			t.Errorf("%s was taken", bad)
		}
	}
	if err := st.RawExec(ctx, "UPDATE workstreams SET lead = 'sometimes' WHERE id = $1", open.ID); err == nil {
		t.Error("a stream lead outside the check was taken")
	}
	if err := st.RawExec(ctx, "INSERT INTO projects (id, slug, name, created_at, updated_at) VALUES ('dup', 'example', 'Dup', 1, 1)"); err == nil {
		t.Error("a duplicate project slug was taken")
	}
	if st.Backend() == "postgres" {
		for _, name := range []string{"projects_max_workers_check", "workstreams_max_workers_check"} {
			var def string
			if err := st.RawQueryRow(ctx, "SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conname = $1", name).Scan(&def); err != nil || def != "CHECK ((max_workers >= 0))" {
				t.Errorf("%s = %q, %v", name, def, err)
			}
		}
	}
	// The references to and from the rebuilt tables still act: deleting the stream clears the session's stream, and a
	// stream needs a project.
	if err := st.RawExec(ctx, "DELETE FROM workstreams WHERE id = $1", stream.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.RawQueryRow(ctx, "SELECT stream_id FROM sessions WHERE lane_id = $1", worker.LaneID).Scan(&streamID); err != nil || streamID != nil {
		t.Fatalf("after deleting the stream, the session's stream_id = %v, %v", streamID, err)
	}
	if err := st.RawExec(ctx, "INSERT INTO workstreams (id, project_id, slug, name, position, created_at, updated_at) VALUES ('orphan', 'nope', 'orphan', 'Orphan', 0, 1, 1)"); err == nil {
		t.Error("a stream of no project was taken")
	}
}
