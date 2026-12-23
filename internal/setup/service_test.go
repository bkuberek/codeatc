package setup_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/setup"
)

func TestTheServicePathTakesTheFoundDirectoriesFirst(t *testing.T) {
	got := setup.ServicePath("/home/user", "/opt/tools/bin/tmux", "", "/home/user/.local/bin/codex", "/opt/tools/bin/atcd", "/opt/lab/atc-tower")
	want := "/opt/tools/bin:/home/user/.local/bin:/opt/lab:/home/user/.local/share/mise/shims:/opt/homebrew/bin:/usr/local/bin:" +
		"/home/linuxbrew/.linuxbrew/bin:/usr/bin:/bin:/usr/sbin:/sbin"
	if got != want {
		t.Errorf("PATH\n%s\nwant\n%s", got, want)
	}
}

// The unit runs the binary by the path it was started as: a mise shim or a Homebrew link stays.
func TestTheBinaryIsThePathItWasStartedAsWithItsLinks(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "installs", "atcd")
	shim := filepath.Join(dir, "shims", "atcd")
	for _, d := range []string{filepath.Dir(target), filepath.Dir(shim)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(target, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, shim); err != nil {
		t.Fatal(err)
	}
	if got, err := setup.Executable(shim); err != nil || got != shim {
		t.Errorf("by its path: %q, %v", got, err)
	}
	t.Chdir(filepath.Dir(shim))
	if got, err := setup.Executable("./atcd"); err != nil || got != shim {
		t.Errorf("by a relative path: %q, %v", got, err)
	}
	t.Setenv("PATH", filepath.Dir(shim))
	if got, err := setup.Executable("atcd"); err != nil || got != shim {
		t.Errorf("by its name on PATH: %q, %v", got, err)
	}
	if got, err := setup.Beside(shim, "atcd"); err != nil || got != shim {
		t.Errorf("beside: %q, %v", got, err)
	}
	if _, err := setup.Beside(shim, "lab-nothing"); setup.Code(err) != setup.ExitFailure {
		t.Errorf("a binary found nowhere: %v", err)
	}
}

// Setup links lab to atc beside the binaries, once, and only where atc is (deployment.md, "Renamed from Lab Console").
func TestLabIsLinkedToAtc(t *testing.T) {
	dir := t.TempDir()
	self := filepath.Join(dir, "atcd")
	if said := setup.LinkLab(self); said != "" {
		t.Errorf("no atc, yet %q", said)
	}
	if err := os.WriteFile(filepath.Join(dir, "atc"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if said := setup.LinkLab(self); !strings.Contains(said, "linked "+filepath.Join(dir, "lab")) {
		t.Errorf("said %q", said)
	}
	if target, err := os.Readlink(filepath.Join(dir, "lab")); err != nil || target != "atc" {
		t.Errorf("lab is %q, %v", target, err)
	}
	if said := setup.LinkLab(self); said != "" {
		t.Errorf("a second run said %q", said)
	}
}
