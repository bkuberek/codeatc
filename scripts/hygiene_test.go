package scripts_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// hygieneRepo lays out a throwaway Git repository with a copy of hygiene.sh and the given tracked files.
func hygieneRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	for _, tool := range []string{"git", "perl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
	script, err := os.ReadFile("hygiene.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	files["go.mod"] = "module github.com/acme/widget\n"
	files["scripts/hygiene.sh"] = string(script)
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

// runHygiene runs the copied script in dir with the given environment on top of a clean one, and returns its output
// and exit code.
func runHygiene(t *testing.T, dir string, env ...string) (string, int) {
	t.Helper()
	cmd := exec.Command("sh", "scripts/hygiene.sh")
	cmd.Dir = dir
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}, env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return string(out), exit.ExitCode()
		}
		t.Fatal(err)
	}
	return string(out), 0
}

func writeDenylist(t *testing.T, dir, body string) string {
	t.Helper()
	path := filepath.Join(dir, "hygiene-denylist")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const denylist = `# a comment

!allowed sunflower
sunflower
acme
`

func TestHygieneDenylistReportsRulesNotTerms(t *testing.T) {
	dir := hygieneRepo(t, map[string]string{
		"a.txt": "one\nthe Sunflower farm\n",
		"b.txt": "import github.com/acme/widget/internal/x\nthe allowed sunflower\n",
	})
	list := writeDenylist(t, t.TempDir(), denylist)

	out, code := runHygiene(t, dir, "ATC_HYGIENE_DENYLIST="+list)
	if code != 1 {
		t.Fatalf("exit %d, want 1:\n%s", code, out)
	}
	if !strings.Contains(out, "a.txt:2: denylist: rule 4") {
		t.Errorf("missing the match of rule 4 in a.txt:\n%s", out)
	}
	if strings.Contains(out, "b.txt") {
		t.Errorf("the module path and an allowed phrase matched:\n%s", out)
	}
	if strings.Contains(strings.ToLower(out), "sunflower") {
		t.Errorf("the output names a denylist term:\n%s", out)
	}
}

func TestHygieneWithoutDenylist(t *testing.T) {
	dir := hygieneRepo(t, map[string]string{"a.txt": "the sunflower farm\n"})
	config := t.TempDir()
	writeDenylist(t, filepath.Join(config, "codeatc"), denylist)

	// Set to the empty string: the generic rules only, even with a default denylist present.
	if out, code := runHygiene(t, dir, "ATC_HYGIENE_DENYLIST=", "XDG_CONFIG_HOME="+config); code != 0 {
		t.Fatalf("exit %d, want 0:\n%s", code, out)
	}
	// Unset: the default path is read.
	out, code := runHygiene(t, dir, "XDG_CONFIG_HOME="+config)
	if code != 1 || !strings.Contains(out, "a.txt:1: denylist: rule 4") {
		t.Fatalf("exit %d, want 1 with the default denylist:\n%s", code, out)
	}
}

func TestHygieneGenericRules(t *testing.T) {
	// The shapes are built from parts, so that this file does not match the rules itself.
	home, tailnet, github := "/ho"+"me/", ".ts"+".net", "https://git"+"hub.com/acme/"
	dir := hygieneRepo(t, map[string]string{
		"a.txt": home + "alice/src and " + home + "user/src\nconsole.example" + tailnet + " and box.tail1234" + tailnet + "\n",
		"b.txt": github + "secret and " + github + "widget\n",
	})
	out, code := runHygiene(t, dir, "ATC_HYGIENE_DENYLIST=")
	if code != 1 {
		t.Fatalf("exit %d, want 1:\n%s", code, out)
	}
	for _, want := range []string{"a.txt:1: home: " + home + "alice", "a.txt:2: tailnet: box.tail1234" + tailnet, "b.txt:1: repository: " + github + "secret"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{home + "user", "console.example" + tailnet, "acme/widget"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("reported the allowed %q:\n%s", unwanted, out)
		}
	}
}

func TestHygieneRefusesDenylistInRepository(t *testing.T) {
	dir := hygieneRepo(t, map[string]string{"a.txt": "fine\n"})
	list := writeDenylist(t, filepath.Join(dir, "private"), denylist)
	out, code := runHygiene(t, dir, "ATC_HYGIENE_DENYLIST="+list)
	if code != 2 || !strings.Contains(out, "outside the repository") {
		t.Fatalf("exit %d, want 2 for a denylist inside the repository:\n%s", code, out)
	}
	if out, code := runHygiene(t, dir, "ATC_HYGIENE_DENYLIST="+filepath.Join(dir, "missing")); code != 2 {
		t.Fatalf("exit %d, want 2 for a missing denylist:\n%s", code, out)
	}
}
