package checkout_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/bkuberek/codeatc/internal/checkout"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// security.md, "Guardrails for agents" (Cloning): atcd clones "never into a path that holds anything but an empty
// directory or other registry checkouts nested in it"; terminal.md: a directory with files of its own is refused. A
// directory that leads to a nested checkout may hold that checkout and the directories that lead to it, nothing else.
func TestAFileBesideANestedCheckoutIsNoCloneRoom(t *testing.T) {
	g := gitEnv(t)
	remote := bareRemote(t, g)
	path := filepath.Join(t.TempDir(), "development", "acme")
	nested := filepath.Join(path, "parts", "docs")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	stranger := filepath.Join(path, "parts", "notes.txt")
	if err := os.WriteFile(stranger, []byte("not the repository's\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	registry := []string{path, nested}

	if room, err := checkout.Placeholder(path, registry); err != nil || room {
		t.Errorf("Placeholder(%s) = %v, %v: it holds parts/notes.txt, a file of its own", path, room, err)
	}
	if state := checkout.Check(context.Background(), g, remote, path, registry); state != protocol.CheckoutNotRepository {
		t.Errorf("Check = %s, want %s", state, protocol.CheckoutNotRepository)
	}
	if err := checkout.Clone(context.Background(), g, remote, path, registry, nil); err == nil {
		t.Errorf("the clone went into %s, around parts/notes.txt", path)
	}
	if _, err := os.Stat(filepath.Join(path, ".git")); err == nil {
		t.Errorf("%s holds a clone, with parts/notes.txt inside its work tree", path)
	}
}

// The directories that lead to a nested checkout, and the checkout's own files, are still clone room, however deep.
func TestDirectoriesLeadingToNestedCheckoutsAreCloneRoom(t *testing.T) {
	path := filepath.Join(t.TempDir(), "development", "acme")
	nested := filepath.Join(path, "parts", "more", "docs")
	empty := filepath.Join(path, "parts", "empty")
	for _, d := range []string{nested, empty} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(nested, "README.md"), []byte("docs\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	room, err := checkout.Placeholder(path, []string{path, nested})
	if err != nil || room {
		t.Errorf("Placeholder with an empty side directory = %v, %v; want false: parts/empty leads to no checkout", room, err)
	}
	if err := os.Remove(empty); err != nil {
		t.Fatal(err)
	}
	if room, err := checkout.Placeholder(path, []string{path, nested}); err != nil || !room {
		t.Errorf("Placeholder = %v, %v; want true", room, err)
	}
}
