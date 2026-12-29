package discovery_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	dtmux "github.com/bkuberek/codeatc/internal/discovery/tmux"
	"github.com/bkuberek/codeatc/internal/protocol"
	labtmux "github.com/bkuberek/codeatc/internal/tmux"
)

// flakyProcs is the scoped process table of a test, with a probe, and with faults the test switches on: a table read
// that leaves out one process (a /proc row that failed to read on a loaded machine) and a probe that fails.
type flakyProcs struct {
	scopedProcs
	mu       sync.Mutex
	dropPID  int
	probeErr error
	// alone keeps the processes of the test and their descendants only, without their ancestors: an agent the test
	// starts as its own child has the agents that run the test among its ancestors.
	alone bool
}

func (f *flakyProcs) set(drop int, probeErr error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dropPID, f.probeErr = drop, probeErr
}

func (f *flakyProcs) Table(ctx context.Context) (*proc.Table, error) {
	table, err := f.scopedProcs.Table(ctx)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	drop := f.dropPID
	f.mu.Unlock()
	own := map[int]bool{}
	for _, pid := range f.pids {
		own[pid] = true
		for _, d := range table.Descendants(pid) {
			own[d] = true
		}
	}
	var kept []proc.Proc
	for _, p := range table.All() {
		if p.PID != drop && (!f.alone || own[p.PID]) {
			kept = append(kept, p)
		}
	}
	return proc.NewTable(kept), nil
}

func (f *flakyProcs) Probe(ctx context.Context, pid int) (proc.Proc, error) {
	f.mu.Lock()
	probeErr := f.probeErr
	f.mu.Unlock()
	if probeErr != nil {
		return proc.Proc{}, probeErr
	}
	return proc.System().(proc.Prober).Probe(ctx, pid)
}

// failingPanes is the real tmux source of a test whose pane listing the test can make fail, as a call past its limit
// or a connect that failed does.
type failingPanes struct {
	dtmux.Source
	mu   sync.Mutex
	fail error
}

func (f *failingPanes) setFail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail = err
}

func (f *failingPanes) ListPanes(ctx context.Context, socket string) ([]dtmux.Pane, error) {
	f.mu.Lock()
	fail := f.fail
	f.mu.Unlock()
	if fail != nil {
		return nil, fail
	}
	return f.Source.ListPanes(ctx, socket)
}

// Two workers the console launched run in one tmux server. One worker's process exits; the other, which has a
// background child process of its own (a test run its agent started), must stay live through that cycle, through a
// pane listing that fails, a process table that leaves its row out and a probe that fails. It ends only when its own
// process is gone, and each end is logged with its evidence (session-discovery.md, "Merge algorithm", step 9).
func TestRealTmuxOneWorkerExitEndsOnlyItsLane(t *testing.T) {
	env := newTmuxEnv(t)
	home := t.TempDir()
	agent := filepath.Join(env.base, "bin", "claude")
	copyExecutable(t, agent)
	command := "env " + fakeAgentEnv + "=1 " + agent
	// The first worker's agent has a background child that outlives nothing in this test but runs beside it.
	withChild := "/bin/sh -c 'sleep 600 & exec " + command + "'"

	laneA, laneB := protocol.NewULID(), protocol.NewULID()
	a := env.startManaged(t, home, withChild, laneA)
	b := env.startManaged(t, home, command, laneB)
	if children := childrenOf(t, a.PID); len(children) == 0 {
		t.Fatalf("worker A's agent has no background child")
	}

	procs := &flakyProcs{scopedProcs: scopedProcs{Source: proc.System(), pids: []int{a.PID, b.PID}}}
	panes := &failingPanes{Source: dtmux.NewSource(filepath.Join(env.base, "tmux-"+strconv.Itoa(env.uid)), labtmux.Options{})}
	logs := &logBuffer{}
	now := time.Now()
	engine, err := discovery.New(discovery.Config{
		Home: home, StateDir: filepath.Join(home, ".local", "state", "atcd"), TmuxTmpDir: env.base, UID: env.uid,
		Procs: procs, Tmux: panes, Clock: func() time.Time { return now },
		Logger: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatal(err)
	}
	step := func() []protocol.Event {
		now = now.Add(6 * time.Second) // the process table and the pane list are due every cycle
		events := engine.Step(context.Background())
		everyEventIsUploadable(t, events)
		return events
	}
	endedLanes := func(events []protocol.Event) []string {
		var lanes []string
		for _, ev := range ofType(events, protocol.EventSessionEnded) {
			lanes = append(lanes, string(ev.LaneID))
		}
		return lanes
	}
	live := func(lane string) bool {
		for _, row := range engine.Snapshot().Rows {
			if string(row.LaneID) == lane && row.State != protocol.StateEnded {
				return true
			}
		}
		return false
	}

	rows := map[string]protocol.SessionRow{}
	for _, ev := range ofType(step(), protocol.EventSessionUpdated) {
		row := rowOf(t, ev)
		rows[string(row.LaneID)] = row
	}
	if rows[laneA].Kind != protocol.KindManaged || rows[laneB].Kind != protocol.KindManaged {
		t.Fatalf("rows = %+v, want both workers managed", rows)
	}

	// Worker B's process exits, and in the same cycle the pane listing fails and the table loses worker A's row.
	if err := syscall.Kill(b.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitGone(t, b.PID)
	panes.setFail(errors.New("tmux list-panes did not answer"))
	procs.set(a.PID, nil)
	if got := endedLanes(step()); len(got) != 1 || got[0] != laneB {
		t.Fatalf("ended lanes = %v, want only worker B's %s", got, laneB)
	}
	if !live(laneA) {
		t.Fatalf("worker A's lane left the snapshot when worker B's process exited")
	}

	// A probe that fails is no evidence either, nor is a pane listing that keeps failing for several cycles. Which
	// tmux answers count as no server (a missing socket) and which as a read that failed is internal/tmux's
	// TestOnlyAMissingSocketReadsAsAbsent; here the source only fails.
	panes.setFail(errors.New("tmux list-panes failed"))
	procs.set(a.PID, errors.New("ps did not answer"))
	for range 3 {
		if got := endedLanes(step()); len(got) != 0 {
			t.Fatalf("ended lanes = %v while worker A's process runs", got)
		}
	}
	if !live(laneA) {
		t.Fatal("worker A's lane left the snapshot while its process runs")
	}

	// The faults clear: worker A is joined again.
	panes.setFail(nil)
	procs.set(0, nil)
	if got := endedLanes(step()); len(got) != 0 {
		t.Fatalf("ended lanes = %v after the faults cleared", got)
	}

	// Worker A's own process exits; its background child runs on, and the lane ends all the same.
	if err := syscall.Kill(a.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitGone(t, a.PID)
	var ended []string
	for i := 0; i < 5 && len(ended) == 0; i++ {
		ended = endedLanes(step())
	}
	if len(ended) != 1 || ended[0] != laneA {
		t.Fatalf("ended lanes = %v, want worker A's %s", ended, laneA)
	}

	text := logs.text()
	for _, want := range []string{
		"msg=\"session ended\" lane=" + laneB,
		"msg=\"session ended\" lane=" + laneA,
		"evidence=process_absent",
		"msg=\"a session's process runs but discovery did not find the session this cycle; it is kept\" lane=" + laneA,
		"msg=\"discovery found a session it had left out again\" lane=" + laneA,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the log lacks %q:\n%s", want, text)
		}
	}
	if strings.Count(text, "it is kept\" lane="+laneA) != 1 {
		t.Errorf("a session left out for several cycles is warned about once:\n%s", text)
	}
}

// childrenOf lists the processes whose parent is pid, waiting a little for one to start.
func childrenOf(t *testing.T, pid int) []int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		table, err := proc.System().Table(context.Background())
		if err == nil {
			if children := table.Descendants(pid); len(children) > 0 {
				return children
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil
}

// waitGone waits for discovery's evidence of exit. A zombie still has a PID until its parent reaps it,
// so kill(pid, 0) can succeed even though the session must end.
func waitGone(t *testing.T, pid int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	probe := proc.System().(proc.Prober)
	var err error
	for ctx.Err() == nil {
		if _, err = probe.Probe(ctx, pid); errors.Is(err, proc.ErrGone) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("process %d did not exit: last probe error: %v", pid, err)
}

// The exit wait must complete even when the parent has not reaped the process: discovery already considers it gone.
func TestWaitGoneAcceptsAnUnreapedChild(t *testing.T) {
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("zombies are read from Linux's /proc")
	}
	child := exec.Command("sh", "-c", "exit 0")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Wait() })
	pid := child.Process.Pid
	waitZombie(t, pid)
	waitGone(t, pid)
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("unreaped child no longer has its PID: %v", err)
	}
}

// A session's process that exited but that its parent has not reaped yet is a zombie: it runs no more, so its session
// ends, on the evidence that the process is gone.
func TestAZombieSessionEnds(t *testing.T) {
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("zombies are read from Linux's /proc")
	}
	home := t.TempDir()
	base, err := os.MkdirTemp("/tmp", "lz-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	agent := filepath.Join(base, "bin", "claude")
	copyExecutable(t, agent)
	cmd := exec.Command(agent)
	cmd.Env = append(os.Environ(), fakeAgentEnv+"=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reaped := false
	t.Cleanup(func() {
		if !reaped {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	p := waitForClaude(t, cmd.Process.Pid)
	registryFor(t, home, p, "11111111-2222-4333-8444-555555555559", "/tmp/zombie", "idle", "")

	procs := &flakyProcs{scopedProcs: scopedProcs{Source: proc.System(), pids: []int{p.PID}}, alone: true}
	logs := &logBuffer{}
	now := time.Now()
	engine, err := discovery.New(discovery.Config{
		Home: home, StateDir: filepath.Join(home, ".local", "state", "atcd"), TmuxTmpDir: base, UID: os.Getuid(),
		// The agent is a child of the test, which plays no atcd here: its children are not left out as atcd's.
		SelfPID: -1, Procs: procs, Clock: func() time.Time { return now },
		Logger: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatal(err)
	}
	if rows := ofType(engine.Step(context.Background()), protocol.EventSessionUpdated); len(rows) != 1 {
		t.Fatalf("rows = %d, want the one session", len(rows))
	}
	if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitZombie(t, p.PID)
	now = now.Add(6 * time.Second)
	if ended := ofType(engine.Step(context.Background()), protocol.EventSessionEnded); len(ended) != 1 {
		t.Fatalf("ended = %d while the process is a zombie, want 1\n%s", len(ended), logs.text())
	}
	if !strings.Contains(logs.text(), "evidence=process_absent") {
		t.Errorf("the end is not logged with its evidence:\n%s", logs.text())
	}
	_ = cmd.Wait()
	reaped = true
}

// waitZombie waits until a child of the test has exited and is not reaped yet: its leader shows Z and every thread of
// it has exited too, which is when discovery takes it for gone. The agent is the multi-threaded Go test binary, and
// right after SIGKILL its leader can show Z while another thread is still exiting; discovery keeps such a process,
// as it keeps a leader that called pthread_exit, and ends the session on the next read.
func waitZombie(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		zombie := err == nil && strings.Contains(string(stat), ") Z ")
		if _, err := proc.System().(proc.Prober).Probe(context.Background(), pid); zombie && errors.Is(err, proc.ErrGone) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("process %d did not become a zombie with no thread left", pid)
}
