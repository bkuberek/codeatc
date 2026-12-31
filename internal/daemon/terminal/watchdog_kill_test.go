package terminal_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmuxtest"
)

// killedRig is what the helper of TestAKilledTestProcessLeavesNoServerOrHeldWorktree tells its parent of its rig.
type killedRig struct {
	Socket   string `json:"socket"`
	Worktree string `json:"worktree"`
	Base     string `json:"base"`
	PID      int    `json:"pid"`
	// ChildPID is the provider's detached child, a descendant of the pane whose working directory is the worktree.
	ChildPID int `json:"child_pid"`
}

const killedRigFileEnv = "ATC_TEST_KILLED_RIG_FILE"

// A test process killed in the middle of a rig, with a session launched in a worktree, runs no cleanup. The tmuxtest
// watchdog that the rig's socket is registered with still stops the server, the provider in its pane and the
// provider's detached child when the process dies, so nothing keeps the worktree in use (session-discovery.md, "Test
// process isolation"). The worktree check reads working directories through proc.System(), on Linux and on macOS.
func TestAKilledTestProcessLeavesNoServerOrHeldWorktree(t *testing.T) {
	requireTools(t)
	file := filepath.Join(t.TempDir(), "rig.json")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binary, "-test.run=^TestKilledRigHelper$")
	cmd.Env = append(os.Environ(), killedRigFileEnv+"="+file)
	hold, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hold.Close() }()
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	defer func() {
		_ = cmd.Process.Kill()
		<-exited
	}()

	var rig killedRig
	waitFor(t, "the helper's rig", func() bool {
		select {
		case <-exited:
			t.Fatalf("the helper exited before its rig was up:\n%s", out.String())
		default:
		}
		raw, err := os.ReadFile(file)
		return err == nil && json.Unmarshal(raw, &rig) == nil
	})
	// The parent owns the socket too, so that a failing watchdog leaves nothing behind, and removes the rig's
	// directory, which the killed helper cannot.
	tmuxtest.Own(t, rig.Socket)
	t.Cleanup(func() { _ = os.RemoveAll(rig.Base) })

	worktree, err := filepath.EvalSymlinks(rig.Worktree)
	if err != nil {
		t.Fatal(err)
	}
	// The processes of the rig, with their start times, while they run: the pane processes of its server and
	// everything below them, and the provider and its child.
	candidates := rigProcesses(t, rig.Socket, rig.PID, rig.ChildPID)
	if before := cwdHolders(t, worktree, candidates); !slices.Contains(before, rig.ChildPID) {
		t.Fatalf("before the kill, the provider's child %d is not among the holders of the worktree: %v", rig.ChildPID, before)
	}

	// As a test binary killed on its -timeout or by a lane's stop: no cleanup runs.
	if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	<-exited

	var holders []int
	waitFor(t, "the rig's server, provider and worktree holders to be gone", func() bool {
		_, statErr := os.Lstat(rig.Socket)
		server := exec.Command("tmux", "-S", rig.Socket, "list-sessions").Run() == nil
		alive := syscall.Kill(rig.PID, 0) == nil && !exitedProcess(rig.PID)
		holders = cwdHolders(t, worktree, candidates)
		return os.IsNotExist(statErr) && !server && !alive && len(holders) == 0
	})
}

// TestKilledRigHelper launches a session in a worktree on a rig, names its socket, worktree, provider and the
// provider's detached child, and waits on its standard input for the parent to kill it.
func TestKilledRigHelper(t *testing.T) {
	file := os.Getenv(killedRigFileEnv)
	if file == "" {
		return
	}
	r := newRig(t)
	r.writeEnv(map[string]string{fakeModeEnv: "daemon-child"})
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/killed")
	r.applyLaunch(item)
	started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 1))
	var child fakeRecord
	waitFor(t, "the detached child's record", func() bool {
		raw, err := os.ReadFile(filepath.Join(r.state, "fake-record.json.child"))
		return err == nil && json.Unmarshal(raw, &child) == nil && child.PID > 0
	})
	raw, err := json.Marshal(killedRig{
		Socket: tmuxtest.Socket("/tmp", r.socket), Worktree: started.WorktreePath, Base: filepath.Dir(r.home), PID: started.PID,
		ChildPID: child.PID,
	})
	if err != nil {
		t.Fatal(err)
	}
	partial := file + ".part"
	if err := os.WriteFile(partial, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(partial, file); err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// exitedProcess says a process has exited and waits to be reaped (Linux); elsewhere it says false.
func exitedProcess(pid int) bool {
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	st, err := proc.ParseStat(string(raw))
	return err == nil && st.Exited()
}

// rigProcesses lists the processes of a rig as they run now: the given PIDs, the pane processes of the server on
// socket, and everything below them. Working directories are read one process at a time on macOS, a slow lsof each,
// so the candidates are the rig's own processes and not the whole table.
func rigProcesses(t *testing.T, socket string, pids ...int) []proc.Proc {
	t.Helper()
	ctx := t.Context()
	table, err := proc.System().Table(ctx)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := exec.CommandContext(ctx, "tmux", "-S", socket, "list-panes", "-a", "-F", "#{pane_pid}").Output()
	for _, word := range strings.Fields(string(out)) {
		if pid, err := strconv.Atoi(word); err == nil {
			pids = append(pids, pid)
		}
	}
	var procs []proc.Proc
	seen := map[int]bool{}
	for _, pid := range pids {
		for _, candidate := range append(table.Descendants(pid), pid) {
			if p, ok := table.Get(candidate); ok && !seen[candidate] {
				seen[candidate] = true
				procs = append(procs, p)
			}
		}
	}
	return procs
}

// cwdHolders lists the PIDs of the candidates that still run, with the start time they were listed with, and whose
// working directory lies in dir. proc.System() reads the directory from /proc on Linux and with lsof on macOS.
func cwdHolders(t *testing.T, dir string, candidates []proc.Proc) []int {
	t.Helper()
	ctx := context.Background()
	table, err := proc.System().Table(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var holders []int
	for _, candidate := range candidates {
		current, ok := table.Get(candidate.PID)
		if !ok || !current.Start.Equal(candidate.Start) {
			continue
		}
		cwd, err := proc.System().Cwd(ctx, candidate.PID)
		if errors.Is(err, proc.ErrGone) {
			continue
		}
		if err != nil {
			t.Fatalf("working directory of %d: %v", candidate.PID, err)
		}
		if cwd == dir || strings.HasPrefix(cwd, dir+string(filepath.Separator)) {
			holders = append(holders, candidate.PID)
		}
	}
	return holders
}

// cwdHolders sees a process whose working directory is in the directory, on every OS the tests run on, and none once
// it has ended or when its directory is another.
func TestCwdHoldersSeesAProcessInTheDirectory(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	holder := exec.Command("cat")
	holder.Dir = dir
	stdin, err := holder.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close(); _ = holder.Process.Kill(); _ = holder.Wait() }()
	table, err := proc.System().Table(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	self, ok := table.Get(holder.Process.Pid)
	if !ok {
		t.Fatal("the process table does not list the holder")
	}
	candidates := []proc.Proc{self}

	if got := cwdHolders(t, dir, candidates); !slices.Equal(got, []int{holder.Process.Pid}) {
		t.Fatalf("holders of its directory = %v, want [%d]", got, holder.Process.Pid)
	}
	if got := cwdHolders(t, filepath.Join(dir, "deeper"), candidates); len(got) != 0 {
		t.Fatalf("holders of a directory below its own = %v", got)
	}
	if got := cwdHolders(t, other, candidates); len(got) != 0 {
		t.Fatalf("holders of another directory = %v", got)
	}
	_ = stdin.Close()
	_ = holder.Process.Kill()
	_ = holder.Wait()
	if got := cwdHolders(t, dir, candidates); len(got) != 0 {
		t.Fatalf("holders after the process ended = %v", got)
	}
}
