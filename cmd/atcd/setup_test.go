package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/deploy"
	"github.com/bkuberek/codeatc/internal/daemon/fakeconsole"
	"github.com/bkuberek/codeatc/internal/setup/setuptest"
)

// sandbox points atcd at a throwaway home with the fake service managers, installs with systemd on every operating
// system, and makes the binary the unit runs a script that sleeps, so the fake systemctl starts no atcd.
func sandbox(t *testing.T) *setuptest.Sandbox {
	t.Helper()
	box := setuptest.New(t)
	box.Setenv(t)
	self := filepath.Join(box.Dir, "bin", "atcd")
	if err := os.MkdirAll(filepath.Dir(self), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(self, []byte("#!/bin/sh\nexec sleep 300\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := selfPath
	selfPath = func() (string, error) { return self, nil }
	t.Cleanup(func() { selfPath = old })
	oldHost := newHost
	newHost = setuptest.SystemdHost
	t.Cleanup(func() { newHost = oldHost })
	return box
}

func TestSetupJoinsInstallsAndTearsDown(t *testing.T) {
	box := sandbox(t)
	console := fakeconsole.New(t)
	t.Setenv("ATCD_OTLP_ADDR", "127.0.0.1:18319")
	// An old name is read too, and written under its new one (deployment.md, "Old environment names").
	t.Setenv("LABD_LOG_LEVEL", "debug")
	joinString := console.NewJoinString("beta")

	status, stdout, stderr := atcd(t, "setup", "--name", "beta", joinString)
	if status != 0 {
		t.Fatalf("setup exited %d: %s", status, stderr)
	}
	if !strings.Contains(stdout, "joined") || !strings.Contains(stdout, "atcd was started: the machine beta reports to") {
		t.Errorf("stdout %q", stdout)
	}
	if strings.Contains(stdout+stderr, joinString) {
		t.Error("setup printed the join string")
	}
	envPath := filepath.Join(box.Home, ".config", "atcd", "service.env")
	raw, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if want := "# Written by atcd setup: setup owns the variables it writes here and keeps every other line.\nATCD_OTLP_ADDR='127.0.0.1:18319'\nATCD_LOG_LEVEL='debug'\n"; string(raw) != want {
		t.Errorf("service.env:\n%s", raw)
	}
	unit := filepath.Join(box.Home, ".config", "systemd", "user", "atcd.service")
	if raw, err := os.ReadFile(unit); err != nil || !strings.Contains(string(raw), deploy.Atcd.Marker()) ||
		!strings.Contains(string(raw), "EnvironmentFile="+envPath) {
		t.Fatalf("the unit: %v\n%s", err, raw)
	}
	if _, running := box.PID("atcd.service"); !running {
		t.Fatalf("the service does not run: %q", box.SystemdCalls(t))
	}

	// Again, joined and with nothing changed: nothing is written or restarted.
	n := len(box.SystemdCalls(t))
	status, stdout, stderr = atcd(t, "setup")
	if status != 0 || !strings.Contains(stdout, "atcd runs: the machine beta") {
		t.Fatalf("a second setup exited %d: %s%s", status, stdout, stderr)
	}
	if got := box.SystemdCalls(t)[n:]; !slices.Equal(got, []string{"is-enabled atcd.service", "is-active atcd.service"}) {
		t.Errorf("a second setup called %q", got)
	}
	status, stdout, _ = atcd(t, "setup", console.NewJoinString("beta"))
	if status != 0 || !strings.Contains(stdout, "the join string was not used") {
		t.Errorf("a join string for a joined machine: %d %q", status, stdout)
	}

	// Teardown --purge removes atcd's files one by one, and nothing it does not know.
	state := filepath.Join(box.Home, ".local", "state", "atcd")
	for _, file := range []string{"journal.db", "journal.db-wal", "journal.db.replaced-1700000000000", "lanes.json",
		"terminals.json", "claude-session-logins.json", ".claude-session-logins.json-1", "launch/01J/prompt.md", "attachments/01M/report.md", "uploads/01N/photo.png", "claude-limits/abc.json", "pane-env/env-123456", "pane-env/env-654321.tmp", "atcd.lock"} {
		touch(t, filepath.Join(state, file))
	}
	touch(t, filepath.Join(state, "notes.txt"))
	owner := filepath.Join(box.Home, ".config", "atcd", "env")
	touch(t, owner)
	status, stdout, stderr = atcd(t, "teardown", "--purge")
	if status != 0 {
		t.Fatalf("teardown exited %d: %s", status, stderr)
	}
	if !strings.Contains(stdout, "stopped atcd") || !strings.Contains(stdout, "kept "+owner) {
		t.Errorf("teardown said %q", stdout)
	}
	if _, running := box.PID("atcd.service"); running {
		t.Error("the service still runs")
	}
	for _, gone := range []string{unit, envPath} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("%s is still there", gone)
		}
	}
	var left []string
	_ = filepath.WalkDir(state, func(path string, d os.DirEntry, _ error) error {
		if d != nil && !d.IsDir() {
			left = append(left, strings.TrimPrefix(path, state+"/"))
		}
		return nil
	})
	if !slices.Equal(left, []string{"notes.txt"}) {
		t.Errorf("the state directory holds %q", left)
	}
	if _, err := os.Stat(owner); err != nil {
		t.Error("teardown removed the owner's env file")
	}

	status, stdout, _ = atcd(t, "teardown")
	if status != 0 || !strings.Contains(stdout, "nothing to do") {
		t.Errorf("a teardown with nothing installed: %d %q", status, stdout)
	}
}

// Every check that can refuse comes before the join, which would spend the token.
func TestSetupRefusesBeforeItJoins(t *testing.T) {
	box := sandbox(t)
	console := fakeconsole.New(t)
	joinString := console.NewJoinString("beta")
	unit := filepath.Join(box.Home, ".config", "systemd", "user", "atcd.service")
	touch(t, unit)

	status, _, stderr := atcd(t, "setup", "--name", "beta", joinString)
	if status != 1 || !strings.Contains(stderr, "move it away first") {
		t.Fatalf("a unit setup did not write: %d %s", status, stderr)
	}
	status, _, stderr = atcd(t, "teardown", "--purge")
	if status != 1 || !strings.Contains(stderr, "was not written by atcd setup") {
		t.Errorf("teardown of a unit setup did not write: %d %s", status, stderr)
	}
	if _, err := os.Stat(unit); err != nil {
		t.Fatal("teardown removed a unit it did not write")
	}
	if err := os.Remove(unit); err != nil {
		t.Fatal(err)
	}

	t.Setenv("ATCD_LOG_LEVEL", "loud")
	if status, _, stderr := atcd(t, "setup", "--name", "beta", joinString); status != 2 || !strings.Contains(stderr, "ATCD_LOG_LEVEL") {
		t.Errorf("a bad ATCD_LOG_LEVEL: %d %s", status, stderr)
	}
	t.Setenv("ATCD_LOG_LEVEL", "")
	for _, tc := range []struct{ key, value string }{
		{envForwardEndpoint, "not-a-url"}, {envCcusage, "relative-command"}, {envOTLPAddr, "0.0.0.0:7319"},
	} {
		t.Setenv(tc.key, tc.value)
		if status, _, stderr := atcd(t, "setup", "--name", "beta", joinString); status != 2 || !strings.Contains(stderr, tc.key) || strings.Contains(stderr, tc.value) {
			t.Errorf("invalid %s: status %d", tc.key, status)
		}
		if _, err := os.Stat(filepath.Join(box.Home, ".config", "atcd", "service.env")); !os.IsNotExist(err) {
			t.Fatal("invalid configuration was saved")
		}
		t.Setenv(tc.key, "")
	}

	if status, _, stderr := atcd(t, "setup", "--name", "auto", joinString); status != 2 || !strings.Contains(stderr, "auto and any are reserved") {
		t.Errorf("a reserved name: %d %s", status, stderr)
	}
	if status, _, stderr := atcd(t, "setup", "--name", "beta"); status != 2 || !strings.Contains(stderr, "has not joined") {
		t.Errorf("no join string: %d %s", status, stderr)
	}
	t.Setenv(envJoin, joinString)
	if status, _, stderr := atcd(t, "setup", joinString); status != 2 || !strings.Contains(stderr, "not both") || strings.Contains(stderr, joinString) {
		t.Errorf("both sources: %d %s", status, stderr)
	}
	if status, _, stderr := atcd(t, "setup", "--name", "9lives"); status != 2 || !strings.Contains(stderr, "--name") {
		t.Errorf("a bad name: %d %s", status, stderr)
	}
	if len(box.SystemdCalls(t)) != 0 {
		t.Errorf("a refused setup called the manager: %q", box.SystemdCalls(t))
	}

	// The token was not spent: the join string still works.
	if status, stdout, stderr := atcd(t, "setup", "--name", "beta"); status != 0 || !strings.Contains(stdout, "joined") {
		t.Fatalf("setup with ATCD_JOIN: %d %s%s", status, stdout, stderr)
	}
	if raw, _ := os.ReadFile(filepath.Join(box.Home, ".config", "atcd", "service.env")); strings.Contains(string(raw), "ATCD_JOIN") {
		t.Error("service.env holds ATCD_JOIN")
	}
}

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Setup replaces the unit that labd setup wrote before the rename to CodeATC, and leaves a hand-installed labd unit
// in place with a warning (deployment.md, "Old service units").
func TestSetupReplacesTheUnitOfLabdSetup(t *testing.T) {
	box := sandbox(t)
	console := fakeconsole.New(t)
	units := filepath.Join(box.Home, ".config", "systemd", "user")
	old := filepath.Join(units, "labd.service")
	if err := os.MkdirAll(units, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("# Written by labd setup: do not edit.\n[Service]\nExecStart=/bin/true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	status, stdout, stderr := atcd(t, "setup", "--name", "beta", console.NewJoinString("beta"))
	if status != 0 || !strings.Contains(stdout, "stopped labd and removed "+old) {
		t.Fatalf("setup exited %d: %s%s", status, stdout, stderr)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("labd's unit is still there: %v", err)
	}
	if calls := strings.Join(box.SystemdCalls(t), ","); !strings.Contains(calls, "disable --now labd.service") {
		t.Errorf("labd was not stopped: %s", calls)
	}

	// A labd unit without the old setup's header is the owner's.
	if err := os.WriteFile(old, []byte("[Service]\nExecStart=/bin/true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	status, stdout, _ = atcd(t, "setup")
	if status != 0 || !strings.Contains(stdout, old+" was not written by labd setup, so it is left as it is") {
		t.Fatalf("setup beside a hand-installed labd exited %d: %s", status, stdout)
	}
	if _, err := os.Stat(old); err != nil {
		t.Errorf("the hand-installed unit is gone: %v", err)
	}
}
