package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/compat"
	"github.com/bkuberek/codeatc/internal/localapi"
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

	_, _, stderr := atcd(t, "join", "not-a-join-string")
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
