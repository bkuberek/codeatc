package daemon_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/localapi"
)

func TestRunBeforeJoinFailsAndSaysToJoin(t *testing.T) {
	paths := daemon.PathsIn(filepath.Join(shortDir(t), "atcd"))
	err := daemon.Run(context.Background(), daemon.Config{Paths: paths, OTLPAddr: "off"})
	if daemon.ExitCode(err) != daemon.ExitFailure {
		t.Fatalf("status = %d (%v), want 1", daemon.ExitCode(err), err)
	}
	if !strings.Contains(err.Error(), "atcd join <join-string>") {
		t.Fatalf("the message does not tell the owner to join: %v", err)
	}
	for _, path := range []string{paths.Socket, paths.Journal, paths.Credential, paths.Identity} {
		if _, statErr := os.Stat(path); statErr == nil {
			t.Errorf("an atcd that never joined made %s", path)
		}
	}
}

func TestSecondLabdOnTheSameStateExitsWithFour(t *testing.T) {
	r := newRig(t)
	first := r.start()
	if _, err := localStatus(t, r); err != nil {
		t.Fatal(err)
	}
	err := daemon.Run(context.Background(), r.config())
	if daemon.ExitCode(err) != daemon.ExitDuplicateProcess || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("a second atcd gave %v (status %d), want status 4", err, daemon.ExitCode(err))
	}
	// The first is untouched.
	if _, err := localapi.NewClient(r.paths.Socket).Status(context.Background()); err != nil {
		t.Fatalf("the first atcd stopped answering: %v", err)
	}
	if err := first.Stop(); err != nil {
		t.Fatal(err)
	}
	// And the lock is free once it is gone.
	second := r.start()
	if _, err := localStatus(t, r); err != nil {
		t.Fatal(err)
	}
	if err := second.Stop(); err != nil {
		t.Fatal(err)
	}
}

// A labd from before the rename to CodeATC that still runs holds labd.lock in the same state directory, and atcd
// refuses to start beside it; once it is gone, atcd starts and links labd.sock to its socket, for a lab mcp started
// before the rename (deployment.md, "Old directories").
func TestAtcdRefusesToStartBesideALabdAndLinksTheOldSocket(t *testing.T) {
	r := newRig(t)
	if err := r.paths.EnsureDir(); err != nil {
		t.Fatal(err)
	}
	held, err := os.OpenFile(filepath.Join(r.paths.Dir, daemon.OldLockFile), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	err = daemon.Run(context.Background(), r.config())
	if daemon.ExitCode(err) != daemon.ExitDuplicateProcess || !strings.Contains(err.Error(), "a labd from before the rename still runs") {
		t.Fatalf("atcd beside a labd gave %v (status %d), want status 4", err, daemon.ExitCode(err))
	}
	_ = held.Close()
	running := r.start()
	defer func() { _ = running.Stop() }()
	if _, err := localStatus(t, r); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(r.paths.Dir, daemon.OldSocketFile)
	if _, err := localapi.NewClient(old).Status(context.Background()); err != nil {
		t.Errorf("labd.sock does not reach atcd: %v", err)
	}
}

func TestRunRefusesWhatItCannotRunWith(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(t *testing.T, r *rig)
		want   string
	}{
		{"a credential others can read", func(t *testing.T, r *rig) {
			if err := os.Chmod(r.paths.Credential, 0o644); err != nil {
				t.Fatal(err)
			}
		}, "chmod 600"},
		{"half a join", func(t *testing.T, r *rig) {
			if err := os.Remove(r.paths.Identity); err != nil {
				t.Fatal(err)
			}
		}, "part of a join"},
		{"an identity with a console address atcd may not reach", func(t *testing.T, r *rig) {
			raw, _ := json.Marshal(daemon.Identity{ConsoleURL: "http://example.com", MachineID: r.identity.MachineID, Name: "gamma"})
			if err := os.WriteFile(r.paths.Identity, raw, 0o600); err != nil {
				t.Fatal(err)
			}
		}, "console_url"},
		{"an identity that is no JSON", func(t *testing.T, r *rig) {
			if err := os.WriteFile(r.paths.Identity, []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "not valid JSON"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t)
			tt.mutate(t, r)
			err := daemon.Run(context.Background(), r.config())
			if daemon.ExitCode(err) != daemon.ExitFailure || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v (status %d), want status 1 and %q", err, daemon.ExitCode(err), tt.want)
			}
			if strings.Contains(err.Error(), r.credential) {
				t.Fatal("the message repeats the credential")
			}
		})
	}
}

func TestRunMakesALooseStateDirectoryPrivate(t *testing.T) {
	r := newRig(t)
	if err := os.Chmod(r.paths.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r.start()
	if _, err := localStatus(t, r); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(r.paths.Dir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("the state directory is %v (%v), want 0700", info.Mode().Perm(), err)
	}
}

func TestRunRefusesAStateDirectoryThatMakesASocketPathTooLong(t *testing.T) {
	r := newRig(t)
	long := daemon.PathsIn(filepath.Join(shortDir(t), strings.Repeat("d", 100)))
	// The same identity, in a directory whose socket path cannot be bound.
	if err := long.EnsureDir(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"identity.json", "credential"} {
		raw, err := os.ReadFile(filepath.Join(r.paths.Dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(long.Dir, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := r.config()
	cfg.Paths = long
	err := daemon.Run(context.Background(), cfg)
	if daemon.ExitCode(err) != daemon.ExitFailure || !strings.Contains(err.Error(), "shorter state directory") {
		t.Fatalf("got %v (status %d)", err, daemon.ExitCode(err))
	}
}

func TestDefaultPathsFollowTheEnvironmentOverride(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	t.Setenv(localapi.EnvStateDir, dir)
	paths, err := daemon.DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	if paths.Dir != dir || paths.Socket != filepath.Join(dir, "atcd.sock") || paths.Credential != filepath.Join(dir, "credential") ||
		paths.Identity != filepath.Join(dir, "identity.json") || paths.Journal != filepath.Join(dir, "journal.db") ||
		paths.Lock != filepath.Join(dir, "atcd.lock") {
		t.Fatalf("paths = %+v", paths)
	}

	t.Setenv(localapi.EnvStateDir, "")
	t.Setenv("HOME", "/home/user")
	paths, err = daemon.DefaultPaths()
	if err != nil || paths.Dir != "/home/user/.local/state/atcd" {
		t.Fatalf("the default state directory is %q (%v), want ~/.local/state/atcd", paths.Dir, err)
	}
}
