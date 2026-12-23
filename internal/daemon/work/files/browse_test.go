package files_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
	"github.com/bkuberek/codeatc/internal/daemon/work/files"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func link(t *testing.T, target, at string) {
	t.Helper()
	if err := os.Symlink(target, at); err != nil {
		t.Fatal(err)
	}
}

func codeOf(err error) string {
	var refused *files.BrowseError
	if errors.As(err, &refused) {
		return refused.Code
	}
	return ""
}

// browseRoot makes a disposable home with the credentials the owner named, and a checkout in it holding every
// secret-looking name, links in and out of it, .git, a FIFO and ordinary files.
func browseRoot(t *testing.T) (home, root string, r *files.Reader) {
	t.Helper()
	home = t.TempDir()
	root = filepath.Join(home, "development", "demo")
	write(t, filepath.Join(home, ".codex", "auth.json"), `{"token":"secret"}`)
	write(t, filepath.Join(home, ".claude", "sessions", "0123.key"), "secret")
	write(t, filepath.Join(home, ".ssh", "config"), "Host *")
	write(t, filepath.Join(home, "outside.md"), "# outside\n")
	write(t, filepath.Join(root, "README.md"), "# Demo\n")
	write(t, filepath.Join(root, "docs", "design.html"), "<!doctype html><p>hi</p>")
	write(t, filepath.Join(root, "docs", "plan.md"), "# Plan\n")
	write(t, filepath.Join(root, ".git", "config"), "[remote \"origin\"]\n\turl = https://token@example.com/x\n")
	for _, name := range []string{".env", ".env.local", "server.key", "cert.pem", "id_rsa", "id_ed25519.pub", "auth.json", ".credentials.json"} {
		write(t, filepath.Join(root, "secrets", name), "secret")
	}
	write(t, filepath.Join(root, "big.txt"), strings.Repeat("x", 2048))
	link(t, filepath.Join(home, ".codex", "auth.json"), filepath.Join(root, "codex-auth"))
	link(t, filepath.Join(home, ".claude", "sessions"), filepath.Join(root, "sessions"))
	link(t, filepath.Join(home, "outside.md"), filepath.Join(root, "outside-link.md"))
	link(t, "/etc", filepath.Join(root, "etc"))
	link(t, filepath.Join(root, "docs", "plan.md"), filepath.Join(root, "plan-link.md"))
	link(t, filepath.Join(root, ".git"), filepath.Join(root, "git-link"))
	if err := syscall.Mkfifo(filepath.Join(root, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	rules := attachpath.Rules{Home: home, StateDir: filepath.Join(home, ".local", "state", "atcd"), GOOS: runtime.GOOS}
	r, err := files.New(root, rules)
	if err != nil {
		t.Fatal(err)
	}
	return home, root, r
}

// The secret names the owner listed, and every path that leaves the root, are refused: read never opens them, and a
// listing shows the names greyed with their rule and nothing more (files.md, "Confinement").
func TestTheBrowserRefusesSecretsAndPathsOutsideTheRoot(t *testing.T) {
	home, _, r := browseRoot(t)
	refused := map[string]string{
		"secrets/.env":              protocol.FilesErrRefused,
		"secrets/.env.local":        protocol.FilesErrRefused,
		"secrets/server.key":        protocol.FilesErrRefused,
		"secrets/cert.pem":          protocol.FilesErrRefused,
		"secrets/id_rsa":            protocol.FilesErrRefused,
		"secrets/id_ed25519.pub":    protocol.FilesErrRefused,
		"secrets/auth.json":         protocol.FilesErrRefused,
		"secrets/.credentials.json": protocol.FilesErrRefused,
		"codex-auth":                protocol.FilesErrOutsideRoot, // ~/.codex/auth.json through a link
		"sessions/0123.key":         protocol.FilesErrOutsideRoot, // ~/.claude/sessions/*.key through a link
		"outside-link.md":           protocol.FilesErrOutsideRoot,
		"etc/passwd":                protocol.FilesErrOutsideRoot,
		"git-link/config":           protocol.FilesErrRefused,
		"pipe":                      protocol.FilesErrNotRegular,
		"../outside.md":             protocol.CodeInvalid,
		".git/config":               protocol.CodeInvalid,
		"docs/../../outside.md":     protocol.CodeInvalid,
		"/etc/passwd":               protocol.CodeInvalid,
		"docs/none.md":              protocol.CodeNotFound,
	}
	for rel, want := range refused {
		data, _, err := r.Open(rel, protocol.MaxBrowseFileBytes)
		if got := codeOf(err); got != want {
			t.Errorf("Open(%q) = %q, %v; want %s", rel, data, err, want)
		}
		if strings.Contains(string(data), "secret") {
			t.Errorf("Open(%q) gave the secret", rel)
		}
	}
	if _, _, err := r.List("etc", ""); codeOf(err) != protocol.FilesErrOutsideRoot {
		t.Errorf("listing a link out of the root = %v", err)
	}
	if _, _, err := r.List("sessions", ""); codeOf(err) != protocol.FilesErrOutsideRoot {
		t.Errorf("listing ~/.claude/sessions through a link = %v", err)
	}

	// A root inside a credential directory is refused at its first read, whatever it is called.
	inCodex, err := files.New(filepath.Join(home, ".codex"), attachpath.Rules{Home: home, GOOS: runtime.GOOS})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := inCodex.Open("auth.json", 1024); codeOf(err) != protocol.FilesErrRefused {
		t.Errorf("auth.json in a root at ~/.codex = %v", err)
	}
	if _, _, err := inCodex.List("", ""); codeOf(err) != protocol.FilesErrRefused {
		t.Errorf("listing a root at ~/.codex = %v", err)
	}

	entries, more, err := r.List("secrets", "")
	if err != nil || more != 0 || len(entries) != 8 {
		t.Fatalf("List(secrets) = %v, %d, %v", entries, more, err)
	}
	for _, e := range entries {
		if e.Refused == "" || e.Size != 0 || e.MtimeMs != 0 {
			t.Errorf("%s is listed as %+v, want refused with no size or time", e.Name, e)
		}
	}
}

func TestTheBrowserListsAndReads(t *testing.T) {
	_, _, r := browseRoot(t)
	entries, more, err := r.List("", "")
	if err != nil || more != 0 {
		t.Fatal(err, more)
	}
	byName := map[string]protocol.Entry{}
	var order []string
	for _, e := range entries {
		byName[e.Name] = e
		order = append(order, e.Name)
	}
	if _, ok := byName[".git"]; ok {
		t.Error(".git was listed")
	}
	if order[0] != "docs" || order[1] != "secrets" {
		t.Errorf("directories do not come first: %v", order)
	}
	if e := byName["plan-link.md"]; !e.Link || e.Kind != protocol.EntryFile || e.Refused != "" || e.Size != 7 {
		t.Errorf("a link inside the root = %+v", e)
	}
	for _, name := range []string{"outside-link.md", "etc", "codex-auth", "sessions"} {
		if e := byName[name]; !e.Link || e.Kind != protocol.EntryOther || !strings.Contains(e.Refused, "out of the root") {
			t.Errorf("%s = %+v", name, e)
		}
	}
	if e := byName["git-link"]; e.Refused == "" {
		t.Errorf("a link to .git = %+v", e)
	}
	if e := byName["pipe"]; e.Kind != protocol.EntryOther {
		t.Errorf("a FIFO = %+v", e)
	}
	if e := byName["README.md"]; e.Kind != protocol.EntryFile || e.Size != 7 || e.MtimeMs == 0 {
		t.Errorf("README.md = %+v", e)
	}

	if filtered, _, _ := r.List("docs", "PL"); len(filtered) != 1 || filtered[0].Name != "plan.md" {
		t.Errorf("prefix PL = %v", filtered)
	}
	data, info, err := r.Open("plan-link.md", 1024)
	if err != nil || string(data) != "# Plan\n" || info.Size() != 7 {
		t.Errorf("a link inside the root = %q, %v", data, err)
	}
	if _, _, err := r.Open("big.txt", 1024); codeOf(err) != protocol.CodeTooLarge || !strings.Contains(err.Error(), "1 KiB") {
		t.Errorf("a file over the limit = %v", err)
	}
	if _, _, err := r.Open("docs", 1024); codeOf(err) != protocol.CodeInvalid {
		t.Errorf("a directory = %v", err)
	}
	if _, _, err := r.List("README.md", ""); codeOf(err) != protocol.CodeInvalid {
		t.Errorf("listing a file = %v", err)
	}
}

func TestTheListingsLimit(t *testing.T) {
	root := t.TempDir()
	for i := range protocol.MaxListEntries + 5 {
		write(t, filepath.Join(root, "f"+strings.Repeat("0", 5-len(itoa(i)))+itoa(i)), "x")
	}
	write(t, filepath.Join(root, "zdir", "a"), "x")
	r, err := files.New(root, attachpath.Rules{GOOS: runtime.GOOS})
	if err != nil {
		t.Fatal(err)
	}
	entries, more, err := r.List("", "")
	if err != nil || len(entries) != protocol.MaxListEntries || more != 6 {
		t.Fatalf("%d entries, %d more, %v", len(entries), more, err)
	}
	if entries[0].Name != "zdir" {
		t.Errorf("the directory is not first: %s", entries[0].Name)
	}
}
