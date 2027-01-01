package setup_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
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

// A subtree whose root is a symbolic link, to a directory or to a file, is kept and named: RemoveTree never follows
// it, so a link left in the state directory costs the owner nothing it points to (X148).
func TestRemoveTreeKeepsALinkedRoot(t *testing.T) {
	for name, target := range map[string]func(t *testing.T, other string) string{
		"to a directory": func(t *testing.T, other string) string {
			touchFile(t, filepath.Join(other, "m1", "f"))
			return other
		},
		"to a file": func(_ *testing.T, other string) string { return filepath.Join(other, "notes.txt") },
	} {
		t.Run(name, func(t *testing.T) {
			other := t.TempDir()
			notes := filepath.Join(other, "notes.txt")
			touchFile(t, notes)
			to := target(t, other)
			before := walk(t, other)
			link := filepath.Join(t.TempDir(), "attachments")
			if err := os.Symlink(to, link); err != nil {
				t.Fatal(err)
			}
			kept, err := setup.RemoveTree(link, 2)
			if err != nil {
				t.Fatal(err)
			}
			if want := []string{link}; !slices.Equal(kept, want) {
				t.Errorf("kept %v, want %v", kept, want)
			}
			if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Errorf("the link is gone: %v", err)
			}
			if after := walk(t, other); !slices.Equal(after, before) {
				t.Errorf("the link's target holds %v, it held %v", after, before)
			}
		})
	}
}

// A link below the root, where a file or a directory of the program would be, is removed as the entry it is: what it
// points to stays.
func TestRemoveTreeUnlinksLinksBelowTheRoot(t *testing.T) {
	other := t.TempDir()
	touchFile(t, filepath.Join(other, "notes.txt"))
	touchFile(t, filepath.Join(other, "sub", "f"))
	dir := filepath.Join(t.TempDir(), "attachments")
	touchFile(t, filepath.Join(dir, "m1", "f"))
	for link, target := range map[string]string{
		"to-dir":         other,
		"to-file":        filepath.Join(other, "notes.txt"),
		"m1/to-dir":      filepath.Join(other, "sub"),
		"m1/to-file":     filepath.Join(other, "sub", "f"),
		"m1/to-dangling": filepath.Join(other, "missing"),
	} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	kept, err := setup.RemoveTree(dir, 2)
	if err != nil || len(kept) != 0 {
		t.Fatalf("%v, %v", kept, err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Error("the emptied directory stays")
	}
	if left := walk(t, other); !slices.Equal(left, []string{"notes.txt", "sub", "sub/f"}) {
		t.Errorf("the links' targets hold %v", left)
	}
}

// Teardown names a linked root it kept.
func TestReportNamesALinkedRootItKept(t *testing.T) {
	other := t.TempDir()
	touchFile(t, filepath.Join(other, "notes.txt"))
	link := filepath.Join(t.TempDir(), "attachments")
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr strings.Builder
	setup.NewReport(&stdout, &stderr, "atcd: teardown").RemoveTree(link, 2)
	if want := "kept " + link + ", which setup did not expect there\n"; stdout.String() != want || stderr.Len() != 0 {
		t.Errorf("the report said %q and %q, want %q", stdout.String(), stderr.String(), want)
	}
	if _, err := os.Stat(filepath.Join(other, "notes.txt")); err != nil {
		t.Errorf("teardown removed a file through the link: %v", err)
	}
}

func touchFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}
