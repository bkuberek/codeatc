package terminal

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestReadCodexRoots(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config.toml")
	write := func(text string) {
		if err := os.WriteFile(config, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`model = "x" # a comment
[sandbox_workspace_write]
writable_roots = [
  "/home/user/development", # the workspaces
  '/home/user/.cache',
  "/home/user/a \"quoted\" dir",
]
exclude_slash_tmp = true
network_access = true

[projects."/home/user/development"]
trust_level = "trusted"
`)
	got, err := readCodexRoots(config)
	if err != nil || !slices.Equal(got.roots, []string{"/home/user/development", "/home/user/.cache", `/home/user/a "quoted" dir`}) || !got.excludeSlashTmp || got.excludeTmpdir {
		t.Fatalf("roots = %+v, %v", got, err)
	}
	write("sandbox_workspace_write.writable_roots = [\"/srv\"]\nsandbox_workspace_write.exclude_tmpdir_env_var = true\n")
	if got, err = readCodexRoots(config); err != nil || !slices.Equal(got.roots, []string{"/srv"}) || !got.excludeTmpdir {
		t.Fatalf("dotted roots = %+v, %v", got, err)
	}
	write("[sandbox_workspace_write]\nwritable_roots = \"/srv\"\n")
	if _, err = readCodexRoots(config); err == nil {
		t.Error("a root that is no array was read")
	}
	if got, err := readCodexRoots(filepath.Join(dir, "none.toml")); err != nil || len(got.roots) != 0 {
		t.Errorf("a missing config = %+v, %v", got, err)
	}
}

// A read folder below one of Codex's writable roots drops that root for the process, /tmp and $TMPDIR are excluded
// when they hold one, an unreadable config drops every root, and a read folder inside the working directory or a
// writable directory is a warning, since no sandbox setting can keep it.
func TestCodexReadOnlyFolders(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(config, []byte("[sandbox_workspace_write]\nwritable_roots = [\"/home/user/development\", \"/home/user/.cache\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	args, warnings := codexReadOnlyFolders(config, "/var/tmp/u", "/home/user/development/.worktrees/p/r/lane", nil, []string{"/home/user/development/notes"})
	if !slices.Equal(args, []string{"-c", `sandbox_workspace_write.writable_roots=["/home/user/.cache"]`}) || len(warnings) != 0 {
		t.Errorf("args %q, warnings %q", args, warnings)
	}
	// Read folders arrive as real paths: /tmp is /private/tmp on macOS.
	tmp, err := filepath.EvalSymlinks("/tmp")
	if err != nil {
		t.Fatal(err)
	}
	args, _ = codexReadOnlyFolders(config, "/var/tmp/u", "/w", nil, []string{filepath.Join(tmp, "notes"), "/var/tmp/u/kb"})
	if !slices.Equal(args, []string{"-c", "sandbox_workspace_write.exclude_slash_tmp=true", "-c", "sandbox_workspace_write.exclude_tmpdir_env_var=true"}) {
		t.Errorf("tmp args %q", args)
	}
	if args, _ = codexReadOnlyFolders(config, "", "/w", nil, []string{"/srv/notes"}); len(args) != 0 {
		t.Errorf("a folder below no root narrowed %q", args)
	}
	if err := os.WriteFile(config, []byte("[sandbox_workspace_write]\nwritable_roots = [\"/a\" \"/b\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if args, _ = codexReadOnlyFolders(config, "", "/w", nil, []string{"/srv/notes"}); !slices.Equal(args, []string{"-c", "sandbox_workspace_write.writable_roots=[]"}) {
		t.Errorf("an unreadable config = %q", args)
	}
	_, warnings = codexReadOnlyFolders(filepath.Join(dir, "none"), "", "/w", []string{"/kb"}, []string{"/w/notes", "/kb/x"})
	if !slices.Equal(warnings, []string{protocol.WarningReadFolderWritable}) {
		t.Errorf("warnings %q", warnings)
	}
	if args, warnings = codexReadOnlyFolders(config, "", "/w", nil, nil); args != nil || warnings != nil {
		t.Error("no read folder narrowed something")
	}
}
