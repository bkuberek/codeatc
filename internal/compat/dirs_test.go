package compat_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/compat"
)

// An old directory moves to the new path with its files and leaves a link behind; a second start changes nothing;
// with both there, both stay as they are (deployment.md, "Old directories").
func TestAnOldDirectoryMovesAndLeavesALink(t *testing.T) {
	home := t.TempDir()
	d := compat.DaemonStateDir(home)
	if err := os.MkdirAll(d.Old, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.Old, "identity.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	var said []string
	say := func(msg string) { said = append(said, msg) }
	if err := compat.MoveAll(say, d); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(d.New, "identity.json")); err != nil || string(raw) != "{}" {
		t.Fatalf("the moved file: %q %v", raw, err)
	}
	if target, err := os.Readlink(d.Old); err != nil || target != d.New {
		t.Fatalf("the old path is %q, %v; want a link to %s", target, err, d.New)
	}
	if raw, err := os.ReadFile(filepath.Join(d.Old, "identity.json")); err != nil || string(raw) != "{}" {
		t.Errorf("the old path does not reach the file: %v", err)
	}
	if len(said) != 1 || !strings.Contains(said[0], "moved "+d.Old+" to "+d.New) {
		t.Errorf("said %q", said)
	}
	said = nil
	if err := compat.MoveAll(say, d); err != nil || len(said) != 0 {
		t.Errorf("a second start: %v, said %q", err, said)
	}
	if err := d.RemoveLink(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(d.Old); !os.IsNotExist(err) {
		t.Errorf("the link stayed: %v", err)
	}

	both := compat.ConsoleDataDir(home)
	for _, dir := range []string{both.Old, both.New} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := compat.MoveAll(say, both); err != nil || len(said) != 1 || !strings.Contains(said[0], both.Old+" is left as it is") {
		t.Errorf("both there: %v, said %q", err, said)
	}
	if info, err := os.Lstat(both.Old); err != nil || !info.IsDir() {
		t.Errorf("the old directory changed: %v", err)
	}
}

// A test never moves a directory outside the temporary directory, whatever home it was given.
func TestATestNeverMovesTheRealDirectories(t *testing.T) {
	if compat.MayTouch("/srv/owner/.local/state/labd") || !compat.MayTouch(filepath.Join(os.TempDir(), "x")) {
		t.Error("MayTouch lets a test touch a real home")
	}
}
