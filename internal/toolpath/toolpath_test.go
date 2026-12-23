package toolpath

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func tool(t *testing.T, dir, name string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDirsTakeThePathFirstThenTheFallbacks(t *testing.T) {
	got := Dirs("/a/bin::relative:/a/bin", "/home/user")
	want := []string{"/a/bin", "/home/user/.local/share/mise/shims", "/home/user/.local/bin", "/opt/homebrew/bin", "/usr/local/bin",
		"/home/linuxbrew/.linuxbrew/bin", "/usr/bin", "/bin"}
	if !slices.Equal(got, want) {
		t.Fatalf("dirs = %v, want %v", got, want)
	}
}

func TestFindFallsBackWithAnEmptyPathAndLooksAgainAfterAFailure(t *testing.T) {
	home := t.TempDir()
	shims := filepath.Join(home, ".local", "share", "mise", "shims")
	dirs := Dirs("", home)
	var cache Cache
	if _, ok := cache.Find(dirs, "lab-test-tool"); ok {
		t.Fatal("found a tool that does not exist")
	}
	path := tool(t, shims, "lab-test-tool")
	if got, ok := cache.Find(dirs, "lab-test-tool"); !ok || got != path {
		t.Fatalf("Find = %q, %v; want %q (a miss must not be remembered)", got, ok, path)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	moved := tool(t, filepath.Join(home, ".local", "bin"), "lab-test-tool")
	if got, ok := cache.Find(dirs, "lab-test-tool"); !ok || got != moved {
		t.Fatalf("Find = %q, %v; want %q (a path that went away is looked for again)", got, ok, moved)
	}
}

func TestThePathWinsOverTheFallbacks(t *testing.T) {
	home, onPath := t.TempDir(), t.TempDir()
	tool(t, filepath.Join(home, ".local", "bin"), "lab-test-tool")
	want := tool(t, onPath, "lab-test-tool")
	if got, ok := Look(Dirs(onPath, home), "lab-test-tool"); !ok || got != want {
		t.Fatalf("Look = %q, %v; want %q", got, ok, want)
	}
}
