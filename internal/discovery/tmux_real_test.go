package discovery_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmuxtest"
)

// fakeAgentEnv makes the test binary act as a fake agent: when it is started with this variable set, it
// sleeps instead of running tests. A copy of the binary named `claude` is a process whose name is claude.
const fakeAgentEnv = "ATC_FAKE_AGENT"

func TestMain(m *testing.M) {
	if os.Getenv(fakeAgentEnv) == "screen-replay" {
		screenReplayAgent()
		return
	}
	if os.Getenv(fakeAgentEnv) == "codex-parent" {
		cmd := exec.Command("bash", "-lc", strconv.Quote(os.Args[0])+" --no-daemon")
		cmd.Env = append(os.Environ(), fakeAgentEnv+"=codex-child")
		if err := cmd.Run(); err != nil {
			os.Exit(1)
		}
		return
	}
	if os.Getenv(fakeAgentEnv) == "codex-child" || os.Getenv(fakeAgentEnv) == "codex-rollout" {
		lock, err := os.OpenFile(os.Getenv("ATC_FAKE_CODEX_LOCK"), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			os.Exit(1)
		}
		defer lock.Close()
		if err := os.WriteFile(os.Getenv("ATC_FAKE_CODEX_PID"), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
			os.Exit(1)
		}
		_, _ = os.Stdout.WriteString("• Working (esc to interrupt)\n")
		time.Sleep(10 * time.Minute)
		return
	}
	if os.Getenv(fakeAgentEnv) != "" {
		time.Sleep(10 * time.Minute)
		return
	}
	os.Exit(m.Run())
}

// tmuxEnv is where the real tmux of this test runs: its sockets live in a directory of the test's own, so
// the default socket, `codeatc` and `lab-console-pilot` of the person running the test are never touched.
type tmuxEnv struct {
	t    *testing.T
	base string
	uid  int
}

func newTmuxEnv(t *testing.T) *tmuxEnv {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed: these tests run against real tmux")
	}
	// A socket path is limited to about 100 bytes, which t.TempDir() can exceed on macOS.
	base, err := os.MkdirTemp("/tmp", "lt-")
	if err != nil {
		t.Fatal(err)
	}
	env := &tmuxEnv{t: t, base: base, uid: os.Getuid()}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	// Own stops each server before the directory goes, and its watchdog stops it when a killed test binary runs
	// no cleanup at all.
	for _, name := range []string{"labtest", "codeatc"} {
		tmuxtest.Own(t, tmuxtest.Socket(base, name))
	}
	return env
}

// tmux runs one tmux command on a socket of the test. A failure is logged, except that of a server that is
// already gone, which is how cleanup finds one that ended on its own.
func (e *tmuxEnv) tmux(socket string, args ...string) {
	cmd := exec.Command("tmux", append([]string{"-u", "-f", "/dev/null", "-L", socket}, args...)...)
	cmd.Env = append(os.Environ(), "TMUX_TMPDIR="+e.base, "TMUX=", "TMUX_PANE=")
	out, err := cmd.CombinedOutput()
	if err != nil && !strings.Contains(string(out), "no server running") && !strings.Contains(string(out), "error connecting") {
		e.t.Logf("tmux -L %s %s: %v\n%s", socket, strings.Join(args, " "), err, out)
	}
}

func (e *tmuxEnv) output(socket string, args ...string) string {
	cmd := exec.Command("tmux", append([]string{"-u", "-f", "/dev/null", "-L", socket}, args...)...)
	cmd.Env = append(os.Environ(), "TMUX_TMPDIR="+e.base, "TMUX=", "TMUX_PANE=")
	out, err := cmd.Output()
	if err != nil {
		e.t.Fatalf("tmux -L %s %s: %v", socket, strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out))
}

// copyExecutable copies the running test binary to path, which gives a process of that name.
func copyExecutable(t *testing.T, path string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	dst, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		t.Fatal(err)
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
}

// waitForClaude waits until the pane's process, or one below it when the shell did not exec the command, is a
// process named claude, and returns it.
func waitForClaude(t *testing.T, panePID int) proc.Proc {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		table, err := proc.System().Table(context.Background())
		if err == nil {
			below := append([]int{panePID}, table.Descendants(panePID)...)
			for _, pid := range below {
				if p, ok := table.Get(pid); ok && p.Comm == "claude" {
					return p
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("no process named claude runs in the pane of process %d", panePID)
	return proc.Proc{}
}

// registryFor writes the registry file a Claude Code process would write, in a home of the test's own.
func registryFor(t *testing.T, home string, p proc.Proc, sessionID, cwd, status, tmuxField string) {
	t.Helper()
	reg := map[string]any{
		"pid": p.PID, "sessionId": sessionID, "cwd": cwd, "startedAt": p.Start.UnixMilli(), "procStart": p.StartKey,
		"version": "2.1.332", "kind": "interactive", "entrypoint": "cli", "status": status, "tmux": tmuxField,
		"name": "real tmux test", "updatedAt": time.Now().UnixMilli(), "statusUpdatedAt": time.Now().UnixMilli(),
	}
	data, _ := json.Marshal(reg)
	path := filepath.Join(home, ".claude", "sessions", strconv.Itoa(p.PID)+".json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRealTmuxAndProcessTable(t *testing.T) {
	env := newTmuxEnv(t)
	home := t.TempDir()
	agent := filepath.Join(env.base, "bin", "claude")
	copyExecutable(t, agent)
	command := "env " + fakeAgentEnv + "=1 " + agent

	// An agent started by hand in tmux, on a socket of its own.
	env.tmux("labtest", "new-session", "-d", "-s", "hand", "-x", "80", "-y", "24", command)
	handPID, _ := strconv.Atoi(env.output("labtest", "list-panes", "-a", "-F", "#{pane_pid}"))
	handTarget := env.output("labtest", "list-panes", "-a", "-F", "#{session_name}:#{window_id}.#{pane_id}")
	handProc := waitForClaude(t, handPID)
	registryFor(t, home, handProc, "11111111-2222-4333-8444-555555555551", "/tmp/hand", "busy", handTarget)

	// An agent the console launched: its pane is on the codeatc socket and its session has @lab_lane. The session
	// is named for its handle, which discovery never reads: it knows a managed session by @lab_lane alone.
	lane := protocol.NewULID()
	session := "lab-codeatc-worker-1"
	env.tmux("codeatc", "new-session", "-d", "-s", session, "-x", "80", "-y", "24", command)
	env.tmux("codeatc", "set-option", "-t", "="+session+":", "@lab_lane", lane)
	managedPID, _ := strconv.Atoi(env.output("codeatc", "list-panes", "-a", "-F", "#{pane_pid}"))
	managedTarget := env.output("codeatc", "list-panes", "-a", "-F", "#{session_name}:#{window_id}.#{pane_id}")
	managedProc := waitForClaude(t, managedPID)
	registryFor(t, home, managedProc, "11111111-2222-4333-8444-555555555552", "/tmp/managed", "idle", managedTarget)

	now := time.Now()
	engine, err := discovery.New(discovery.Config{
		Home: home, StateDir: filepath.Join(home, ".local", "state", "atcd"), TmuxTmpDir: env.base, UID: env.uid,
		Procs: scoped(handPID, managedPID), Clock: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	events := engine.Step(context.Background())
	rows := map[int]protocol.SessionRow{}
	for _, ev := range ofType(events, protocol.EventSessionUpdated) {
		row := rowOf(t, ev)
		rows[row.PID] = row
	}
	if len(rows) != 2 {
		t.Fatalf("found %d sessions, want 2: %v", len(rows), types(events))
	}
	socketDir := filepath.Join(env.base, "tmux-"+strconv.Itoa(env.uid))

	hand := rows[handProc.PID]
	if hand.Provider != protocol.ProviderClaude || hand.Kind != protocol.KindObserved || hand.State != protocol.StateWorking ||
		hand.TerminalKind != protocol.TerminalTmux || hand.TmuxSocket != filepath.Join(socketDir, "labtest") || hand.TmuxConsole ||
		hand.TmuxTarget != handTarget || hand.ProcessStartedAt != handProc.StartedAt() || hand.LaneID != "" || len(hand.Warnings) != 0 {
		t.Errorf("session started by hand = %+v", hand)
	}
	managed := rows[managedProc.PID]
	if managed.Kind != protocol.KindManaged || string(managed.LaneID) != lane || managed.State != protocol.StateIdle ||
		managed.TmuxSocket != filepath.Join(socketDir, "codeatc") || !managed.TmuxConsole || managed.TmuxTarget != managedTarget {
		t.Errorf("session on the console's socket = %+v", managed)
	}
	everyEventIsUploadable(t, events)

	// The console does not know the managed lane (its database was restored) and adopts the session as observed:
	// its assignment replaces the managed lane, and the session takes the lane it is given and reports as
	// observed, also after a restart of atcd.
	adopted := protocol.NewULID()
	engine.AssignLanes([]protocol.LaneAssignment{{PID: managedProc.PID, ProcessStartedAt: managedProc.StartedAt(), LaneID: adopted, Generation: 1, Replaces: lane}})
	now = now.Add(2 * time.Second)
	var after []protocol.SessionRow
	for _, ev := range ofType(engine.Step(context.Background()), protocol.EventSessionUpdated) {
		if row := rowOf(t, ev); row.PID == managedProc.PID {
			after = append(after, row)
		}
	}
	if len(after) != 1 || string(after[0].LaneID) != adopted || after[0].Kind != protocol.KindObserved {
		t.Fatalf("the adopted session reports %+v, want lane %s observed", after, adopted)
	}
	engine.Flush()
	restarted, err := discovery.New(discovery.Config{
		Home: home, StateDir: filepath.Join(home, ".local", "state", "atcd"), TmuxTmpDir: env.base, UID: env.uid,
		Procs: scoped(handPID, managedPID), Clock: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	after = nil
	for _, ev := range ofType(restarted.Step(context.Background()), protocol.EventSessionUpdated) {
		if row := rowOf(t, ev); row.PID == managedProc.PID {
			after = append(after, row)
		}
	}
	if len(after) != 1 || string(after[0].LaneID) != adopted || after[0].Kind != protocol.KindObserved {
		t.Fatalf("after a restart of atcd the adopted session reports %+v, want lane %s observed", after, adopted)
	}

	// The agent process leaves, and so does its session, within a process scan.
	env.tmux("labtest", "kill-server")
	env.tmux("codeatc", "kill-server")
	deadline := time.Now().Add(15 * time.Second)
	var gone []protocol.Event
	for time.Now().Before(deadline) && len(gone) < 2 {
		now = now.Add(4 * time.Second)
		gone = append(gone, ofType(engine.Step(context.Background()), protocol.EventSessionEnded)...)
		time.Sleep(100 * time.Millisecond)
	}
	if len(gone) != 2 {
		t.Fatalf("ended sessions = %d, want 2", len(gone))
	}
	for _, ev := range gone {
		if got := decode[protocol.SessionEnded](t, ev); got.EndReason != protocol.EndProcessGone {
			t.Errorf("ended = %+v", got)
		}
	}
}

// startManaged starts a fake agent in a session of the console's socket, as a launch does: the session is named
// for the lane and carries @lab_lane, @lab_launch and @lab_generation. The agent's registry file is written too.
func (e *tmuxEnv) startManaged(t *testing.T, home, command, lane string) proc.Proc {
	t.Helper()
	session := "lab-" + strings.ToLower(lane)
	e.tmux("codeatc", "new-session", "-d", "-s", session, "-x", "80", "-y", "24", command)
	for option, value := range map[string]string{"@lab_lane": lane, "@lab_launch": protocol.NewULID(), "@lab_generation": "1"} {
		e.tmux("codeatc", "set-option", "-t", "="+session+":", option, value)
	}
	panePID, err := strconv.Atoi(e.output("codeatc", "list-panes", "-t", "="+session+":", "-F", "#{pane_pid}"))
	if err != nil {
		t.Fatal(err)
	}
	target := e.output("codeatc", "list-panes", "-t", "="+session+":", "-F", "#{session_name}:#{window_id}.#{pane_id}")
	p := waitForClaude(t, panePID)
	registryFor(t, home, p, protocol.NewULID()[:8]+"-2222-4333-8444-555555555555", "/tmp/"+session, "idle", target)
	return p
}

// A launched process that discovery sees before it has read the pane of its session: the pane list is read every
// 5 seconds, a process table every 3, and a launch is noted a moment after its tmux session exists. Whether the
// launch is noted before the first cycle that sees the process or after it, and whatever the console assigned in
// between, the session reports its managed lane.
func TestRealTmuxALaunchedProcessSeenBeforeItsPaneIsReadKeepsItsLane(t *testing.T) {
	env := newTmuxEnv(t)
	home := t.TempDir()
	agent := filepath.Join(env.base, "bin", "claude")
	copyExecutable(t, agent)
	command := "env " + fakeAgentEnv + "=1 " + agent

	// The console's tmux server runs already: another session holds it, and discovery lists its panes.
	env.tmux("codeatc", "new-session", "-d", "-s", "lab-keeper", "-x", "80", "-y", "24", "sleep 300")
	serverPID, err := strconv.Atoi(env.output("codeatc", "display-message", "-p", "#{pid}"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	logs := &logBuffer{}
	engine, err := discovery.New(discovery.Config{
		Home: home, StateDir: filepath.Join(home, ".local", "state", "atcd"), TmuxTmpDir: env.base, UID: env.uid,
		Procs: scoped(serverPID), Clock: func() time.Time { return now },
		Logger: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatal(err)
	}
	if events := engine.Step(context.Background()); len(events) != 0 {
		t.Fatalf("the keeper session is no agent: %v", types(events))
	}

	// Two launches start after that cycle, so the pane list of the next cycle is the one the cycle read before they
	// existed. The first is noted at once, and the second after discovery has seen its process.
	notedFirst, notedLater := protocol.NewULID(), protocol.NewULID()
	first := env.startManaged(t, home, command, notedFirst)
	second := env.startManaged(t, home, command, notedLater)
	launch := func(lane string, p proc.Proc) discovery.Launch {
		return discovery.Launch{LaneID: lane, Generation: 1, Provider: protocol.ProviderClaude, PID: p.PID, ProcessStartedAt: p.StartedAt()}
	}
	assign := func(lane string, p proc.Proc) []protocol.LaneAssignment {
		// The console's answer: the launch's lane and the lane of the duplicate it made from the row with no lane, in lane order.
		duplicate := protocol.NewULID()
		out := []protocol.LaneAssignment{
			{PID: p.PID, ProcessStartedAt: p.StartedAt(), LaneID: lane, Generation: 1},
			{PID: p.PID, ProcessStartedAt: p.StartedAt(), LaneID: duplicate, Generation: 1},
		}
		if duplicate < lane {
			out[0], out[1] = out[1], out[0]
		}
		return out
	}
	engine.NoteLaunch(launch(notedFirst, first))
	engine.AssignLanes(assign(notedFirst, first))

	rowsOfProcess := func(events []protocol.Event) map[int]protocol.SessionRow {
		rows := map[int]protocol.SessionRow{}
		for _, ev := range ofType(events, protocol.EventSessionUpdated) {
			row := rowOf(t, ev)
			rows[row.PID] = row
		}
		return rows
	}
	now = now.Add(3500 * time.Millisecond) // the process table is due, the pane list is not
	rows := rowsOfProcess(engine.Step(context.Background()))
	if len(rows) != 2 {
		t.Fatalf("found %d sessions, want 2", len(rows))
	}
	if row := rows[first.PID]; string(row.LaneID) != notedFirst || row.Kind != protocol.KindManaged {
		t.Errorf("a process whose launch was noted before discovery saw it reports %+v, want lane %s managed", row, notedFirst)
	}
	if row := rows[second.PID]; row.LaneID != "" || row.Kind != protocol.KindObserved || row.TmuxTarget != "" {
		t.Fatalf("a process seen before its pane was read is observed with no lane: %+v", row)
	}

	// The second launch is noted now, and the console's answer reaches discovery, the two lanes in lane order.
	engine.NoteLaunch(launch(notedLater, second))
	engine.AssignLanes(assign(notedLater, second))
	engine.AssignLanes(assign(notedFirst, first))
	now = now.Add(3500 * time.Millisecond)
	events := engine.Step(context.Background())
	rows = rowsOfProcess(events)
	for p, lane := range map[int]string{first.PID: notedFirst, second.PID: notedLater} {
		row, ok := rows[p]
		if !ok {
			t.Errorf("process %d reported no row after its pane was read", p)
			continue
		}
		if string(row.LaneID) != lane || row.Kind != protocol.KindManaged || !row.TmuxConsole || row.TmuxTarget == "" || row.LaunchID == "" {
			t.Errorf("process %d reports %+v, want lane %s managed on the console's socket", p, row, lane)
		}
	}
	for _, ev := range events {
		if ev.LaneID != "" && string(ev.LaneID) != notedFirst && string(ev.LaneID) != notedLater {
			t.Errorf("%s names lane %s, which is the lane of no launch", ev.Type, ev.LaneID)
		}
	}
	everyEventIsUploadable(t, events)

	// Later answers repeat both assignments: nothing about the sessions changes, and no lane is warned about.
	engine.AssignLanes(assign(notedFirst, first))
	engine.AssignLanes(assign(notedLater, second))
	now = now.Add(2 * time.Second)
	if again := rowsOfProcess(engine.Step(context.Background())); len(again) != 0 {
		t.Errorf("an assignment changed a managed session: %+v", again)
	}
	if text := logs.text(); strings.Contains(text, "level=WARN") || strings.Contains(text, "level=ERROR") {
		t.Errorf("discovery warned:\n%s", text)
	}
	for _, row := range engine.Snapshot().Rows {
		if row.Kind != protocol.KindManaged || (string(row.LaneID) != notedFirst && string(row.LaneID) != notedLater) {
			t.Errorf("snapshot row %+v", row)
		}
	}
}

func TestRealTmuxSocketsAreEnumeratedAndEmptyOnesSkipped(t *testing.T) {
	env := newTmuxEnv(t)
	home := t.TempDir()
	env.tmux("labtest", "new-session", "-d", "-s", "idle", "-x", "80", "-y", "24", "sleep 300")
	// A stale socket file: a socket nobody listens on.
	stale := filepath.Join(env.base, "tmux-"+strconv.Itoa(env.uid), "stale")
	listener, err := listenUnix(stale)
	if err != nil {
		t.Fatal(err)
	}
	_ = listener.Close() // the socket file stays, with no server behind it

	engine, err := discovery.New(discovery.Config{
		Home: home, StateDir: filepath.Join(home, "state"), TmuxTmpDir: env.base, UID: env.uid,
		Procs: scoped(), Clock: func() time.Time { return time.Now() },
	})
	if err != nil {
		t.Fatal(err)
	}
	if events := engine.Step(context.Background()); len(events) != 0 {
		t.Errorf("sessions with no agent: %v", types(events))
	}
	if _, err := os.Stat(stale); err != nil {
		t.Errorf("a socket that answers no server is skipped, never deleted: %v", err)
	}
}

// scopedProcs reads the real process table and keeps only the processes the test started: the given
// processes, their ancestors (the tmux server) and their descendants. The machine running the test may have
// agents of its own, which are not the test's business.
type scopedProcs struct {
	proc.Source
	pids []int
}

func scoped(pids ...int) proc.Source { return scopedProcs{Source: proc.System(), pids: pids} }

func (s scopedProcs) Table(ctx context.Context) (*proc.Table, error) {
	table, err := s.Source.Table(ctx)
	if err != nil {
		return nil, err
	}
	keep := map[int]bool{}
	for _, pid := range s.pids {
		keep[pid] = true
		for _, a := range table.Ancestors(pid, discovery.MaxAncestors) {
			keep[a.PID] = true
		}
		for _, d := range table.Descendants(pid) {
			keep[d] = true
		}
	}
	var procs []proc.Proc
	for _, p := range table.All() {
		if keep[p.PID] {
			procs = append(procs, p)
		}
	}
	return proc.NewTable(procs), nil
}

// A real shell keeps the pane PID while it waits for a forked provider. The launch records that
// shell, and discovery must attest the native owner's handoff rather than ending or duplicating the lane.
func TestRealTmuxForkingWrapperHandsOffManagedOwner(t *testing.T) {
	env := newTmuxEnv(t)
	home := t.TempDir()
	agent := filepath.Join(env.base, "bin", "claude")
	copyExecutable(t, agent)
	wrapper := filepath.Join(env.base, "launcher.sh")
	mustWrite(t, wrapper, "#!/bin/sh\nenv "+fakeAgentEnv+"=1 "+agent+" &\nwait\n")
	env.tmux("codeatc", "new-session", "-d", "-s", "example-worker", "/bin/sh", wrapper)
	lane, launch := protocol.NewULID(), protocol.NewULID()
	env.tmux("codeatc", "set-option", "-t", "example-worker", "@lab_lane", lane)
	env.tmux("codeatc", "set-option", "-t", "example-worker", "@lab_launch", launch)
	env.tmux("codeatc", "set-option", "-t", "example-worker", "@lab_generation", "1")
	panePID, err := strconv.Atoi(env.output("codeatc", "list-panes", "-F", "#{pane_pid}"))
	if err != nil {
		t.Fatal(err)
	}
	owner := waitForClaude(t, panePID)
	if owner.PID == panePID {
		t.Fatal("test did not fork a provider")
	}
	target := env.output("codeatc", "list-panes", "-F", "#{session_name}:#{window_id}.#{pane_id}")
	registryFor(t, home, owner, "11111111-2222-4333-8444-555555555553", "/home/user/repo", "busy", target)
	source := scoped(panePID)
	table, err := source.Table(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	launcher, ok := table.Get(panePID)
	if !ok {
		t.Fatal("launcher missing")
	}
	cfg := discovery.Config{Home: home, StateDir: filepath.Join(home, "state"), TmuxTmpDir: env.base, UID: env.uid, Procs: source}
	engine, err := discovery.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	engine.NoteLaunch(discovery.Launch{LaunchID: launch, LaneID: lane, Generation: 1, Provider: protocol.ProviderClaude, PID: launcher.PID, ProcessStartedAt: launcher.StartedAt(), ProviderSessionID: "11111111-2222-4333-8444-555555555553"})
	events := engine.Step(t.Context())
	rows := rowsOf(t, events)
	if len(rows) != 1 || rows[0].PID != owner.PID || string(rows[0].LaneID) != lane || rows[0].ReplacesProcess == nil || rows[0].ReplacesProcess.PID != launcher.PID {
		t.Fatalf("forking launch lost its lane: %+v", rows)
	}
	everyEventIsUploadable(t, events)
	engine.Flush()
	again, err := discovery.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	again.NoteLaunch(discovery.Launch{LaunchID: launch, LaneID: lane, Generation: 1, Provider: protocol.ProviderClaude, PID: launcher.PID, ProcessStartedAt: launcher.StartedAt()})
	after := rowsOf(t, again.Step(t.Context()))
	if len(after) != 1 || after[0].ProcessKey() != rows[0].ProcessKey() || after[0].ReplacesProcess == nil || *after[0].ReplacesProcess != *rows[0].ReplacesProcess {
		t.Fatalf("daemon restart lost wrapper handoff: %+v", after)
	}
}

// Real bash optimizes a single command into exec. Discovery must preserve the
// unbound pane owner when its same-executable native child takes a writer lock.
func TestRealTmuxCodexToolShellExecDoesNotStealManagedLane(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is required")
	}
	env := newTmuxEnv(t)
	home := t.TempDir()
	agent := filepath.Join(env.base, "bin", "codex")
	copyExecutable(t, agent)
	text := caseNamed(t, "codex/0.172.0/linux/managed-starting-race").read(t, "rollout.jsonl")
	id, started := rolloutMeta(t, text)
	lock := filepath.Join(home, ".codex", "thread-writer-locks", id+".lock")
	if err := os.MkdirAll(filepath.Dir(lock), 0o700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(home, ".codex", "sessions", started.Format("2006/01/02"), "rollout-"+started.Format("2006-01-02T15-04-05")+"-"+id+".jsonl"), text)
	childFile := filepath.Join(env.base, "child.pid")
	env.tmux("codeatc", "new-session", "-d", "-s", "example-worker", "env", fakeAgentEnv+"=codex-parent", "ATC_FAKE_CODEX_LOCK="+lock, "ATC_FAKE_CODEX_PID="+childFile, agent, "--no-daemon")
	lane, launch := protocol.NewULID(), protocol.NewULID()
	for option, value := range map[string]string{"@lab_lane": lane, "@lab_launch": launch, "@lab_generation": "1"} {
		env.tmux("codeatc", "set-option", "-t", "example-worker", option, value)
	}
	panePID, err := strconv.Atoi(env.output("codeatc", "list-panes", "-F", "#{pane_pid}"))
	if err != nil {
		t.Fatal(err)
	}
	var parent, child proc.Proc
	deadline := time.Now().Add(10 * time.Second)
	for {
		raw, readErr := os.ReadFile(childFile)
		table, tableErr := proc.System().Table(t.Context())
		if readErr == nil && tableErr == nil {
			pid, _ := strconv.Atoi(string(raw))
			parent, _ = table.Get(panePID)
			child, _ = table.Get(pid)
			if parent.Comm == "codex" && child.Comm == "codex" && child.PPID == parent.PID && child.Exe == parent.Exe && child.Exe != "" {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("shell did not exec to direct native child: parent=%+v child=%+v", parent, child)
		}
		time.Sleep(20 * time.Millisecond)
	}
	cfg := discovery.Config{Home: home, StateDir: filepath.Join(home, "state"), TmuxTmpDir: env.base, UID: env.uid, Procs: scoped(panePID)}
	engine, err := discovery.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	engine.NoteLaunch(discovery.Launch{LaunchID: launch, LaneID: lane, Generation: 1, Provider: protocol.ProviderCodex, PID: parent.PID, ProcessStartedAt: parent.StartedAt()})
	rows := rowsOf(t, engine.Step(t.Context()))
	var ownerSeen, childSeen bool
	for _, row := range rows {
		if row.PID == parent.PID {
			ownerSeen = true
			if string(row.LaneID) != lane || row.ReplacesProcess != nil {
				t.Fatalf("worker lost lane: %+v", row)
			}
		}
		if row.PID == child.PID {
			childSeen = true
			if row.ProviderSessionID != id || row.Kind != protocol.KindObserved || row.TmuxTarget != "" || row.ReplacesProcess != nil {
				t.Fatalf("nested child stole lane: %+v", row)
			}
		}
	}
	if !ownerSeen || !childSeen {
		t.Fatalf("missing worker or bound nested child: %+v", rows)
	}
}
