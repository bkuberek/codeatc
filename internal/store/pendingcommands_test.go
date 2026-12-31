package store_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// pendingFixture is a worker of a supervised project, and its coordinator, on one machine.
func pendingFixture(t *testing.T) (*fixture, store.Machine, store.Project, store.Session, store.Session) {
	t.Helper()
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p := f.project(t, "ropeshift")
	if _, err := f.SetAutonomy(f.ctx, p.ID, store.AutonomySupervised, owner); err != nil {
		t.Fatal(err)
	}
	coord := f.started(t, m.ID, p.ID, 1)
	worker := f.started(t, m.ID, p.ID, 2)
	return f, m, p, coord, worker
}

func (f *fixture) queue(t *testing.T, worker, coord store.Session, command string) (store.PendingCommand, *store.PendingCommand) {
	t.Helper()
	pc, replaced, err := f.QueueCommand(f.ctx, store.NewPendingCommand{
		LaneID: worker.LaneID, Generation: worker.Generation, Command: command, Text: command, By: coord.LaneID,
		Role: worker.Role, Timeout: 30 * time.Minute,
	})
	if err != nil {
		t.Fatalf("QueueCommand: %v", err)
	}
	return pc, replaced
}

func (f *fixture) desiredCommandIDs(t *testing.T, machineID string) []string {
	t.Helper()
	got, err := f.DesiredCommands(f.ctx, machineID)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, len(got))
	for i, c := range got {
		ids[i] = c.ID
	}
	return ids
}

// A lane holds one pending command: a newer one replaces the older, both writes are events, and each moves the
// machine to a new revision.
func TestQueueCommandKeepsOnePerLaneAndRecordsTheReplacement(t *testing.T) {
	f, m, _, coord, worker := pendingFixture(t)
	before, _ := f.GetMachine(f.ctx, m.ID)

	first, replaced := f.queue(t, worker, coord, "/compact")
	if replaced != nil || first.ExpiresAt != first.QueuedAt+(30*time.Minute).Milliseconds() || first.QueuedByLaneID != coord.LaneID {
		t.Fatalf("first = %+v, replaced = %+v", first, replaced)
	}
	after, _ := f.GetMachine(f.ctx, m.ID)
	if after.DesiredRev <= before.DesiredRev {
		t.Fatalf("desired rev %d -> %d, want it moved", before.DesiredRev, after.DesiredRev)
	}

	second, replaced := f.queue(t, worker, coord, "/clear")
	if replaced == nil || replaced.ID != first.ID || second.ID == first.ID || second.Command != "/clear" {
		t.Fatalf("second = %+v, replaced = %+v", second, replaced)
	}
	if got, err := f.GetPendingCommand(f.ctx, worker.LaneID); err != nil || got.ID != second.ID {
		t.Fatalf("pending = %+v, %v", got, err)
	}
	if all, err := f.ListPendingCommands(f.ctx); err != nil || len(all) != 1 || all[0].ID != second.ID {
		t.Fatalf("list = %+v, %v", all, err)
	}
	f.hasEvents(t, store.SubjectSession, worker.LaneID,
		"session.command_queued", "session.command_replaced", "session.command_queued")
	evs, _ := f.EventsOfType(f.ctx, "session.command_queued", 0, 10)
	if len(evs) != 2 || jsonField(t, evs[1].Data, "replaced_command_id") != first.ID || evs[1].ActorID != coord.LaneID {
		t.Fatalf("queued events = %+v", evs)
	}
}

// Desired state lists a pending command until it is typed; a typed report of a replaced command leaves the newer
// one pending.
func TestSettleTypedCommandDeletesOnlyTheOneTyped(t *testing.T) {
	f, m, _, coord, worker := pendingFixture(t)
	first, _ := f.queue(t, worker, coord, "/compact")
	second, _ := f.queue(t, worker, coord, "/compact")
	if got := f.desiredCommandIDs(t, m.ID); !slices.Equal(got, []string{second.ID}) {
		t.Fatalf("desired = %v, want %v", got, second.ID)
	}
	if deleted, err := f.SettleTypedCommand(f.ctx, worker.LaneID, first.ID); err != nil || deleted {
		t.Fatalf("settle the replaced one = %v, %v", deleted, err)
	}
	before, _ := f.GetMachine(f.ctx, m.ID)
	if deleted, err := f.SettleTypedCommand(f.ctx, worker.LaneID, second.ID); err != nil || !deleted {
		t.Fatalf("settle = %v, %v", deleted, err)
	}
	after, _ := f.GetMachine(f.ctx, m.ID)
	if got := f.desiredCommandIDs(t, m.ID); len(got) != 0 || after.DesiredRev <= before.DesiredRev {
		t.Fatalf("desired after typed = %v, rev %d -> %d", got, before.DesiredRev, after.DesiredRev)
	}
}

// The manual level, a pause and hands-off hold a pending command out of desired state, and lifting each offers it
// again on a new revision; the timeout runs meanwhile.
func TestDesiredCommandsAreHeldBySwitchesAndTheManualLevel(t *testing.T) {
	f, m, p, coord, worker := pendingFixture(t)
	pc, _ := f.queue(t, worker, coord, "/compact")
	want := []string{pc.ID}
	rev := func() int64 {
		got, _ := f.GetMachine(f.ctx, m.ID)
		return got.DesiredRev
	}
	steps := []struct {
		name   string
		apply  func() error
		listed bool
	}{
		{"paused", func() error { _, err := f.SetPaused(f.ctx, p.ID, true, owner); return err }, false},
		{"resumed", func() error { _, err := f.SetPaused(f.ctx, p.ID, false, owner); return err }, true},
		{"manual", func() error { _, err := f.SetAutonomy(f.ctx, p.ID, store.AutonomyManual, owner); return err }, false},
		{"supervised", func() error { _, err := f.SetAutonomy(f.ctx, p.ID, store.AutonomySupervised, owner); return err }, true},
		{"hands off", func() error { return f.SetHandsOff(f.ctx, true, owner) }, false},
		{"hands on", func() error { return f.SetHandsOff(f.ctx, false, owner) }, true},
	}
	for _, step := range steps {
		before := rev()
		if err := step.apply(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		got := f.desiredCommandIDs(t, m.ID)
		if step.listed != slices.Equal(got, want) || (step.listed && len(got) == 0) {
			t.Fatalf("%s: desired = %v, listed want %v", step.name, got, step.listed)
		}
		// Pausing and hands-off move every machine already; lifting them and the level must move this one.
		if step.listed && rev() <= before {
			t.Fatalf("%s: the revision did not move", step.name)
		}
	}
}

// A pending command expires at its time, or when its worker ends, with the reason; the look writes nothing while
// nothing is due.
func TestExpirePendingCommands(t *testing.T) {
	f, m, p, coord, worker := pendingFixture(t)
	if got, _, err := f.ExpirePendingCommands(f.ctx); err != nil || len(got) != 0 {
		t.Fatalf("expire with none = %v, %v", got, err)
	}
	pc, _ := f.queue(t, worker, coord, "/compact")
	f.clock.Advance(29 * time.Minute)
	if got, _, err := f.ExpirePendingCommands(f.ctx); err != nil || len(got) != 0 {
		t.Fatalf("expire early = %v, %v", got, err)
	}
	f.clock.Advance(time.Minute)
	before, _ := f.GetMachine(f.ctx, m.ID)
	got, asOf, err := f.ExpirePendingCommands(f.ctx)
	if err != nil || len(got) != 1 || got[0].ID != pc.ID {
		t.Fatalf("expire on time = %v, %v", got, err)
	}
	if want := f.clock.Now().UnixMilli(); asOf != want {
		t.Fatalf("expire on time read as of %d, want %d", asOf, want)
	}
	after, _ := f.GetMachine(f.ctx, m.ID)
	if after.DesiredRev <= before.DesiredRev {
		t.Fatal("expiry did not move the revision")
	}
	evs, _ := f.EventsOfType(f.ctx, "session.command_expired", 0, 10)
	if len(evs) != 1 || jsonField(t, evs[0].Data, "reason") != store.CommandExpiredTimeout || jsonField(t, evs[0].Data, "command_id") != pc.ID {
		t.Fatalf("expired events = %+v", evs)
	}

	other := f.started(t, m.ID, p.ID, 3)
	ended, _ := f.queue(t, other, coord, "/clear")
	if _, _, err := f.EndSession(f.ctx, other.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	if got := f.desiredCommandIDs(t, m.ID); len(got) != 0 {
		t.Fatalf("desired lists an ended worker's command: %v", got)
	}
	if got, _, err := f.ExpirePendingCommands(f.ctx); err != nil || len(got) != 1 || got[0].ID != ended.ID {
		t.Fatalf("expire ended = %v, %v", got, err)
	}
	evs, _ = f.EventsOfType(f.ctx, "session.command_expired", 0, 10)
	if len(evs) != 2 || jsonField(t, evs[1].Data, "reason") != store.CommandExpiredLaneEnded {
		t.Fatalf("expired events = %+v", evs)
	}
}

// A session whose role changes is no longer the worker its coordinator's command was checked for (X113): the change
// deletes its pending command with session.command_expired (reason role_changed) and moves its machine to a new
// revision, so the command leaves desired state. Letting it go again does not bring the command back.
func TestSetSessionRoleDropsTheLanesPendingCommand(t *testing.T) {
	f, m, p, coord, worker := pendingFixture(t)
	pc, _ := f.queue(t, worker, coord, "/clear")
	before, _ := f.GetMachine(f.ctx, m.ID)

	if _, err := f.SetSessionRole(f.ctx, worker.LaneID, store.RoleCoordinator, p.ID, store.OwnerActor(owner)); err != nil {
		t.Fatal(err)
	}
	if got, err := f.GetPendingCommand(f.ctx, worker.LaneID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("pending command after the role change = %+v, %v", got, err)
	}
	if ids := f.desiredCommandIDs(t, m.ID); len(ids) != 0 {
		t.Fatalf("desired commands = %v, want none", ids)
	}
	after, _ := f.GetMachine(f.ctx, m.ID)
	if after.DesiredRev <= before.DesiredRev {
		t.Fatalf("desired rev %d -> %d, want it moved", before.DesiredRev, after.DesiredRev)
	}
	evs, _ := f.EventsOfType(f.ctx, protocol.EventSessionCommandExpired, 0, 10)
	if len(evs) != 1 || evs[0].SubjectID != worker.LaneID || jsonField(t, evs[0].Data, "command_id") != pc.ID ||
		jsonField(t, evs[0].Data, "reason") != store.CommandExpiredRoleChanged {
		t.Fatalf("expired events = %+v", evs)
	}

	if _, err := f.SetSessionRole(f.ctx, worker.LaneID, worker.Role, p.ID, store.OwnerActor(owner)); err != nil {
		t.Fatal(err)
	}
	if got, err := f.GetPendingCommand(f.ctx, worker.LaneID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("pending command after the release = %+v, %v", got, err)
	}
}

// QueueCommand refuses a session whose role is not the one the caller checked, so an adoption that commits between
// the coordinator's checks and the write cannot leave a command behind for the adopted session (X113).
func TestQueueCommandRefusesASessionWhoseRoleChanged(t *testing.T) {
	f, m, p, coord, worker := pendingFixture(t)
	if _, err := f.SetSessionRole(f.ctx, worker.LaneID, store.RoleCoordinator, p.ID, store.OwnerActor(owner)); err != nil {
		t.Fatal(err)
	}
	_, _, err := f.QueueCommand(f.ctx, store.NewPendingCommand{
		LaneID: worker.LaneID, Generation: worker.Generation, Command: "/clear", Text: "/clear", By: coord.LaneID,
		Role: worker.Role, Timeout: 30 * time.Minute,
	})
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("QueueCommand for the adopted session = %v, want a conflict", err)
	}
	if ids := f.desiredCommandIDs(t, m.ID); len(ids) != 0 {
		t.Fatalf("desired commands = %v, want none", ids)
	}
}
