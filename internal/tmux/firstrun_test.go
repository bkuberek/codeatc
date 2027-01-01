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
// scratch repositories: a worktree, a main checkout, a plain folder, a 50-column pane that wraps the paths, and the
// added directory and MCP server dialogs that follow trust. Their paths were rewritten to this placeholder root (the
// narrow capture rewrapped at its 46 columns, as Claude Code wraps a path: at any character).
const captureRoot = "/home/user/development/example/"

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
				{c.repository, c.folder + "/"},
				{c.repository, strings.TrimSuffix(c.folder, "/"+filepath.Base(c.folder))},
				{c.repository, filepath.Dir(c.folder) + "/x" + filepath.Base(c.folder)},
				{c.repository + "x", c.folder},
				{strings.TrimSuffix(c.repository, "/"+filepath.Base(c.repository)), c.folder},
				{c.folder, c.repository},
				{"", ""},
			} {
				// A folder dialog ignores the repository: only a change of the folder must fail it.
				if !c.isRepository && other[1] == c.folder {
					continue
				}
				if d.Names(other[0], other[1]) {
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

// A blank inside a row is part of the path: a path that differs from the dialog's by a blank there is another path
// (Q9: "project a" and "projecta" are two directories). Only where a row breaks may a blank be lost, so a break reads
// as nothing or as one blank, and the caller settles which directory that is (terminal.md, "First-run dialogs").
func TestReadFirstRunTrustKeepsBlanks(t *testing.T) {
	plain := plainCapture(t, "trust-plain")
	d, ok := tmux.ReadFirstRun(plain)
	if !ok {
		t.Fatal("the capture is not a trust dialog")
	}
	if d.Names("", captureRoot+"pl ain") || d.Names("", captureRoot+"plain ") || d.Names("", " "+captureRoot+"plain") {
		t.Fatal("a path that differs by a blank inside a row matches")
	}
	spaced, ok := tmux.ReadFirstRun(strings.Replace(plain, captureRoot+"plain", captureRoot+"project a", 1))
	if !ok {
		t.Fatal("the spaced screen is not a trust dialog")
	}
	if !spaced.Names("", captureRoot+"project a") || spaced.Names("", captureRoot+"projecta") {
		t.Fatal("a blank inside a row is not read as the path has it")
	}
	// The same path broken where its blank is: both readings, and no other.
	broken, ok := tmux.ReadFirstRun(strings.Replace(plain, captureRoot+"plain", captureRoot+"project\n a", 1))
	if !ok {
		t.Fatal("the broken screen is not a trust dialog")
	}
	_, rows, _ := broken.PathRows()
	if len(rows) != 2 || rows[0] != captureRoot+"project" || rows[1] != "a" {
		t.Fatalf("PathRows = %q", rows)
	}
	for path, want := range map[string]bool{
		captureRoot + "project a": true, captureRoot + "projecta": true,
		captureRoot + "project  a": false, captureRoot + "project\ta": false, captureRoot + "projec ta": false,
	} {
		if got := broken.Names("", path); got != want {
			t.Errorf("Names(%q) = %v, want %v", path, got, want)
		}
	}
}

// A repository dialog is split at its one "Opened from" row; two such rows, or none, leave the paths unknown.
func TestReadFirstRunTrustOpenedFromIsOneRow(t *testing.T) {
	screen := plainCapture(t, "trust-worktree")
	d, _ := tmux.ReadFirstRun(screen)
	repository, folder, ok := d.PathRows()
	if !ok || len(repository) != 1 || repository[0] != captureRoot+"repo" || len(folder) != 1 || folder[0] != captureRoot+"wt" {
		t.Fatalf("PathRows = %q, %q, %v", repository, folder, ok)
	}
	twice := strings.Replace(screen, " "+captureRoot+"repo\n", " "+captureRoot+"repo\n Opened from "+captureRoot+"x\n", 1)
	if twice == screen {
		t.Fatal("the capture's repository row was not found")
	}
	d, ok = tmux.ReadFirstRun(twice)
	if !ok {
		t.Fatal("the screen is not a trust dialog")
	}
	if _, _, ok := d.PathRows(); ok || d.Names(captureRoot+"repo", captureRoot+"x") || d.Names(captureRoot+"repo", captureRoot+"wt") {
		t.Fatal("a repository dialog with two \"Opened from\" rows was read")
	}
}

// The login menu is read by its layout: a heading quoted in a permission menu's preview, the same menu typed with
// /login under a conversation, or choices that are not numbered from 1 under it, are not the login menu's.
func TestReadFirstRunLoginLookalikes(t *testing.T) {
	login := plainCapture(t, "login")
	bash, err := os.ReadFile(filepath.Join("testdata", "command-prompts", "claude-2.1.353-real-dialog-bash.ansi"))
	if err != nil {
		t.Fatal(err)
	}
	permission := regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`).ReplaceAllString(string(bash), "")
	quoted := strings.Replace(permission, " rm -rf build", " Select login method:", 1)
	if quoted == permission {
		t.Fatal("the permission capture's preview was not found")
	}
	// The footer cut, as in a pane where the menu's last choice is the last row.
	quoted = strings.Replace(quoted, " tab to amend · esc to cancel", "", 1)
	for name, screen := range map[string]string{
		"a heading in a permission menu's preview": quoted,
		"choices that do not start at 1":           strings.Replace(login, " 1. Claude account", " 4. Claude account", 1),
		"no selection marker":                      strings.Replace(login, "❯ 1.", "  1.", 1),
		"two selection markers":                    strings.Replace(login, "  2. Anthropic", "❯ 2. Anthropic", 1),
		"a row between the heading and the menu":   strings.Replace(login, "Select login method:\n", "Select login method:\n  Pick one\n", 1),
	} {
		if d, ok := tmux.ReadFirstRun(screen); ok {
			t.Errorf("%s: read as %+v", name, d)
		}
	}
	if d, ok := tmux.ReadFirstRun(login); !ok || d.Kind != tmux.DialogLogin {
		t.Fatalf("the login capture: ReadFirstRun = %+v, %v", d, ok)
	}
}

// The added directory and MCP server dialogs are not first-run dialogs atcd reads, and so are never answered, but
// StartDialog sees them, as it sees every dialog ReadFirstRun reads. A prompt, a permission menu and a conversation
// that quotes such a dialog are not start dialogs.
func TestStartDialog(t *testing.T) {
	for _, capture := range []string{"adddir", "mcp", "trust-worktree", "trust-narrow", "theme", "login", "apikey", "bypass", "bypass-narrow"} {
		if !tmux.StartDialog(firstRunCapture(t, capture)) {
			t.Errorf("%s: not a start dialog", capture)
		}
	}
	for _, capture := range []string{"adddir", "mcp"} {
		if d, ok := tmux.ReadFirstRun(firstRunCapture(t, capture)); ok {
			t.Errorf("%s: read as %+v", capture, d)
		}
	}
	composer := "\n────────────────\n❯ \n────────────────\n  ? for shortcuts\n"
	if tmux.StartDialog(plainCapture(t, "mcp") + composer) {
		t.Error("a dialog quoted above a composer is a start dialog")
	}
	if tmux.StartDialog(strings.Replace(plainCapture(t, "mcp"), "❯ Continue", "  Continue", 1)) {
		t.Error("a dialog with no selection is a start dialog")
	}
	for _, name := range []string{"claude-2.1.353-default-idle-empty.ansi", "claude-2.1.353-real-dialog-edit.ansi",
		"claude-2.1.353-real-dialog-bash.ansi", "claude-2.1.353-real-busy-tip.ansi"} {
		raw, err := os.ReadFile(filepath.Join("testdata", "command-prompts", name))
		if err != nil {
			t.Fatal(err)
		}
		if tmux.StartDialog(string(raw)) {
			t.Errorf("%s: a start dialog", name)
		}
	}
}

// autoModeScreen is the auto mode dialog of Claude Code 2.1.353, rebuilt from the screen an X156 capture printed with
// its blank rows taken out (a signed-in account sees it once, so it cannot be captured again on demand), with the blank
// rows of Claude Code's other two-choice dialogs put back; the bypass warning captures show that layout.
func autoModeScreen(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "first-run", "claude-2.1.353-automode.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// The one verbatim capture of the offer (claude-2.1.353-automode-manual.ansi): Claude Code 2.1.353 in a disposable tmux
// server under a temporary home on December 28, 2026, 120 columns, in "default" (manual) mode, so its choice is "No,
// keep manual mode". It shows the layout the rebuilt fixture assumes: the blank rows, no numbers, the footer last.
func TestReadFirstRunAutoModeCapture(t *testing.T) {
	for name, s := range map[string]string{"plain": plainCapture(t, "automode-manual"), "styled": firstRunCapture(t, "automode-manual")} {
		d, ok := tmux.ReadFirstRun(s)
		if !ok || d.Kind != tmux.DialogAutoMode || !d.Yes || d.Keep != "manual mode" {
			t.Errorf("%s: ReadFirstRun = %+v, %v", name, d, ok)
		}
		if !tmux.StartDialog(s) {
			t.Errorf("%s: not a start dialog", name)
		}
	}
}

func TestReadFirstRunAutoMode(t *testing.T) {
	screen := autoModeScreen(t)
	var squeezed []string // as the X156 capture printed it: no blank rows
	for _, row := range strings.Split(screen, "\n") {
		if strings.TrimSpace(row) != "" {
			squeezed = append(squeezed, row)
		}
	}
	for name, s := range map[string]string{"capture": screen, "no blank rows": strings.Join(squeezed, "\n"),
		"esc to cancel": strings.Replace(screen, "esc to decline", "esc to cancel", 1)} {
		d, ok := tmux.ReadFirstRun(s)
		if !ok || d.Kind != tmux.DialogAutoMode || !d.Yes || d.Keep != "bypass permissions" {
			t.Errorf("%s: ReadFirstRun = %+v, %v", name, d, ok)
		}
		if !tmux.StartDialog(s) {
			t.Errorf("%s: not a start dialog", name)
		}
	}
	moved := strings.NewReplacer("❯ Yes, set", "  Yes, set", "    No, keep", "  ❯ No, keep").Replace(screen)
	if d, ok := tmux.ReadFirstRun(moved); !ok || d.Kind != tmux.DialogAutoMode || d.Yes {
		t.Errorf("selection on No: ReadFirstRun = %+v, %v", d, ok)
	}
	for name, s := range map[string]string{
		"no selection":     strings.Replace(screen, "❯ Yes, set", "  Yes, set", 1),
		"two selections":   strings.Replace(screen, "    No, keep", "  ❯ No, keep", 1),
		"no title":         strings.Replace(screen, "Make auto mode your default permission mode?", "Make it so?", 1),
		"other choice":     strings.Replace(screen, "No, keep bypass permissions", "Not now", 1),
		"quoted in a chat": screen + "\n────────────────\n❯ \n────────────────\n  ? for shortcuts\n",
		"other footer":     strings.Replace(screen, "esc to decline", "esc to go back", 1),
	} {
		if d, ok := tmux.ReadFirstRun(s); ok && d.Kind == tmux.DialogAutoMode {
			t.Errorf("%s: read as %+v", name, d)
		}
	}
}

func TestReadFirstRunBypassWarning(t *testing.T) {
	for _, capture := range []string{"bypass", "bypass-narrow"} {
		d, ok := tmux.ReadFirstRun(firstRunCapture(t, capture))
		if !ok || d.Kind != tmux.DialogBypass || d.Yes {
			t.Errorf("%s: ReadFirstRun = %+v, %v", capture, d, ok)
		}
		if d.Names("", "/") {
			t.Errorf("%s: the bypass warning names a path", capture)
		}
	}
	accepted := strings.NewReplacer("❯ No, exit", "  No, exit", "    Yes, I accept", "  ❯ Yes, I accept").Replace(plainCapture(t, "bypass"))
	if d, ok := tmux.ReadFirstRun(accepted); !ok || d.Kind != tmux.DialogBypass || !d.Yes {
		t.Errorf("selection on Yes: ReadFirstRun = %+v, %v", d, ok)
	}
	if d, ok := tmux.ReadFirstRun(strings.Replace(plainCapture(t, "bypass"), "Bypass Permissions mode\n", "Something else\n", 1)); ok {
		t.Errorf("a two-choice dialog with another title: read as %+v", d)
	}
}

// A path row that holds only the box border is still the trust dialog, so the watch refuses it at once and discovery
// still sees a dialog, but its paths cannot be read: PathRows is not ok and it names no path.
func TestReadFirstRunTrustBorderOnlyRowIsUnreadable(t *testing.T) {
	plain := plainCapture(t, "trust-plain")
	screen := strings.Replace(plain, captureRoot+"plain\n", captureRoot+"plain\n │\n", 1)
	if screen == plain {
		t.Fatal("the capture's path row was not found")
	}
	d, ok := tmux.ReadFirstRun(screen)
	if !ok || d.Kind != tmux.DialogTrust {
		t.Fatalf("ReadFirstRun = %+v, %v: a trust dialog with a border-only row is not recognized", d, ok)
	}
	if _, _, ok := d.PathRows(); ok {
		t.Error("PathRows read a dialog with a border-only row")
	}
	if d.Names("", captureRoot+"plain") {
		t.Error("a dialog with a border-only row names its path")
	}
	if !tmux.StartDialog(screen) {
		t.Error("StartDialog does not see a trust dialog with a border-only row")
	}
}
