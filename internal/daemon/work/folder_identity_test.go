package work

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bkuberek/codeatc/internal/testos"
)

// folders.md, "Paths": a folder that is ~/.ssh under another name, through the Data volume's firmlink on macOS
// (which EvalSymlinks leaves alone) or spelled with "ß" on a case-insensitive APFS volume, is refused, and its Git
// is never read.
func TestCheckFolderRefusesAnotherNameOfARefusedDirectory(t *testing.T) {
	testos.Only(t, "darwin")
	home := resolvedPath(t, t.TempDir())
	ssh := filepath.Join(home, ".ssh")
	write(t, filepath.Join(ssh, "inner", ".git", "HEAD"), "ref: refs/heads/main\n")
	data := filepath.Join("/System/Volumes/Data", ssh)
	if a, err := os.Stat(data); err != nil || !sameDir(t, a, ssh) {
		t.Skipf("no Data volume alias here: %v", err)
	}
	spellings := []string{data, filepath.Join(data, "inner")}
	if a, err := os.Stat(filepath.Join(home, ".\u00dfh")); err == nil && sameDir(t, a, ssh) {
		spellings = append(spellings, filepath.Join(home, ".\u00dfh", "inner"))
	}
	for _, p := range spellings {
		check := CheckFolder(p, home, "darwin")
		if check.Refused == "" || check.Git != nil {
			t.Errorf("CheckFolder(%s) = %+v, want refused with no Git", p, check)
		}
	}
}

func sameDir(t *testing.T, a os.FileInfo, b string) bool {
	t.Helper()
	y, err := os.Stat(b)
	return err == nil && os.SameFile(a, y)
}
