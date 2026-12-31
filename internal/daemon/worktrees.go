package daemon

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

const (
	// worktreesEvery is how often atcd counts the worktree root (worker-protocol.md, "Heartbeat", worktrees).
	worktreesEvery = 15 * time.Minute
	// worktreesLook is how often atcd looks whether a count is due: the first one waits for desired state to name
	// the root, and a new root is counted at once.
	worktreesLook = time.Minute
	// worktreesLimit is how long one count may take; a count that runs out is partial.
	worktreesLimit = 30 * time.Second
	// worktreesDepth is how many directories below the root a worktree may lie.
	worktreesDepth = 4
)

// watchWorktrees counts the worktrees below the worktree root once desired state names it, again every
// worktreesEvery and whenever the root changes, and keeps the count for the reports.
func (d *daemon) watchWorktrees(ctx context.Context) {
	ticker := time.NewTicker(worktreesLook)
	defer ticker.Stop()
	var counted string
	var at time.Time
	for {
		if root := (hostOf{d}).WorktreeRoot(); root != "" && (root != counted || d.cfg.Now().Sub(at) >= worktreesEvery) {
			usage := countWorktrees(ctx, root, worktreesLimit)
			if ctx.Err() != nil {
				return
			}
			counted, at = root, d.cfg.Now()
			d.machine.SetWorktrees(usage, at)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// countWorktrees counts the Git worktrees below root, the directories whose .git is a file, at most worktreesDepth
// levels down, and adds up the disk space of their files. Links are not followed, and a directory that cannot be read
// is skipped. A root that does not exist holds none. It finds every worktree first and sizes them after, so a few
// large worktrees cannot hide the others from the count. A count that runs past limit stops there and is partial:
// usually only the bytes are then short, the count too only when the search itself ran out.
func countWorktrees(ctx context.Context, root string, limit time.Duration) protocol.WorktreeUsage {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var usage protocol.WorktreeUsage
	errStop := errors.New("stop")
	// The root may itself be a link, as a home on macOS reaches /private through one: the walk starts where it leads.
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	var found []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return errStop
		}
		if err != nil || !entry.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return filepath.SkipDir
		}
		depth := 0
		if rel != "." {
			depth = strings.Count(rel, string(filepath.Separator)) + 1
		}
		if depth > 0 {
			if info, err := os.Lstat(filepath.Join(path, ".git")); err == nil && info.Mode().IsRegular() {
				found = append(found, path)
				return filepath.SkipDir
			}
		}
		if depth >= worktreesDepth {
			return filepath.SkipDir
		}
		return nil
	})
	usage.Count = len(found)
	if errors.Is(err, errStop) {
		usage.Partial = true
	}
	for _, path := range found {
		bytes, complete := sizeWorktree(ctx, path)
		usage.Bytes += bytes
		if !complete {
			usage.Partial = true
			break
		}
	}
	return usage
}

// sizeWorktree is diskUsage; a test replaces it to run out of time while sizing.
var sizeWorktree = diskUsage

// diskUsage adds up the disk space of the files below dir, links not followed, and says whether it finished before
// ctx ended.
func diskUsage(ctx context.Context, dir string) (int64, bool) {
	var total int64
	complete := true
	_ = filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			complete = false
			return filepath.SkipAll
		}
		if err != nil {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		total += allocated(info)
		return nil
	})
	return total, complete
}

// allocated is the disk space a file takes: its allocated blocks where the system says, else its size.
func allocated(info fs.FileInfo) int64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return st.Blocks * 512
	}
	return info.Size()
}
