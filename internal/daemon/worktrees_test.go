package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// writeFile writes a file of size bytes, with its parents.
func writeFile(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
}

// worktreeAt makes a directory that Git would take for a worktree: its .git is a file.
func worktreeAt(t *testing.T, dir string, size int) {
	t.Helper()
	writeFile(t, filepath.Join(dir, ".git"), 0)
	writeFile(t, filepath.Join(dir, "work.bin"), size)
}

func TestCountWorktreesCountsTheWorktreesBelowTheRoot(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "real")
	worktreeAt(t, filepath.Join(target, "example", "repo", "L1"), 64<<10)
	worktreeAt(t, filepath.Join(target, "example", "repo", "L2"), 64<<10)
	worktreeAt(t, filepath.Join(target, "demo", "L3"), 64<<10)
	// Not worktrees: a checkout (its .git is a directory), one too deep, and one a link leads to.
	writeFile(t, filepath.Join(target, "example", "checkout", ".git", "HEAD"), 10)
	worktreeAt(t, filepath.Join(target, "a", "b", "c", "d", "deep"), 64<<10)
	worktreeAt(t, filepath.Join(base, "outside", "L4"), 64<<10)
	if err := os.Symlink(filepath.Join(base, "outside"), filepath.Join(target, "link")); err != nil {
		t.Fatal(err)
	}
	// The root is reached through a link, as a home on macOS reaches /private through one.
	root := filepath.Join(base, "root")
	if err := os.Symlink(target, root); err != nil {
		t.Fatal(err)
	}

	got := countWorktrees(context.Background(), root, time.Minute)
	if got.Count != 3 || got.Partial {
		t.Errorf("usage = %+v, want 3 worktrees, complete", got)
	}
	if got.Bytes < 3*64<<10 || got.Bytes > 3*(64<<10+64<<10) {
		t.Errorf("bytes = %d, want about %d", got.Bytes, 3*64<<10)
	}
}

func TestCountWorktreesOfAMissingRootIsZero(t *testing.T) {
	got := countWorktrees(context.Background(), filepath.Join(t.TempDir(), "missing"), time.Minute)
	if got != (protocol.WorktreeUsage{}) {
		t.Errorf("usage = %+v", got)
	}
}

func TestACountThatRunsOutOfTimeIsPartial(t *testing.T) {
	root := t.TempDir()
	worktreeAt(t, filepath.Join(root, "example", "L1"), 1)
	if got := countWorktrees(context.Background(), root, 0); !got.Partial {
		t.Errorf("usage = %+v, want partial", got)
	}
}

// Sizing runs after the search, so worktrees too large to size in time still count: only the bytes fall short.
func TestASizeThatRunsOutOfTimeStillCountsEveryWorktree(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"L1", "L2", "L3"} {
		worktreeAt(t, filepath.Join(root, "example", name), 1)
	}
	sized := 0
	saved := sizeWorktree
	t.Cleanup(func() { sizeWorktree = saved })
	sizeWorktree = func(context.Context, string) (int64, bool) {
		sized++
		return 4096, false // the first worktree alone uses up the time
	}
	got := countWorktrees(context.Background(), root, time.Minute)
	if got.Count != 3 || !got.Partial || got.Bytes != 4096 || sized != 1 {
		t.Errorf("usage = %+v after %d sizes, want 3 worktrees, partial, 4096 bytes after 1 size", got, sized)
	}
}

func TestTheReportCarriesTheWorktreeCount(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	m := newTestMachine(t, &staticSampler{healthySample()}, &now)
	m.Measure(context.Background(), 10*time.Second, 0)
	if report, _ := m.PendingReport(); report == nil || report.Worktrees != nil {
		t.Fatalf("a report before the first count carries worktrees: %+v", report)
	}
	m.SetWorktrees(protocol.WorktreeUsage{Count: 5, Bytes: 3 << 30}, now)
	now = now.Add(2 * time.Second)
	m.Measure(context.Background(), 10*time.Second, 0)
	report, _ := m.PendingReport()
	if report == nil || report.Worktrees == nil || *report.Worktrees != (protocol.WorktreeUsage{Count: 5, Bytes: 3 << 30, CheckedAgeMs: 2000}) {
		t.Fatalf("report worktrees = %+v", report.Worktrees)
	}
	if err := report.Validate(); err != nil {
		t.Fatal(err)
	}
}
