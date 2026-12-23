package watch_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/watch"
)

const tick = 20 * time.Millisecond

// waitFor drains the watcher until it has seen every wanted directory, or fails after a while.
func waitFor(t *testing.T, w watch.Watcher, want ...string) {
	t.Helper()
	seen := map[string]bool{}
	deadline := time.After(5 * time.Second)
	missing := func() bool {
		for _, d := range want {
			if !seen[d] {
				return true
			}
		}
		return false
	}
	for missing() {
		select {
		case <-w.Signal():
			for _, d := range w.Drain() {
				seen[d] = true
			}
		case <-deadline:
			t.Fatalf("saw %v, want %v", seen, want)
		}
	}
}

func expectQuiet(t *testing.T, w watch.Watcher) {
	t.Helper()
	select {
	case <-w.Signal():
		t.Fatalf("a quiet directory reported %v", w.Drain())
	case <-time.After(10 * tick):
	}
}

func TestPollReportsAddedChangedAndRemovedFiles(t *testing.T) {
	dir := t.TempDir()
	w := watch.NewPoll([]watch.Dir{{Path: dir, Entries: true}}, tick)
	defer func() { _ = w.Close() }()
	expectQuiet(t, w)

	file := filepath.Join(dir, "207.json")
	if err := os.WriteFile(file, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, w, dir)

	// An update in place changes the size, which only an entries signature sees.
	if err := os.WriteFile(file, []byte(`{"status":"busy"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, w, dir)

	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	waitFor(t, w, dir)
	if w.Degraded() {
		t.Error("a poller that was asked for is not degraded")
	}
}

func TestPollOfADirectoryByItsOwnModTime(t *testing.T) {
	dir := t.TempDir()
	w := watch.NewPoll([]watch.Dir{{Path: dir}}, tick)
	defer func() { _ = w.Close() }()
	expectQuiet(t, w)
	if err := os.WriteFile(filepath.Join(dir, "a.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, w, dir)
}

func TestPollNoticesADirectoryThatAppears(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "later")
	w := watch.NewPoll([]watch.Dir{{Path: dir, Entries: true}}, tick)
	defer func() { _ = w.Close() }()
	expectQuiet(t, w)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	waitFor(t, w, dir)
}

func TestDrainForgetsWhatItReturned(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	w := watch.NewPoll([]watch.Dir{{Path: a, Entries: true}, {Path: b, Entries: true}}, tick)
	defer func() { _ = w.Close() }()
	for _, d := range []string{a, b} {
		if err := os.WriteFile(filepath.Join(d, "x"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, w, a, b)
	if left := w.Drain(); len(left) != 0 {
		t.Errorf("a second drain returned %v", left)
	}
}

func TestNewWatchesTheDirectories(t *testing.T) {
	dir := t.TempDir()
	later := filepath.Join(t.TempDir(), "later")
	w, err := watch.New([]watch.Dir{{Path: dir, Entries: true}, {Path: later}}, tick)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	if err := os.WriteFile(filepath.Join(dir, "207.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, w, dir)
	if err := os.Mkdir(later, 0o700); err != nil {
		t.Fatal(err)
	}
	waitFor(t, w, later)
}
