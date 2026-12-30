package terminal

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestScopedAddDirsRefuseSymlinkEscape(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "trees", "demo")
	outside := filepath.Join(home, "elsewhere")
	for _, dir := range []string{root, outside} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	h := &Handler{cfg: Config{Home: home}}
	item := protocol.LaunchItem{AddDirs: []string{link}, AddDirRoots: []string{root}}
	if _, failure := h.resolveAddDirs(item); failure == nil {
		t.Fatal("accepted symlink outside project root")
	}
	item.AddDirs = []string{root}
	if _, failure := h.resolveAddDirs(item); failure != nil {
		t.Fatal(failure)
	}
	oldLane := filepath.Join(home, "old", "demo", "lane")
	sibling := filepath.Join(home, "old", "demo", "sibling")
	for _, dir := range []string{oldLane, sibling} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	item.AddDirRoots = []string{root, oldLane}
	item.AddDirs = []string{oldLane}
	if _, failure := h.resolveAddDirs(item); failure != nil {
		t.Fatal(failure)
	}
	item.AddDirs = []string{sibling}
	if _, failure := h.resolveAddDirs(item); failure == nil {
		t.Fatal("accepted sibling of persisted old lane")
	}
}
