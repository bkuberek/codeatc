package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// scene is a machine with three sessions on it, each from a case of testdata/fixtures: a Claude Code session
// that is working and one that waits for a permission, both in real tmux panes, and a Codex TUI that is idle and
// holds its thread-writer lock. The fixtures' files lie in a home of the test's own and name the real processes.
type scene struct {
	*machine
	working, waiting *claudeSession
	codex            agent
	thread           codexThread
	cases            map[string]fixtureCase
}

const (
	nameWorking = "working"
	nameWaiting = "waiting"
	nameCodex   = "codex"
)

func newScene(t *testing.T) *scene {
	t.Helper()
	m := newMachine(t, "omega")
	// The three sessions are one machine's captures, in one checkout, so the project of one is the project of all.
	// That set is the Linux one on every operating system: only it holds a session in the middle of a turn.
	s := &scene{machine: m, cases: map[string]fixtureCase{
		nameWorking: workingFixture(t),
		nameWaiting: fixtureOn(t, "claude", workingFixtureOS, "waiting-permission"),
		nameCodex:   fixtureOn(t, "codex", workingFixtureOS, "no-daemon-idle"),
	}}
	var meta struct {
		Running string `json:"running_cli_version"`
	}
	if err := json.Unmarshal(s.cases[nameCodex].read(t, "case.json"), &meta); err != nil {
		t.Fatal(err)
	}
	m.codexVersion = discovery.ParseVersion(meta.Running)

	work := m.tmux.start("alpha", "claude", nil)
	wait := m.tmux.start("beta", "claude", nil)
	s.working = m.home.layClaude(s.cases[nameWorking], work, filepath.Join(m.home.root, "work", "alpha"))
	s.waiting = m.home.layClaude(s.cases[nameWaiting], wait, filepath.Join(m.home.root, "work", "beta"))
	s.thread = m.home.layCodex(s.cases[nameCodex])
	s.codex = m.tmux.start("gamma", "codex", []string{"--no-daemon"}, fakeHoldEnv+"="+s.thread.lock)
	m.track(work, wait, s.codex)
	return s
}

// byPID indexes the sessions of the console by the process they are.
func byPID(sessions []console.SessionView) map[int]console.SessionView {
	out := map[int]console.SessionView{}
	for _, view := range sessions {
		if view.PID != nil {
			out[*view.PID] = view
		}
	}
	return out
}

// lanes returns the lane of each of the scene's sessions, by process, once the console has all three live.
func (s *scene) lanes() map[int]string {
	s.t.Helper()
	var lanes map[int]string
	eventually(s.t, "the three sessions of the machine to be live in the console", func() bool {
		lanes = map[int]string{}
		for pid, view := range byPID(s.owner.sessions()) {
			if view.State != protocol.StateEnded {
				lanes[pid] = view.LaneID
			}
		}
		return len(lanes) == 3
	})
	return lanes
}

// bound waits until the console has the provider session of every lane of the scene. It arrives in a fact that
// goes after the row that carries the lane, so once it is there atcd knows its lanes and has said so.
func (s *scene) bound(lanes map[int]string) {
	s.t.Helper()
	eventually(s.t, "every lane to be bound to its provider session", func() bool {
		for _, lane := range lanes {
			if len(s.owner.events(protocol.EventSessionProviderSessionBound, lane)) == 0 {
				return false
			}
		}
		return true
	})
}

// goldenRow returns what a fixture's golden says the first row of its session says, as the keys of a row.
func goldenRow(t *testing.T, c fixtureCase) map[string]any {
	t.Helper()
	rows := c.golden(t, protocol.EventSessionUpdated)
	if len(rows) == 0 {
		t.Fatalf("%s has no row", c.dir)
	}
	var row map[string]any
	if err := json.Unmarshal(rows[0], &row); err != nil {
		t.Fatal(err)
	}
	return row
}

// asMap renders a value of the owner API as the keys of its JSON.
func asMap(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// goldenMismatch says what the console's view of a session lacks of what the fixture's golden says of its state
// and of what describes it, or "" when it lacks nothing. The golden is what the engine reports of the fixture's
// files with a process table of the fixture's own, so it is the right answer for the same files read here from a
// real one.
func goldenMismatch(t *testing.T, view console.SessionView, c fixtureCase) string {
	t.Helper()
	got, want := asMap(t, view), goldenRow(t, c)
	for _, key := range []string{"provider", "kind", "state", "state_reason", "state_source", "provider_session_id", "model", "cli_version", "entrypoint", "title", "terminal_kind"} {
		if wantValue, ok := want[key]; ok && got[key] != wantValue {
			return key + " is " + toString(got[key]) + " in the console, and " + toString(wantValue) + " in the golden of " + filepath.Base(c.dir)
		}
	}
	return ""
}

func toString(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func TestSessionsReachTheOwnerWithTheirStateAndALane(t *testing.T) {
	s := newScene(t)
	run := s.startLabd()
	lanes := s.lanes()

	for _, tt := range []struct {
		name  string
		pid   int
		agent agent
		c     fixtureCase
	}{
		{"claude working", s.working.agent.proc.PID, s.working.agent, s.cases[nameWorking]},
		{"claude waiting", s.waiting.agent.proc.PID, s.waiting.agent, s.cases[nameWaiting]},
		{"codex idle", s.codex.proc.PID, s.codex, s.cases[nameCodex]},
	} {
		until(t, tt.name+" to be as its fixture says", func() string {
			return goldenMismatch(t, byPID(s.owner.sessions())[tt.pid], tt.c)
		})
		view := byPID(s.owner.sessions())[tt.pid]
		if !protocol.ValidULID(view.LaneID) || view.MachineID != s.id || view.Kind != protocol.KindObserved {
			t.Errorf("%s: lane %q, machine %q, kind %q", tt.name, view.LaneID, view.MachineID, view.Kind)
		}
		if view.ProcessStartedAt == nil || *view.ProcessStartedAt != tt.agent.proc.StartedAt() {
			t.Errorf("%s: process_started_at = %v, want %d", tt.name, view.ProcessStartedAt, tt.agent.proc.StartedAt())
		}
		if view.TerminalKind == nil || *view.TerminalKind != protocol.TerminalTmux || view.TmuxConsole ||
			view.TmuxSocket == nil || !strings.HasSuffix(*view.TmuxSocket, "/"+socketName) ||
			view.TmuxTarget == nil || *view.TmuxTarget != tt.agent.target {
			t.Errorf("%s: terminal = %v, tmux = %v %v console %v", tt.name, deref(view.TerminalKind), deref(view.TmuxSocket), deref(view.TmuxTarget), view.TmuxConsole)
		}
		if len(view.Warnings) != 0 || view.Unreachable || view.Generation != 1 {
			t.Errorf("%s: warnings %v, unreachable %v, generation %d", tt.name, view.Warnings, view.Unreachable, view.Generation)
		}
	}
	if len(lanes) != 3 {
		t.Fatalf("lanes = %v", lanes)
	}
	if machine := s.owner.machine(s.id); machine.Status != console.StatusReachable || machine.LiveSessions != 3 || machine.Name != "omega" {
		t.Errorf("machine = %s, %d live sessions", machine.Status, machine.LiveSessions)
	}

	// The facts follow the lane: the row that carries it goes first, and then the provider session each
	// session is bound to and the tokens it has used, which the golden of each case gives.
	for name, c := range map[string]fixtureCase{nameWorking: s.cases[nameWorking], nameWaiting: s.cases[nameWaiting], nameCodex: s.cases[nameCodex]} {
		pid := map[string]int{nameWorking: s.working.agent.proc.PID, nameWaiting: s.waiting.agent.proc.PID, nameCodex: s.codex.proc.PID}[name]
		lane := lanes[pid]
		eventually(t, name+" to be bound to its provider session", func() bool {
			return len(s.owner.events(protocol.EventSessionProviderSessionBound, lane)) > 0
		})
		if golden := c.golden(t, protocol.EventUsageSession); len(golden) > 0 {
			want := tokensOf(t, golden[len(golden)-1])
			eventually(t, name+" to have its usage reported", func() bool {
				stored := s.owner.events(protocol.EventUsageSession, lane)
				return len(stored) > 0 && tokensOf(t, stored[len(stored)-1].Data) == want
			})
		}
	}

	// The first snapshot atcd sent was of a machine it had looked at whole.
	eventually(t, "a snapshot", func() bool { _, snapshots := run.link.heartbeats(); return len(snapshots) > 0 })
	if _, snapshots := run.link.heartbeats(); len(snapshots[0].Sessions) != 3 {
		t.Errorf("the first snapshot lists %d sessions, and the machine has 3", len(snapshots[0].Sessions))
	}

	// A session that starts while atcd runs is found within a few cycles, with the state its files say, although
	// its process was there before its registry file was.
	laterCase := fixtureFor(t, "claude", "after-clear")
	later := s.tmux.start("delta", "claude", nil)
	s.track(later)
	s.home.layClaude(laterCase, later, filepath.Join(s.home.root, "work", "delta"))
	until(t, "the session that started later to be as its fixture says", func() string {
		view, ok := byPID(s.owner.sessions())[later.proc.PID]
		if !ok {
			return "the console does not list it"
		}
		return goldenMismatch(t, view, laterCase)
	})
	if view := byPID(s.owner.sessions())[later.proc.PID]; !protocol.ValidULID(view.LaneID) || view.State == protocol.StateEnded {
		t.Errorf("the session that started later = lane %q, state %s", view.LaneID, view.State)
	}

	// A session of the machine is gone: its process ends, and the console shows it ended, with the same lane.
	s.tmux.kill(s.waiting.agent)
	eventually(t, "the console to end the session whose process is gone", func() bool {
		return byPID(s.owner.sessions())[s.waiting.agent.proc.PID].State == protocol.StateEnded
	})
	ended := byPID(s.owner.sessions())[s.waiting.agent.proc.PID]
	if ended.LaneID != lanes[s.waiting.agent.proc.PID] || ended.EndedAt == nil ||
		(deref(ended.EndReason) != protocol.EndProcessGone && deref(ended.EndReason) != protocol.EndExited) {
		t.Errorf("ended = lane %s, ended_at %v, reason %q", ended.LaneID, ended.EndedAt, deref(ended.EndReason))
	}

	// A Codex session ends the same way: its process leaves, and the lock it held goes with it.
	s.tmux.kill(s.codex)
	eventually(t, "the console to end the Codex session whose process is gone", func() bool {
		return byPID(s.owner.sessions())[s.codex.proc.PID].State == protocol.StateEnded
	})
	if got := byPID(s.owner.sessions())[s.codex.proc.PID]; got.LaneID != lanes[s.codex.proc.PID] || got.Provider != protocol.ProviderCodex || got.EndedAt == nil {
		t.Errorf("the Codex session ended as lane %s (%s), ended_at %v", got.LaneID, got.Provider, got.EndedAt)
	}

	// A session changes state: Claude Code writes its registry file, and the console follows.
	s.home.setStatus(s.working, "idle")
	eventually(t, "the console to follow the registry file", func() bool {
		view := byPID(s.owner.sessions())[s.working.agent.proc.PID]
		return view.State == protocol.StateIdle && deref(view.StateReason) == "turn_finished" && deref(view.StateSource) == protocol.SourceRegistry
	})
	for pid, lane := range lanes {
		if view := byPID(s.owner.sessions())[pid]; view.LaneID != lane {
			t.Errorf("the lane of process %d changed from %s to %s", pid, lane, view.LaneID)
		}
	}
	if err := run.Stop(); err != nil {
		t.Fatalf("atcd stopped with %v", err)
	}
}

// tokensOf reads the counters of a usage.session payload: input, output, cache read and cache creation.
func tokensOf(t *testing.T, raw json.RawMessage) [4]int64 {
	t.Helper()
	var fields struct {
		Input         int64 `json:"input_tokens"`
		Output        int64 `json:"output_tokens"`
		CacheRead     int64 `json:"cache_read_tokens"`
		CacheCreation int64 `json:"cache_creation_tokens"`
	}
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	return [4]int64{fields.Input, fields.Output, fields.CacheRead, fields.CacheCreation}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// laneEntry is what lanes.json keeps of one session.
type laneEntry struct {
	PID       int    `json:"pid"`
	StartedAt int64  `json:"process_started_at"`
	LaneID    string `json:"lane_id"`
}

// lanesFile reads lanes.json of the machine's state directory.
func (m *machine) lanesFile() map[int]string {
	m.t.Helper()
	path := filepath.Join(m.paths.Dir, "lanes.json")
	info, err := os.Stat(path)
	if err != nil {
		m.t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		m.t.Errorf("lanes.json is mode %04o, want 0600", info.Mode().Perm())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		m.t.Fatal(err)
	}
	var file struct {
		Lanes []laneEntry `json:"lanes"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		m.t.Fatal(err)
	}
	out := map[int]string{}
	for _, entry := range file.Lanes {
		out[entry.PID] = entry.LaneID
	}
	return out
}

func TestLanesSurviveARestartOfLabdAndAnIncompleteLookIsNotASnapshot(t *testing.T) {
	s := newScene(t)
	first := s.startLabd()
	lanes := s.lanes()
	s.bound(lanes)
	if err := first.Stop(); err != nil {
		t.Fatalf("atcd stopped with %v", err)
	}
	saved := s.lanesFile()
	for pid, lane := range lanes {
		if saved[pid] != lane {
			t.Errorf("lanes.json holds %q for process %d, and the console assigned %s", saved[pid], pid, lane)
		}
	}

	// While atcd is down a session ends, and atcd starts again over a machine whose first look takes a long time.
	s.tmux.kill(s.waiting.agent)
	s.scope.shut()
	second := s.startLabd()
	eventually(t, "atcd to heartbeat while discovery has not looked at the machine yet", func() bool {
		beats, _ := second.link.heartbeats()
		return beats >= 12
	})
	if _, snapshots := second.link.heartbeats(); len(snapshots) != 0 {
		t.Fatalf("atcd sent %d snapshots before discovery had looked at the machine: the console would end every lane they lack", len(snapshots))
	}
	for _, view := range s.owner.sessions() {
		if view.State == protocol.StateEnded {
			t.Fatalf("the console ended lane %s before any snapshot existed", view.LaneID)
		}
	}
	if status, err := s.status(); err != nil || status.DiscoveryComplete || status.Sessions != 0 {
		t.Errorf("status = %+v, %v: discovery has not completed a look", status, err)
	}

	// Discovery looks: the session that ended is absent, and the console ends it; the others stay with their lanes.
	s.scope.open()
	gone := s.waiting.agent.proc.PID
	eventually(t, "the console to end the lane that is absent from the snapshot", func() bool {
		return byPID(s.owner.sessions())[gone].State == protocol.StateEnded
	})
	if reason := deref(byPID(s.owner.sessions())[gone].EndReason); reason != protocol.EndExited {
		t.Errorf("a lane absent from the snapshot ends as %q, want %q", reason, protocol.EndExited)
	}
	views := byPID(s.owner.sessions())
	if len(views) != 3 {
		t.Fatalf("the console knows %d sessions after the restart, want the same 3: %v", len(views), views)
	}
	for pid, lane := range lanes {
		if views[pid].LaneID != lane {
			t.Errorf("process %d has lane %s after a restart of atcd, and had %s", pid, views[pid].LaneID, lane)
		}
		if pid != gone && views[pid].State == protocol.StateEnded {
			t.Errorf("lane %s of a session that still runs was ended", lane)
		}
	}
	_, snapshots := second.link.heartbeats()
	if len(snapshots) == 0 || len(snapshots[0].Sessions) != 2 {
		t.Fatalf("the first snapshot of the restarted atcd = %+v, want the two sessions that run", snapshots)
	}
	for _, row := range snapshots[0].Sessions {
		if string(row.LaneID) != lanes[row.PID] {
			t.Errorf("the snapshot names lane %q for process %d, which has lane %s", row.LaneID, row.PID, lanes[row.PID])
		}
	}
	// The lanes came from lanes.json: the console had nothing to assign, and nobody had to be told twice.
	if assigned := second.link.assignments(); len(assigned) != 0 {
		t.Errorf("the console assigned %d lanes to an atcd that kept its own", len(assigned))
	}
	if status, err := s.status(); err != nil || !status.DiscoveryComplete || status.Sessions != 2 {
		t.Errorf("status = %+v, %v", status, err)
	}
}

// eventCount counts the events of a type of a subject.
func (s *scene) eventCount(eventType, lane string) int {
	return len(s.owner.events(eventType, lane))
}

func TestARestartOfTheConsoleLosesNothingAndRepeatsNothing(t *testing.T) {
	s := newScene(t)
	run := s.startLabd()
	lanes := s.lanes()
	workLane, waitLane := lanes[s.working.agent.proc.PID], lanes[s.waiting.agent.proc.PID]
	s.bound(lanes)
	eventually(t, "the usage of the sessions and the journal to be confirmed", func() bool {
		status, err := s.status()
		return err == nil && status.Events.LastSeq > 0 && status.Events.Pending == 0 &&
			len(s.owner.events(protocol.EventUsageSession, "")) >= 3
	})
	before := s.owner.machine(s.id)

	// The console goes away. The machine goes on: a session changes state, another one ends, and atcd journals both.
	s.console.Stop()
	s.home.setStatus(s.working, "idle")
	s.tmux.kill(s.waiting.agent)
	eventually(t, "atcd to journal what happened while the console was away", func() bool {
		status, err := s.status()
		return err == nil && status.Events.Pending >= 2 && status.Sessions == 2 && status.DiscoveryComplete
	})

	// The console comes back, with none of its memory. The owner is still signed in: the session is in the database.
	s.owner.client.CloseIdleConnections()
	s.console.Start()
	s.owner.do(http.MethodGet, "/v1/session", nil, nil)
	eventually(t, "atcd to reconnect and send what it kept", func() bool {
		status, err := s.status()
		return err == nil && status.Events.Pending == 0 && status.Events.Confirmed == status.Events.LastSeq
	})
	eventually(t, "the console to show what happened while it was away", func() bool {
		views := byPID(s.owner.sessions())
		return views[s.working.agent.proc.PID].State == protocol.StateIdle && views[s.waiting.agent.proc.PID].State == protocol.StateEnded
	})

	// The console holds every event atcd journaled, no more and no fewer: its mark is atcd's last number.
	var after console.MachineView
	until(t, "the console to hold exactly the events atcd journaled", func() string {
		status, err := s.status()
		after = s.owner.machine(s.id)
		if err != nil || after.EventsHighWater != status.Events.LastSeq {
			return fmt.Sprintf("the console holds events through %d, and atcd journaled %d (%v)", after.EventsHighWater, status.Events.LastSeq, err)
		}
		return ""
	})
	if after.EventsHighWater <= before.EventsHighWater || !after.Reachable {
		t.Errorf("the console holds events through %d (it held %d), reachable %v", after.EventsHighWater, before.EventsHighWater, after.Reachable)
	}
	// Each thing that happened is in the log once: the lanes were found once, the state changed once, the session
	// ended once, however often atcd offered them.
	for pid, lane := range lanes {
		if got := s.eventCount(protocol.EventSessionDiscovered, lane); got != 1 {
			t.Errorf("lane %s (process %d) was discovered %d times", lane, pid, got)
		}
	}
	if got := s.eventCount(protocol.EventSessionStateChanged, workLane); got != 1 {
		t.Errorf("the working session changed state %d times in the log, want once", got)
	}
	if got := s.eventCount(protocol.EventSessionEnded, waitLane); got != 1 {
		t.Errorf("the ended session ended %d times in the log, want once", got)
	}
	if got := len(byPID(s.owner.sessions())); got != 3 {
		t.Errorf("the console knows %d sessions, want 3: a console that forgot its lane assignments must find the same lanes", got)
	}
	for pid, lane := range lanes {
		if view := byPID(s.owner.sessions())[pid]; view.LaneID != lane {
			t.Errorf("process %d has lane %s after the restart of the console, and had %s", pid, view.LaneID, lane)
		}
	}
	if err := run.Stop(); err != nil {
		t.Fatalf("atcd stopped with %v", err)
	}
}
