package checkout_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/checkout"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// remoteWith is a bare repository at <dir>/<name>.git whose one commit holds the files.
func remoteWith(t *testing.T, g checkout.Git, name string, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	work, remote := filepath.Join(root, "work"), filepath.Join(root, "example", name+".git")
	run(t, g, root, "init", "-q", "-b", "main", work)
	for file, body := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(work, file)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(work, file), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run(t, g, work, "add", ".")
	run(t, g, work, "commit", "-q", "-m", "first")
	run(t, g, root, "clone", "-q", "--bare", work, remote)
	return remote
}

// failingGit is a git that writes into the directory it was asked to clone into and then fails, as a clone cut off
// half way does.
func failingGit(t *testing.T) checkout.Git {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\nfor a; do t=\"$a\"; done\nmkdir -p \"$t/partial\" && echo x > \"$t/partial/file\"\necho 'fatal: the remote hung up' >&2\nexit 128\n"
	path := filepath.Join(dir, "git")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	g := gitEnv(t)
	g.Path = path
	return g
}

// leftovers lists the clone's own directories beside path that it left.
func leftovers(t *testing.T, path string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "."+filepath.Base(path)+".clone-") {
			out = append(out, e.Name())
		}
	}
	return out
}

// A workspace and a repository checked out inside it: the inner checkout is never removed, whatever happens to the
// outer clone, and the outer clone goes around it.
func TestACloneAroundANestedCheckout(t *testing.T) {
	g := gitEnv(t)
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	ctx := context.Background()
	docsRemote := remoteWith(t, g, "acme-docs", map[string]string{"README.md": "docs\n"})
	workspaceRemote := remoteWith(t, g, "acme", map[string]string{"README.md": "workspace\n", ".gitignore": "/docs/\n"})
	dir := t.TempDir()
	workspace := filepath.Join(dir, "development", "acme")
	docs := filepath.Join(workspace, "docs")
	nested := []string{workspace, docs}

	// The inner checkout first: the outer path now holds it, and nothing else.
	if err := checkout.Clone(ctx, g, docsRemote, docs, nested, nil); err != nil {
		t.Fatal(err)
	}
	if got := checkout.Check(ctx, g, workspaceRemote, workspace, nested); got != protocol.CheckoutMissing {
		t.Fatalf("a workspace that holds only a registry checkout = %s, want missing", got)
	}
	if got := checkout.Check(ctx, g, workspaceRemote, workspace, nil); got != protocol.CheckoutNotRepository {
		t.Fatalf("a directory that holds a checkout the registry does not name = %s, want not_repository", got)
	}

	// A clone of the outer repository that fails half way removes only its own directory.
	var failure *checkout.Failure
	if err := checkout.Clone(ctx, failingGit(t), workspaceRemote, workspace, nested, nil); !errors.As(err, &failure) || failure.Reason != protocol.CloneReasonGitFailed {
		t.Fatalf("a failing clone = %v", err)
	}
	if !strings.Contains(failure.Message, "the remote hung up") {
		t.Errorf("failure message %q", failure.Message)
	}
	if got := checkout.Check(ctx, g, docsRemote, docs, nested); got != protocol.CheckoutReady {
		t.Fatalf("the inner checkout after a failed outer clone = %s", got)
	}
	if left := leftovers(t, workspace); len(left) != 0 {
		t.Fatalf("a failed clone left %v", left)
	}
	if _, err := os.Stat(filepath.Join(workspace, "partial")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a failed clone wrote into the workspace: %v", err)
	}

	// A path the registry does not name is no room for a clone.
	var refusal *checkout.Refusal
	if err := checkout.Clone(ctx, g, workspaceRemote, workspace, nil, nil); !errors.As(err, &refusal) || refusal.Reason != protocol.CloneReasonExists {
		t.Fatalf("a clone into a directory with a checkout of its own = %v", err)
	}

	// The outer clone goes around the inner checkout.
	if err := checkout.Clone(ctx, g, workspaceRemote, workspace, nested, nil); err != nil {
		t.Fatal(err)
	}
	if got := checkout.Check(ctx, g, workspaceRemote, workspace, nested); got != protocol.CheckoutReady {
		t.Fatalf("the workspace after its clone = %s", got)
	}
	if got := checkout.Check(ctx, g, docsRemote, docs, nested); got != protocol.CheckoutReady {
		t.Fatalf("the inner checkout after the outer clone = %s", got)
	}
	if left := leftovers(t, workspace); len(left) != 0 {
		t.Fatalf("a clone left %v", left)
	}
}

// A repository that holds a directory where a nested checkout already is: the clone refuses before it moves anything.
func TestACloneNeverMovesOverANestedCheckout(t *testing.T) {
	g := gitEnv(t)
	ctx := context.Background()
	docsRemote := remoteWith(t, g, "acme-docs", map[string]string{"README.md": "docs\n"})
	clash := remoteWith(t, g, "acme", map[string]string{"README.md": "workspace\n", "docs/notes.md": "mine\n"})
	workspace := filepath.Join(t.TempDir(), "acme")
	docs := filepath.Join(workspace, "docs")
	if err := checkout.Clone(ctx, g, docsRemote, docs, []string{docs}, nil); err != nil {
		t.Fatal(err)
	}
	var refusal *checkout.Refusal
	if err := checkout.Clone(ctx, g, clash, workspace, []string{workspace, docs}, nil); !errors.As(err, &refusal) || refusal.Reason != protocol.CloneReasonExists {
		t.Fatalf("a clone over a nested checkout = %v", err)
	}
	entries, err := os.ReadDir(workspace)
	if err != nil || len(entries) != 1 || entries[0].Name() != "docs" {
		t.Fatalf("the workspace after the refusal = %v, %v", entries, err)
	}
	if got := checkout.Check(ctx, g, docsRemote, docs, nil); got != protocol.CheckoutReady {
		t.Fatalf("the inner checkout after the refusal = %s", got)
	}
	if left := leftovers(t, workspace); len(left) != 0 {
		t.Fatalf("a refused clone left %v", left)
	}
}

// A link at the path: one to nothing is refused and kept; one to an empty directory is cloned through and stays a
// link.
func TestACloneAndLinks(t *testing.T) {
	g := gitEnv(t)
	ctx := context.Background()
	remote := remoteWith(t, g, "acme", map[string]string{"README.md": "acme\n"})
	dir := t.TempDir()
	dangling := filepath.Join(dir, "dangling")
	if err := os.Symlink(filepath.Join(dir, "nowhere"), dangling); err != nil {
		t.Fatal(err)
	}
	var refusal *checkout.Refusal
	if err := checkout.Clone(ctx, g, remote, dangling, nil, nil); !errors.As(err, &refusal) || refusal.Reason != protocol.CloneReasonExists {
		t.Fatalf("a clone onto a link to nothing = %v", err)
	}
	if info, err := os.Lstat(dangling); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the link to nothing after the refusal: %v, %v", info, err)
	}
	target, linked := filepath.Join(dir, "real"), filepath.Join(dir, "linked")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, linked); err != nil {
		t.Fatal(err)
	}
	if err := checkout.Clone(ctx, g, remote, linked, nil, nil); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(linked); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the link after the clone: %v, %v", info, err)
	}
	if got := checkout.Check(ctx, g, remote, target, nil); got != protocol.CheckoutReady {
		t.Fatalf("the directory behind the link = %s", got)
	}
}

// A clone holds its path and every path above and below it, through links.
func TestTheCloneLockCoversNestedPaths(t *testing.T) {
	dir := t.TempDir()
	workspace := filepath.Join(dir, "acme")
	if err := os.Mkdir(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(workspace, link); err != nil {
		t.Fatal(err)
	}
	unlock, ok := checkout.TryLock(workspace)
	if !ok {
		t.Fatal("TryLock")
	}
	for _, p := range []string{workspace, filepath.Join(workspace, "docs"), filepath.Join(link, "docs", "deeper"), dir, link + "/"} {
		if u, ok := checkout.TryLock(p); ok {
			u()
			t.Errorf("TryLock(%s) while %s is held", p, workspace)
		}
	}
	other, ok := checkout.TryLock(filepath.Join(dir, "acme-tools"))
	if !ok {
		t.Fatal("a sibling whose name starts the same is another path")
	}
	other()
	unlock()
	inner, ok := checkout.TryLock(filepath.Join(workspace, "docs"))
	if !ok {
		t.Fatal("TryLock after unlock")
	}
	if u, ok := checkout.TryLock(workspace); ok {
		u()
		t.Error("the workspace locked while a checkout inside it is held")
	}
	inner()
}
