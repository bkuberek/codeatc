package discovery_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	dtmux "github.com/bkuberek/codeatc/internal/discovery/tmux"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// claudeStartedAt is the start of the process the fixture cases of Claude name (PID 207), as a process key has it.
var claudeStartedAt = time.Date(2025, 11, 8, 16, 45, 33, 0, time.UTC).UnixMilli()

// flakyTmux fails the listing of panes on demand.
type flakyTmux struct {
	dtmux.Source
	fail bool
}

func (f *flakyTmux) ListPanes(ctx context.Context, socket string) ([]dtmux.Pane, error) {
	if f.fail {
		return nil, errors.New("tmux did not answer")
	}
	return f.Source.ListPanes(ctx, socket)
}

// engineOver builds an engine over the rig's sources, with the given sources replacing the rig's, and its own
// state directory unless one is named.
func engineOver(t *testing.T, r *rig, procs proc.Source, tmux dtmux.Source, stateDir string) *discovery.Engine {
	t.Helper()
	if stateDir == "" {
		stateDir = filepath.Join(r.home, "state-"+t.Name())
	}
	engine, err := discovery.New(discovery.Config{
		Home: r.home, StateDir: stateDir, UID: 1000, SelfPID: 999999, Procs: procs, Tmux: tmux, FS: r.fs,
		Clock: func() time.Time { return r.now }, Logger: slog.New(slog.NewTextHandler(testLog{t}, &slog.HandlerOptions{Level: slog.LevelError})),
	})
	if err != nil {
		t.Fatal(err)
	}
	return engine
}

// stepOf advances the rig's clock and runs one cycle of an engine, with no console to answer.
func stepOf(r *rig, engine *discovery.Engine, d time.Duration) []protocol.Event {
	r.now = r.now.Add(d)
	return engine.Step(context.Background())
}

func TestSnapshotIsCompleteOnlyOnceTheWholeMachineWasSeen(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeIdle))
	failing := &failingProcs{Static: r.procs}
	panes := &flakyTmux{Source: r.tmux}
	engine := engineOver(t, r, failing, panes, "")
	if snap := engine.Snapshot(); snap.Complete || len(snap.Rows) != 0 {
		t.Fatalf("before the first cycle the snapshot is empty and incomplete: %+v", snap)
	}

	// The panes of tmux tell a managed session from an observed one, so a cycle that could not read them has not
	// seen the machine, though it found the process.
	panes.fail = true
	stepOf(r, engine, 0)
	if snap := engine.Snapshot(); snap.Complete || len(snap.Rows) != 1 {
		t.Errorf("tmux did not answer: complete %v with %d rows", snap.Complete, len(snap.Rows))
	}
	panes.fail = false
	stepOf(r, engine, 6*time.Second)
	if snap := engine.Snapshot(); !snap.Complete || len(snap.Rows) != 1 {
		t.Errorf("a whole look: complete %v with %d rows", snap.Complete, len(snap.Rows))
	}

	// A process table that cannot be read says nothing of the machine, and the snapshot says so until it can.
	failing.fail = true
	stepOf(r, engine, 4*time.Second)
	if snap := engine.Snapshot(); snap.Complete {
		t.Error("a process table that did not answer left the snapshot complete")
	}
	panes.fail = true // a later failure of tmux keeps the last panes: the machine was seen
	failing.fail = false
	stepOf(r, engine, 4*time.Second)
	if snap := engine.Snapshot(); !snap.Complete {
		t.Error("the process table answered again, and the snapshot stayed incomplete")
	}
}

func TestSnapshotIsCompleteAfterAFirstCycleThatFindsNoSession(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeIdle))
	r.procs.Procs = proc.NewTable(nil)
	engine := engineOver(t, r, r.procs, r.tmux, "")
	stepOf(r, engine, 0)
	if snap := engine.Snapshot(); !snap.Complete || len(snap.Rows) != 0 {
		t.Errorf("an empty machine is a complete look at an empty machine: %+v", snap)
	}
}

// blockedProcs blocks the process table until released, and says when a read began.
type blockedProcs struct {
	*proc.Static
	reading chan struct{}
	release chan struct{}
}

func (b *blockedProcs) Table(ctx context.Context) (*proc.Table, error) {
	b.reading <- struct{}{}
	select {
	case <-b.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return b.Static.Table(ctx)
}

func TestSnapshotAndLaneAssignmentsNeverWaitForACycle(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeIdle))
	blocked := &blockedProcs{Static: r.procs, reading: make(chan struct{}, 1), release: make(chan struct{})}
	engine := engineOver(t, r, blocked, r.tmux, "")
	stepped := make(chan struct{})
	go func() {
		defer close(stepped)
		engine.Step(context.Background())
	}()
	<-blocked.reading // the cycle is inside ps, holding the engine

	answered := make(chan discovery.Snapshot, 1)
	go func() {
		engine.AssignLanes([]protocol.LaneAssignment{{PID: 207, ProcessStartedAt: claudeStartedAt, LaneID: laneOf(207), Generation: 1}})
		answered <- engine.Snapshot()
	}()
	select {
	case snap := <-answered:
		if snap.Complete {
			t.Error("a snapshot of no cycle at all is complete")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the snapshot and the lane assignments waited for the cycle that was reading the process table")
	}
	close(blocked.release)
	<-stepped
	if snap := engine.Snapshot(); !snap.Complete || len(snap.Rows) != 1 {
		t.Errorf("after the cycle: %+v", snap)
	}
}

func TestFlushKeepsTheLanesThatWaitForTheNextCycle(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeIdle))
	state := filepath.Join(r.home, "state-flush")
	first := engineOver(t, r, r.procs, r.tmux, state)
	stepOf(r, first, 0)
	// The console answered, and atcd stops before the cycle that would carry the lane into the session.
	first.AssignLanes([]protocol.LaneAssignment{{PID: 207, ProcessStartedAt: claudeStartedAt, LaneID: laneOf(207), Generation: 1}})
	first.Flush()

	second := engineOver(t, r, r.procs, r.tmux, state)
	rows := ofType(stepOf(r, second, time.Second), protocol.EventSessionUpdated)
	var lane protocol.NullString
	if len(rows) > 0 {
		lane = rowOf(t, rows[0]).LaneID
	}
	if len(rows) != 1 || lane != protocol.NullString(laneOf(207)) {
		t.Fatalf("an atcd that restarted reports the lane the console had assigned: %d rows, the first of lane %q", len(rows), lane)
	}
}

func TestTheLaneTheConsoleAssignsInPlaceOfTheOneASessionHas(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeIdle))
	engine := engineOver(t, r, r.procs, r.tmux, "")
	assign := func(lane string, generation int) {
		engine.AssignLanes([]protocol.LaneAssignment{{PID: 207, ProcessStartedAt: claudeStartedAt, LaneID: lane, Generation: generation}})
	}
	first := laneOf(207)
	stepOf(r, engine, 0)
	assign(first, 1)
	stepOf(r, engine, 2*time.Second) // the row that carries the lane, and the facts that name it

	// The console ended that lane, in error, and gave the process a new one, which it repeats until a row carries it.
	second := protocol.NewULID()
	assign(second, 1)
	events := stepOf(r, engine, 2*time.Second)
	var kinds []string
	for _, ev := range events {
		kinds = append(kinds, ev.Type+"@"+string(ev.LaneID))
	}
	rows := ofType(events, protocol.EventSessionUpdated)
	if len(rows) != 1 || string(rows[0].LaneID) != second || rows[0].Generation != 1 || rowOf(t, rows[0]).LaneID != protocol.NullString(second) {
		t.Fatalf("the session reports under the lane it was given: %v", kinds)
	}
	bound := ofType(events, protocol.EventSessionProviderSessionBound)
	if len(bound) != 1 || string(bound[0].LaneID) != second {
		t.Errorf("the provider session is reported again, for the new lane: %v", kinds)
	}
	usage := ofType(events, protocol.EventUsageSession)
	if len(usage) != 1 || string(usage[0].LaneID) != second {
		t.Errorf("the usage is reported again, for the new lane: %v", kinds)
	}
	everyEventIsUploadable(t, events)

	// An answer that was on its way when the session switched names the lane it left. The session does not go back.
	assign(first, 1)
	for _, ev := range stepOf(r, engine, 2*time.Second) {
		if string(ev.LaneID) == first {
			t.Errorf("the session went back to the lane it left: %s", ev.Type)
		}
	}
	assign(second, 1) // the console repeats an assignment until a row carries it: nothing changes
	if again := stepOf(r, engine, 2*time.Second); len(ofType(again, protocol.EventSessionUpdated)) != 0 {
		t.Errorf("an assignment the session already has changed it: %v", types(again))
	}

	// The new lane is what a restart of atcd remembers.
	engine.Flush()
	restarted := engineOver(t, r, r.procs, r.tmux, filepath.Join(r.home, "state-"+t.Name()))
	rows = ofType(stepOf(r, restarted, time.Second), protocol.EventSessionUpdated)
	if len(rows) != 1 || string(rows[0].LaneID) != second {
		t.Errorf("after a restart the session is lane %v, want %s", rows, second)
	}
}

func TestTheGenerationOfAnAssignmentIsAdoptedWhenItIsHigher(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeIdle))
	engine := engineOver(t, r, r.procs, r.tmux, "")
	stepOf(r, engine, 0)
	lane := protocol.NewULID()
	// The console's lane is at generation 3, as when it assigns the lane again to an atcd that lost lanes.json.
	engine.AssignLanes([]protocol.LaneAssignment{{PID: 207, ProcessStartedAt: claudeStartedAt, LaneID: lane, Generation: 3}})
	rows := ofType(stepOf(r, engine, 2*time.Second), protocol.EventSessionUpdated)
	if len(rows) != 1 || string(rows[0].LaneID) != lane || rows[0].Generation != 3 || rowOf(t, rows[0]).Generation != 3 {
		t.Fatalf("the row carries the lane's generation: %+v", rows)
	}
}

func TestIntervalsScale(t *testing.T) {
	spec := discovery.DefaultIntervals()
	if spec.Process != discovery.ProcessScanInterval || spec.Reconcile != discovery.ReconcileInterval || spec.Step != discovery.StepInterval {
		t.Fatalf("the default intervals are the spec's: %+v", spec)
	}
	tenth := spec.Scaled(0.1)
	if tenth.Process != 300*time.Millisecond || tenth.Reconcile != 3*time.Second || tenth.RowMinGap != 100*time.Millisecond {
		t.Errorf("a tenth of the spec: %+v", tenth)
	}
	if got := spec.Scaled(0); got != spec {
		t.Errorf("a factor of 0 leaves the intervals alone: %+v", got)
	}
	if tiny := spec.Scaled(1e-9); tiny.Step != time.Millisecond {
		t.Errorf("an interval is never shorter than a millisecond: %v", tiny.Step)
	}
}

func TestAStateIsDatedAfterTheStartingStateItReplaces(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeIdle))
	registry := filepath.Join(r.home, ".claude", "sessions", "207.json")
	raw, err := os.ReadFile(registry)
	if err != nil {
		t.Fatal(err)
	}
	// The process is there a moment before its registry file: the first cycle can only say it is starting, and
	// dates that with its own clock, which is later than the registry file's own time when it comes.
	if err := os.Remove(registry); err != nil {
		t.Fatal(err)
	}
	first := ofType(r.step(0), protocol.EventSessionUpdated)
	if len(first) != 1 || rowOf(t, first[0]).State != protocol.StateStarting {
		t.Fatalf("a process with no registry file is starting: %d rows", len(first))
	}
	if err := os.WriteFile(registry, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var idle protocol.SessionRow
	for range 4 {
		for _, ev := range ofType(r.step(2*time.Second), protocol.EventSessionUpdated) {
			if row := rowOf(t, ev); row.State == protocol.StateIdle {
				idle = row
			}
		}
	}
	if idle.State != protocol.StateIdle {
		t.Fatal("the registry file did not make the session idle")
	}
	if starting := rowOf(t, first[0]); idle.StateAt <= starting.StateAt {
		t.Errorf("the state that replaced starting is dated %d, and starting %d: the console keeps the newest state_at, so it would stay starting",
			idle.StateAt, starting.StateAt)
	}
}
