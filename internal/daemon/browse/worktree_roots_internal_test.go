package browse

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestConfiguredRootsKeepOnlyRecordedOldWorktrees(t *testing.T) {
	home := t.TempDir()
	checkout := filepath.Join(home, "checkout")
	root := filepath.Join(home, "new")
	old := filepath.Join(home, "old", "demo", "repo")
	write := func(name, value string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	add := func(name, dir string) {
		admin := filepath.Join(checkout, ".git", "worktrees", name)
		write(filepath.Join(admin, "gitdir"), filepath.Join(dir, ".git"))
		write(filepath.Join(dir, ".git"), "gitdir: "+admin)
	}
	lane := filepath.Join(old, "lane")
	add("lane", lane)
	add("sibling", filepath.Join(old, "sibling"))
	add("current", filepath.Join(root, "demo", "repo", "current"))
	outside := filepath.Join(home, "outside")
	add("escape", outside)
	link := filepath.Join(root, "demo", "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(checkout, ".git", "worktrees", "escape", "gitdir"), filepath.Join(link, ".git"))
	ref := protocol.ProjectRef{ID: "project", Slug: "demo", CheckoutPath: checkout, WorktreePaths: []string{lane}}
	p := Project{ID: ref.ID, Registry: func() []protocol.ProjectRef { return []protocol.ProjectRef{ref} }, WorktreeRoot: func() string { return root }}
	got := p.worktrees(ref, checkout)
	if len(got) != 2 {
		t.Fatalf("allowed worktrees = %+v", got)
	}
	if _, err := p.reader("demo", "lane"); err != nil {
		t.Fatalf("old lane inaccessible: %v", err)
	}
	for _, name := range []string{"sibling", "escape"} {
		if _, err := p.reader("demo", name); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}
