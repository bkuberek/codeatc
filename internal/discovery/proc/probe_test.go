package proc_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
)

// exitOf runs a shell that ends the given way and returns its error: an *exec.ExitError with a status or a signal.
func exitOf(t *testing.T, script string) error {
	t.Helper()
	err := exec.Command("/bin/sh", "-c", script).Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("%q ended with %v, want an exit error", script, err)
	}
	return err
}

// Only ps's own answer that no process matched says a process is gone. Any other failure of ps is no evidence, so a
// session never ends on it (session-discovery.md, "Merge algorithm", step 9).
func TestProbeOutcomeTakesOnlyPsNoMatchAsGone(t *testing.T) {
	line := []byte("  42     1 Sat Dec 26 07:00:00 2026 ttys001  claude\n")
	if p, err := proc.ProbeOutcome(42, line, nil); err != nil || p.PID != 42 || p.Comm != "claude" {
		t.Errorf("a matching line = %+v, %v", p, err)
	}
	if _, err := proc.ProbeOutcome(43, line, nil); err == nil || errors.Is(err, proc.ErrGone) {
		t.Errorf("a line of another process = %v, want an error that is not gone", err)
	}
	if _, err := proc.ProbeOutcome(42, nil, exitOf(t, "exit 1")); !errors.Is(err, proc.ErrGone) {
		t.Errorf("status 1 with no output = %v, want gone", err)
	}
	for name, err := range map[string]error{
		"status 2":           exitOf(t, "exit 2"),
		"killed by a signal": exitOf(t, "kill -9 $$"),
		"a timeout":          errors.New("ps did not answer within 10s"),
	} {
		if _, got := proc.ProbeOutcome(42, nil, err); got == nil || errors.Is(got, proc.ErrGone) {
			t.Errorf("%s = %v, want an error that is not gone", name, got)
		}
	}
	if _, err := proc.ProbeOutcome(42, []byte("ps: something odd\n"), exitOf(t, "exit 1")); err == nil || errors.Is(err, proc.ErrGone) {
		t.Errorf("status 1 with output = %v, want an error that is not gone", err)
	}
}

// A zombie has exited and waits for its parent to reap it: it is in no table, and a probe says it is gone. A thread
// group leader that shows Z while other threads of it run is a live process.
func TestProcfsTakesAZombieForGone(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "stat"), []byte("cpu  1 2 3\nbtime 1700000000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeProc(t, root, 100, "100 (claude) Z 1 100 100 34816 100 0 0 0 0 0 250 50 0 0 20 0 1 0 12345 0 0 0", "claude")
	writeProc(t, root, 200, "200 (claude) Z 1 200 200 34816 200 0 0 0 0 0 250 50 0 0 20 0 2 0 12346 0 0 0", "claude")
	for task, state := range map[string]string{"200": "Z", "201": "S"} {
		dir := filepath.Join(root, "200", "task", task)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		stat := task + " (claude) " + state + " 1 200 200 34816 200 0 0 0 0 0 250 50 0 0 20 0 2 0 12346 0 0 0"
		if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A leader whose threads are all gone too is a zombie, whatever the task directory still lists.
	writeProc(t, root, 300, "300 (claude) Z 1 300 300 34816 300 0 0 0 0 0 250 50 0 0 20 0 2 0 12347 0 0 0", "claude")
	for task := range map[string]bool{"300": true, "301": true} {
		dir := filepath.Join(root, "300", "task", task)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		stat := task + " (claude) Z 1 300 300 34816 300 0 0 0 0 0 250 50 0 0 20 0 2 0 12347 0 0 0"
		if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	src := proc.Procfs{Root: root}
	table, err := src.Table(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := table.Get(100); ok {
		t.Error("a zombie is in the table")
	}
	if _, ok := table.Get(200); !ok {
		t.Error("a leader whose threads run is not in the table")
	}
	if _, err := src.Probe(context.Background(), 100); !errors.Is(err, proc.ErrGone) {
		t.Errorf("probe of a zombie = %v, want gone", err)
	}
	if p, err := src.Probe(context.Background(), 200); err != nil || p.PID != 200 {
		t.Errorf("probe of a leader whose threads run = %+v, %v", p, err)
	}
	if _, err := src.Probe(context.Background(), 300); !errors.Is(err, proc.ErrGone) {
		t.Errorf("probe of a zombie whose threads are zombies too = %v, want gone", err)
	}
	if _, err := src.Probe(context.Background(), 400); !errors.Is(err, proc.ErrGone) {
		t.Errorf("probe of no process = %v, want gone", err)
	}
}

// A real child of the test that exited and is not reaped yet is a zombie of the real /proc.
func TestARealZombieIsGone(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("procfs is Linux's")
	}
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Wait() }()
	pid := cmd.Process.Pid
	deadline := time.Now().Add(10 * time.Second)
	for {
		stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err == nil && strings.Contains(string(stat), ") Z ") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("process %d did not become a zombie: %q, %v", pid, stat, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	src := proc.System()
	table, err := src.Table(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := table.Get(pid); ok {
		t.Error("the zombie is in the table")
	}
	if _, err := src.(proc.Prober).Probe(context.Background(), pid); !errors.Is(err, proc.ErrGone) {
		t.Errorf("probe of the zombie = %v, want gone", err)
	}
}
