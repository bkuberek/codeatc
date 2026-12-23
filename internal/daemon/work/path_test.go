package work

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func writeFile(t *testing.T, p, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A task-file item carries its file's path relative to the root, for the file browser's link (files.md, "Links").
func TestATaskFileItemNamesItsFile(t *testing.T) {
	checkout := t.TempDir()
	writeFile(t, filepath.Join(checkout, "odd", "tasks", "T1.md"), "# One\n\nStatus: ready\n")
	writeFile(t, filepath.Join(checkout, "docs", "ledger.md"), "## worker\n\n| Unit | State |\n|---|---|\n| **U1** First | ready |\n")
	env := Env{Rules: attachpath.Rules{GOOS: runtime.GOOS}}
	for _, c := range []struct {
		read protocol.WorkRead
		want string
	}{
		{protocol.WorkRead{Kind: protocol.TrackerFiles, Ref: "odd/tasks/*.md", CheckoutPath: checkout}, "odd/tasks/T1.md"},
		{protocol.WorkRead{Kind: protocol.TrackerFiles, Ref: "docs/ledger.md", Config: []byte(`{"layout":"table"}`), CheckoutPath: checkout}, "docs/ledger.md"},
	} {
		r, err := NewReader(c.read, env)
		if err != nil {
			t.Fatal(err)
		}
		snap, err := r.Snapshot(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		items := snap.frame(1).Items
		if len(items) != 1 || items[0].Path != c.want {
			t.Errorf("%s: items = %+v", c.read.Ref, items)
		}
	}
}
