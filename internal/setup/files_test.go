package setup_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bkuberek/codeatc/internal/setup"
)

func TestTheMarkerIsOnOneOfTheFirstTwoLines(t *testing.T) {
	dir := t.TempDir()
	for name, tt := range map[string]struct {
		content string
		owned   bool
	}{
		"first line":  {"# " + marker + "\n[Unit]\n", true},
		"second line": {"<?xml version=\"1.0\"?>\n<!-- " + marker + " -->\n", true},
		"third line":  {"a\nb\n# " + marker + "\n", false},
		"another one": {"# Written by atcd setup\n", false},
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(tt.content), 0o600); err != nil {
			t.Fatal(err)
		}
		exists, owned, err := setup.Owned(path, marker)
		if err != nil || !exists || owned != tt.owned {
			t.Errorf("%s: exists %v, owned %v, %v", name, exists, owned, err)
		}
	}
	if exists, _, err := setup.Owned(filepath.Join(dir, "none"), marker); exists || err != nil {
		t.Errorf("a missing file: %v, %v", exists, err)
	}
}

// RemoveTree goes no deeper than the program that made the files, so a directory set to a wrong path loses nothing
// else.
func TestRemoveTreeRemovesFilesOnlyToItsDepth(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "attachments")
	for _, file := range []string{"a", "m1/f", "m1/g", "m2/f", "deep/x/y"} {
		path := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	kept, err := setup.RemoveTree(dir, 2)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{filepath.Join(dir, "deep", "x")}; !slices.Equal(kept, want) {
		t.Errorf("kept %v, want %v", kept, want)
	}
	left := walk(t, dir)
	if want := []string{"deep", "deep/x", "deep/x/y"}; !slices.Equal(left, want) {
		t.Errorf("left %v, want %v", left, want)
	}
	if err := os.RemoveAll(filepath.Join(dir, "deep")); err != nil {
		t.Fatal(err)
	}
	if kept, err := setup.RemoveTree(dir, 2); err != nil || len(kept) != 0 {
		t.Fatalf("%v, %v", kept, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("the emptied directory stays")
	}
}

func walk(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if rel, _ := filepath.Rel(dir, path); rel != "." {
			out = append(out, rel)
		}
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return out
}
