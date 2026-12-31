package terminal_test

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
}

const killedRigFileEnv = "ATC_TEST_KILLED_RIG_FILE"

// A test process killed in the middle of a rig, with a session launched in a worktree, runs no cleanup. The tmuxtest
// watchdog that the rig's socket is registered with still stops the server and the provider in its pane when the
// process dies, so nothing keeps the worktree in use (session-discovery.md, "Test process isolation").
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

	// As a test binary killed on its -timeout or by a lane's stop: no cleanup runs.
	if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	<-exited

	worktree, err := filepath.EvalSymlinks(rig.Worktree)
	if err != nil {
		t.Fatal(err)
	}
	var holders []string
	waitFor(t, "the rig's server, provider and worktree holders to be gone", func() bool {
		_, statErr := os.Lstat(rig.Socket)
		server := exec.Command("tmux", "-S", rig.Socket, "list-sessions").Run() == nil
		alive := syscall.Kill(rig.PID, 0) == nil && !exitedProcess(rig.PID)
		holders = cwdHolders(worktree)
		return os.IsNotExist(statErr) && !server && !alive && len(holders) == 0
	})
}

// TestKilledRigHelper launches a session in a worktree on a rig, names its socket, worktree and provider, and waits
// on its standard input for the parent to kill it.
func TestKilledRigHelper(t *testing.T) {
	file := os.Getenv(killedRigFileEnv)
	if file == "" {
		return
	}
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/killed")
	r.applyLaunch(item)
	started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 1))
	raw, err := json.Marshal(killedRig{
		Socket: tmuxtest.Socket("/tmp", r.socket), Worktree: started.WorktreePath, Base: filepath.Dir(r.home), PID: started.PID,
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

// cwdHolders lists the processes whose working directory lies in dir, on Linux; elsewhere it lists none.
func cwdHolders(dir string) []string {
	if runtime.GOOS != "linux" {
		return nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var holders []string
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		cwd, err := os.Readlink(filepath.Join("/proc", entry.Name(), "cwd"))
		if err != nil {
			continue
		}
		if cwd == dir || strings.HasPrefix(cwd, dir+string(filepath.Separator)) {
			holders = append(holders, entry.Name())
		}
	}
	return holders
}
