package work

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func resolvedPath(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Check reads what is at a folder's path from files: a plain folder, a Git checkout with its branch and its remote
// without the token, a worktree's .git file, a missing path, a file, and a link into a refused place.
func TestCheckFolder(t *testing.T) {
	home := resolvedPath(t, t.TempDir())
	plain := filepath.Join(home, "plain")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(home, "notes")
	write(t, filepath.Join(notes, ".git", "HEAD"), "ref: refs/heads/journal\n")
	write(t, filepath.Join(notes, ".git", "config"),
		"[core]\n\tbare = false\n[remote \"upstream\"]\n\turl = https://example.com/x.git\n[remote \"origin\"]\n\turl = https://x-access-token:ghp_secret@github.com/me/notes.git\n")
	linked := filepath.Join(home, "linked")
	write(t, filepath.Join(notes, ".git", "worktrees", "linked", "HEAD"), "0123456789abcdef0123456789abcdef01234567\n")
	write(t, filepath.Join(notes, ".git", "worktrees", "linked", "commondir"), "../..\n")
	write(t, filepath.Join(linked, ".git"), "gitdir: "+filepath.Join(notes, ".git", "worktrees", "linked")+"\n")
	file := filepath.Join(home, "file")
	write(t, file, "x")
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	keys := filepath.Join(home, "keys")
	if err := os.Symlink(filepath.Join(home, ".ssh"), keys); err != nil {
		t.Fatal(err)
	}

	got := CheckFolder(plain, home, "linux")
	if !got.Exists || !got.Dir || got.RealPath != plain || got.Refused != "" || got.Git != nil {
		t.Errorf("plain = %+v", got)
	}
	got = CheckFolder(notes, home, "linux")
	if got.Git == nil || got.Git.Branch != "journal" || got.Git.Remote != "https://github.com/me/notes.git" {
		t.Errorf("checkout = %+v %+v", got, got.Git)
	}
	if strings.Contains(got.Git.Remote, "ghp_secret") {
		t.Error("the token left atcd")
	}
	got = CheckFolder(linked, home, "linux")
	if got.Git == nil || got.Git.Branch != "" || got.Git.Remote != "https://github.com/me/notes.git" {
		t.Errorf("worktree = %+v %+v", got, got.Git)
	}
	if got = CheckFolder(filepath.Join(home, "gone"), home, "linux"); got.Exists || got.Dir {
		t.Errorf("missing = %+v", got)
	}
	if got = CheckFolder(file, home, "linux"); !got.Exists || got.Dir {
		t.Errorf("file = %+v", got)
	}
	got = CheckFolder(keys, home, "linux")
	if !strings.Contains(got.Refused, "~/.ssh") || got.Git != nil {
		t.Errorf("a link into ~/.ssh = %+v", got)
	}
	if got = CheckFolder(filepath.Join(home, "development", ".worktrees", "x"), home, "linux"); !strings.Contains(got.Refused, "worktree root") {
		t.Errorf("worktree root = %+v", got)
	}
	if err := CheckFolder(notes, home, "linux").Validate(); err != nil {
		t.Errorf("the frame does not validate: %v", err)
	}
}

func TestCheckFolderWithConfiguredWorktreeRoot(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "trees")
	target := filepath.Join(root, "demo")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "notes")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{target, link} {
		if got := CheckFolder(dir, home, "linux", root); !strings.Contains(got.Refused, "worktree root") {
			t.Fatalf("accepted configured root through %s: %+v", dir, got)
		}
	}
}
