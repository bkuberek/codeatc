package terminal_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// folderDirs makes folders below the rig's home and returns their resolved paths.
func folderDirs(t *testing.T, r *rig, names ...string) []string {
	t.Helper()
	var out []string
	for _, name := range names {
		dir := filepath.Join(r.home, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, resolved)
	}
	return out
}

// Claude Code gets every folder as --add-dir, after the launch's add_dirs; it has no read-only directory, so a read
// folder is the prompt's rule.
func TestAClaudeLaunchGetsEveryFolder(t *testing.T) {
	r := newRig(t, fastStart())
	rp := r.newRepo("demo")
	extra := extraDirs(t, r, "sibling")
	folders := folderDirs(t, r, "notes", "journal")
	item := r.launchItem(rp, func(l *protocol.LaunchItem) {
		l.AddDirs, l.Prompt = extra, "read the notes"
		l.Folders = []protocol.FolderRef{{Slug: "notes", Path: folders[0]}, {Slug: "journal", Path: folders[1], Write: true}}
	})
	r.applyLaunch(item)
	bound := decode[protocol.ProviderSessionBound](t, r.waitEvent(protocol.EventSessionProviderSessionBound, 1))
	want := []string{"--add-dir", extra[0], folders[0], folders[1], "--session-id", bound.ProviderSessionID,
		"--name", item.Handle, "--remote-control", item.Handle, "--settings", `{"promptSuggestionEnabled":false}`, promptInstruction(r, item)}
	if rec := r.record(); !slices.Equal(rec.Args, want) {
		t.Errorf("the CLI ran with %q, want %q", rec.Args, want)
	}
}

// Codex gets --add-dir only for a folder the session may write, and the writable roots of its own config lose the
// ones that hold a read folder: it reads a read folder and cannot write it.
func TestACodexLaunchGetsOnlyTheFoldersItMayWrite(t *testing.T) {
	r, rp := codexRig(t, "none")
	folders := folderDirs(t, r, "notes", "journal")
	config := filepath.Join(r.home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(config), 0o700); err != nil {
		t.Fatal(err)
	}
	roots := "[sandbox_workspace_write]\nwritable_roots = [\"" + r.home + "\", \"/opt/cache\"]\nexclude_slash_tmp = true\nexclude_tmpdir_env_var = true\n"
	if err := os.WriteFile(config, []byte(roots), 0o600); err != nil {
		t.Fatal(err)
	}
	item := codexItem(r, rp, func(l *protocol.LaunchItem) {
		l.Prompt = "start"
		l.Folders = []protocol.FolderRef{{Slug: "notes", Path: folders[0]}, {Slug: "journal", Path: folders[1], Write: true}}
	})
	r.applyLaunch(item)
	r.waitEvent(protocol.EventSessionLaunchStarted, 1)
	want := []string{"--no-daemon", "--add-dir", folders[1], "-c", trustedTable(t, rp.checkout),
		"-c", `sandbox_workspace_write.writable_roots=["/opt/cache"]`, promptInstruction(r, item)}
	rec := r.record()
	if !slices.Equal(rec.Args, want) {
		t.Errorf("the CLI ran with %q, want %q", rec.Args, want)
	}
	if slices.Contains(rec.Args, folders[0]) {
		t.Error("a read folder was passed to Codex as --add-dir")
	}
}

// The writable roots of the read folders are narrowed for a mode that runs the workspace-write sandbox. A read-only
// sandbox writes nothing, and danger-full-access and bypass have no sandbox, so they get no sandbox_workspace_write
// argument.
func TestCodexWritableRootsFollowTheMode(t *testing.T) {
	for _, tc := range []struct {
		mode   string
		flags  []string
		narrow bool
	}{
		{"approve_for_me", []string{"--approve-for-me"}, true},
		{"workspace-write:on-request", []string{"--sandbox", "workspace-write", "--ask-for-approval", "on-request"}, true},
		{"read-only:never", []string{"--sandbox", "read-only", "--ask-for-approval", "never"}, false},
		{"danger-full-access:never", []string{"--sandbox", "danger-full-access", "--ask-for-approval", "never"}, false},
		{"bypass", []string{"--dangerously-bypass-approvals-and-sandbox"}, false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			r, rp := codexRig(t, "none")
			folders := folderDirs(t, r, "notes", "journal")
			config := filepath.Join(r.home, ".codex", "config.toml")
			if err := os.MkdirAll(filepath.Dir(config), 0o700); err != nil {
				t.Fatal(err)
			}
			roots := "[sandbox_workspace_write]\nwritable_roots = [\"" + r.home + "\", \"/opt/cache\"]\nexclude_slash_tmp = true\nexclude_tmpdir_env_var = true\n"
			if err := os.WriteFile(config, []byte(roots), 0o600); err != nil {
				t.Fatal(err)
			}
			item := codexItem(r, rp, func(l *protocol.LaunchItem) {
				l.PermissionMode, l.Prompt = tc.mode, "start"
				l.Folders = []protocol.FolderRef{{Slug: "notes", Path: folders[0]}, {Slug: "journal", Path: folders[1], Write: true}}
			})
			r.applyLaunch(item)
			r.waitEvent(protocol.EventSessionLaunchStarted, 1)
			want := append(append([]string{"--no-daemon", "--add-dir", folders[1]}, tc.flags...), "-c", trustedTable(t, rp.checkout))
			if tc.narrow {
				want = append(want, "-c", `sandbox_workspace_write.writable_roots=["/opt/cache"]`)
			}
			want = append(want, promptInstruction(r, item))
			if rec := r.record(); !slices.Equal(rec.Args, want) {
				t.Errorf("the CLI ran with %q, want %q", rec.Args, want)
			}
		})
	}
}

// A Codex session launched in a folder it may not write runs with the read-only sandbox, under each permission mode
// that has a sandbox; under bypass there is none to narrow.
func TestACodexLaunchInAReadFolderIsReadOnly(t *testing.T) {
	for _, tc := range []struct {
		mode  string
		write bool
		flags []string
	}{
		{"default", false, []string{"--sandbox", "read-only"}},
		{"full_auto", false, []string{"--sandbox", "read-only", "--ask-for-approval", "never"}},
		{"bypass", false, []string{"--dangerously-bypass-approvals-and-sandbox"}},
		{"full_auto", true, []string{"--sandbox", "workspace-write", "--ask-for-approval", "never"}},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			r, rp := codexRig(t, "none")
			notes := folderDirs(t, r, "notes")[0]
			item := codexItem(r, rp, func(l *protocol.LaunchItem) {
				l.PermissionMode, l.Prompt = tc.mode, "read"
				l.Mode, l.Worktree, l.Directory = protocol.ModeDirectory, nil, notes
				l.Folder = &protocol.FolderRef{Slug: "notes", Path: notes, Write: tc.write}
			})
			r.applyLaunch(item)
			started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 1))
			if started.CWD != notes {
				t.Errorf("the session started in %s, not the folder %s", started.CWD, notes)
			}
			want := append(append([]string{"--no-daemon"}, tc.flags...), "-c", trustedTable(t, notes), promptInstruction(r, item))
			if rec := r.record(); !slices.Equal(rec.Args, want) {
				t.Errorf("the CLI ran with %q, want %q", rec.Args, want)
			}
		})
	}
}

// A folder path the rules refuse, given or through a link, and one that is missing fail the launch before tmux.
func TestFolderPathsFailBeforeTmux(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(t *testing.T, r *rig, l *protocol.LaunchItem)
		code   string
		detail string
	}{
		{"a missing folder", func(_ *testing.T, r *rig, l *protocol.LaunchItem) {
			l.Folders = []protocol.FolderRef{{Slug: "notes", Path: filepath.Join(r.home, "gone")}}
		}, protocol.LaunchAddDirMissing, "the folder notes"},
		{"a folder in the worktree root", func(t *testing.T, r *rig, l *protocol.LaunchItem) {
			dir := filepath.Join(r.home, "development", ".worktrees", "demo", "x")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			l.Folders = []protocol.FolderRef{{Slug: "notes", Path: dir}}
		}, protocol.LaunchAddDirRefused, "worktree root"},
		{"a link into the worktree root", func(t *testing.T, r *rig, l *protocol.LaunchItem) {
			dir := filepath.Join(r.home, "development", ".worktrees", "demo")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(r.home, "notes")
			mustLink(t, dir, link)
			l.Folders = []protocol.FolderRef{{Slug: "notes", Path: link}}
		}, protocol.LaunchAddDirRefused, "leads to"},
		{"a working folder that is a link into ~/.config", func(t *testing.T, r *rig, l *protocol.LaunchItem) {
			config := filepath.Join(r.home, ".config", "notes")
			if err := os.MkdirAll(config, 0o755); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(r.home, "notes")
			mustLink(t, config, link)
			l.Mode, l.Worktree, l.Directory = protocol.ModeDirectory, nil, link
			l.Folder = &protocol.FolderRef{Slug: "notes", Path: link}
		}, protocol.LaunchAddDirRefused, "~/.config"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			rp := r.newRepo("demo")
			item := r.launchItem(rp)
			tc.mutate(t, r, &item)
			r.applyLaunch(item)
			failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, 1))
			if failed.Code != tc.code || !strings.Contains(failed.Detail, tc.detail) {
				t.Errorf("launch_failed = %+v, want %s naming %q", failed, tc.code, tc.detail)
			}
			if _, err := os.Stat(filepath.Join(r.state, "fake-record.json")); err == nil {
				t.Error("the CLI ran")
			}
		})
	}
}

// A folder nested in a repository's checkout is a folder like any other.
func TestAFolderInsideACheckout(t *testing.T) {
	r := newRig(t, fastStart())
	rp := r.newRepo("demo")
	notes := filepath.Join(rp.checkout, "notes")
	if err := os.MkdirAll(notes, 0o755); err != nil {
		t.Fatal(err)
	}
	resolved, _ := filepath.EvalSymlinks(notes)
	item := r.launchItem(rp, func(l *protocol.LaunchItem) {
		l.Folders = []protocol.FolderRef{{Slug: "notes", Path: notes}}
	})
	r.applyLaunch(item)
	r.waitEvent(protocol.EventSessionProviderSessionBound, 1)
	if rec := r.record(); !slices.Contains(rec.Args, resolved) {
		t.Errorf("the CLI ran with %q, without %s", rec.Args, resolved)
	}
}
