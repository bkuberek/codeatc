package files_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
	"github.com/bkuberek/codeatc/internal/daemon/work/files"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// files.md, "Confinement" step 2 and "Security": no .git element; ".git never listed or read". On macOS the file
// system ignores case, so ".GIT" names the same directory as ".git".
func TestTheGitDirectoryInAnotherCaseIsNeverRead(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("case-insensitive file system only")
	}
	home := t.TempDir()
	root := filepath.Join(home, "development", "demo")
	write(t, filepath.Join(root, "README.md"), "# Demo\n")
	write(t, filepath.Join(root, ".git", "config"), "[remote \"origin\"]\n\turl = https://user:PLACEHOLDER@example.com/example/repo.git\n")
	if _, err := os.Stat(filepath.Join(root, ".GIT", "config")); err != nil {
		t.Skipf("file system is case-sensitive here: %v", err)
	}
	rules := attachpath.Rules{Home: home, StateDir: filepath.Join(home, ".local", "state", "atcd"), GOOS: runtime.GOOS}
	r, err := files.New(root, rules)
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := r.Open(".git/config", 1<<20); codeOf(err) != protocol.CodeInvalid {
		t.Fatalf(".git/config: %v", err)
	}
	for _, rel := range []string{".GIT/config", ".Git/config"} {
		if data, _, err := r.Open(rel, 1<<20); err == nil {
			t.Errorf("%s was read (%d bytes, holds the remote URL: %v)", rel, len(data), strings.Contains(string(data), "PLACEHOLDER@"))
		}
	}
	if entries, _, err := r.List(".GIT", ""); err == nil {
		t.Errorf(".GIT was listed: %v", entries)
	}
	entries, _, err := r.List("", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.EqualFold(e.Name, ".git") {
			t.Errorf("the root lists %s", e.Name)
		}
	}
	// The console-side shape check that the spec puts first refuses it too.
	if err := protocol.ValidBrowsePath(".GIT/config"); err == nil {
		t.Errorf("protocol.ValidBrowsePath accepts .GIT/config")
	}
}

// The same on every OS for the task files' reader: a glob or a table file through another spelling of .git.
func TestTheTaskFilesReaderRefusesGitInAnotherCase(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("case-insensitive file system only")
	}
	home := t.TempDir()
	root := filepath.Join(home, "development", "demo")
	write(t, filepath.Join(root, ".git", "notes.md"), "# Not a task\n")
	if _, err := os.Stat(filepath.Join(root, ".GIT", "notes.md")); err != nil {
		t.Skipf("file system is case-sensitive here: %v", err)
	}
	r, err := files.New(root, attachpath.Rules{Home: home, GOOS: runtime.GOOS})
	if err != nil {
		t.Fatal(err)
	}
	if entries, _, err := r.Glob(".GIT/*.md"); err != nil || len(entries) != 0 {
		t.Errorf("Glob(.GIT/*.md) = %v, %v; want nothing", entries, err)
	}
	if _, _, err := r.File(".GIT/notes.md"); err == nil {
		t.Errorf("File(.GIT/notes.md) was read")
	}
}
