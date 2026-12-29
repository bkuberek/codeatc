package browse_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
	"github.com/bkuberek/codeatc/internal/daemon/browse"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// linkedWorktrees is a checkout with worktrees that real Git added below links: the worktree root dir/trees and an
// older root dir/old, each a link to its real directory, as a home or /tmp is on some machines. Git records each
// worktree by its real path. It returns the checkout and the worktree paths as the console placed them.
func linkedWorktrees(t *testing.T) (dir, checkout string, placed map[string]string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir = t.TempDir()
	checkout = filepath.Join(dir, "checkout")
	write(t, filepath.Join(checkout, "README.md"), "# Demo\n")
	git(t, checkout, "init", "-q")
	git(t, checkout, "add", ".")
	git(t, checkout, "commit", "-q", "-m", "init")
	for _, name := range []string{"trees", "old"} {
		target := filepath.Join(dir, "real-"+name)
		if err := os.MkdirAll(target, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	placed = map[string]string{
		"01CURRENT": filepath.Join(dir, "trees", "demo", "repo", "01CURRENT"),
		"01LANE":    filepath.Join(dir, "old", "demo", "repo", "01LANE"),
		"01SIBLING": filepath.Join(dir, "old", "demo", "repo", "01SIBLING"),
	}
	for name, p := range placed {
		git(t, checkout, "worktree", "add", "-q", "-b", strings.ToLower(name), p)
		write(t, filepath.Join(p, "notes.md"), "# "+name+"\n")
	}
	recorded, err := os.ReadFile(filepath.Join(checkout, ".git", "worktrees", "01LANE", "gitdir"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(recorded)); got == filepath.Join(placed["01LANE"], ".git") {
		t.Fatalf("git recorded the path as the console placed it, %s, not its real path", got)
	}
	return dir, checkout, placed
}

// worktreeNames are the names of the worktrees the project's checkout lists.
func worktreeNames(t *testing.T, p browse.Project) []string {
	t.Helper()
	roots := p.Roots()
	if len(roots) != 1 || roots[0].Slug != "repo" || !roots[0].Exists {
		t.Fatalf("roots = %+v", roots)
	}
	var names []string
	for _, w := range roots[0].Worktrees {
		names = append(names, w.Name)
	}
	slices.Sort(names)
	return names
}

func linkedProject(dir, checkout, root string, lanes ...string) browse.Project {
	ref := protocol.ProjectRef{
		ID: protocol.NewULID(), Slug: "demo", Repositories: []protocol.RepositoryRef{{Slug: "repo", CheckoutPath: checkout}},
		WorktreePaths: lanes,
	}
	return browse.Project{
		ID: ref.ID, Registry: func() []protocol.ProjectRef { return []protocol.ProjectRef{ref} },
		Rules: attachpath.Rules{Home: dir, GOOS: runtime.GOOS}, WorktreeRoot: func() string { return root },
	}
}

// The project's worktrees below a linked root, and a persisted lane below a linked older root, are listed and read
// although Git names them by their real paths; an unrecorded sibling of the lane is not.
func TestRealGitWorktreesBelowALinkedRoot(t *testing.T) {
	dir, checkout, placed := linkedWorktrees(t)
	p := linkedProject(dir, checkout, filepath.Join(dir, "trees"), placed["01LANE"])
	if got, want := worktreeNames(t, p), []string{"01CURRENT", "01LANE"}; !slices.Equal(got, want) {
		t.Fatalf("worktrees = %v, want %v", got, want)
	}
	conn := relay(t, p)
	for _, name := range []string{"01CURRENT", "01LANE"} {
		ask(t, conn, protocol.NewList("l-"+name, "repo", name, "", ""))
		if list, ok := next(t, conn).(protocol.ListResult); !ok || len(list.Entries) != 2 {
			t.Errorf("the listing of %s = %+v", name, list)
		}
	}
	ask(t, conn, protocol.NewList("sibling", "repo", "01SIBLING", "", ""))
	if got, ok := next(t, conn).(protocol.ErrorFrame); !ok || got.Code != protocol.FilesErrRootMissing {
		t.Errorf("the unrecorded sibling = %+v", got)
	}
}

// With no worktree root, as the console sends while the machine's root is refused, the project's directory below the
// root grants nothing: only the persisted lanes are listed.
func TestNoWorktreeRootListsOnlyPersistedLanes(t *testing.T) {
	dir, checkout, placed := linkedWorktrees(t)
	p := linkedProject(dir, checkout, "", placed["01LANE"])
	if got, want := worktreeNames(t, p), []string{"01LANE"}; !slices.Equal(got, want) {
		t.Fatalf("worktrees = %v, want %v", got, want)
	}
	conn := relay(t, p)
	ask(t, conn, protocol.NewList("current", "repo", "01CURRENT", "", ""))
	if got, ok := next(t, conn).(protocol.ErrorFrame); !ok || got.Code != protocol.FilesErrRootMissing {
		t.Errorf("a worktree below the project's directory with no root = %+v", got)
	}
}
