package terminal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	clonelock "github.com/bkuberek/codeatc/internal/checkout"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// gitError is a git command that failed, with the first 2 KiB of its standard error.
type gitError struct {
	args   []string
	detail string
}

func (e *gitError) Error() string {
	return fmt.Sprintf("git %s: %s", e.args[0], e.detail)
}

// git runs a git command in dir (or the current directory when empty) with GIT_TERMINAL_PROMPT=0, so a
// credential prompt fails instead of waiting for a keyboard nobody holds, and a limit of time.
func (h *Handler) git(ctx context.Context, env []string, limit time.Duration, dir string, args ...string) (string, error) {
	path, ok := h.cfg.Prober.Lookup("git")
	if !ok {
		var err error
		if path, err = exec.LookPath("git"); err != nil {
			return "", &gitError{args: args, detail: "git is not installed"}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = dir
	cmd.Env = append(slicesClone(env), "GIT_TERMINAL_PROMPT=0")
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.String(), nil
	}
	if ctx.Err() != nil {
		return "", &gitError{args: args, detail: fmt.Sprintf("it did not finish within %s", limit)}
	}
	detail := scrub(stderr.String())
	if detail == "" {
		detail = err.Error()
	}
	return stdout.String(), &gitError{args: args, detail: detail}
}

func slicesClone(s []string) []string { return append([]string(nil), s...) }

// failure is a launch that cannot go on: the code of session.launch_failed and what to tell the owner.
type failure struct {
	code   string
	detail string
}

func (f *failure) Error() string { return f.code + ": " + f.detail }

func fail(code, format string, args ...any) *failure {
	return &failure{code: code, detail: fmt.Sprintf(format, args...)}
}

// workspace is the directory a launch runs in, and the worktree behind it when there is one.
type workspace struct {
	dir          string
	checkout     string
	worktreePath string
	branch       string
	warnings     []string
	// readOnly are the real paths of a Codex launch's folders it may not write (folders.md, "Who writes").
	readOnly []string
}

// prepareWorkspace makes the directory of a launch: the checkout for mode "checkout", or a worktree for mode
// "worktree" (terminal.md, "Worktrees"). A checkout that is not there is cloned for either mode.
func (h *Handler) prepareWorkspace(ctx context.Context, item protocol.LaunchItem) (workspace, *failure) {
	// Repository maintenance is the daemon’s work, not an agent session.
	env := h.cfg.Environ()
	if item.Mode == protocol.ModeDirectory {
		// A directory launch runs where the launch says, as it is: atcd clones nothing and adds no worktree.
		ws := workspace{dir: item.Directory, checkout: item.Directory}
		if info, err := os.Stat(item.Directory); err != nil {
			return ws, fail(protocol.LaunchCheckoutMissing, "the directory %s cannot be read: %v", item.Directory, err)
		} else if !info.IsDir() {
			return ws, fail(protocol.LaunchCheckoutMissing, "%s is not a directory", item.Directory)
		}
		return ws, nil
	}
	checkout := item.Project.CheckoutPath
	ws := workspace{dir: checkout, checkout: checkout}
	// A Clone here of the same path, or of one above or below it, may be writing it: the launch waits for it, then
	// looks at what it left (terminal.md, "Worktrees").
	unlock, err := clonelock.Lock(ctx, checkout)
	if err != nil {
		return ws, fail(protocol.LaunchCheckoutMissing, "the checkout %s is being cloned and the launch stopped waiting: %v", checkout, err)
	}
	failed := h.ensureCheckout(ctx, item, env)
	unlock()
	if failed != nil {
		return ws, failed
	}
	if item.Mode == protocol.ModeCheckout {
		return ws, nil
	}
	return h.prepareWorktree(ctx, item, env, ws)
}

// ensureCheckout makes sure the launch's checkout is the top of a Git work tree. A path with nothing there, an empty
// directory, or one that holds only other checkouts of the registry nested below it is cloned into, as Clone here
// does; anything else is refused, so a launch never starts in a directory that is not a repository. The caller holds
// the checkout's clone lock.
func (h *Handler) ensureCheckout(ctx context.Context, item protocol.LaunchItem, env []string) *failure {
	checkout := item.Project.CheckoutPath
	git := clonelock.Git{Env: env, Limit: h.cfg.Timing.CloneLimit}
	if path, ok := h.cfg.Prober.Lookup("git"); ok {
		git.Path = path
	}
	info, err := os.Stat(checkout)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fail(protocol.LaunchCheckoutMissing, "the checkout %s cannot be read: %v", checkout, err)
	case !info.IsDir():
		return fail(protocol.LaunchCheckoutMissing, "the checkout %s is not a directory", checkout)
	case clonelock.IsTopLevel(ctx, git, checkout):
		return nil
	}
	nested := protocol.RegistryCheckoutPaths(h.host.Projects())
	if err == nil {
		if room, err := clonelock.Placeholder(checkout, nested); err != nil || !room {
			return fail(protocol.LaunchCheckoutMissing,
				"the checkout %s is not a Git repository and holds files of its own: move them, or set another path for the repository", checkout)
		}
	}
	if item.Project.RepoURL == "" {
		return fail(protocol.LaunchCheckoutMissing, "the checkout %s is missing and the project has no repository URL to clone", checkout)
	}
	err = clonelock.CloneLocked(ctx, git, item.Project.RepoURL, checkout, nested, nil)
	var refusal *clonelock.Refusal
	var failure *clonelock.Failure
	switch {
	case err == nil:
		return nil
	case errors.As(err, &refusal):
		return fail(protocol.LaunchCheckoutMissing, "the checkout %s cannot be cloned: %s", checkout, refusal.Message)
	case errors.As(err, &failure):
		return fail(protocol.LaunchCheckoutMissing, "the checkout %s could not be cloned: %s", checkout, failure.Message)
	}
	return fail(protocol.LaunchCheckoutMissing, "the checkout %s could not be cloned: %v", checkout, err)
}

func (h *Handler) prepareWorktree(ctx context.Context, item protocol.LaunchItem, env []string, ws workspace) (workspace, *failure) {
	spec := item.Worktree
	checkout := ws.checkout
	ws.worktreePath, ws.branch, ws.dir = spec.Path, spec.Branch, spec.Path

	if _, err := h.git(ctx, env, h.cfg.Timing.GitLimit, checkout, "check-ref-format", "--branch", spec.Branch); err != nil {
		return ws, fail(protocol.LaunchWorktreeFailed, "the branch name %q is not valid: %v", spec.Branch, err)
	}
	// A retried launch finds its worktree already there, on the same branch.
	if h.ownedWorktreePath(spec.Path) && h.initializingWorktree(ctx, env, spec.Path) {
		if old, ok := h.ledger.get(item.LaneID); ok && old.State == stateLive {
			return ws, fail(protocol.LaunchWorktreeFailed, "worktree initialization is still owned by a live lane")
		}
		if err := h.ledger.put(entry{LaneID: item.LaneID, LaunchID: item.LaunchID, Generation: item.Generation, State: stateClosed, Checkout: checkout, WorktreePath: spec.Path, Branch: spec.Branch, Worktree: worktreePresent}); err != nil {
			return ws, fail(protocol.LaunchWorktreeFailed, "cannot record interrupted worktree initialization: %v", err)
		}
		h.cleanWorktree(ctx, item.LaneID)
		return ws, fail(protocol.LaunchWorktreeFailed, "worktree initialization was interrupted; safe cleanup attempted; retry the launch")
	}
	if h.isWorktreeOf(ctx, env, checkout, spec.Path, spec.Branch) {
		return ws, nil
	}

	for _, e := range h.ledger.all() {
		if e.State != stateLive && e.Worktree != worktreeNone && e.Branch == spec.Branch && e.Checkout == checkout {
			return ws, fail(protocol.LaunchWorktreeFailed, "branch %q is held by ended lane %s at %s; review and remove that worktree before retrying; if Git reports it locked, explicitly unlock it first", spec.Branch, e.LaneID, e.WorktreePath)
		}
	}

	base := spec.BaseRef
	if _, err := h.git(ctx, env, h.cfg.Timing.FetchLimit, checkout, "fetch", "origin", item.Project.DefaultBranch); err != nil {
		h.cfg.Logger.Warn("fetch failed: the worktree starts from the local default branch", "lane", item.LaneID, "error", err)
		base = item.Project.DefaultBranch
		ws.warnings = append(ws.warnings, protocol.WarningFetchFailed)
	}
	if err := os.MkdirAll(filepath.Dir(spec.Path), 0o755); err != nil {
		return ws, fail(protocol.LaunchWorktreeFailed, "the parent of %s cannot be made: %v", spec.Path, err)
	}
	args := []string{"worktree", "add", spec.Path, spec.Branch}
	if _, err := h.git(ctx, env, h.cfg.Timing.GitLimit, checkout, "rev-parse", "--verify", "--quiet", "refs/heads/"+spec.Branch); err != nil {
		args = []string{"worktree", "add", "-b", spec.Branch, spec.Path, base}
	}
	if _, err := h.git(ctx, env, h.cfg.Timing.GitLimit, checkout, args...); err != nil {
		return ws, fail(protocol.LaunchWorktreeFailed, "%v", err)
	}
	return ws, nil
}

// isWorktreeOf says whether path is a worktree of the checkout's repository that has the branch checked out.
func (h *Handler) isWorktreeOf(ctx context.Context, env []string, checkout, path, branch string) bool {
	if _, err := os.Stat(path); err != nil {
		return false
	}
	out, err := h.git(ctx, env, h.cfg.Timing.GitLimit, checkout, "worktree", "list", "--porcelain")
	if err != nil {
		return false
	}
	listed := false
	for line := range strings.SplitSeq(out, "\n") {
		if rest, ok := strings.CutPrefix(line, "worktree "); ok && clonelock.SameDirectory(rest, path) {
			listed = true
		}
	}
	if !listed {
		return false
	}
	head, err := h.git(ctx, env, h.cfg.Timing.GitLimit, path, "rev-parse", "--abbrev-ref", "HEAD")
	return err == nil && strings.TrimSpace(head) == branch
}

// resolvePath follows symbolic links, as macOS's /var and /tmp need, and cleans the path.
func resolvePath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return filepath.Clean(path)
}
