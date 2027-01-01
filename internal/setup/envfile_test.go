package setup_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/setup"
)

const (
	marker = "Written by atc-tower setup"
	writer = "atc-tower setup"
)

func TestAnEnvFileKeepsTheLinesItDoesNotOwn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "env")
	before := "# " + marker + ": header\n" +
		"# the owner's note\n" +
		"ATC_TOWER_MODE=\"fleet\"\n" +
		"EXTRA_SETTING=kept as it is\n" +
		"ATC_TOWER_LISTEN='127.0.0.1:1'\n" +
		"ATC_TOWER_MODE='twice'\n"
	if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	env, err := setup.ReadEnvFile(path, marker, writer)
	if err != nil {
		t.Fatal(err)
	}
	if !env.Exists() {
		t.Fatal("the file is there")
	}
	if got, _ := env.Get("ATC_TOWER_MODE"); got != "twice" {
		t.Errorf("a later line wins: %q", got)
	}
	if _, ok := env.Get("EXTRA_SETTING"); ok {
		t.Error("a value with spaces and no quotes is not one setup reads")
	}
	for key, value := range map[string]string{"ATC_TOWER_MODE": "local", "ATC_TOWER_DATA_DIR": "/data/lab console"} {
		if err := env.Set(key, value); err != nil {
			t.Fatal(err)
		}
	}
	want := "# " + marker + ": header\n" +
		"# the owner's note\n" +
		"ATC_TOWER_MODE='local'\n" +
		"EXTRA_SETTING=kept as it is\n" +
		"ATC_TOWER_LISTEN='127.0.0.1:1'\n" +
		"ATC_TOWER_DATA_DIR='/data/lab console'\n"
	if got := string(env.Content()); got != want {
		t.Errorf("content:\n%s\nwant:\n%s", got, want)
	}
	env.Unset("ATC_TOWER_LISTEN")
	if strings.Contains(string(env.Content()), "LISTEN") {
		t.Error("Unset left the line")
	}
}

func TestAnEnvFileRefusesAValueItCannotHold(t *testing.T) {
	env, err := setup.ReadEnvFile(filepath.Join(t.TempDir(), "env"), marker, writer)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"it's", `back\slash`, "new\nline", "tab\there", "bell\a"} {
		err := env.Set("ATC_TOWER_DATABASE_URL", value)
		if setup.Code(err) != setup.ExitUsage || !strings.Contains(err.Error(), "ATC_TOWER_DATABASE_URL") || strings.Contains(err.Error(), value) {
			t.Errorf("%q: %v", value, err)
		}
	}
}

func TestAnEnvFileWithoutTheHeaderIsNotSetups(t *testing.T) {
	path := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(path, []byte("ATC_TOWER_MODE=local\nATC_TOWER_LISTEN=127.0.0.1:1\n# "+marker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := setup.ReadEnvFile(path, marker, writer)
	if setup.Code(err) != setup.ExitFailure || !strings.Contains(err.Error(), "move it away first") {
		t.Fatalf("a file without the header: %v", err)
	}
}

func TestAnEnvFileIsWrittenPrivatelyAndOnlyWhenItChanges(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "atc-tower")
	path := filepath.Join(dir, "env")
	env, err := setup.ReadEnvFile(path, marker, writer)
	if err != nil {
		t.Fatal(err)
	}
	// Both systemd's EnvironmentFile= and the shell read single quotes literally.
	value := `a $HOME "b" %h ` + "`c`"
	if err := env.Set("ATC_PROBE", value); err != nil {
		t.Fatal(err)
	}
	if changed, err := env.Save(); err != nil || !changed {
		t.Fatalf("the first save: %v, %v", changed, err)
	}
	mode(t, dir, 0o700)
	mode(t, path, 0o600)
	stamp := modTime(t, path)

	again, err := setup.ReadEnvFile(path, marker, writer)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := again.Get("ATC_PROBE"); got != value {
		t.Errorf("read back %q", got)
	}
	if err := again.Set("ATC_PROBE", value); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if changed, err := again.Save(); err != nil || changed {
		t.Fatalf("a save of the same content wrote: %v, %v", changed, err)
	}
	mode(t, dir, 0o700)
	if modTime(t, path) != stamp {
		t.Error("the file was written again")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 || entries[0].Name() != ".pending-apply" || entries[1].Name() != "env" {
		t.Error("the directory must contain only the env file and its pending-apply marker")
	}
	mode(t, filepath.Join(dir, ".pending-apply"), 0o600)
	out, err := exec.Command("/bin/sh", "-c", `set -a; . "$0"; set +a; printf %s "$ATC_PROBE"`, path).Output()
	if err != nil || string(out) != value {
		t.Errorf("the shell read %q (%v)", out, err)
	}
}

func mode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s is mode %04o, want %04o", path, got, want)
	}
}

func modTime(t *testing.T, path string) time.Time {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.ModTime()
}

// An env file the old setup wrote is setup's own, and its variables take their new names (deployment.md, "Old
// environment names"): an old name whose new one the file sets goes, and every other line stays.
func TestAnEnvFileOfTheOldSetupTakesTheNewNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "env")
	before := "# Written by lab-console setup: header\n" +
		"# the owner's note\n" +
		"LAB_CONSOLE_MODE='local'\n" +
		"LAB_CONSOLE_LISTEN='127.0.0.1:1'\n" +
		"ATC_TOWER_LISTEN='127.0.0.1:2'\n" +
		"LAB_OTHER=kept\n"
	if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	if exists, owned, err := setup.Owned(path, marker); err != nil || !exists || !owned {
		t.Fatalf("Owned = %v %v %v", exists, owned, err)
	}
	env, err := setup.ReadEnvFile(path, marker, writer)
	if err != nil {
		t.Fatal(err)
	}
	want := "# " + marker + ": header\n" +
		"# the owner's note\n" +
		"ATC_TOWER_MODE='local'\n" +
		"ATC_TOWER_LISTEN='127.0.0.1:2'\n" +
		"LAB_OTHER=kept\n"
	if got := string(env.Content()); got != want {
		t.Errorf("content\n%s\nwant\n%s", got, want)
	}
	// A file of another program's setup is still not setup's.
	if err := os.WriteFile(path, []byte("# Written by labd setup\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := setup.ReadEnvFile(path, marker, writer); err == nil {
		t.Error("the console's setup took labd's file")
	}
}
