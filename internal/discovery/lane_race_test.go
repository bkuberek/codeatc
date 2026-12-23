package discovery_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	dtmux "github.com/bkuberek/codeatc/internal/discovery/tmux"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// The tests of this file play a managed launch that discovery sees at once, before it has read the pane that
// would tell it the session is managed (a pane list is re-read every 5 seconds), and the console's answers to the
// rows that followed.

const (
	// managedLane and managedLaunch are the @lab_lane and @lab_launch of the pane of the `managed` fixture case.
	managedLane   = "01JF2AAAAAAAAAAAAAAAAAAAAA"
	managedLaunch = "01JF2BBBBBBBBBBBBBBBBBBBBB"
	managedPID    = 207
)

// logBuffer collects what the engine logs.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logBuffer) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// raceRig is the `managed` case, with the pane of its session hidden and shown on demand: the socket stays and
// lists no pane, as tmux does for a pane that was not read yet.
type raceRig struct {
	*rig
	logs   *logBuffer
	socket string
	panes  []dtmux.Pane
}

func newRaceRig(t *testing.T) *raceRig {
	t.Helper()
	logs := &logBuffer{}
	r := newRigWith(t, caseNamed(t, claudeManaged), func(c *discovery.Config) {
		c.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	x := &raceRig{rig: r, logs: logs}
	for socket, panes := range r.tmux {
		x.socket, x.panes = socket, panes
	}
	if x.socket == "" || len(x.panes) != 1 {
		t.Fatalf("the managed case has one pane on one socket: %v", r.tmux)
	}
	return x
}

func (x *raceRig) hidePane() { x.tmux[x.socket] = nil }
func (x *raceRig) showPane() { x.tmux[x.socket] = x.panes }

// run advances the clock and runs one cycle, with no console to answer.
func (x *raceRig) run(d time.Duration) []protocol.Event { return stepOf(x.rig, x.engine, d) }

func (x *raceRig) noteLaunch(lane string) {
	x.engine.NoteLaunch(discovery.Launch{
		LaneID: lane, Generation: 1, Provider: protocol.ProviderClaude, PID: managedPID, ProcessStartedAt: claudeStartedAt,
		ProviderSessionID: "cafebabe-2222-4333-8444-555555555555",
	})
}

func assignment(lane, replaces string) protocol.LaneAssignment {
	return protocol.LaneAssignment{PID: managedPID, ProcessStartedAt: claudeStartedAt, LaneID: lane, Generation: 1, Replaces: replaces}
}

func (x *raceRig) stateDir() string { return filepath.Join(x.home, ".local", "state", "atcd") }

// lanesFile returns lanes.json as text, after the engine saved it.
func (x *raceRig) lanesFile(t *testing.T) string {
	t.Helper()
	x.engine.Flush()
	data, err := os.ReadFile(filepath.Join(x.stateDir(), "lanes.json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// restart is an atcd that starts over the saved state, and runs its first cycle.
func (x *raceRig) restart(t *testing.T) []protocol.SessionRow {
	t.Helper()
	x.engine.Flush()
	again := engineOver(t, x.rig, x.procs, x.tmux, x.stateDir())
	return rowsOf(t, stepOf(x.rig, again, time.Second))
}

func rowsOf(t *testing.T, events []protocol.Event) []protocol.SessionRow {
	t.Helper()
	var rows []protocol.SessionRow
	for _, ev := range ofType(events, protocol.EventSessionUpdated) {
		rows = append(rows, rowOf(t, ev))
	}
	return rows
}

func (x *raceRig) noWarnings(t *testing.T) {
	t.Helper()
	if text := x.logs.text(); strings.Contains(text, "level=WARN") || strings.Contains(text, "level=ERROR") {
		t.Errorf("the engine warned:\n%s", text)
	}
}

// onlyLane fails the test when an event names a lane other than the one given (or none).
func onlyLane(t *testing.T, events []protocol.Event, lane string) {
	t.Helper()
	for _, ev := range events {
		if ev.LaneID != "" && string(ev.LaneID) != lane {
			t.Errorf("%s names lane %s, want %s", ev.Type, ev.LaneID, lane)
		}
	}
}

// The order of the incident: discovery sees the launched process before it has read its pane, so the session is
// observed with no lane. The launch is noted, and the console's answer names the launch's lane and the lane of the
// duplicate it made meanwhile, in lane order. The session takes the launch's lane and keeps it.
func TestALaunchedProcessSeenBeforeItsPaneKeepsTheLaunchLane(t *testing.T) {
	x := newRaceRig(t)
	duplicate := protocol.NewULID()

	x.hidePane()
	first := rowsOf(t, x.run(0))
	if len(first) != 1 || first[0].LaneID != "" || first[0].Kind != protocol.KindObserved {
		t.Fatalf("a process whose pane was not read is observed with no lane: %+v", first)
	}

	x.showPane()
	x.noteLaunch(managedLane)
	x.engine.AssignLanes([]protocol.LaneAssignment{assignment(managedLane, ""), assignment(duplicate, "")})
	events := x.run(6 * time.Second)
	rows := rowsOf(t, events)
	if len(rows) != 1 || string(rows[0].LaneID) != managedLane || rows[0].Kind != protocol.KindManaged || rows[0].Generation != 1 ||
		!rows[0].TmuxConsole || rows[0].LaunchID != managedLaunch {
		t.Fatalf("the session reports %+v, want the launch's lane %s, managed", rows, managedLane)
	}
	onlyLane(t, events, managedLane)
	if bound := ofType(events, protocol.EventSessionProviderSessionBound); len(bound) != 1 || string(bound[0].LaneID) != managedLane {
		t.Errorf("the provider session binds under the launch's lane: %v", types(events))
	}
	everyEventIsUploadable(t, events)
	x.noWarnings(t)

	// The console repeats its assignments until a row carries the lane, and an answer already on its way can
	// name either lane again: nothing changes.
	for _, again := range [][]protocol.LaneAssignment{
		{assignment(managedLane, "")}, {assignment(duplicate, "")}, {assignment(managedLane, ""), assignment(duplicate, "")},
	} {
		x.engine.AssignLanes(again)
		if got := x.run(2 * time.Second); len(got) != 0 {
			t.Errorf("an assignment changed the managed session: %v", types(got))
		}
	}
	snap := x.engine.Snapshot()
	if len(snap.Rows) != 1 || string(snap.Rows[0].LaneID) != managedLane || snap.Rows[0].Kind != protocol.KindManaged {
		t.Errorf("snapshot rows = %+v", snap.Rows)
	}
	x.noWarnings(t)

	// lanes.json never held the duplicate's lane, and a restart of atcd finds the managed session again.
	if file := x.lanesFile(t); strings.Contains(file, duplicate) {
		t.Errorf("lanes.json holds the lane of the duplicate:\n%s", file)
	}
	if after := x.restart(t); len(after) != 1 || string(after[0].LaneID) != managedLane || after[0].Kind != protocol.KindManaged {
		t.Errorf("after a restart the session reports %+v", after)
	}
}

// A process the launch noted before discovery saw it is managed at first sight, with or without its pane.
func TestAProcessWithANotedLaunchIsManagedAtFirstSight(t *testing.T) {
	x := newRaceRig(t)
	duplicate := protocol.NewULID()
	x.hidePane()
	x.noteLaunch(managedLane)
	events := x.run(0)
	rows := rowsOf(t, events)
	if len(rows) != 1 || string(rows[0].LaneID) != managedLane || rows[0].Kind != protocol.KindManaged || rows[0].Generation != 1 {
		t.Fatalf("the first row is %+v, want the launch's lane %s, managed", rows, managedLane)
	}
	onlyLane(t, events, managedLane)
	x.engine.AssignLanes([]protocol.LaneAssignment{assignment(duplicate, "")})
	if got := x.run(2 * time.Second); len(got) != 0 {
		t.Errorf("an assignment changed the managed session: %v", types(got))
	}
	x.noWarnings(t)
	if file := x.lanesFile(t); strings.Contains(file, duplicate) {
		t.Errorf("lanes.json holds the lane of the duplicate:\n%s", file)
	}
}

// The console can answer before the launch is noted: the session takes the assigned lane, and when the launch is
// noted it moves to the launch's lane and reports as a new session of it.
func TestALaneAssignedBeforeTheLaunchWasNotedGivesWayToTheLaunchLane(t *testing.T) {
	x := newRaceRig(t)
	duplicate := protocol.NewULID()

	x.hidePane()
	x.run(0)
	x.engine.AssignLanes([]protocol.LaneAssignment{assignment(duplicate, "")})
	rows := rowsOf(t, x.run(2*time.Second))
	if len(rows) != 1 || string(rows[0].LaneID) != duplicate || rows[0].Kind != protocol.KindObserved {
		t.Fatalf("the session takes the lane it is assigned: %+v", rows)
	}

	x.showPane()
	x.noteLaunch(managedLane)
	events := x.run(6 * time.Second)
	rows = rowsOf(t, events)
	if len(rows) != 1 || string(rows[0].LaneID) != managedLane || rows[0].Kind != protocol.KindManaged || rows[0].Generation != 1 {
		t.Fatalf("the session reports %+v, want the launch's lane %s, managed", rows, managedLane)
	}
	onlyLane(t, events, managedLane)
	if bound := ofType(events, protocol.EventSessionProviderSessionBound); len(bound) != 1 || string(bound[0].LaneID) != managedLane {
		t.Errorf("the provider session is reported again, for the launch's lane: %v", types(events))
	}
	everyEventIsUploadable(t, events)

	// The lane the session left is not taken back, and the launch's lane is not given up.
	x.engine.AssignLanes([]protocol.LaneAssignment{assignment(duplicate, ""), assignment(managedLane, "")})
	if got := x.run(2 * time.Second); len(got) != 0 {
		t.Errorf("an assignment changed the managed session: %v", types(got))
	}
	if file := x.lanesFile(t); strings.Contains(file, duplicate) {
		t.Errorf("lanes.json holds the lane the session left:\n%s", file)
	}
	if after := x.restart(t); len(after) != 1 || string(after[0].LaneID) != managedLane || after[0].Kind != protocol.KindManaged {
		t.Errorf("after a restart the session reports %+v", after)
	}
}

// A managed session does not take a lane the console assigns unless the assignment replaces its lane, which is
// the console saying it does not know that lane.
func TestAManagedSessionIgnoresAnAssignmentThatDoesNotReplaceItsLane(t *testing.T) {
	x := newRaceRig(t)
	rows := rowsOf(t, x.run(0))
	if len(rows) != 1 || string(rows[0].LaneID) != managedLane || rows[0].Kind != protocol.KindManaged {
		t.Fatalf("rows = %+v", rows)
	}
	other := protocol.NewULID()
	for _, a := range []protocol.LaneAssignment{
		assignment(other, ""),                 // replaces nothing
		assignment(other, protocol.NewULID()), // replaces a lane the session does not have
	} {
		x.engine.AssignLanes([]protocol.LaneAssignment{a})
		if got := x.run(2 * time.Second); len(got) != 0 {
			t.Errorf("assignment %+v changed the managed session: %v", a, types(got))
		}
	}
	x.noWarnings(t)
	if after := x.restart(t); len(after) != 1 || string(after[0].LaneID) != managedLane || after[0].Kind != protocol.KindManaged {
		t.Errorf("after a restart the session reports %+v", after)
	}
}

// The console that does not know the managed lane adopts the process as an observed session, and its assignment
// replaces the managed lane. The session reports as observed under the new lane, also when its launch is noted, and
// after a restart of atcd, which finds the managed lane in the pane again.
func TestAnAssignmentThatReplacesTheManagedLaneAdoptsTheSessionAsObserved(t *testing.T) {
	x := newRaceRig(t)
	x.noteLaunch(managedLane)
	if rows := rowsOf(t, x.run(0)); len(rows) != 1 || string(rows[0].LaneID) != managedLane || rows[0].Kind != protocol.KindManaged {
		t.Fatalf("rows = %+v", rows)
	}

	adopted := protocol.NewULID()
	x.engine.AssignLanes([]protocol.LaneAssignment{assignment(adopted, managedLane)})
	events := x.run(2 * time.Second)
	rows := rowsOf(t, events)
	if len(rows) != 1 || string(rows[0].LaneID) != adopted || rows[0].Kind != protocol.KindObserved {
		t.Fatalf("the adopted session reports %+v, want lane %s observed", rows, adopted)
	}
	onlyLane(t, events, adopted)

	// The launch that is still noted does not take the session back, and the lane it left stays left.
	x.engine.AssignLanes([]protocol.LaneAssignment{assignment(managedLane, ""), assignment(adopted, managedLane)})
	if got := x.run(2 * time.Second); len(got) != 0 {
		t.Errorf("the adopted session changed: %v", types(got))
	}
	if snap := x.engine.Snapshot(); len(snap.Rows) != 1 || string(snap.Rows[0].LaneID) != adopted || snap.Rows[0].Kind != protocol.KindObserved {
		t.Errorf("snapshot rows = %+v", snap.Rows)
	}

	if file := x.lanesFile(t); !strings.Contains(file, adopted) || !strings.Contains(file, `"adopted": true`) {
		t.Errorf("lanes.json does not keep the adopted lane:\n%s", file)
	}
	if after := x.restart(t); len(after) != 1 || string(after[0].LaneID) != adopted || after[0].Kind != protocol.KindObserved {
		t.Errorf("after a restart the adopted session reports %+v, want lane %s observed", after, adopted)
	}
}

// lanes.json decides between its lane and the pane's only for an adopted session. An entry with no adopted flag
// is a lane the console assigned to an observed session, and it never overrides the lane of a managed pane.
func TestAStoredLaneOverridesAManagedPaneOnlyWhenItWasAdopted(t *testing.T) {
	for _, tc := range []struct {
		name    string
		adopted bool
		kind    string
	}{
		{"not adopted", false, protocol.KindManaged},
		{"adopted", true, protocol.KindObserved},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newRaceRig(t)
			stored := protocol.NewULID()
			entry := map[string]any{
				"pid": managedPID, "process_started_at": claudeStartedAt, "provider": protocol.ProviderClaude,
				"lane_id": stored, "generation": 1, "last_seen_at": x.now.UnixMilli(),
			}
			if tc.adopted {
				entry["adopted"] = true
			}
			data, err := json.Marshal(map[string]any{"version": 1, "lanes": []any{entry}})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(x.stateDir(), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(x.stateDir(), "lanes.json"), data, 0o600); err != nil {
				t.Fatal(err)
			}
			want := managedLane
			if tc.adopted {
				want = stored
			}
			engine := engineOver(t, x.rig, x.procs, x.tmux, x.stateDir())
			rows := rowsOf(t, stepOf(x.rig, engine, 0))
			if len(rows) != 1 || string(rows[0].LaneID) != want || rows[0].Kind != tc.kind {
				t.Fatalf("the session reports %+v, want lane %s %s", rows, want, tc.kind)
			}
			// The stale lane of a managed session leaves lanes.json with the next save.
			if !tc.adopted {
				engine.Flush()
				saved, err := os.ReadFile(filepath.Join(x.stateDir(), "lanes.json"))
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(saved), stored) {
					t.Errorf("lanes.json keeps the lane the managed session does not have:\n%s", saved)
				}
			}
		})
	}
}

// noteLaunchOfAnotherProcess notes a launch for a process no fixture runs, so no session has it.
func (x *raceRig) noteLaunchOfAnotherProcess() {
	x.engine.NoteLaunch(discovery.Launch{
		LaneID: protocol.NewULID(), Generation: 1, Provider: protocol.ProviderClaude, PID: 4242, ProcessStartedAt: claudeStartedAt + 1,
	})
}

// A noted launch goes with its session: when the process is gone and the session ends, nothing is left of it, and
// the launch of another process stays.
func TestANotedLaunchIsForgottenWhenItsSessionEnds(t *testing.T) {
	x := newRaceRig(t)
	x.noteLaunch(managedLane)
	x.noteLaunchOfAnotherProcess()
	if rows := rowsOf(t, x.run(0)); len(rows) != 1 || string(rows[0].LaneID) != managedLane {
		t.Fatalf("rows = %+v", rows)
	}
	if n := x.engine.NotedLaunches(); n != 2 {
		t.Fatalf("launches held = %d, want 2", n)
	}

	x.procs.Procs = proc.NewTable(nil)
	ended := ofType(x.run(4*time.Second), protocol.EventSessionEnded)
	if len(ended) != 1 || string(ended[0].LaneID) != managedLane {
		t.Fatalf("the session did not end: %v", types(ended))
	}
	if n := x.engine.NotedLaunches(); n != 1 {
		t.Errorf("launches held after the session ended = %d, want only the other process's", n)
	}
}

// The console adopts a managed lane it does not know: the session gives its launch's lane up, and the launch of that
// lane is forgotten with it.
func TestANotedLaunchIsForgottenWhenTheConsoleAdoptsItsSession(t *testing.T) {
	x := newRaceRig(t)
	x.noteLaunch(managedLane)
	x.run(0)
	if n := x.engine.NotedLaunches(); n != 1 {
		t.Fatalf("launches held = %d, want 1", n)
	}
	adopted := protocol.NewULID()
	x.engine.AssignLanes([]protocol.LaneAssignment{assignment(adopted, managedLane)})
	rows := rowsOf(t, x.run(2*time.Second))
	if len(rows) != 1 || string(rows[0].LaneID) != adopted || rows[0].Kind != protocol.KindObserved {
		t.Fatalf("the adopted session reports %+v", rows)
	}
	if n := x.engine.NotedLaunches(); n != 0 {
		t.Errorf("launches held after the adoption = %d, want 0", n)
	}
	if got := x.run(2 * time.Second); len(got) != 0 {
		t.Errorf("the adopted session changed: %v", types(got))
	}
}

// A launch whose process no live session has is kept for a day, and no longer: it failed, or its process was never
// seen as a session.
func TestANotedLaunchNoSessionHasIsForgottenAfterADay(t *testing.T) {
	x := newRaceRig(t)
	x.noteLaunchOfAnotherProcess()
	x.run(0)
	if n := x.engine.NotedLaunches(); n != 1 {
		t.Fatalf("launches held = %d, want 1", n)
	}
	x.run(discovery.LaunchKeep - time.Second)
	if n := x.engine.NotedLaunches(); n != 1 {
		t.Errorf("a launch noted just under a day ago is forgotten: %d held", n)
	}
	x.run(2 * time.Second)
	if n := x.engine.NotedLaunches(); n != 0 {
		t.Errorf("a launch noted over a day ago for a process with no session is kept: %d held", n)
	}
}

// The launch of a live session is kept however old it is: the session stays managed under the lane of its launch,
// with or without a pane.
func TestTheLaunchOfALiveSessionIsKeptPastADay(t *testing.T) {
	x := newRaceRig(t)
	x.hidePane()
	x.noteLaunch(managedLane)
	x.noteLaunchOfAnotherProcess()
	x.run(0)
	x.run(discovery.LaunchKeep + time.Hour)
	if n := x.engine.NotedLaunches(); n != 1 {
		t.Fatalf("launches held after a day and an hour = %d, want the live session's", n)
	}
	rows := x.engine.Snapshot().Rows
	if len(rows) != 1 || string(rows[0].LaneID) != managedLane || rows[0].Kind != protocol.KindManaged {
		t.Fatalf("the session reports %+v, want lane %s managed", rows, managedLane)
	}
	other := protocol.NewULID()
	x.engine.AssignLanes([]protocol.LaneAssignment{assignment(other, "")})
	x.run(2 * time.Second)
	if rows := x.engine.Snapshot().Rows; len(rows) != 1 || string(rows[0].LaneID) != managedLane || rows[0].Kind != protocol.KindManaged {
		t.Errorf("an assignment moved the session: %+v", rows)
	}
}

// A lane an observed session gave up for a new one is remembered while the console names it, however long that
// is, and forgotten a day after the last assignment that named it: a late answer is ignored in any window where it
// can arrive, and the set does not grow with every re-lane.
func TestALaneGivenUpIsForgottenADayAfterTheLastAssignmentThatNamedIt(t *testing.T) {
	x := newRaceRig(t)
	left, taken := protocol.NewULID(), protocol.NewULID()
	x.hidePane()
	x.run(0)
	x.engine.AssignLanes([]protocol.LaneAssignment{assignment(left, "")})
	x.run(2 * time.Second)
	x.engine.AssignLanes([]protocol.LaneAssignment{assignment(taken, "")})
	if rows := rowsOf(t, x.run(2*time.Second)); len(rows) != 1 || string(rows[0].LaneID) != taken {
		t.Fatalf("the session reports %+v, want the new lane %s", rows, taken)
	}
	if n := x.engine.AbandonedLanes(); n != 1 {
		t.Fatalf("lanes given up = %d, want 1", n)
	}

	// The console names the lane given up again and again, for longer than a day in all: each time it is ignored.
	for range 3 {
		x.run(discovery.AbandonedKeep - time.Hour)
		x.engine.AssignLanes([]protocol.LaneAssignment{assignment(left, "")})
		if got := x.run(2 * time.Second); len(got) != 0 {
			t.Fatalf("a late assignment of the lane given up changed the session: %v", types(got))
		}
		if n := x.engine.AbandonedLanes(); n != 1 {
			t.Fatalf("lanes given up while the console still names it = %d, want 1", n)
		}
	}

	x.run(discovery.AbandonedKeep - time.Minute)
	if n := x.engine.AbandonedLanes(); n != 1 {
		t.Fatalf("a lane named just under a day ago is forgotten: %d held", n)
	}
	x.run(2 * time.Minute)
	if n := x.engine.AbandonedLanes(); n != 0 {
		t.Fatalf("a lane no assignment named for over a day is kept: %d held", n)
	}
	if rows := x.engine.Snapshot().Rows; len(rows) != 1 || string(rows[0].LaneID) != taken {
		t.Errorf("forgetting the lane given up moved the session: %+v", rows)
	}
}

// The lane a managed launch took its session from is remembered while the console has not withdrawn its
// assignment, and forgotten once it stopped naming it for a day; the session keeps the launch's lane throughout.
func TestALaneAManagedLaunchLeftIsForgottenADayAfterTheConsoleStopsNamingIt(t *testing.T) {
	x := newRaceRig(t)
	duplicate := protocol.NewULID()
	x.hidePane()
	x.run(0)
	x.engine.AssignLanes([]protocol.LaneAssignment{assignment(duplicate, "")})
	x.run(2 * time.Second)
	x.noteLaunch(managedLane)
	x.run(2 * time.Second)
	if n := x.engine.AbandonedLanes(); n != 1 {
		t.Fatalf("lanes given up = %d, want the duplicate", n)
	}
	x.run(discovery.AbandonedKeep - time.Hour)
	// The console has not applied the launch's start yet, and repeats the duplicate's assignment.
	x.engine.AssignLanes([]protocol.LaneAssignment{assignment(duplicate, "")})
	x.run(time.Second)
	x.run(2 * time.Hour)
	if n := x.engine.AbandonedLanes(); n != 1 {
		t.Fatalf("a lane the console named two hours ago is forgotten: %d held", n)
	}
	x.run(discovery.AbandonedKeep)
	if n := x.engine.AbandonedLanes(); n != 0 {
		t.Fatalf("a lane no assignment named for over a day is kept: %d held", n)
	}
	if rows := x.engine.Snapshot().Rows; len(rows) != 1 || string(rows[0].LaneID) != managedLane || rows[0].Kind != protocol.KindManaged {
		t.Errorf("the session reports %+v, want lane %s managed", rows, managedLane)
	}
}
