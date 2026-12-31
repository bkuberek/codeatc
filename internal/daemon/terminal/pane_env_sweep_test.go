package terminal_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Bind removes the pane environment files that a crash or an early close left behind, and leaves what a pane may
// still be about to read, and anything atcd did not make there.
func TestBindSweepsStalePaneEnvFiles(t *testing.T) {
	r := newRig(t, func(o *rigOptions) { o.noTmux = true; o.noBind = true })
	dir := filepath.Join(r.state, "pane-env")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-10 * time.Minute)
	write := func(name string, age time.Time) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("ATC_X='fake'\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, age, age); err != nil {
			t.Fatal(err)
		}
		return path
	}
	stale := write("env-stale", old)
	fresh := write("env-fresh", time.Now())
	foreign := write("notes.txt", old)
	subdir := filepath.Join(dir, "env-subdir")
	if err := os.Mkdir(subdir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(subdir, old, old); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(r.state, "outside")
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "env-link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}

	if err := r.handler.Bind(r.ctx, r.host); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(stale); !os.IsNotExist(err) {
		t.Errorf("the stale file was left: %v", err)
	}
	for _, path := range []string{fresh, foreign, subdir, link, outside} {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("%s was removed: %v", filepath.Base(path), err)
		}
	}
}

// A state directory with no pane environment directory binds without error.
func TestBindWithoutPaneEnvDirectory(t *testing.T) {
	r := newRig(t, func(o *rigOptions) { o.noTmux = true; o.noBind = true })
	if err := r.handler.Bind(r.ctx, r.host); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(r.state, "pane-env")); !os.IsNotExist(err) {
		t.Fatalf("Bind made the directory: %v", err)
	}
}
