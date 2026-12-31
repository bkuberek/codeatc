package files_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
	"github.com/bkuberek/codeatc/internal/daemon/work/files"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A checkout in a disposable home, with a file outside it, one under .git, a secret-looking name, a link out of the
// checkout and a file over the limit among the task files.
func TestTheReaderReadsOnlyTheCheckoutsTaskFiles(t *testing.T) {
	home := t.TempDir()
	checkout := filepath.Join(home, "src", "demo")
	write(t, filepath.Join(checkout, "odd", "tasks", "T1.md"), "# T1\n")
	write(t, filepath.Join(checkout, "odd", "tasks", "T2.md"), "# T2\n")
	write(t, filepath.Join(checkout, "odd", "tasks", ".env.md"), "SECRET=1\n")
	write(t, filepath.Join(checkout, "odd", "tasks", "big.md"), strings.Repeat("x", files.MaxFileBytes+1))
	write(t, filepath.Join(checkout, "odd", "tasks", "notes.txt"), "not markdown\n")
	// A coordinator that moves old task files into a subfolder takes them off the board: * does not cross a / (work.md,
	// "The Work page", Archived done items).
	write(t, filepath.Join(checkout, "odd", "tasks", "archive", "T0.md"), "# T0\n")
	write(t, filepath.Join(checkout, ".git", "tasks", "G.md"), "# in git\n")
	write(t, filepath.Join(home, "outside.md"), "# outside\n")
	if err := os.Symlink(filepath.Join(home, "outside.md"), filepath.Join(checkout, "odd", "tasks", "link.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(checkout, "odd", "tasks", "T1.md"), filepath.Join(checkout, "odd", "tasks", "inside.md")); err != nil {
		t.Fatal(err)
	}
	r, err := files.New(checkout, attachpath.Rules{Home: home, StateDir: filepath.Join(home, ".local", "state", "atcd"), GOOS: runtime.GOOS})
	if err != nil {
		t.Fatal(err)
	}
	entries, refused, err := r.Glob("odd/tasks/*.md")
	if err != nil {
		t.Fatal(err)
	}
	var read []string
	for _, e := range entries {
		read = append(read, e.Rel)
	}
	if !slices.Equal(read, []string{"odd/tasks/T1.md", "odd/tasks/T2.md", "odd/tasks/inside.md"}) {
		t.Errorf("read %v", read)
	}
	why := map[string]string{}
	for _, f := range refused {
		why[f.Rel] = f.Why
	}
	for rel, want := range map[string]string{
		"odd/tasks/.env.md": "credentials", "odd/tasks/big.md": "larger than", "odd/tasks/link.md": "out of the checkout",
	} {
		if !strings.Contains(why[rel], want) {
			t.Errorf("%s refused with %q, want %q", rel, why[rel], want)
		}
	}
	if entries, _, _ := r.Glob(".git/tasks/*.md"); len(entries) != 0 {
		t.Errorf(".git was read: %v", entries)
	}
	if _, _, err := r.Glob("../outside.md"); err == nil {
		t.Error("a glob out of the checkout was expanded")
	}
	if _, _, err := r.Glob(filepath.Join(home, "outside.md")); err == nil {
		t.Error("an absolute glob was expanded")
	}
	data, err := r.Read(entries[0])
	if err != nil || string(data) != "# T1\n" {
		t.Fatalf("read = %q, %v", data, err)
	}
	if _, data, err := r.File("odd/tasks/T2.md"); err != nil || string(data) != "# T2\n" {
		t.Errorf("File = %q, %v", data, err)
	}
	if _, _, err := r.File("odd/tasks/none.md"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing file = %v", err)
	}
	if _, _, err := r.File("odd/tasks/link.md"); err == nil {
		t.Error("File read a link out of the checkout")
	}
	if _, err := files.New(filepath.Join(home, "missing"), attachpath.Rules{}); !errors.Is(err, files.ErrCheckout) {
		t.Errorf("a missing checkout = %v", err)
	}
}

func TestTheReadersLimits(t *testing.T) {
	checkout := t.TempDir()
	for i := range files.MaxFiles + 1 {
		write(t, filepath.Join(checkout, "many", "f"+strings.Repeat("0", 4-len(itoa(i)))+itoa(i)+".md"), "x")
	}
	r, err := files.New(checkout, attachpath.Rules{GOOS: runtime.GOOS})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.Glob("many/*.md"); !errors.Is(err, files.ErrTooManyFiles) {
		t.Errorf("1,001 files = %v", err)
	}
	// 8 MiB a read: 33 files of 256 KiB exceed it, before any is read.
	for i := range 32 {
		write(t, filepath.Join(checkout, "big", "b"+itoa(100+i)+".md"), strings.Repeat("y", files.MaxFileBytes))
	}
	write(t, filepath.Join(checkout, "more", "b132.md"), strings.Repeat("y", files.MaxFileBytes))
	if _, _, err := r.Glob("*/b*.md"); !errors.Is(err, files.ErrTooManyBytes) {
		t.Errorf("33 files of 256 KiB = %v", err)
	}
	// Read keeps the budget too, across globs: 32 files are 8 MiB, and one more is over it.
	entries, _, err := r.Glob("big/*.md")
	if err != nil || len(entries) != 32 {
		t.Fatalf("32 files = %d, %v", len(entries), err)
	}
	last, _, err := r.Glob("more/*.md")
	if err != nil || len(last) != 1 {
		t.Fatalf("the 33rd file = %d, %v", len(last), err)
	}
	entries = append(entries, last...)
	r.Reset()
	var failed error
	for _, e := range entries {
		if _, err := r.Read(e); err != nil {
			failed = err
			break
		}
	}
	if !errors.Is(failed, files.ErrTooManyBytes) || !strings.Contains(failed.Error(), "8 MiB") {
		t.Errorf("a read over 8 MiB = %v", failed)
	}
	r.Reset()
	if _, err := r.Read(entries[0]); err != nil {
		t.Errorf("after Reset: %v", err)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	s := ""
	for ; i > 0; i /= 10 {
		s = string(rune('0'+i%10)) + s
	}
	return s
}

// The one file of a table layout may hold up to 4 MiB; a file per task stays within 256 KiB.
func TestATableFileMayBeLarger(t *testing.T) {
	checkout := t.TempDir()
	write(t, filepath.Join(checkout, "docs", "ledger.md"), strings.Repeat("| **U1** row | queued |\n", 60000))
	write(t, filepath.Join(checkout, "docs", "huge.md"), strings.Repeat("x", files.MaxTableBytes+1))
	r, err := files.New(checkout, attachpath.Rules{GOOS: runtime.GOOS})
	if err != nil {
		t.Fatal(err)
	}
	if _, data, err := r.File("docs/ledger.md"); err != nil || len(data) <= files.MaxFileBytes {
		t.Fatalf("a ledger of %d bytes = %v", len(data), err)
	}
	if _, _, err := r.File("docs/huge.md"); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("a table over 4 MiB = %v", err)
	}
	if entries, refused, _ := r.Glob("docs/ledger.md"); len(entries) != 0 || len(refused) != 1 {
		t.Errorf("the per-task limit applies to a glob: %v %v", entries, refused)
	}
}

// A .git match and a path over the wire's length each get their own reason, not the control-character one.
func TestRefusalReasonsNameTheirCause(t *testing.T) {
	home, checkout := t.TempDir(), t.TempDir()
	write(t, filepath.Join(checkout, ".git", "x.md"), "# in git\n")
	long := strings.Repeat("d", 200)
	deep := filepath.Join(checkout, long, long, long, long, long, long)
	write(t, filepath.Join(deep, "x.md"), "# deep\n")
	r, err := files.New(checkout, attachpath.Rules{Home: home, StateDir: filepath.Join(home, ".local", "state", "atcd"), GOOS: runtime.GOOS})
	if err != nil {
		t.Fatal(err)
	}
	for pattern, want := range map[string]string{
		"*/*.md":           "under .git",
		"*/*/*/*/*/*/*.md": "longer than",
	} {
		_, refused, err := r.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		if len(refused) != 1 || !strings.Contains(refused[0].Why, want) || strings.Contains(refused[0].Why, "control character") {
			t.Errorf("%s: refused = %+v, want a reason with %q", pattern, refused, want)
		}
	}
}
