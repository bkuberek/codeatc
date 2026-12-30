package tmux_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/tmux"
)

// The captures in testdata/first-run are Claude Code 2.1.353 in a disposable tmux server under a temporary home, in
// scratch repositories: a worktree, a main checkout, a plain folder, and a 50-column pane that wraps the paths.
const captureRoot = "/tmp/claude-1000/s/796384780021/scratchpad/x19/repos/"

func firstRunCapture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "first-run", "claude-2.1.353-"+name+".ansi"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// plainCapture is a capture without its styles and links, so a test can change its text.
func plainCapture(t *testing.T, name string) string {
	t.Helper()
	styles := regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	return styles.ReplaceAllString(firstRunCapture(t, name), "")
}

func TestReadFirstRunTrust(t *testing.T) {
	long := captureRoot + "very-long-worktree-name-to-force-wrapping-in-a-narrow-pane"
	for _, c := range []struct {
		name, capture, repository, folder string
		isRepository                      bool
	}{
		{"a worktree names its repository and itself", "trust-worktree", captureRoot + "repo", captureRoot + "wt", true},
		{"a narrow pane wraps the paths in a box", "trust-narrow", captureRoot + "other", long, true},
		{"a main checkout is a folder", "trust-main", "", captureRoot + "other", false},
		{"a plain folder", "trust-plain", "", captureRoot + "plain", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, ok := tmux.ReadFirstRun(firstRunCapture(t, c.capture))
			if !ok || d.Kind != tmux.DialogTrust || d.Repository != c.isRepository || d.Yes {
				t.Fatalf("ReadFirstRun = %+v, %v", d, ok)
			}
			if !d.Names(c.repository, c.folder) {
				t.Fatalf("the dialog does not name %q, %q", c.repository, c.folder)
			}
			for _, other := range [][2]string{
				{c.repository, c.folder + "x"},
				{c.repository, strings.TrimSuffix(c.folder, "/"+filepath.Base(c.folder))},
				{c.repository + "x", c.folder},
				{c.folder, c.repository},
				{"", ""},
			} {
				if (other[0] != c.repository || !c.isRepository) && d.Names(other[0], other[1]) && other[1] != c.folder {
					t.Fatalf("the dialog names %q, %q too", other[0], other[1])
				}
			}
		})
	}
	// The repository dialog needs the repository; the folder dialog ignores it.
	d, _ := tmux.ReadFirstRun(firstRunCapture(t, "trust-worktree"))
	if d.Names("", captureRoot+"wt") || d.Names(captureRoot+"wt", captureRoot+"repo") {
		t.Fatal("a repository dialog matched without its repository")
	}
}

func TestReadFirstRunTrustSelection(t *testing.T) {
	screen := plainCapture(t, "trust-worktree")
	moved := strings.Replace(strings.Replace(screen, "❯ No, exit", "  No, exit", 1), "  Yes, I trust", "❯ Yes, I trust", 1)
	if moved == screen {
		t.Fatal("the capture's choices were not found")
	}
	if d, ok := tmux.ReadFirstRun(moved); !ok || !d.Yes {
		t.Fatalf("ReadFirstRun of the moved selection = %+v, %v", d, ok)
	}
	both := strings.Replace(screen, "  Yes, I trust", "❯ Yes, I trust", 1)
	if _, ok := tmux.ReadFirstRun(both); ok {
		t.Fatal("two selection markers read as a dialog")
	}
}

func TestReadFirstRunRefusesLookalikes(t *testing.T) {
	trust := plainCapture(t, "trust-worktree")
	composer := "\n────────────────\n❯ \n────────────────\n  ? for shortcuts\n"
	for name, screen := range map[string]string{
		"a dialog quoted above a composer":       trust + composer,
		"another title":                          strings.Replace(trust, "Trust this repository?", "Trust this checkout?", 1),
		"a title that does not match its choice": strings.Replace(trust, "Trust this repository?", "Trust this folder?", 1),
		"another choice":                         strings.Replace(trust, "No, exit", "No, keep going", 1),
		"another footer":                         strings.Replace(trust, "enter to confirm · esc to cancel", "enter to confirm", 1),
		"no warning":                             strings.Replace(trust, "Files here can run code without asking.", "Files here are fine.", 1),
		"no rule over the title":                 strings.ReplaceAll(trust, "─", " "),
		"an empty screen":                        "",
	} {
		if d, ok := tmux.ReadFirstRun(screen); ok {
			t.Errorf("%s: read as %+v", name, d)
		}
	}
	for _, name := range []string{"claude-2.1.353-default-idle-empty.ansi", "claude-2.1.353-real-dialog-edit.ansi",
		"claude-2.1.353-real-dialog-bash.ansi", "live-codex-trust.ansi", "claude-2.1.353-real-busy-tip.ansi"} {
		raw, err := os.ReadFile(filepath.Join("testdata", "command-prompts", name))
		if err != nil {
			t.Fatal(err)
		}
		if d, ok := tmux.ReadFirstRun(string(raw)); ok {
			t.Errorf("%s: read as %+v", name, d)
		}
	}
}

func TestReadFirstRunOtherDialogs(t *testing.T) {
	for capture, kind := range map[string]string{"theme": tmux.DialogTheme, "login": tmux.DialogLogin, "apikey": tmux.DialogAPIKey} {
		d, ok := tmux.ReadFirstRun(firstRunCapture(t, capture))
		if !ok || d.Kind != kind {
			t.Errorf("%s: ReadFirstRun = %+v, %v", capture, d, ok)
		}
		if d.Names("", "/") {
			t.Errorf("%s: a dialog that is not about trust names a path", capture)
		}
	}
}
