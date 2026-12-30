package discovery_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/discovery/claude"
	"github.com/bkuberek/codeatc/internal/discovery/merge"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	dtmux "github.com/bkuberek/codeatc/internal/discovery/tmux"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// fleet is a machine with sessions of both providers, built from the captured fixtures: what the limits of
// session-discovery.md, "Resource limits", are measured on.
type fleet struct {
	home    string
	procs   *proc.Static
	tmux    dtmux.StaticSource
	screens *fleetScreens
	fs      *countingFS
	now     time.Time
	engine  *discovery.Engine
	claudes int
	codexes int
}

// newFleet builds n sessions, half of them Claude Code and half Codex (--no-daemon), each in its own tmux pane,
// among a few hundred other processes. Each Claude transcript is padded to the size of gamma's median, 1.7 MB.
func newFleet(t testing.TB, n int) *fleet {
	t.Helper()
	f := &fleet{home: t.TempDir(), tmux: dtmux.StaticSource{}, fs: &countingFS{FS: discovery.OS{}, paths: map[string]int{}}}
	claudeCase := caseNamed(t, claudeIdle)
	codexCase := caseNamed(t, codexIdle)
	regText := claudeCase.read(t, "registry.json")
	var baseReg map[string]any
	if err := json.Unmarshal([]byte(regText), &baseReg); err != nil {
		t.Fatal(err)
	}
	transcript := claudeCase.read(t, "transcript.jsonl")
	padding := strings.Repeat(`{"type":"attachment","timestamp":"2025-11-08T16:00:00Z","padding":"`+strings.Repeat("x", 900)+`"}`+"\n", 1700)
	rollout := codexCase.read(t, "rollout.jsonl")
	_, baseStart := rolloutMeta(t, rollout)
	baseID, _ := rolloutMeta(t, rollout)

	start := time.Date(2025, 11, 8, 16, 45, 33, 0, time.UTC)
	f.now = start.Add(10 * time.Minute)
	var procs []proc.Proc
	flags := map[int][]string{}
	held := map[int][]string{}
	cwds := map[int]string{}
	socket := filepath.Join(tmuxDir, "default")
	var panes []dtmux.Pane
	for i := range n {
		shell, tmuxPID := 20000+i*10, 19000
		session := shell + 1
		panes = append(panes, dtmux.Pane{SocketPath: socket, PID: shell, Session: "s" + strconv.Itoa(i), WindowID: "@1", PaneID: "%" + strconv.Itoa(i), TTY: "/dev/ttys" + strconv.Itoa(i)})
		procs = append(procs, proc.Proc{PID: shell, PPID: tmuxPID, Start: start, StartKey: proc.FormatLstart(start), TTY: "ttys" + strconv.Itoa(i), Comm: "-zsh"})
		if i%2 == 0 {
			f.claudes++
			reg := map[string]any{}
			for k, v := range baseReg {
				reg[k] = v
			}
			sid := fmt.Sprintf("%08x-0000-4000-8000-000000000000", i)
			cwd := fmt.Sprintf("/home/user/project%d", i)
			reg["pid"], reg["sessionId"], reg["cwd"] = session, sid, cwd
			reg["procStart"] = proc.FormatLstart(start)
			reg["tmux"] = "s" + strconv.Itoa(i) + ":@1.%" + strconv.Itoa(i)
			reg["name"] = "session " + strconv.Itoa(i)
			data, _ := json.Marshal(reg)
			mustWrite(t, filepath.Join(f.home, ".claude", "sessions", strconv.Itoa(session)+".json"), string(data))
			mustWrite(t, filepath.Join(f.home, ".claude", "projects", claude.EncodeProjectDir(cwd), sid+".jsonl"), padding+transcript)
			procs = append(procs, proc.Proc{PID: session, PPID: shell, Start: start, StartKey: proc.FormatLstart(start), TTY: "ttys" + strconv.Itoa(i), Comm: "claude"})
			continue
		}
		f.codexes++
		id := fmt.Sprintf("%08x", i) + baseID[8:]
		day := baseStart.Format("2006/01/02")
		mustWrite(t, filepath.Join(f.home, ".codex", "sessions", day, "rollout-2025-11-08T11-48-09-"+id+".jsonl"), strings.ReplaceAll(rollout, baseID, id))
		lock := filepath.Join(f.home, ".codex", "thread-writer-locks", id+".lock")
		mustWrite(t, lock, "")
		procs = append(procs, proc.Proc{PID: session, PPID: shell, Start: start, StartKey: proc.FormatLstart(start), TTY: "ttys" + strconv.Itoa(i), Comm: "codex"})
		flags[session], held[session] = []string{"--no-daemon"}, []string{lock}
		cwds[session] = fmt.Sprintf("/home/user/project%d", i)
	}
	procs = append(procs, proc.Proc{PID: 19000, PPID: 1, Start: start, StartKey: proc.FormatLstart(start), Comm: "tmux"})
	for i := range 400 {
		procs = append(procs, proc.Proc{PID: 30000 + i, PPID: 1, Start: start.Add(time.Duration(i) * time.Second), Comm: "noise" + strconv.Itoa(i%7)})
	}
	f.procs = &proc.Static{Procs: proc.NewTable(procs), FlagsOf: flags, CwdOf: cwds, Held: held}
	f.tmux[socket] = panes
	f.screens = &fleetScreens{StaticSource: f.tmux, view: promptCapture(t, "claude-2.1.353-default-idle-empty.ansi"), captures: map[string]int{}}
	engine, err := discovery.New(discovery.Config{
		Home: f.home, StateDir: filepath.Join(f.home, ".local", "state", "atcd"), UID: 1000, SelfPID: 999999,
		Procs: f.procs, Tmux: f.screens, FS: f.fs, Clock: func() time.Time { return f.now },
		CodexVersion: func(context.Context, proc.Proc) string { return "0.177.3" },
	})
	if err != nil {
		t.Fatal(err)
	}
	f.engine = engine
	return f
}

// fleetScreens counts the visible-screen captures of each pane. wedged makes each capture run past its
// deadline, as on a tmux server that stopped answering.
type fleetScreens struct {
	dtmux.StaticSource
	view     string
	wedged   bool
	captures map[string]int
	deadline time.Duration
}

func (s *fleetScreens) Screen(ctx context.Context, socket, pane string) (string, error) {
	s.captures[socket+":"+pane]++
	if d, ok := ctx.Deadline(); ok && time.Until(d) > s.deadline {
		s.deadline = time.Until(d)
	}
	if s.wedged {
		return "", context.DeadlineExceeded
	}
	return s.view, nil
}

func (s *fleetScreens) total() int {
	n := 0
	for _, c := range s.captures {
		n += c
	}
	return n
}

func (f *fleet) step(d time.Duration) []protocol.Event {
	f.now = f.now.Add(d)
	events := f.engine.Step(context.Background())
	assignLanes(f.engine, events)
	return events
}

func openFDs(t testing.TB) int {
	t.Helper()
	entries, err := os.ReadDir("/dev/fd")
	if err != nil {
		t.Skip("cannot count open file descriptors here")
	}
	return len(entries)
}

func cpuTime() time.Duration {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}

// TestResourceLimits measures the work of 20 sessions against the limits of session-discovery.md,
// "Resource limits": child processes, descriptors, memory, CPU, and what a tail read costs.
func TestResourceLimits(t *testing.T) {
	const sessions = 20
	f := newFleet(t, sessions)
	fdsBefore := openFDs(t)

	// The first cycles find every session and scan the transcripts.
	var first []protocol.Event
	for range 6 {
		first = append(first, f.step(500*time.Millisecond)...)
	}
	if rows := len(f.engine.Snapshot().Rows); rows != sessions {
		t.Fatalf("found %d of %d sessions", rows, sessions)
	}
	for _, row := range f.engine.Snapshot().Rows {
		if row.State != protocol.StateIdle {
			t.Errorf("row = %+v", row)
		}
	}
	everyEventIsUploadable(t, first)
	if usage := len(ofType(first, protocol.EventUsageSession)); usage != sessions {
		t.Errorf("usage.session events = %d, want one per session", usage)
	}

	// Every file is read in ranges that open, read and close it: none is held between cycles, and the
	// number of descriptors does not grow.
	if after := openFDs(t); after > fdsBefore {
		t.Errorf("open descriptors grew from %d to %d", fdsBefore, after)
	}
	if after := openFDs(t); after > 64 {
		t.Errorf("%d descriptors are open, the limit for discovery is 64", after)
	}

	// Steady state: 5 simulated minutes of half-second cycles, with nothing changing.
	statBefore, readsBefore, bytesBefore := f.fs.statCalls, f.fs.reads, f.fs.bytes
	f.screens.captures = map[string]int{}
	procBefore := f.procs.Calls.Table.Load()
	other := f.procs.Children() - procBefore
	var mem runtime.MemStats
	cpuBefore := cpuTime()
	const cycles = 600
	for range cycles {
		if events := f.step(500 * time.Millisecond); len(events) != 0 {
			t.Fatalf("a quiet machine emitted %v", types(events))
		}
	}
	cpu := cpuTime() - cpuBefore
	simulated := cycles * 500 * time.Millisecond

	tables := f.procs.Calls.Table.Load() - procBefore
	if tables != int64(simulated/discovery.ProcessScanInterval) {
		t.Errorf("the process table was read %d times in %s, want one per %s", tables, simulated, discovery.ProcessScanInterval)
	}
	if extra := f.procs.Children() - procBefore - tables - other; extra > int64(simulated/discovery.ReconcileInterval)+1 {
		t.Errorf("%d other child processes (lsof, cwd, flags) in %s: only the %s reconcile may run lsof", extra, simulated, discovery.ReconcileInterval)
	}
	if opens := f.procs.Calls.OpenFiles.Load(); opens > int64(simulated/discovery.ReconcileInterval)+2 {
		t.Errorf("lsof ran %d times, never in the 3-second scan", opens)
	}
	if f.procs.Calls.Flags.Load() > int64(f.codexes) || f.procs.Calls.Cwd.Load() > 0 {
		t.Errorf("flags and cwd are read once per new Codex process, not per cycle: %s", f.procs)
	}
	if reads := f.fs.reads - readsBefore; reads > 0 {
		t.Errorf("%d file reads in a quiet %s: a tail that did not grow is stat-ed, not read", reads, simulated)
	}
	if bytes := f.fs.bytes - bytesBefore; bytes > 0 {
		t.Errorf("%d bytes read in a quiet %s", bytes, simulated)
	}
	// Each verified pane's visible screen is captured at most once per PanesInterval: one capture-pane
	// child process each, 4 a second for 20 sessions, each under ScreenCaptureTimeout.
	if len(f.screens.captures) != sessions {
		t.Errorf("%d of %d panes were captured", len(f.screens.captures), sessions)
	}
	for pane, n := range f.screens.captures {
		if n > int(simulated/discovery.PanesInterval)+1 {
			t.Errorf("pane %s was captured %d times in %s, at most once per %s", pane, n, simulated, discovery.PanesInterval)
		}
	}
	if f.screens.deadline <= 0 || f.screens.deadline > discovery.ScreenCaptureTimeout {
		t.Errorf("a capture ran with %s left, want a deadline of at most %s", f.screens.deadline, discovery.ScreenCaptureTimeout)
	}
	capturesPerSecond := float64(f.screens.total()) / simulated.Seconds()
	perSecond := float64(f.fs.statCalls-statBefore) / simulated.Seconds()
	if perSecond > float64(sessions)*4 {
		t.Errorf("%.0f stats per second for %d idle sessions", perSecond, sessions)
	}

	// CPU: under 1% of one core on average. The race detector slows the code ten times over.
	limit := simulated / 100
	if raceEnabled {
		limit *= 20
	}
	if cpu > limit {
		t.Errorf("%s of CPU for %s of discovery, limit %s", cpu, simulated, limit)
	}
	t.Logf("20 sessions: %s of CPU for %s simulated (%.2f%% of a core), %.1f stats/s, %.1f screen captures/s", cpu, simulated, 100*cpu.Seconds()/simulated.Seconds(), perSecond, capturesPerSecond)

	// Memory: under 96 MB resident. The heap is the part discovery controls.
	runtime.GC()
	runtime.ReadMemStats(&mem)
	if mem.HeapAlloc > 96<<20 {
		t.Errorf("heap = %d MiB", mem.HeapAlloc>>20)
	}
	if after := openFDs(t); after > fdsBefore {
		t.Errorf("open descriptors grew from %d to %d", fdsBefore, after)
	}
}

// TestWorkingSessionsAreTailedEverySecond: the tail of a working session is stat-ed each second and read only
// when it grew.
func TestWorkingSessionsAreTailedEverySecond(t *testing.T) {
	r := workingRig(t)
	r.step(0)
	r.step(2 * time.Second)
	transcript := filepath.Join(r.home, ".claude", "projects", "-home-user-p4a1f2b-p33c9ef", "827c4ad6-ce54-4ea7-8d91-7715231a0439.jsonl")
	stats := map[string]int{}
	r.fs.onAccess = func(path string) { stats[path]++ }
	for range 20 {
		r.step(500 * time.Millisecond)
	}
	// 10 seconds, one stat per second for a working session.
	if n := stats[transcript]; n < 9 || n > 12 {
		t.Errorf("a working session's transcript was stat-ed %d times in 10 seconds, want about 10", n)
	}
	// The same session once idle is stat-ed every 5 seconds.
	idle := newRig(t, caseNamed(t, claudeIdle))
	idle.step(0)
	idle.step(2 * time.Second)
	idleStats := map[string]int{}
	idle.fs.onAccess = func(path string) { idleStats[path]++ }
	for range 20 {
		idle.step(500 * time.Millisecond)
	}
	idleTranscript := filepath.Join(idle.home, ".claude", "projects", "-home-user-p4a1f2b-p33c9ef", "827c4ad6-ce54-4ea7-8d91-7715231a0439.jsonl")
	if n := idleStats[idleTranscript]; n < 1 || n > 4 {
		t.Errorf("an idle session's transcript was stat-ed %d times in 10 seconds, want about 2", n)
	}
}

func BenchmarkStepQuietFleet(b *testing.B) {
	f := newFleet(b, 20)
	for range 6 {
		f.step(500 * time.Millisecond)
	}
	b.ResetTimer()
	for b.Loop() {
		f.step(500 * time.Millisecond)
	}
}

func BenchmarkJoin(b *testing.B) {
	table, claudes, panes := joinInput(b, 20)
	b.ResetTimer()
	for b.Loop() {
		if got := merge.Join(merge.Input{Now: time.Now(), Table: table, Panes: panes, Claude: claudes}); len(got) != 20 {
			b.Fatalf("sessions = %d", len(got))
		}
	}
}

// joinInput builds the input of a join over n Claude sessions.
func joinInput(t testing.TB, n int) (*proc.Table, []merge.ClaudeInput, map[int]dtmux.Pane) {
	t.Helper()
	at := time.Date(2025, 11, 8, 16, 0, 0, 0, time.UTC)
	var procs []proc.Proc
	var claudes []merge.ClaudeInput
	panes := map[int]dtmux.Pane{}
	for i := range n {
		shell, session := 100+i*10, 101+i*10
		sh := proc.Proc{PID: shell, PPID: 1, Start: at, Comm: "-zsh", TTY: "ttys1"}
		cl := proc.Proc{PID: session, PPID: shell, Start: at, Comm: "claude", TTY: "ttys1"}
		procs = append(procs, sh, cl)
		panes[shell] = dtmux.Pane{SocketPath: "/tmp/tmux-1000/default", PID: shell, Session: "s" + strconv.Itoa(i), WindowID: "@1", PaneID: "%1"}
		tail := &claude.TailState{}
		claudes = append(claudes, merge.ClaudeInput{Proc: cl, Registry: &claude.Registry{PID: session, SessionID: "s" + strconv.Itoa(i), CWD: "/w", Status: "idle"}, Tail: tail})
	}
	return proc.NewTable(procs), claudes, panes
}

// TestScreenCaptureTimeoutSkipsTheSocket: a capture that runs past ScreenCaptureTimeout skips the other
// panes of its socket for the rest of the cycle, so a wedged tmux server costs one timeout per cycle, and
// the next cycle tries again.
func TestScreenCaptureTimeoutSkipsTheSocket(t *testing.T) {
	f := newFleet(t, 4)
	for range 6 {
		f.step(500 * time.Millisecond)
	}
	if rows := len(f.engine.Snapshot().Rows); rows != 4 {
		t.Fatalf("found %d of 4 sessions", rows)
	}
	f.screens.wedged = true
	for range 3 {
		before := f.screens.total()
		f.step(discovery.PanesInterval)
		if n := f.screens.total() - before; n != 1 {
			t.Fatalf("a wedged socket was captured %d times in one cycle, want 1", n)
		}
	}
	for _, row := range f.engine.Snapshot().Rows {
		if row.State != protocol.StateIdle {
			t.Errorf("a failed capture changed the state: %+v", row)
		}
	}
	f.screens.wedged = false
	before := f.screens.total()
	f.step(discovery.PanesInterval)
	if n := f.screens.total() - before; n != 4 {
		t.Fatalf("after the socket answered again, %d of 4 panes were captured", n)
	}
}
