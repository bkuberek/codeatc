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
