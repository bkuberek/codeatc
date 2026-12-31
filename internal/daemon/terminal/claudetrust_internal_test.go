package terminal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// Only a launch's own checkout or worktree is answered: a directory launch never is, even in the checkout, and a
// worktree dialog must name the checkout the worktree was added to.
func TestNamesOwnDirectory(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "tmux", "testdata", "first-run", "claude-2.1.353-trust-worktree.ansi"))
	if err != nil {
		t.Fatal(err)
	}
	// The guard reads the directories the dialog names, so they exist: the capture's root is a temporary directory.
	root := realTempDir(t) + "/"
	for _, name := range []string{"wt", "wt2", "repo", "other"} {
		if err := os.Mkdir(root+name, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	worktreeDialog, ok := tmux.ReadFirstRun(strings.ReplaceAll(string(raw), "/home/user/development/example/", root))
	if !ok {
		t.Fatal("the capture is not a trust dialog")
	}
	worktree := workspace{dir: root + "wt", checkout: root + "repo"}
	for _, c := range []struct {
		name string
		mode string
		ws   workspace
		want bool
	}{
		{"its own worktree", protocol.ModeWorktree, worktree, true},
		{"a directory launch there", protocol.ModeDirectory, worktree, false},
		{"a worktree of another checkout", protocol.ModeWorktree, workspace{dir: root + "wt", checkout: root + "other"}, false},
		{"another worktree", protocol.ModeWorktree, workspace{dir: root + "wt2", checkout: root + "repo"}, false},
		{"a checkout launch", protocol.ModeCheckout, worktree, false},
	} {
		if got := namesOwnDirectory(context.Background(), protocol.LaunchItem{Mode: c.mode}, c.ws, worktreeDialog); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// trustScreen is Claude Code's "Trust this folder?" dialog naming path, as the plain capture draws it.
func trustScreen(t *testing.T, path string) tmux.FirstRun {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "tmux", "testdata", "first-run", "claude-2.1.353-trust-plain.ansi"))
	if err != nil {
		t.Fatal(err)
	}
	screen := strings.Replace(string(raw), "/home/user/development/example/plain", path, 1)
	if screen == string(raw) {
		t.Fatal("the capture's path was not found")
	}
	d, ok := tmux.ReadFirstRun(screen)
	if !ok {
		t.Fatal("the screen is not a trust dialog")
	}
	return d
}

// Claude Code shows its working directory with its symbolic links resolved. A checkout reached through a link is
// answered when the dialog names where the link leads; a dialog naming the link of a checkout that is not one, or
// the target of a link that leads to another directory, is not.
func TestNamesOwnDirectoryThroughSymlinks(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target, other := filepath.Join(base, "repo"), filepath.Join(base, "other")
	for _, dir := range []string{target, other} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link, away := filepath.Join(base, "link"), filepath.Join(base, "away")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, away); err != nil {
		t.Fatal(err)
	}
	checkout := func(dir string) (protocol.LaunchItem, workspace) {
		return protocol.LaunchItem{Mode: protocol.ModeCheckout}, workspace{dir: dir, checkout: dir}
	}
	for _, c := range []struct {
		name, dir, named string
		want             bool
	}{
		{"a checkout reached through a link, named resolved", link, target, true},
		{"a checkout reached through a link, named as the link", link, link, true},
		{"a real checkout, named as a link to it", target, link, false},
		{"a link to another directory, named resolved", away, target, false},
		{"a link, named as its parent", link, base, false},
	} {
		item, ws := checkout(c.dir)
		if got := namesOwnDirectory(context.Background(), item, ws, trustScreen(t, c.named)); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
