//go:build linux

package proc_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
)

// A process that exited and that its parent has not reaped is a zombie: /proc still lists it, with its comm and
// start time, so a killed agent under a parent that never waits would stay a session for as long as the parent
// lived. The table leaves it out (session-discovery.md, "Process identification").
func TestTheTableLeavesOutAZombie(t *testing.T) {
	child := exec.Command("sh", "-c", "exit 0")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	pid := child.Process.Pid
	// The child stays a zombie until Wait reaps it.
	t.Cleanup(func() { _ = child.Wait() })
	stat := filepath.Join("/proc", strconv.Itoa(pid), "stat")
	deadline := time.Now().Add(10 * time.Second)
	for {
		raw, err := os.ReadFile(stat)
		if err != nil {
			t.Fatal(err)
		}
		st, err := proc.ParseStat(string(raw))
		if err != nil {
			t.Fatal(err)
		}
		if st.Exited() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("process %d is still in state %s", pid, st.State)
		}
		time.Sleep(5 * time.Millisecond)
	}

	table, err := proc.Procfs{Root: "/proc"}.Table(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := table.Get(pid); ok {
		t.Fatalf("the table lists zombie %d", pid)
	}
	if _, ok := table.Get(os.Getpid()); !ok {
		t.Fatal("the table lacks the test process itself")
	}
}

func TestParseStatReadsTheState(t *testing.T) {
	for state, exited := range map[string]bool{"S": false, "R": false, "D": false, "Z": true, "X": true} {
		st, err := proc.ParseStat("42 (codex) " + state + " 1 42 42 0 -1 4194560 100 0 0 0 7 8 0 0 20 0 1 0 138014508 1000 100")
		if err != nil {
			t.Fatal(err)
		}
		if st.State != state || st.Exited() != exited {
			t.Errorf("state %s: read %q, exited %v", state, st.State, st.Exited())
		}
	}
}

// Observed on Linux on December 26, 2026: a test pane's process, read the moment it started, had its new program's
// comm and an empty /proc/<pid>/environ, because execve names the program before the new environment is in place.
// Every read of a marked process that execs at once is either pending or a test process: never a decision that it is
// not one.
func TestAMarkedProcessIsNeverReadAsUnmarkedMidExec(t *testing.T) {
	source := proc.Procfs{Root: "/proc"}
	pending := 0
	for range 200 {
		child := exec.Command("sh", "-c", "exec sleep 5")
		child.Env = []string{proc.TestProcessEnv + "=1", "PATH=/usr/bin:/bin"}
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		pid := child.Process.Pid
		commFile := filepath.Join("/proc", strconv.Itoa(pid), "comm")
		for {
			// Discovery reads a process by its comm, so only a read made once comm names the new program counts:
			// before the first exec the child is still a copy of the test binary, with the test binary's environment.
			raw, err := os.ReadFile(commFile)
			if err != nil {
				t.Fatal(err)
			}
			comm := strings.TrimSpace(string(raw))
			if comm != "sh" && comm != "sleep" {
				continue
			}
			test, err := source.TestProcess(t.Context(), pid)
			if errors.Is(err, proc.ErrEnvironmentPending) {
				pending++
				continue
			}
			if err != nil {
				t.Fatalf("process %d: %v", pid, err)
			}
			if !test {
				_ = child.Process.Kill()
				_ = child.Wait()
				t.Fatalf("process %d (%s) was read as no test process", pid, comm)
			}
			if comm == "sleep" {
				break
			}
		}
		_ = child.Process.Kill()
		_ = child.Wait()
	}
	t.Logf("%d reads were pending", pending)
}
