package watch_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/watch"
)

// A directory that does not exist yet, such as ~/.codex on a machine without Codex, is polled until it
// appears, and that is not a degraded watcher.
func TestAMissingDirectoryIsPolledWithoutDegrading(t *testing.T) {
	root := t.TempDir()
	present := filepath.Join(root, "present")
	missing := filepath.Join(root, "missing")
	if err := os.Mkdir(present, 0o700); err != nil {
		t.Fatal(err)
	}
	w, err := watch.New([]watch.Dir{{Path: present, Entries: true}, {Path: missing, Entries: true}}, tick)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if w.Degraded() {
		t.Fatal("a missing directory degraded the watcher")
	}

	if err := os.Mkdir(missing, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(missing, "a.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case <-w.Signal():
			for _, path := range w.Drain() {
				if path == missing {
					return
				}
			}
		case <-deadline:
			t.Fatal("the directory that appeared was never reported")
		}
	}
}
