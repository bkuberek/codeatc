//go:build linux

package proc_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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
