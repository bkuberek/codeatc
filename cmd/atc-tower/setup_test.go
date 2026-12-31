package main

import (
	"bytes"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/setup/setuptest"
	"github.com/bkuberek/codeatc/internal/store"
)

// setupSandbox points setup at a throwaway home with the fake service managers, installs with systemd on every
// operating system, and gives it binaries that are scripts, so nothing real is installed.
func setupSandbox(t *testing.T) *setuptest.Sandbox {
	t.Helper()
	box := setuptest.New(t)
	box.Setenv(t)
	bin := filepath.Join(box.Dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"atc-tower", "atcd"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nexec sleep 300\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"claude", "codex"} {
		if err := os.WriteFile(filepath.Join(box.Tools, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := selfPath
	selfPath = func() (string, error) { return filepath.Join(bin, "atc-tower"), nil }
	t.Cleanup(func() { selfPath = old })
	oldHost := newHost
	newHost = setuptest.SystemdHost
	t.Cleanup(func() { newHost = oldHost })
	return box
}

// setupListen selects a per-test address without a shared fixed port.
func setupListen(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return address
}

// Every flag is checked before anything is written, and a wrong one exits with status 2 and names it, never a value.
func TestSetupChecksEverythingBeforeItWrites(t *testing.T) {
	box := setupSandbox(t)
	envFile := filepath.Join(box.Home, ".config", "atc-tower", "env")
	tests := []struct {
		name   string
		args   []string
		status int
		says   string
	}{
		{"no kind", []string{"setup"}, 2, "setup local"},
		{"an unknown kind", []string{"setup", "cloud"}, 2, "setup local"},
		{"an argument", []string{"setup", "local", "now"}, 2, "flags only"},
		{"an unknown flag", []string{"setup", "local", "--base-url", "http://x"}, 2, "base-url"},
		{"a bad zone", []string{"setup", "local", "--time-zone", "Mars/Base"}, 2, "--time-zone"},
		{"a bad machine", []string{"setup", "local", "--machine", "9lives"}, 2, "--machine"},
		{"a reserved machine name", []string{"setup", "local", "--machine", "auto"}, 2, "auto and any are reserved"},
		{"a public listen address", []string{"setup", "local", "--listen", "0.0.0.0:18741", "--machine", "box"}, 2, "ATC_TOWER_LISTEN"},
		{"a value the env file cannot hold", []string{"setup", "local", "--database-url", "postgres://u:it's@db/x", "--machine", "box"}, 2, "ATC_TOWER_DATABASE_URL"},
		{"a relative SQLite path", []string{"setup", "local", "--database-url", "sqlite://lab.db", "--machine", "box"}, 2, "ATC_TOWER_DATABASE_URL"},
		{"a fleet without a base URL or a login", []string{"setup", "console", "--machine", "box"}, 2, "ATC_TOWER_OWNER_LOGIN"},
		{"tailscale access without a login", []string{"setup", "console", "--base-url", "https://console.example.ts.net", "--machine", "box"}, 2, "ATC_TOWER_OWNER_LOGIN"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, stdout, stderr := invoke(t, environ(nil), tt.args...)
			if status != tt.status || !strings.Contains(stderr, tt.says) {
				t.Errorf("exit %d, stderr %q", status, stderr)
			}
			if strings.Contains(stderr, "it's") || strings.Contains(stdout+stderr, "postgres://") {
				t.Errorf("a value was repeated: %q", stderr)
			}
			if _, err := os.Stat(envFile); !os.IsNotExist(err) {
				t.Fatal("the env file was written")
			}
		})
	}
	if calls := box.SystemdCalls(t); len(calls) != 0 {
		t.Errorf("a refused setup called systemctl: %q", calls)
	}
}

// -h on setup and teardown prints the usage and the flags and exits 0; a wrong flag prints them too and exits 2
// (deployment.md, "Exit statuses of setup and teardown").
func TestSetupAndTeardownAnswerHelp(t *testing.T) {
	box := setupSandbox(t)
	tests := []struct {
		args   []string
		code   int
		stdout string
		stderr string
	}{
		{[]string{"setup", "-h"}, 0, "setup local -h", ""},
		{[]string{"setup", "local", "-h"}, 0, "-time-zone", ""},
		{[]string{"setup", "local", "--help"}, 0, "-new-token", ""},
		{[]string{"setup", "console", "-h"}, 0, "-base-url", ""},
		{[]string{"teardown", "-h"}, 0, "-purge", ""},
		{[]string{"db", "copy", "-h"}, 0, "-from", ""},
		{[]string{"demo", "-h"}, 0, "-seed", ""},
		{[]string{"setup", "local", "--bogus"}, 2, "", "-machine"},
		{[]string{"teardown", "--bogus"}, 2, "", "-purge"},
	}
	for _, tt := range tests {
		code, stdout, stderr := invoke(t, environ(nil), tt.args...)
		if code != tt.code || !strings.Contains(stdout, tt.stdout) || !strings.Contains(stderr, tt.stderr) {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", tt.args, code, stdout, stderr)
		}
		if strings.Contains(stdout+stderr, "flag: help requested") {
			t.Errorf("%q: %q", tt.args, stdout+stderr)
		}
	}
	if calls := box.SystemdCalls(t); len(calls) != 0 {
		t.Errorf("a help called systemctl: %q", calls)
	}
}

// A unit setup did not write is never replaced, and setup says so before it writes anything.
func TestSetupLeavesAUnitItDidNotWrite(t *testing.T) {
	box := setupSandbox(t)
	for _, name := range []string{"atc-tower.service", "atcd.service"} {
		unit := filepath.Join(box.Home, ".config", "systemd", "user", name)
		if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(unit, []byte("[Service]\nExecStart=/usr/bin/true\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		status, _, stderr := invoke(t, environ(nil), "setup", "local", "--listen", setupListen(t), "--machine", "box")
		if status != 1 || !strings.Contains(stderr, name) || !strings.Contains(stderr, "move it away first") {
			t.Errorf("%s: exit %d, %s", name, status, stderr)
		}
		if _, err := os.Stat(filepath.Join(box.Home, ".config", "atc-tower", "env")); !os.IsNotExist(err) {
			t.Fatal("the env file was written")
		}
		if strings.Contains(stderr, "owner token") {
			t.Error("a token was made for a run that wrote nothing")
		}
		// Without its env file, teardown does not know atcd's unit for its own: only the console's is its business.
		status, _, stderr = invoke(t, environ(nil), "teardown", "--purge")
		if name == "atc-tower.service" && (status != 1 || !strings.Contains(stderr, "was not written by")) {
			t.Errorf("teardown of %s: exit %d, %s", name, status, stderr)
		}
		if raw, _ := os.ReadFile(unit); string(raw) != "[Service]\nExecStart=/usr/bin/true\n" {
			t.Fatal("the unit changed")
		}
		if err := os.Remove(unit); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTeardownWithNothingInstalledSaysSo(t *testing.T) {
	setupSandbox(t)
	status, stdout, stderr := invoke(t, environ(nil), "teardown", "--purge")
	if status != 0 || !strings.Contains(stdout, "nothing to do") || stderr != "" {
		t.Errorf("exit %d, stdout %q, stderr %q", status, stdout, stderr)
	}
	if status, _, stderr := invoke(t, environ(nil), "teardown", "--now"); status != 2 || !strings.Contains(stderr, "--purge") {
		t.Errorf("a bad flag: exit %d, %s", status, stderr)
	}
}

// A machine of the chosen name whose atcd is connected stays: setup waits the console's window for it to be marked
// unreachable, then refuses as atcd join does, and revokes nothing.
func TestSetupRefusesTheNameOfALiveMachine(t *testing.T) {
	box := setupSandbox(t)
	ctx := t.Context()
	old := livenessWindow
	livenessWindow = 1500 * time.Millisecond
	t.Cleanup(func() { livenessWindow = old })

	// The console's database, with a machine "box" that a heartbeat made reachable.
	path := filepath.Join(box.Home, ".local", "share", "atc-tower", "atc-tower.db")
	st, err := store.Open(ctx, store.SQLiteURL(path))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LoadSettings(ctx, true); err != nil {
		t.Fatal(err)
	}
	secret := protocol.NewSecret()
	grant, err := st.CreateJoinGrant(ctx, store.JoinGrant{ID: st.NewID(), SecretDigest: protocol.Digest(secret),
		MachineName: "box", CreatedBy: "user", ExpiresAt: time.Now().Add(time.Hour).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	machine, err := st.RegisterMachine(ctx, store.Registration{GrantID: grant.ID, SecretDigest: protocol.Digest(secret),
		MachineID: st.NewID(), Name: "box", CredentialDigest: protocol.Digest(protocol.NewSecret())})
	if err != nil {
		t.Fatal(err)
	}
	if machine, err = st.OpenMachineSession(ctx, machine.ID, store.SessionOpen{Protocol: 1, LabdVersion: "test"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordHeartbeat(ctx, machine.ID, store.Heartbeat{Epoch: machine.Epoch}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	// The console's service runs, as far as the fake systemctl says: a process that is not a console.
	stand := exec.Command("sleep", "60")
	if err := stand.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stand.Process.Kill(); _ = stand.Wait() })
	if err := os.MkdirAll(filepath.Join(box.SystemdState, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(box.SystemdState, "run", "atc-tower.service.pid"), []byte(strconv.Itoa(stand.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}

	status, stdout, stderr := invoke(t, environ(nil), "setup", "local", "--listen", setupListen(t), "--machine", "box")
	if status != 2 || !strings.Contains(stderr, protocol.NameTaken("box")) {
		t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", status, stdout, stderr)
	}
	if !strings.Contains(stdout, "waiting up to 1.5s") || strings.Contains(stdout, "revoked") {
		t.Errorf("stdout:\n%s", stdout)
	}
	for _, call := range box.SystemdCalls(t) {
		if call != "is-active atc-tower.service" {
			t.Errorf("setup called systemctl %s", call)
		}
	}

	st, err = store.Open(ctx, store.SQLiteURL(path))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if live, err := st.GetLiveMachineByName(ctx, "box"); err != nil || live.ID != machine.ID {
		t.Errorf("the machine: %+v, %v", live, err)
	}
	if grants, err := st.ListOpenJoinGrants(ctx); err != nil || len(grants) != 0 {
		t.Errorf("setup made a join token: %v, %v", grants, err)
	}
}

// setup console needs no --base-url with tailscale access: the env file leaves ATC_TOWER_BASE_URL out, the console
// takes its address from each request, and the report sends the owner to the Machines page for a join string.
func TestSetupConsoleNeedsNoBaseURL(t *testing.T) {
	setupSandbox(t)
	o, err := parseSetup([]string{"console", "--owner-login", "owner@example.com", "--machine", "alpha"}, io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	host, err := newHost()
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	in := &installer{o: o, host: host, stdout: &stdout, stderr: &stderr}
	if err := in.composeEnv(); err != nil {
		t.Fatalf("composeEnv: %v", err)
	}
	if _, ok := in.env.Get(console.EnvBaseURL); ok || in.cfg.BaseURL != "" || in.cfg.Mode != console.ModeFleet {
		t.Fatalf("base URL %q in the env file, mode %q", in.cfg.BaseURL, in.cfg.Mode)
	}
	in.report()
	if !strings.Contains(stdout.String(), "tailscale serve --bg") || !strings.Contains(stdout.String(), "Machines page") {
		t.Errorf("report:\n%s", stdout.String())
	}
}
