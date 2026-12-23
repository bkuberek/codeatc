package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/fakeconsole"
	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// asMain makes the test binary run atcd's main when a test starts it as a child, so that the exit status and the
// standard streams of the command line are those of a process.
const asMain = "ATCD_TEST_AS_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(asMain) == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

// stateDir returns a short state directory and points ATCD_STATE_DIR at it: a Unix socket path is at most 103 bytes.
func stateDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ld")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	state := filepath.Join(dir, "atcd")
	t.Setenv(localapi.EnvStateDir, state)
	t.Setenv(envJoin, "")
	return state
}

// atcd runs the command line in this process.
func atcd(t *testing.T, args ...string) (status int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	status = run(context.Background(), args, &out, &errOut, nil)
	return status, out.String(), errOut.String()
}

// child runs the command line as a process of its own and returns its exit status and standard error.
func child(t *testing.T, state string, env []string, args ...string) (status int, stderr string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), asMain+"=1", localapi.EnvStateDir+"="+state, envJoin+"=")
	cmd.Env = append(cmd.Env, env...)
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), errOut.String()
	}
	if err != nil {
		t.Fatal(err)
	}
	return 0, errOut.String()
}

func TestJoinWritesTheFilesAndPrintsNoSecret(t *testing.T) {
	state := stateDir(t)
	console := fakeconsole.New(t)
	joinString := console.NewJoinString("beta")

	status, stdout, stderr := atcd(t, "join", "--name", "beta", joinString)
	if status != 0 {
		t.Fatalf("join exited %d: %s", status, stderr)
	}
	if !strings.Contains(stdout, "joined") || !strings.Contains(stdout, "beta") {
		t.Fatalf("stdout = %q", stdout)
	}
	credential, err := os.ReadFile(filepath.Join(state, "credential"))
	if err != nil {
		t.Fatal(err)
	}
	for _, output := range []string{stdout, stderr} {
		if strings.Contains(output, strings.TrimSpace(string(credential))) || strings.Contains(output, joinString) {
			t.Fatalf("join printed a secret: %q", output)
		}
	}
	// The same machine, again, changes nothing.
	status, _, stderr = atcd(t, "join", "--name", "beta", console.NewJoinString("beta"))
	if status != 2 || !strings.Contains(stderr, "joined a console already") {
		t.Fatalf("a second join exited %d: %s", status, stderr)
	}
}

func TestJoinReadsTheStringFromTheEnvironment(t *testing.T) {
	stateDir(t)
	console := fakeconsole.New(t)
	t.Setenv(envJoin, console.NewJoinString("beta"))
	if status, _, stderr := atcd(t, "join", "--name", "beta"); status != 0 {
		t.Fatalf("join exited %d: %s", status, stderr)
	}
}

func TestJoinTakesTheStringFromOneSourceOnly(t *testing.T) {
	stateDir(t)
	console := fakeconsole.New(t)
	joinString := console.NewJoinString("beta")
	t.Setenv(envJoin, joinString)
	status, _, stderr := atcd(t, "join", joinString)
	if status != 2 || !strings.Contains(stderr, "not both") || strings.Contains(stderr, joinString) {
		t.Fatalf("both sources: status %d, stderr %q", status, stderr)
	}
	t.Setenv(envJoin, "")
	for name, args := range map[string][]string{
		"neither":  {"join"},
		"two":      {"join", joinString, joinString},
		"bad flag": {"join", "--nope", joinString},
	} {
		if status, _, stderr := atcd(t, args...); status != 2 || strings.Contains(stderr, joinString) {
			t.Errorf("%s: status %d, stderr %q", name, status, stderr)
		}
	}
	if console.Calls(fakeconsole.RouteRegister) != 0 {
		t.Fatal("a join that was refused at the command line called the console")
	}
}

func TestJoinExitStatusesOfTheProcess(t *testing.T) {
	state := stateDir(t)
	console := fakeconsole.New(t)
	for name, tt := range map[string]struct {
		args   []string
		env    []string
		status int
		stderr string
	}{
		"not a join string":  {[]string{"join", "nonsense"}, nil, 2, "no join string"},
		"another name":       {[]string{"join", "--name", "other", console.NewJoinString("beta")}, nil, 2, "--name"},
		"nothing to join":    {[]string{"join"}, nil, 2, "join string"},
		"unknown command":    {[]string{"frobnicate"}, nil, 2, "unknown command"},
		"no command":         {nil, nil, 2, "usage"},
		"run with arguments": {[]string{"run", "--now"}, nil, 2, "no arguments"},
		"bad log level":      {[]string{"run"}, []string{envLogLevel + "=loud"}, 1, "debug, info, warn or error"},
		"run before join":    {[]string{"run"}, nil, 1, "atcd join <join-string>"},
	} {
		t.Run(name, func(t *testing.T) {
			status, stderr := child(t, state, tt.env, tt.args...)
			if status != tt.status || !strings.Contains(stderr, tt.stderr) {
				t.Fatalf("exit %d with %q, want exit %d mentioning %q", status, stderr, tt.status, tt.stderr)
			}
		})
	}
}

func TestVersionAndHelp(t *testing.T) {
	for _, arg := range []string{"version", "--version", "-version"} {
		status, stdout, _ := atcd(t, arg)
		if status != 0 || !strings.HasPrefix(stdout, "atcd ") {
			t.Errorf("%s: status %d, stdout %q", arg, status, stdout)
		}
	}
	if status, stdout, _ := atcd(t, "help"); status != 0 || !strings.Contains(stdout, "atcd run") {
		t.Errorf("help: status %d, stdout %q", status, stdout)
	}
	// Each command's -h prints its usage and flags and exits 0; a wrong flag prints them on stderr and exits 2.
	for _, tt := range []struct {
		args         []string
		status       int
		stdout, errs string
	}{
		{[]string{"setup", "-h"}, 0, "-name", ""},
		{[]string{"teardown", "--help"}, 0, "-purge", ""},
		{[]string{"join", "-h"}, 0, "-name", ""},
		{[]string{"backfill", "-h"}, 0, "-dry-run", ""},
		{[]string{"run", "-h"}, 0, "usage: atcd run", ""},
		{[]string{"setup", "--bogus"}, 2, "", "-name"},
		{[]string{"teardown", "--bogus"}, 2, "", "-purge"},
	} {
		status, stdout, stderr := atcd(t, tt.args...)
		if status != tt.status || !strings.Contains(stdout, tt.stdout) || !strings.Contains(stderr, tt.errs) || strings.Contains(stdout+stderr, "help requested") {
			t.Errorf("%q: status %d, stdout %q, stderr %q", tt.args, status, stdout, stderr)
		}
	}
}

// fakeSampler measures a machine that is well, without running anything.
type fakeSampler struct{}

func (fakeSampler) Sample(context.Context) (daemon.Sample, error) {
	return daemon.Sample{
		Cores:   4,
		Load:    protocol.MachineLoad{MemoryTotalBytes: 16 << 30, MemoryAvailableBytes: 8 << 30, MemoryPressure: protocol.PressureNormal},
		Volumes: []protocol.Volume{{Path: "/home/user", Roles: []string{"home", "worktrees"}, FreeBytes: 100 << 30, TotalBytes: 200 << 30}},
	}, nil
}

// noTools keeps a daemon of a test from looking for, or running, the tools of the machine it runs on.
func noTools(t *testing.T) func(*daemon.Config) {
	empty := t.TempDir()
	return func(c *daemon.Config) {
		c.Sampler = fakeSampler{}
		c.Prober = &daemon.Prober{Dirs: []string{empty}}
		c.OTLPAddr = "off"
		c.Source = daemon.NoSource{}
	}
}

// syncWriter is a log destination that several goroutines write to.
type syncWriter struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func (w *syncWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func TestRunAfterJoinConnectsAndEndsCleanlyWhenItsContextEnds(t *testing.T) {
	state := stateDir(t)
	console := fakeconsole.New(t)
	console.SetHeartbeatMs(1000)
	if status, _, stderr := atcd(t, "join", "--name", "beta", console.NewJoinString("beta")); status != 0 {
		t.Fatalf("join exited %d: %s", status, stderr)
	}

	ctx, cancel := context.WithCancel(context.Background())
	var out bytes.Buffer
	var errOut syncWriter
	done := make(chan int, 1)
	go func() { done <- run(ctx, []string{"run"}, &out, &errOut, noTools(t)) }()
	fakeconsole.Eventually(t, 10*time.Second, "a heartbeat", func() bool { return len(console.Heartbeats()) > 0 })

	// The daemon of this process holds the lock: a second atcd, as a process of its own, exits with status 4.
	status, stderr := child(t, state, nil, "run")
	if status != 4 || !strings.Contains(stderr, "already running") {
		t.Fatalf("a second atcd exited %d with %q, want 4", status, stderr)
	}

	cancel()
	select {
	case status := <-done:
		if status != 0 {
			t.Fatalf("atcd exited %d: %s", status, errOut.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("atcd did not stop")
	}
	if out.Len() != 0 {
		t.Fatalf("atcd run wrote %q to its standard output", out.String())
	}
	if !strings.Contains(errOut.String(), "atcd is running") {
		t.Fatalf("atcd said nothing of starting: %q", errOut.String())
	}
	credential, _ := os.ReadFile(filepath.Join(state, "credential"))
	if strings.Contains(errOut.String(), strings.TrimSpace(string(credential))) {
		t.Fatal("atcd logged the credential")
	}
}

func TestRunEndsWithTheStatusOfTheProtocolRefusal(t *testing.T) {
	stateDir(t)
	console := fakeconsole.New(t)
	if status, _, stderr := atcd(t, "join", "--name", "beta", console.NewJoinString("beta")); status != 0 {
		t.Fatalf("join exited %d: %s", status, stderr)
	}
	console.SetProtocol(7)
	var errOut syncWriter
	status := run(context.Background(), []string{"run"}, &bytes.Buffer{}, &errOut, noTools(t))
	if status != 3 {
		t.Fatalf("atcd exited %d, want 3: %s", status, errOut.String())
	}
}
