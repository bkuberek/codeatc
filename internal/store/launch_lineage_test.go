package store_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// adopt ends a started lane as gone while its process runs and records the observed session the console adopts
// for that process. keep says whether it keeps the launch's role and coordinator, as the console does from X17; an
// older console made it driven.
func adopt(t *testing.T, st *store.Store, worker store.Session, keep bool) store.Session {
	t.Helper()
	ctx := t.Context()
	if _, _, err := st.EndSession(ctx, worker.LaneID, store.EndParams{Reason: store.EndProcessGone, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	d := store.Discovered{
		MachineID: worker.MachineID, ProjectID: deref(worker.ProjectID), Provider: worker.Provider, State: store.StateIdle,
		PID: worker.PID, ProcessStartedAt: worker.ProcessStartedAt, HandleName: worker.Handle,
	}
	if keep {
		d.Role, d.CoordinatorLaneID = worker.Role, deref(worker.CoordinatorLaneID)
	}
	s, _, err := st.DiscoverSession(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// The owner's stop-workers switch stops the workers the console adopted after it ended their managed lanes while
// they ran, as it stops managed ones: a switch that missed one would leave a worker running. Sessions the project's
// coordinator did not launch are left alone.
func TestStopProjectWorkersStopsAdoptedWorkers(t *testing.T) {
	r := newIdleRig(t)
	m := r.worker.MachineID
	worker, err := r.GetSession(r.ctx, r.worker.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	adopted := adopt(t, r.Store, worker, true)
	pid, started := 9100, r.ms()
	byHand, _, err := r.DiscoverSession(r.ctx, store.Discovered{
		MachineID: m, ProjectID: r.project.ID, Provider: store.ProviderCodex, State: store.StateIdle, PID: &pid, ProcessStartedAt: &started,
	})
	if err != nil {
		t.Fatal(err)
	}
	lanes, err := r.StopProjectWorkers(r.ctx, r.project.ID, owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(lanes) != 1 || lanes[0] != adopted.LaneID {
		t.Fatalf("stopped %v, want the adopted worker %s", lanes, adopted.LaneID)
	}
	if s, _ := r.GetSession(r.ctx, adopted.LaneID); s.StopRequestedAt == nil {
		t.Error("the adopted worker has no stop requested")
	}
	if s, _ := r.GetSession(r.ctx, byHand.LaneID); s.StopRequestedAt != nil {
		t.Error("a session the owner started was stopped")
	}
}

// The idle-worker safeguard warns about and stops an adopted worker as it does a managed one.
func TestIdleWorkerStopsAnAdoptedWorker(t *testing.T) {
	r := newIdleRig(t)
	worker, err := r.GetSession(r.ctx, r.worker.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	r.worker = adopt(t, r.Store, worker, true)
	r.tick(t)
	r.clock.Advance(30 * time.Minute)
	r.tick(t)
	warning := r.warning(t)
	if !strings.Contains(warning.Body, r.worker.LaneID) {
		t.Fatalf("the warning names another lane: %s", warning.Body)
	}
	r.admit(t, warning)
	r.clock.Advance(store.IdleWorkerGrace)
	r.tick(t)
	r.stopped(t, true)
}

// Migration 0039 gives a live session that an older console adopted as driven the role and coordinator of the
// launch it descends from. A session whose lane a stop ended, and one the owner started, stay driven.
func TestMigration0039BackfillsTheOwnershipOfOlderAdoptions(t *testing.T) {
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
		if m.Version() == 39 {
			split = i
			break
		}
	}
	if split == 0 {
		t.Fatal("migration 0039 missing")
	}
	if err := st.MigrateWith(t.Context(), migrations[:split]); err != nil {
		t.Fatal(err)
	}
	// The fixtures below are written by this release's store, which reads the column of a later migration (0041):
	// it is added for them and dropped again before the migrations run.
	if err := st.RawExec(t.Context(), "ALTER TABLE repositories ADD COLUMN checkout_path TEXT"); err != nil {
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
	if err := st.RawExec(t.Context(), "ALTER TABLE machines ADD COLUMN home TEXT"); err != nil {
		t.Fatal(err)
	}
	f := &fixture{Store: st, clock: clock, ctx: t.Context()}
	m := f.machine(t, "alpha")
	p := f.project(t, "example")
	coord := f.startedAs(t, m.ID, p.ID, store.RoleCoordinator, "", 10)
	gone := f.startedAs(t, m.ID, p.ID, store.RoleWorker, coord.LaneID, 11)
	stopped := f.startedAs(t, m.ID, p.ID, store.RoleWorker, coord.LaneID, 12)
	if _, _, err := st.RequestStop(t.Context(), stopped.LaneID, store.StopRequest{Mode: store.StopGraceful, By: store.OwnerActor(owner)}); err != nil {
		t.Fatal(err)
	}
	adopted, notAdopted := adopt(t, st, gone, false), adopt(t, st, stopped, false)
	pid, started := 9100, f.ms()
	byHand, _, err := st.DiscoverSession(t.Context(), store.Discovered{
		MachineID: m.ID, ProjectID: p.ID, Provider: store.ProviderCodex, State: store.StateIdle, PID: &pid, ProcessStartedAt: &started,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Sessions that differ from an ended worker's lane in one part of its identity, each against a lane of its own.
	beta := f.machine(t, "beta")
	unrelated := []string{notAdopted.LaneID, byHand.LaneID}
	for i, vary := range []func(d *store.Discovered, e store.Session){
		func(d *store.Discovered, _ store.Session) { d.MachineID = beta.ID },
		func(d *store.Discovered, _ store.Session) { d.Provider = store.ProviderClaude },
		func(d *store.Discovered, e store.Session) { d.PID = ptrTo(*e.PID + 100) },
		func(d *store.Discovered, e store.Session) { d.ProcessStartedAt = ptrTo(*e.ProcessStartedAt + 60_000) },
		nil, // older than the lane, below
	} {
		worker := f.startedAs(t, m.ID, p.ID, store.RoleWorker, coord.LaneID, 20+i)
		e, _, err := st.EndSession(t.Context(), worker.LaneID, store.EndParams{Reason: store.EndProcessGone, Actor: store.SystemActor})
		if err != nil {
			t.Fatal(err)
		}
		d := store.Discovered{MachineID: m.ID, ProjectID: p.ID, Provider: e.Provider, State: store.StateIdle,
			PID: ptrTo(*e.PID), ProcessStartedAt: ptrTo(*e.ProcessStartedAt)}
		if vary != nil {
			vary(&d, e)
		}
		s, _, err := st.DiscoverSession(t.Context(), d)
		if err != nil {
			t.Fatal(err)
		}
		if vary == nil {
			if err := st.RawExec(t.Context(), "UPDATE sessions SET created_at = $2 WHERE lane_id = $1", s.LaneID, e.CreatedAt-1); err != nil {
				t.Fatal(err)
			}
		}
		unrelated = append(unrelated, s.LaneID)
	}

	if err := st.RawExec(t.Context(), "ALTER TABLE repositories DROP COLUMN checkout_path"); err != nil {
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
	if err := st.RawExec(t.Context(), "ALTER TABLE machines DROP COLUMN home"); err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	// The backfill is idempotent: running its statement again changes nothing.
	again, err := os.ReadFile(filepath.Join("migrations", migrationDir(st), "0039_adopted_launch_ownership.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RawExec(t.Context(), string(again)); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetSession(t.Context(), adopted.LaneID)
	if err != nil || got.Role != store.RoleWorker || deref(got.CoordinatorLaneID) != coord.LaneID || got.Kind != store.KindObserved {
		t.Fatalf("the older adoption after 0039 = %+v, %v", got, err)
	}
	for _, lane := range unrelated {
		if s, _ := st.GetSession(t.Context(), lane); s.Role != store.RoleDriven || s.CoordinatorLaneID != nil {
			t.Errorf("lane %s after 0039 = role %s coordinator %v, want driven", lane, s.Role, s.CoordinatorLaneID)
		}
	}
}

func ptrTo[T any](v T) *T { return &v }

func migrationDir(st *store.Store) string {
	if strings.HasPrefix(st.DatabaseURL(), "sqlite:") {
		return "sqlite"
	}
	return "postgres"
}

// launchedSQL, which the kill switches and the idle stop select with, reads the newest lineage of a process as
// FindLaunchLineage does: a session that matches an older launch's ownership but not the newest's is no launch's.
func TestTheSwitchesReadTheNewestLineage(t *testing.T) {
	r := newIdleRig(t)
	m := r.worker.MachineID
	worker, err := r.GetSession(r.ctx, r.worker.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.EndSession(r.ctx, worker.LaneID, store.EndParams{Reason: store.EndProcessGone, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	// A later launch of the same process key, by the owner (no coordinator), also ended as gone.
	later, _, err := r.CreateLaunch(r.ctx, store.LaunchRequest{LaunchID: r.NewID(), MachineID: m, ProjectID: r.project.ID,
		Provider: store.ProviderCodex, Role: store.RoleWorker, Spec: json.RawMessage(`{"prompt":"work"}`), RequestedBy: store.OwnerActor(owner)})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.ApplyLaunchStarted(r.ctx, store.LaunchStarted{LaunchID: *later.LaunchID, PID: *worker.PID, ProcessStartedAt: *worker.ProcessStartedAt}); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(time.Second)
	if _, _, err := r.EndSession(r.ctx, later.LaneID, store.EndParams{Reason: store.EndProcessGone, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(time.Second)
	// The session holds the first launch's ownership (the coordinator's worker), not the newest's.
	s := adopt(t, r.Store, worker, true)
	if lineage, err := r.FindLaunchLineage(r.ctx, s); err != nil || lineage.LaneID != later.LaneID {
		t.Fatalf("newest lineage = %s, %v, want %s", lineage.LaneID, err, later.LaneID)
	}
	if lanes, err := r.StopProjectWorkers(r.ctx, r.project.ID, owner); err != nil || len(lanes) != 0 {
		t.Errorf("stop-workers stopped %v, %v: an older launch's ownership counted", lanes, err)
	}
}
