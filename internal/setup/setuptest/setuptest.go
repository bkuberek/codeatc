// Package setuptest is the sandbox that the tests of setup run in (docs/specs/deployment.md, "Setup and teardown",
// Tests): a throwaway home with its XDG directories, a tmux directory, and the fake systemctl and launchctl of
// internal/setup/testdata first on PATH, which record every call and never reach a real service manager.
package setuptest

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/setup"
	"github.com/bkuberek/codeatc/internal/tmuxtest"
)

// Sandbox is a throwaway machine for setup: everything setup writes goes below Dir.
type Sandbox struct {
	t testing.TB
	// Dir holds everything else. It is short, because a Unix socket's path is at most 103 bytes on macOS.
	Dir string
	// Home is HOME, with XDG_CONFIG_HOME, XDG_DATA_HOME and XDG_STATE_HOME in it.
	Home string
	// Fakes is the directory of the fake service managers, first on PATH.
	Fakes string
	// Tools is a directory on PATH after Fakes, for the tools a test installs (the fake agent CLIs).
	Tools string
	// TmuxDir is TMUX_TMPDIR.
	TmuxDir string
	// RuntimeDir is XDG_RUNTIME_DIR.
	RuntimeDir string
	// SystemdState and LaunchdState are the state directories of the fakes.
	SystemdState, LaunchdState string
}

// FakesDir is internal/setup/testdata, where the fake systemctl and launchctl are.
func FakesDir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(filepath.Dir(file)), "testdata")
}

// New makes a sandbox, and on cleanup stops every process the fake systemctl started in it and the tmux servers of
// its tmux directory.
func New(t testing.TB) *Sandbox {
	t.Helper()
	dir, err := os.MkdirTemp("", "su")
	if err != nil {
		t.Fatal(err)
	}
	s := &Sandbox{
		t: t, Dir: dir, Home: filepath.Join(dir, "home"), Fakes: FakesDir(), Tools: filepath.Join(dir, "tools"),
		TmuxDir: filepath.Join(dir, "tmux"), RuntimeDir: filepath.Join(dir, "run"),
		SystemdState: filepath.Join(dir, "systemd"), LaunchdState: filepath.Join(dir, "launchd"),
	}
	for _, d := range []string{s.Home, s.Tools, s.TmuxDir, s.RuntimeDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// A killed test binary runs no cleanup: the watchdog stops the sandbox's tmux servers when the test process exits.
	tmuxtest.WatchDir(t, s.TmuxDir)
	t.Cleanup(func() {
		s.StopAll()
		_ = os.RemoveAll(dir)
	})
	return s
}

// vars are the variables of the sandbox, which replace the process's own.
func (s *Sandbox) vars() map[string]string {
	return map[string]string{
		"HOME":               s.Home,
		"XDG_CONFIG_HOME":    filepath.Join(s.Home, ".config"),
		"XDG_DATA_HOME":      filepath.Join(s.Home, ".local", "share"),
		"XDG_STATE_HOME":     filepath.Join(s.Home, ".local", "state"),
		"XDG_RUNTIME_DIR":    s.RuntimeDir,
		"TMUX_TMPDIR":        s.TmuxDir,
		"PATH":               s.Fakes + ":" + s.Tools + ":/usr/bin:/bin",
		"FAKE_SYSTEMD_STATE": s.SystemdState,
		"FAKE_LAUNCHD_STATE": s.LaunchdState,
	}
}

// Setenv points this process at the sandbox for the rest of the test, and clears every ATC_TOWER_ and ATCD_
// variable, and their old names, which the binaries still read (deployment.md, "Old environment names").
func (s *Sandbox) Setenv(t testing.TB) {
	t.Helper()
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "ATC_TOWER_") || strings.HasPrefix(key, "ATCD_") || strings.HasPrefix(key, "LAB_CONSOLE_") ||
			strings.HasPrefix(key, "LABD_") || key == "TMUX" {
			t.Setenv(key, "")
		}
	}
	for key, value := range s.vars() {
		t.Setenv(key, value)
	}
}

// Environ is the environment of a process in the sandbox: the sandbox's variables, USER, LOGNAME and LANG of this
// process, and extra ("KEY=value"). Nothing else of this process's environment goes in.
func (s *Sandbox) Environ(extra ...string) []string {
	var env []string
	for key, value := range s.vars() {
		env = append(env, key+"="+value)
	}
	for _, key := range []string{"USER", "LOGNAME", "LANG"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return append(env, extra...)
}

// SystemdCalls are the calls the fake systemctl took, one line each, without --user.
func (s *Sandbox) SystemdCalls(t testing.TB) []string { return calls(t, s.SystemdState, "--user ") }

// LaunchdCalls are the calls the fake launchctl took.
func (s *Sandbox) LaunchdCalls(t testing.TB) []string { return calls(t, s.LaunchdState, "") }

func calls(t testing.TB, dir, prefix string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "calls.log"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line != "" {
			out = append(out, strings.TrimPrefix(line, prefix))
		}
	}
	return out
}

// PID is the process the fake systemctl runs for a unit, and whether it runs.
func (s *Sandbox) PID(unit string) (int, bool) {
	raw, err := os.ReadFile(filepath.Join(s.SystemdState, "run", unit+".pid"))
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, syscall.Kill(pid, 0) == nil
}

// ServiceLog is what a unit's process printed.
func (s *Sandbox) ServiceLog(unit string) string {
	raw, _ := os.ReadFile(filepath.Join(s.SystemdState, "run", unit+".log"))
	return string(raw)
}

// StopAll ends every process the fake systemctl started and the tmux servers of the sandbox.
func (s *Sandbox) StopAll() {
	pids, _ := filepath.Glob(filepath.Join(s.SystemdState, "run", "*.pid"))
	for _, file := range pids {
		unit := strings.TrimSuffix(filepath.Base(file), ".pid")
		if pid, ok := s.PID(unit); ok {
			_ = syscall.Kill(pid, syscall.SIGTERM)
			for i := 0; i < 50 && syscall.Kill(pid, 0) == nil; i++ {
				time.Sleep(100 * time.Millisecond)
			}
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
	sockets, _ := filepath.Glob(filepath.Join(s.TmuxDir, "tmux-*", "*"))
	for _, socket := range sockets {
		tmuxtest.Stop(s.t, socket)
	}
}

// SystemdHost is setup.NewHost with systemd's user manager on every operating system. The fake systemctl runs the
// units it starts, so a test that needs its services to run, or that seeds units under systemd/user, installs with
// it; the launchd path is tested by its calls in internal/setup.
func SystemdHost() (*setup.Host, error) {
	host, err := setup.NewHost()
	if err != nil {
		return nil, err
	}
	host.GOOS = "linux"
	return host, nil
}
