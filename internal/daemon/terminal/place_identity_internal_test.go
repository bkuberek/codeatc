package terminal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/testos"
)

// macHome is a home with ~/.ssh on macOS, its links resolved, and the spelling of ~/.ssh through the Data volume's
// firmlink (/System/Volumes/Data/<path> is /<path>), which EvalSymlinks leaves alone.
func macHome(t *testing.T) (home, dataSSH string) {
	t.Helper()
	testos.Only(t, "darwin")
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ssh := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(filepath.Join(ssh, "inner"), 0o700); err != nil {
		t.Fatal(err)
	}
	dataSSH = filepath.Join("/System/Volumes/Data", ssh)
	a, errA := os.Stat(dataSSH)
	b, errB := os.Stat(ssh)
	if errA != nil || errB != nil || !os.SameFile(a, b) {
		t.Skipf("no Data volume alias here: %v %v", errA, errB)
	}
	return home, dataSSH
}

// terminal.md, "Launch options", Where the paths may point: an extra directory or a folder that is ~/.ssh under
// another name, through the Data volume's firmlink or spelled with "ß" on a case-insensitive APFS volume, fails the
// launch with add_dir_refused.
func TestLaunchPlacesUnderAnotherNameOfARefusedDirectoryAreRefused(t *testing.T) {
	home, dataSSH := macHome(t)
	if err := os.MkdirAll(filepath.Join(home, ".local", "state", "atcd"), 0o700); err != nil {
		t.Fatal(err)
	}
	spellings := []string{dataSSH, filepath.Join(dataSSH, "inner")}
	if sharp := filepath.Join(home, ".\u00dfh"); sameFile(sharp, filepath.Join(home, ".ssh")) {
		spellings = append(spellings, sharp, filepath.Join(home, ".local", "\ufb06ate", "atcd"))
	} else {
		t.Log("the volume does not fold ß, so only the Data volume spelling is checked")
	}
	h := &Handler{cfg: Config{Home: home}}
	for _, dir := range spellings {
		if _, failed := h.resolveAddDirs(protocol.LaunchItem{AddDirs: []string{dir}}); failed == nil || failed.code != protocol.LaunchAddDirRefused {
			t.Errorf("add_dirs %s: %+v, want add_dir_refused", dir, failed)
		}
		item := protocol.LaunchItem{Folders: []protocol.FolderRef{{Slug: "keys", Path: dir}}}
		if _, _, _, failed := h.resolveFolders(item); failed == nil || failed.code != protocol.LaunchAddDirRefused {
			t.Errorf("folder %s: %+v, want add_dir_refused", dir, failed)
		}
		item = protocol.LaunchItem{Folder: &protocol.FolderRef{Slug: "keys", Path: dir}}
		if _, _, _, failed := h.resolveFolders(item); failed == nil || failed.code != protocol.LaunchAddDirRefused {
			t.Errorf("working folder %s: %+v, want add_dir_refused", dir, failed)
		}
	}
	if _, failed := h.resolveAddDirs(protocol.LaunchItem{AddDirs: []string{filepath.Join("/System/Volumes/Data", home)}}); failed == nil {
		t.Error("add_dirs: the home through the Data volume is not refused")
	}
}

// terminal.md, "Worktrees": a worktree whose path lies in a refused directory under another name is never added.
func TestAWorktreeInAnotherNameOfARefusedDirectoryIsRefused(t *testing.T) {
	home, dataSSH := macHome(t)
	h := &Handler{cfg: Config{Home: home}}
	path := filepath.Join(dataSSH, "trees", "demo", "lane")
	item := protocol.LaunchItem{Worktree: &protocol.WorktreeSpec{Path: path, Branch: "lane", BaseRef: "origin/main"}}
	_, failed := h.prepareWorktree(context.Background(), item, nil, workspace{checkout: filepath.Join(home, "development", "demo")})
	if failed == nil || failed.code != protocol.LaunchWorktreeFailed || !strings.Contains(failed.detail, "~/.ssh") {
		t.Fatalf("prepareWorktree(%s) = %+v, want worktree_failed naming ~/.ssh", path, failed)
	}
	if _, err := os.Stat(filepath.Join(home, ".ssh", "trees")); err == nil {
		t.Error("the worktree's parent was made inside ~/.ssh")
	}
}

func sameFile(a, b string) bool {
	x, errA := os.Stat(a)
	y, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(x, y)
}
