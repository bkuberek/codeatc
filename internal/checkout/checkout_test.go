package checkout_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/checkout"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// gitEnv is an environment for Git that reads no configuration of the user running the tests.
func gitEnv(t *testing.T) checkout.Git {
	t.Helper()
	home := t.TempDir()
	return checkout.Git{Env: []string{
		"HOME=" + home, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
	}}
}

func run(t *testing.T, g checkout.Git, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = dir, g.Env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// bareRemote makes a bare repository at <dir>/example/acme.git with one commit on main, and returns its path.
func bareRemote(t *testing.T, g checkout.Git) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	work := filepath.Join(root, "work")
	remote := filepath.Join(root, "example", "acme.git")
	run(t, g, root, "init", "-q", "-b", "main", work)
	if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("acme\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, g, work, "add", "README.md")
	run(t, g, work, "commit", "-q", "-m", "first")
	run(t, g, root, "clone", "-q", "--bare", work, remote)
	return remote
}

func TestCheck(t *testing.T) {
	g := gitEnv(t)
	remote := bareRemote(t, g)
	ctx := context.Background()
	dir := t.TempDir()

	ready := filepath.Join(dir, "acme")
	run(t, g, dir, "clone", "-q", remote, ready)
	other := filepath.Join(dir, "other")
	run(t, g, dir, "init", "-q", other)
	run(t, g, other, "remote", "add", "origin", "git@github.com:example/other.git")
	upstream := filepath.Join(dir, "fork")
	run(t, g, dir, "init", "-q", upstream)
	run(t, g, upstream, "remote", "add", "origin", "git@github.com:someone/fork.git")
	run(t, g, upstream, "remote", "add", "upstream", remote)
	noRemote := filepath.Join(dir, "bare-work")
	run(t, g, dir, "init", "-q", noRemote)
	inside := filepath.Join(ready, "docs")
	empty := filepath.Join(dir, "empty")
	file := filepath.Join(dir, "file")
	for _, d := range []string{inside, empty} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(inside, "x"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		filepath.Join(dir, "nothing"): protocol.CheckoutMissing,
		empty:                         protocol.CheckoutMissing,
		file:                          protocol.CheckoutNotRepository,
		inside:                        protocol.CheckoutNotRepository, // a plain directory inside another checkout
		ready:                         protocol.CheckoutReady,
		upstream:                      protocol.CheckoutReady, // any remote that names the repository
		other:                         protocol.CheckoutDifferentRemote,
		noRemote:                      protocol.CheckoutDifferentRemote,
	} {
		if got := checkout.Check(ctx, g, remote, path, nil); got != want {
			t.Errorf("Check(%s) = %s, want %s", filepath.Base(path), got, want)
		}
	}
	// The same repository by another form of its URL.
	run(t, g, ready, "remote", "set-url", "origin", "https://github.com/Example/Acme.git")
	if got := checkout.Check(ctx, g, "git@github.com:example/acme.git", ready, nil); got != protocol.CheckoutReady {
		t.Errorf("Check by another URL form = %s", got)
	}
	// Git that cannot run is unknown.
	if got := checkout.Check(ctx, checkout.Git{Path: filepath.Join(dir, "no-git"), Env: g.Env}, remote, ready, nil); got != protocol.CheckoutUnknown {
		t.Errorf("Check without git = %s", got)
	}
}

func TestClone(t *testing.T) {
	g := gitEnv(t)
	remote := bareRemote(t, g)
	ctx := context.Background()
	dir := t.TempDir()

	// Into a path that does not exist, its parents made.
	path := filepath.Join(dir, "development", "example", "acme")
	var phases []string
	if err := checkout.Clone(ctx, g, remote, path, nil, func(phase string, _ int) { phases = append(phases, phase) }); err != nil {
		t.Fatal(err)
	}
	if got := checkout.Check(ctx, g, remote, path, nil); got != protocol.CheckoutReady {
		t.Fatalf("after the clone: %s", got)
	}
	// Into an empty directory.
	empty := filepath.Join(dir, "empty")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkout.Clone(ctx, g, remote, empty, nil, nil); err != nil {
		t.Fatalf("into an empty directory: %v", err)
	}

	// Never into a path that holds something.
	var refusal *checkout.Refusal
	if err := checkout.Clone(ctx, g, remote, path, nil, nil); !errors.As(err, &refusal) || refusal.Reason != protocol.CloneReasonExists {
		t.Fatalf("into an existing checkout: %v", err)
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := checkout.Clone(ctx, g, remote, file, nil, nil); !errors.As(err, &refusal) || refusal.Reason != protocol.CloneReasonExists {
		t.Fatalf("onto a file: %v", err)
	}
	// Never with credentials in the URL.
	if err := checkout.Clone(ctx, g, "https://user:secret@example.invalid/example/acme.git", filepath.Join(dir, "c"), nil, nil); !errors.As(err, &refusal) || refusal.Reason != protocol.CloneReasonCredentialsInURL {
		t.Fatalf("with credentials: %v", err)
	}
	// Never while another clone writes the path.
	busy := filepath.Join(dir, "busy")
	unlock, ok := checkout.TryLock(busy)
	if !ok {
		t.Fatal("TryLock")
	}
	if err := checkout.Clone(ctx, g, remote, busy, nil, nil); !errors.As(err, &refusal) || refusal.Reason != protocol.CloneReasonBusy {
		t.Fatalf("while busy: %v", err)
	}
	unlock()

	// A failed clone leaves nothing behind, and an empty directory empty.
	var failure *checkout.Failure
	gone := filepath.Join(dir, "gone", "acme")
	if err := checkout.Clone(ctx, g, filepath.Join(dir, "no-such.git"), gone, nil, nil); !errors.As(err, &failure) || failure.Reason != protocol.CloneReasonGitFailed {
		t.Fatalf("from a missing remote: %v", err)
	}
	if _, err := os.Stat(gone); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a failed clone left %s: %v", gone, err)
	}
	if failure.Message == "" || strings.Contains(failure.Message, "\n") {
		t.Fatalf("failure message %q", failure.Message)
	}
	keep := filepath.Join(dir, "keep")
	if err := os.Mkdir(keep, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkout.Clone(ctx, g, filepath.Join(dir, "no-such.git"), keep, nil, nil); !errors.As(err, &failure) {
		t.Fatalf("into an empty directory from a missing remote: %v", err)
	}
	if entries, err := os.ReadDir(keep); err != nil || len(entries) != 0 {
		t.Fatalf("the empty directory after a failed clone: %v, %v", entries, err)
	}
}

func TestScrubAndMessage(t *testing.T) {
	got := checkout.Scrub("fatal: unable to access 'https://user:secret@example.com/example/acme.git/': denied")
	if strings.Contains(got, "secret") || strings.Contains(got, "user") || !strings.Contains(got, "https://example.com/example/acme.git") {
		t.Fatalf("Scrub = %q", got)
	}
	if m := checkout.Message(strings.Repeat("é", 300)); len([]rune(m)) != protocol.MaxCloneMessageRunes {
		t.Fatalf("Message has %d runes", len([]rune(m)))
	}
}

func TestLockWaits(t *testing.T) {
	unlock, ok := checkout.TryLock("/tmp/example/acme")
	if !ok {
		t.Fatal("TryLock")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := checkout.Lock(ctx, "/tmp/example/acme/"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Lock while held = %v", err)
	}
	got := make(chan error, 1)
	go func() {
		u, err := checkout.Lock(context.Background(), "/tmp/example/acme")
		if err == nil {
			u()
		}
		got <- err
	}()
	unlock()
	if err := <-got; err != nil {
		t.Fatal(err)
	}
}
