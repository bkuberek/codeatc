package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/compat"
	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// On its first start atcd moves labd's directories to its own and links the old paths to them; an old socket
// reaches atc while no atcd socket is there (deployment.md, "Old directories").
func TestAtcdMovesLabdsDirectoriesOnItsFirstStart(t *testing.T) {
	home, err := os.MkdirTemp("", "h")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("HOME", home)
	t.Setenv(localapi.EnvStateDir, "")
	t.Setenv(compat.OldName(localapi.EnvStateDir), "")
	state, config := compat.DaemonStateDir(home), compat.DaemonConfigDir(home)
	for _, file := range []string{filepath.Join(state.Old, "identity.json"), filepath.Join(config.Old, "env")} {
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("kept"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A labd that still runs has its socket in the old directory, which atc dials while atcd's is not there.
	if err := os.WriteFile(filepath.Join(state.Old, localapi.OldSocketFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := localapi.SocketPath(); err != nil || got != filepath.Join(state.Old, localapi.OldSocketFile) {
		t.Errorf("atc dials %q (%v), want labd's socket", got, err)
	}

	// A machine that joined already: the join reads the moved identity and stops before it calls the console.
	_, _, stderr := atcd(t, "join", validJoinString(t))
	for _, d := range []compat.Dir{state, config} {
		if !strings.Contains(stderr, "moved "+d.Old+" to "+d.New) {
			t.Errorf("stderr %q does not say %s moved", stderr, d.Old)
		}
		if target, err := os.Readlink(d.Old); err != nil || target != d.New {
			t.Errorf("%s is %q (%v), want a link", d.Old, target, err)
		}
	}
	for _, file := range []string{filepath.Join(state.New, "identity.json"), filepath.Join(config.New, "env")} {
		if raw, err := os.ReadFile(file); err != nil || string(raw) != "kept" {
			t.Errorf("%s: %q %v", file, raw, err)
		}
	}
	// The old socket is still reached through the link until atcd's own is there.
	if got, _ := localapi.SocketPath(); got != filepath.Join(state.Old, localapi.OldSocketFile) {
		t.Errorf("atc dials %q", got)
	}
	if err := os.WriteFile(filepath.Join(state.New, localapi.SocketFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := localapi.SocketPath(); got != filepath.Join(state.New, localapi.SocketFile) {
		t.Errorf("atc dials %q, want atcd's socket", got)
	}
}

// validJoinString is a join string that parses, for a console nobody runs.
func validJoinString(t *testing.T) string {
	t.Helper()
	text, err := protocol.JoinString{ConsoleURL: "https://console.example.ts.net", Token: protocol.JoinToken("01J0000000000000000000000", protocol.NewSecret())}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// A version, a help, and a command line atcd refuses move nothing: the old directories move only when a command
// starts its work (deployment.md, "Old directories").
func TestAtcdMovesNothingBeforeACommandStartsItsWork(t *testing.T) {
	home, err := os.MkdirTemp("", "h")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("HOME", home)
	t.Setenv(localapi.EnvStateDir, "")
	t.Setenv(compat.OldName(localapi.EnvStateDir), "")
	t.Setenv(envJoin, "")
	state, config := compat.DaemonStateDir(home), compat.DaemonConfigDir(home)
	for _, d := range []compat.Dir{state, config} {
		if err := os.MkdirAll(d.Old, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"version"}, {"--version"}, {"help"}, {"-h"}, {"--help"},
		{"run", "-h"}, {"run", "--bogus"},
		{"join", "-h"}, {"join", "--bogus"}, {"join"}, {"join", "not-a-join-string"},
		{"setup", "-h"}, {"setup", "--bogus"}, {"setup", "--name", "9lives"}, {"setup", "not-a-join-string"},
		{"teardown", "-h"}, {"teardown", "--bogus"}, {"teardown", "now"},
	} {
		status, _, stderr := atcd(t, args...)
		if strings.Contains(stderr, "moved ") {
			t.Errorf("%q (status %d) moved a directory: %q", args, status, stderr)
		}
		for _, d := range []compat.Dir{state, config} {
			if info, err := os.Lstat(d.Old); err != nil || !info.IsDir() {
				t.Fatalf("%q: %s is no longer a directory (%v)", args, d.Old, err)
			}
			if _, err := os.Lstat(d.New); !os.IsNotExist(err) {
				t.Fatalf("%q: %s exists (%v)", args, d.New, err)
			}
		}
	}
}
