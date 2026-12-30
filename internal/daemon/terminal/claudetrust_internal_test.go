package terminal

import (
	"os"
	"path/filepath"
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
	worktreeDialog, ok := tmux.ReadFirstRun(string(raw))
	if !ok {
		t.Fatal("the capture is not a trust dialog")
	}
	root := "/tmp/claude-1000/s/796384780021/scratchpad/x19/repos/"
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
		if got := namesOwnDirectory(protocol.LaunchItem{Mode: c.mode}, c.ws, worktreeDialog); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
