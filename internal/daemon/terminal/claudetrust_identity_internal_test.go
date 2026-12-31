package terminal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// realTempDir is a temporary directory with its symbolic links resolved (macOS's /var is a link).
func realTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// mkdirs makes each directory below base and answers their paths.
func mkdirs(t *testing.T, base string, names ...string) []string {
	t.Helper()
	var out []string
	for _, name := range names {
		p := filepath.Join(base, name)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func checkoutLaunch(dir string) (protocol.LaunchItem, workspace) {
	return protocol.LaunchItem{Mode: protocol.ModeCheckout, TrustOwnDirs: true}, workspace{dir: dir, checkout: dir}
}

// Q9, section 3: the guard took every blank out of both sides, so a dialog naming ".../projecta" passed for a launch
// in ".../project a". The finding's proof, as it was written: the paths need not exist.
func TestQ9TrustMustNotCollapseDistinctPaths(t *testing.T) {
	own := "/home/user/development/example/project a"
	other := "/home/user/development/example/projecta"
	d := trustScreen(t, other)
	if namesOwnDirectory(context.Background(), protocol.LaunchItem{Mode: protocol.ModeCheckout, TrustOwnDirs: true}, workspace{dir: own, checkout: own}, d) {
		t.Errorf("auto-trust accepts different directory %q for launch in %q", other, own)
	}
}

// The same with both directories there, each way round, on one row: a blank inside a row is part of the path.
func TestTrustTellsPathsThatDifferByABlankApart(t *testing.T) {
	dirs := mkdirs(t, realTempDir(t), "project a", "projecta")
	spaced, joined := dirs[0], dirs[1]
	for _, c := range []struct {
		name, own, named string
		want             bool
	}{
		{"its own spaced directory", spaced, spaced, true},
		{"its own joined directory", joined, joined, true},
		{"the joined one for the spaced launch", spaced, joined, false},
		{"the spaced one for the joined launch", joined, spaced, false},
	} {
		item, ws := checkoutLaunch(c.own)
		if got := namesOwnDirectory(context.Background(), item, ws, trustScreen(t, c.named)); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// A narrow pane breaks a path at any character and loses a blank at the break, so rows broken at ".../project|a" read
// as both ".../projecta" and ".../project a". With only the launch's own directory there, the dialog is its own; with
// the other there too, the rows cannot tell which one Claude Code shows, and the guard refuses.
func TestTrustRefusesRowsThatTwoDirectoriesReadAs(t *testing.T) {
	base := realTempDir(t)
	broken := func() string { return filepath.Join(base, "project") + "\n a" }
	own := mkdirs(t, base, "projecta")[0]
	item, ws := checkoutLaunch(own)
	if !namesOwnDirectory(context.Background(), item, ws, trustScreen(t, broken())) {
		t.Fatal("rows broken inside its own directory's name, with no other directory to read, were refused")
	}
	other := mkdirs(t, base, "project a")[0]
	if namesOwnDirectory(context.Background(), item, ws, trustScreen(t, broken())) {
		t.Errorf("rows that also read as %s were taken for %s", other, own)
	}
	item, ws = checkoutLaunch(other)
	if namesOwnDirectory(context.Background(), item, ws, trustScreen(t, broken())) {
		t.Errorf("rows that also read as %s were taken for %s", own, other)
	}
}

// On a file system that ignores case or Unicode normalization (APFS), another spelling names a directory too: a
// sibling whose name differs from the launch's own only by case or the form of its accents, or by blanks where the
// rows break, could be the one Claude Code shows. The guard cannot tell how the file system compares, so it refuses
// on every machine.
func TestTrustRefusesRowsAFoldedSpellingReadsAs(t *testing.T) {
	for _, c := range []struct{ name, own, other, rows string }{
		{"upper case", "projecta", "PROJECTA", ""},
		{"long s", "sab", "\u017fab", ""},    // U+017F LATIN SMALL LETTER LONG S folds to "s"
		{"kelvin sign", "ka", "\u212aa", ""}, // U+212A KELVIN SIGN folds to "k"
		{"sharp s", "ssa", "\u00dfa", ""},    // "ß" folds to "ss"
		{"decomposed accent", "caf\u00e9a", "cafe\u0301a", ""},
		{"upper case and a blank at the break", "projecta", "PROJECT A", "project\n a"},
		{"blanks lost at the break", "projecta", "project   a", "project\n a"},
		{"a blank lost at the end", "projecta", "projecta ", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			base := realTempDir(t)
			own := mkdirs(t, base, c.own)[0]
			rows := own
			if c.rows != "" {
				rows = filepath.Join(base, c.rows)
			}
			item, ws := checkoutLaunch(own)
			if !namesOwnDirectory(context.Background(), item, ws, trustScreen(t, rows)) {
				t.Fatalf("%q alone was refused", rows)
			}
			if _, err := os.Stat(filepath.Join(base, c.other)); err == nil {
				t.Skipf("the file system takes %q for %q", c.other, c.own)
			}
			other := mkdirs(t, base, c.other)[0]
			if namesOwnDirectory(context.Background(), item, ws, trustScreen(t, rows)) {
				t.Errorf("%q was taken for %s while %q is there", rows, own, other)
			}
		})
	}
}

// A repository dialog is held to the same: the repository's rows and the folder's must each read as one directory.
func TestTrustRefusesARepositoryDialogTwoCheckoutsReadAs(t *testing.T) {
	base := realTempDir(t)
	dirs := mkdirs(t, base, "repoa", "wt")
	item := protocol.LaunchItem{Mode: protocol.ModeWorktree, TrustOwnDirs: true}
	ws := workspace{dir: dirs[1], checkout: dirs[0]}
	screen := worktreeScreen(t, filepath.Join(base, "repo")+"\n a", dirs[1])
	if !namesOwnDirectory(context.Background(), item, ws, screen) {
		t.Fatal("its own worktree's dialog was refused")
	}
	mkdirs(t, base, "repo a")
	if namesOwnDirectory(context.Background(), item, ws, worktreeScreen(t, filepath.Join(base, "repo")+"\n a", dirs[1])) {
		t.Error("a repository dialog whose repository rows read as two checkouts was answered")
	}
}

// A directory on the way that the guard cannot list leaves a doubt: it refuses.
func TestTrustRefusesWhatItCannotList(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root lists every directory")
	}
	base := realTempDir(t)
	own := mkdirs(t, base, "locked/project")[0]
	locked := filepath.Join(base, "locked")
	if err := os.Chmod(locked, 0o100); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	item, ws := checkoutLaunch(own)
	if namesOwnDirectory(context.Background(), item, ws, trustScreen(t, own)) {
		t.Error("a dialog was answered although a directory on its path could not be listed")
	}
}

// worktreeScreen is Claude Code's "Trust this repository?" dialog naming repository and the folder it was opened
// from, as the worktree capture draws it.
func worktreeScreen(t *testing.T, repository, folder string) tmux.FirstRun {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "tmux", "testdata", "first-run", "claude-2.1.353-trust-worktree.ansi"))
	if err != nil {
		t.Fatal(err)
	}
	root := "/home/user/development/example/"
	screen := strings.Replace(strings.Replace(string(raw), root+"repo", repository, 1), root+"wt", folder, 1)
	d, ok := tmux.ReadFirstRun(screen)
	if !ok || !d.Repository {
		t.Fatal("the screen is not a repository trust dialog")
	}
	return d
}

// foldASCII, the fast path, folds every ASCII rune, alone and in a name, as foldSpelling's full fold does.
func TestFoldASCIIIsTheFullFold(t *testing.T) {
	var all strings.Builder
	for c := 0; c < 0x80; c++ {
		all.WriteByte(byte(c))
	}
	for _, s := range []string{all.String(), "Project A", "projecta", "", "\tK\u0053x"} {
		got, ok := foldASCII(s)
		if !ok {
			t.Fatalf("foldASCII(%q) refused an ASCII name", s)
		}
		if want := foldSpelling(s); got != want {
			t.Errorf("foldASCII(%q) = %q, want %q", s, got, want)
		}
	}
	if _, ok := foldASCII("caf\u00e9"); ok {
		t.Error("foldASCII took a name that is not ASCII")
	}
}

// A directory on the way with more entries than the limit is a doubt: the walk stops reading it and refuses, and at
// the limit it still reads every entry. Batches are read a nameBatch at a time, so the counts straddle a batch.
func TestTrustRefusesADirectoryPastTheEntryLimit(t *testing.T) {
	base := realTempDir(t)
	own := mkdirs(t, base, "big/project")[0]
	big := filepath.Join(base, "big")
	for i := 1; i < nameBatch+10; i++ { // with "project", nameBatch+10 entries
		if err := os.WriteFile(filepath.Join(big, fmt.Sprintf("f%05d", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rows := []string{own}
	if !onlyDirectory(context.Background(), rows, own, onlyIn(big, nameBatch+10)) {
		t.Error("a directory with exactly the limit's entries was refused")
	}
	if onlyDirectory(context.Background(), rows, own, onlyIn(big, nameBatch+9)) {
		t.Error("a directory with one entry past the limit was answered")
	}
	if !onlyDirectory(context.Background(), rows, own, defaultEntryLimit) {
		t.Error("the walk refused its own directory under the default limit")
	}
}

// A cancelled context stops the walk before it reads a directory, and a stop is a doubt.
func TestTrustWalkStopsOnCancel(t *testing.T) {
	own := mkdirs(t, realTempDir(t), "project")[0]
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if onlyDirectory(ctx, []string{own}, own, defaultEntryLimit) {
		t.Error("a cancelled walk answered")
	}
	err := eachName(ctx, own, entryLimit, func(string) error { return nil })
	if !errors.Is(err, context.Canceled) {
		t.Errorf("eachName on a cancelled context = %v, want context.Canceled", err)
	}
}

// onlyIn is a per-directory limit that caps only dir at n; every other directory on the walk keeps entryLimit, so
// the machine's own /tmp cannot decide a test about one directory.
func onlyIn(dir string, n int) func(string) int {
	return func(d string) int {
		if d == dir {
			return n
		}
		return entryLimit
	}
}
