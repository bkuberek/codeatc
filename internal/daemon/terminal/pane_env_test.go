package terminal

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The pane's shell exports every value exactly as it was set, runs nothing a value holds, and removes the file; no
// value is on the command line.
func TestPaneCommandPassesValuesThroughAPrivateFile(t *testing.T) {
	state := t.TempDir()
	marker := filepath.Join(state, "ran")
	values := map[string]string{
		"ATC_PLAIN":   "alpha",
		"ATC_QUOTES":  `it's "quoted" '' \' \\`,
		"ATC_EXPAND":  "$HOME `touch " + marker + "` $(touch " + marker + ") ${PATH}",
		"ATC_LINES":   "first\nsecond; touch " + marker + "\n",
		"ATC_EMPTY":   "",
		"ATC_UNICODE": "ñandú ✓",
		"PATH":        "/nowhere",
	}
	vars := newVariables()
	names := []string{"ATC_PLAIN", "ATC_QUOTES", "ATC_EXPAND", "ATC_LINES", "ATC_EMPTY", "ATC_UNICODE", "PATH"}
	for _, name := range names {
		vars.set(name, values[name])
	}
	out := filepath.Join(state, "out")
	// The CLI writes each variable, NUL-terminated, in the order of names.
	script := `for n in "$@"; do eval "printf '%s\0' \"\${$n}\""; done > ` + out
	command, _, err := paneCommand(state, vars, "/bin/sh", append([]string{"-c", script, "sh"}, names...))
	if err != nil {
		t.Fatal(err)
	}
	for _, arg := range command {
		for name, value := range values {
			if value != "" && name != "PATH" && strings.Contains(arg, value) {
				t.Fatalf("the value of %s is on the command line", name)
			}
		}
	}
	entries, err := os.ReadDir(filepath.Join(state, paneEnvDir))
	if err != nil || len(entries) != 1 {
		t.Fatalf("want one environment file, got %v, %v", entries, err)
	}
	info, err := entries[0].Info()
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the environment file is not mode 0600: %v", err)
	}
	cmd := exec.CommandContext(t.Context(), command[0], command[1:]...)
	cmd.Env = []string{"HOME=/home/user", "PATH=/usr/bin:/bin"}
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the pane command failed: %v: %s", err, output)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	want := make([]string, 0, len(names))
	for _, name := range names {
		want = append(want, values[name])
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a value ran as a command")
	}
	if entries, err := os.ReadDir(filepath.Join(state, paneEnvDir)); err != nil || len(entries) != 0 {
		t.Fatalf("the environment file was left: %v, %v", entries, err)
	}
}

// A name the shell cannot assign is refused before anything is written, and remove deletes an unread file.
func TestPaneCommandRefusesAnUnassignableName(t *testing.T) {
	state := t.TempDir()
	vars := newVariables()
	vars.set("BAD-NAME", "x")
	if _, _, err := paneCommand(state, vars, "/bin/true", nil); err == nil {
		t.Fatal("an unassignable name was accepted")
	}
	vars = newVariables()
	vars.set("GOOD", "x")
	_, remove, err := paneCommand(state, vars, "/bin/true", nil)
	if err != nil {
		t.Fatal(err)
	}
	remove()
	if entries, err := os.ReadDir(filepath.Join(state, paneEnvDir)); err != nil || len(entries) != 0 {
		t.Fatalf("remove left the file: %v, %v", entries, err)
	}
}

// readonlyNames are the variables bash, running as sh, will not assign: an assignment in a sourced file ends the
// shell.
var readonlyNames = []string{"UID", "EUID", "PPID", "SHELLOPTS", "BASHOPTS", "BASH_VERSINFO"}

// The environment file is gone once the pane's shell has run the script, even when sourcing it ends that shell, as a
// readonly assignment does in bash running as sh. The script runs under the machine's own /bin/sh, and under bash
// started as sh where there is one, so the case is covered where /bin/sh is dash.
func TestPaneScriptRemovesTheFileWhenSourcingFails(t *testing.T) {
	shells := map[string]string{"/bin/sh": paneShell}
	if bash, err := exec.LookPath("bash"); err == nil {
		shells["bash as sh"] = bash
	}
	for label, shell := range shells {
		for _, name := range readonlyNames {
			t.Run(label+"/"+name, func(t *testing.T) {
				file := filepath.Join(t.TempDir(), "env-test")
				content := "ATC_BEFORE='kept'\n" + name + "='1'\nATC_AFTER='kept'\n"
				if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
				cmd := exec.CommandContext(t.Context(), shell, "-c", paneScript, "sh", file, "/usr/bin/true")
				cmd.Args[0] = "sh"
				cmd.Env = []string{"PATH=/usr/bin:/bin"}
				_ = cmd.Run() // the shell may end at the assignment; the file must be gone either way
				if _, err := os.Stat(file); !os.IsNotExist(err) {
					t.Fatalf("the environment file was left after sourcing: %v", err)
				}
			})
		}
	}
}

// A name the pane's shell cannot assign is refused with the variable named, and nothing is written.
func TestPaneCommandRefusesAReadonlyShellName(t *testing.T) {
	for _, name := range readonlyNames {
		state := t.TempDir()
		vars := newVariables()
		vars.set("ATC_OK", "x")
		vars.set(name, "1")
		_, _, err := paneCommand(state, vars, "/bin/true", nil)
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Fatalf("%s: want a refusal naming the variable, got %v", name, err)
		}
		if entries, _ := os.ReadDir(filepath.Join(state, paneEnvDir)); len(entries) != 0 {
			t.Fatalf("%s: a file was written: %v", name, entries)
		}
	}
}

// A value that holds NUL is refused, because a shell cannot hold it.
func TestPaneCommandRefusesANULValue(t *testing.T) {
	state := t.TempDir()
	vars := newVariables()
	vars.set("ATC_NUL", "a\x00b")
	if _, _, err := paneCommand(state, vars, "/bin/true", nil); err == nil {
		t.Fatal("a value with NUL was accepted")
	}
	if entries, _ := os.ReadDir(filepath.Join(state, paneEnvDir)); len(entries) != 0 {
		t.Fatalf("a file was written: %v", entries)
	}
}
