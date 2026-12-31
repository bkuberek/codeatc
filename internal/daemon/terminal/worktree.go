package terminal

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/redact"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// removal is one worktree to remove, whoever asked for it: the end of its session, atcd's start, the daily sweep or
// the owner.
type removal struct {
	laneID string
	// launchID is the launch whose ledger entry the removal updates: an entry of another launch of the lane (a
	// relaunch that replaced it) is left as it is.
	launchID   string
	generation int
	path       string
	branch     string
	checkout   string
	force      bool
}

// removeRequested applies a worktree_removals item of desired state: the owner asked for it, with force after
// confirming. What atcd knows of the lane's worktree from its own ledger fills in what the item leaves out. A removal
// never applies to a lane that runs again: one with a launch in progress, whose entry is live, or of a later
// generation than the item's (the lane was relaunched, into the same worktree, after the owner asked), is answered
// session.worktree_kept, reason in_use, and nothing is removed (terminal.md, "Worktrees"). The check runs under the
// removal locks, which a launch that reuses the worktree takes too: a launch either is in progress when the check
// runs, or finds the worktree gone once the removal is over.
func (h *Handler) removeRequested(item protocol.WorktreeRemoval) {
	if h.removalLocking != nil {
		h.removalLocking(item.LaneID)
	}
	if h.removeRequestedLocked(item) {
		h.markApplied(removalKey(item), "refused")
		return
	}
	h.markApplied(removalKey(item), "done")
}

// removeRequestedLocked is removeRequested under the removal locks. It says whether the removal was refused.
func (h *Handler) removeRequestedLocked(item protocol.WorktreeRemoval) (refused bool) {
	r := removal{laneID: item.LaneID, generation: item.Generation, path: item.Path, force: item.Force}
	h.worktreeMu.Lock()
	defer h.worktreeMu.Unlock()
	defer h.lockWorktreePath(r.path)()
	e, ok := h.ledger.get(item.LaneID)
	if detail := relaunchedDetail(e, ok, item, h.launchInProgress(item.LaneID)); detail != "" {
		h.refuseRemoval(r, detail)
		return true
	}
	if ok {
		r.launchID, r.branch, r.checkout = e.LaunchID, e.Branch, e.Checkout
		if r.generation < 1 {
			r.generation = e.Generation
		}
	}
	if r.generation < 1 {
		r.generation = 1
	}
	h.removeWorktreeLocked(h.ctx, r)
	return false
}

// relaunchedDetail says why a removal the owner asked for must not touch the lane's worktree now, or is empty when it
// may: a launch of the lane is in progress, the lane's entry is live, or it belongs to a later generation than the
// one the removal was asked for.
func relaunchedDetail(e entry, found bool, item protocol.WorktreeRemoval, launching bool) string {
	switch {
	case launching:
		return "the lane is being launched again: a worktree is not removed under a starting session"
	case !found:
		return ""
	case e.State == stateLive && item.Generation >= 1 && e.Generation > item.Generation:
		return fmt.Sprintf("the lane runs again (generation %d): a worktree is not removed under a running session", e.Generation)
	case e.State == stateLive:
		return fmt.Sprintf("the lane's process (generation %d) is not seen to end yet: a worktree is not removed under a running session", e.Generation)
	case item.Generation >= 1 && e.Generation > item.Generation:
		return fmt.Sprintf("the removal was asked for generation %d and the lane was relaunched since (generation %d)", item.Generation, e.Generation)
	}
	return ""
}

// refuseRemoval answers a removal that atcd does not carry out with session.worktree_kept, reason in_use, so that the
// console drops the request; the ledger is left as it is.
func (h *Handler) refuseRemoval(r removal, detail string) {
	detail = keptDetail(detail)
	h.cfg.Logger.Info("a worktree removal was refused", "lane", r.laneID, "reason", protocol.KeptInUse, "detail", detail)
	h.emit(protocol.EventSessionWorktreeKept, r.laneID, max(r.generation, 1), protocol.WorktreeKept{
		Path: r.path, Reason: protocol.KeptInUse, Detail: detail,
	})
}

// cleanWorktree is the cleanup that runs when a managed session with a worktree ends: all three checks of
// terminal.md, "Worktrees", must pass, and a worktree that fails one is kept. It returns what became of the worktree,
// or nil when the lane has none left to clean.
func (h *Handler) cleanWorktree(ctx context.Context, laneID, launchID string) *protocol.WorktreeOutcome {
	e, ok := h.ledger.get(laneID)
	if !ok || e.LaunchID != launchID || e.WorktreePath == "" || e.Worktree == worktreeNone || e.State == stateLive {
		return nil
	}
	if e.KeepWorktree {
		h.retainWorktree(laneID, launchID)
		return &protocol.WorktreeOutcome{Path: e.WorktreePath, Outcome: protocol.WorktreeOutcomeKept, Reason: protocol.KeptRetained}
	}
	out := h.removeWorktree(ctx, removal{
		laneID: e.LaneID, launchID: e.LaunchID, generation: e.Generation, path: e.WorktreePath, branch: e.Branch, checkout: e.Checkout,
	})
	return &out
}

// removeWorktree runs the checks (unless the removal is forced), removes the worktree, reports
// session.worktree_removed or session.worktree_kept, and returns which of the two it was.
func (h *Handler) removeWorktree(ctx context.Context, r removal) protocol.WorktreeOutcome {
	h.worktreeMu.Lock()
	defer h.worktreeMu.Unlock()
	defer h.lockWorktreePath(r.path)()
	return h.removeWorktreeLocked(ctx, r)
}

// removeWorktreeLocked is removeWorktree for a caller that holds worktreeMu and the lock of the worktree's path.
func (h *Handler) removeWorktreeLocked(ctx context.Context, r removal) (out protocol.WorktreeOutcome) {
	env := h.cfg.Environ()
	out = protocol.WorktreeOutcome{Path: r.path, Outcome: protocol.WorktreeOutcomeRemoved}

	kept := func(reason, detail string) {
		out = protocol.WorktreeOutcome{Path: r.path, Outcome: protocol.WorktreeOutcomeKept, Reason: reason}
		detail = keptDetail(detail)
		h.cfg.Logger.Info("a worktree was kept", "lane", r.laneID, "reason", reason, "detail", detail)
		h.emit(protocol.EventSessionWorktreeKept, r.laneID, r.generation, protocol.WorktreeKept{
			Path: r.path, Reason: reason, Detail: detail,
		})
		h.markWorktree(r.laneID, r.launchID, worktreeKept)
	}

	if _, err := os.Stat(r.path); errors.Is(err, fs.ErrNotExist) {
		// Someone removed the directory: git only needs to forget the worktree.
		if r.checkout != "" {
			_, _ = h.git(ctx, env, h.cfg.Timing.GitLimit, r.checkout, "worktree", "prune")
		}
		h.worktreeGone(r, false)
		return
	}
	if r.checkout == "" {
		checkout, err := h.mainCheckout(ctx, env, r.path)
		if err != nil {
			kept(protocol.KeptRemoveFailed, err.Error())
			return
		}
		r.checkout = checkout
	}
	if r.branch == "" {
		if head, err := h.git(ctx, env, h.cfg.Timing.GitLimit, r.path, "rev-parse", "--abbrev-ref", "HEAD"); err == nil && strings.TrimSpace(head) != "HEAD" {
			r.branch = strings.TrimSpace(head)
		}
	}

	if r.force {
		// Forced removal skips the checks and keeps the branch.
		if _, err := h.git(ctx, env, h.cfg.Timing.GitLimit, r.checkout, "worktree", "remove", "--force", r.path); err != nil {
			kept(protocol.KeptRemoveFailed, err.Error())
			return
		}
		h.worktreeGone(r, false)
		return
	}

	// Check 1: no process has its working directory inside the path.
	holders, err := h.cwdInside(ctx, r.path)
	switch {
	case err != nil:
		kept(protocol.KeptRemoveFailed, "the processes of the machine could not be checked: "+err.Error())
		return
	case len(holders) > 0:
		kept(protocol.KeptInUse, inUseDetail(holders))
		return
	}
	// Check 2: nothing is uncommitted.
	status, err := h.git(ctx, env, h.cfg.Timing.GitLimit, r.path, "status", "--porcelain")
	switch {
	case err != nil:
		kept(protocol.KeptRemoveFailed, err.Error())
		return
	case strings.TrimSpace(status) != "":
		kept(protocol.KeptUncommitted, "the worktree has uncommitted changes")
		return
	}
	// Check 3: every commit of the branch is on a remote.
	tip := r.branch
	if tip == "" {
		tip = "HEAD"
	}
	count, err := h.git(ctx, env, h.cfg.Timing.GitLimit, r.path, "rev-list", "--count", tip, "--not", "--remotes")
	switch {
	case err != nil:
		kept(protocol.KeptRemoveFailed, err.Error())
		return
	case strings.TrimSpace(count) != "0":
		kept(protocol.KeptUnpushed, fmt.Sprintf("%s commits of the branch are on no remote", strings.TrimSpace(count)))
		return
	}

	// The only lock atcd lifts is the initializing lock of a worktree its ledger records for an ended lane, under the
	// current worktree root, after the checks above passed. Other locks keep the worktree.
	unlocked := false
	if e, ok := h.ledger.get(r.laneID); ok && e.LaunchID == r.launchID && e.State != stateLive && e.Worktree != worktreeNone && e.WorktreePath == r.path &&
		h.ownedWorktreePath(r.path) && h.initializingWorktree(ctx, env, r.path) {
		if _, err := h.git(ctx, env, h.cfg.Timing.GitLimit, r.checkout, "worktree", "unlock", r.path); err != nil {
			kept(protocol.KeptRemoveFailed, err.Error())
			return
		}
		unlocked = true
	}
	if _, err := h.git(ctx, env, h.cfg.Timing.GitLimit, r.checkout, "worktree", "remove", r.path); err != nil {
		detail := err.Error()
		if unlocked {
			// The worktree is still there: it is locked again, as it was.
			if _, lockErr := h.git(ctx, env, h.cfg.Timing.GitLimit, r.checkout, "worktree", "lock", "--reason", initializingLock, r.path); lockErr != nil {
				detail += "; the worktree could not be locked again: " + lockErr.Error()
			}
		}
		kept(protocol.KeptRemoveFailed, detail)
		return
	}
	branchDeleted := false
	if r.branch != "" {
		// -d keeps a branch that is not merged.
		_, err := h.git(ctx, env, h.cfg.Timing.GitLimit, r.checkout, "branch", "-d", r.branch)
		branchDeleted = err == nil
	}
	h.worktreeGone(r, branchDeleted)
	return out
}

// worktreeGone reports a removed worktree and updates the ledger: an entry whose session is closed has nothing left.
func (h *Handler) worktreeGone(r removal, branchDeleted bool) {
	h.cfg.Logger.Info("a worktree was removed", "lane", r.laneID, "branch_deleted", branchDeleted)
	h.emit(protocol.EventSessionWorktreeRemoved, r.laneID, r.generation, protocol.WorktreeRemoved{Path: r.path, BranchDeleted: branchDeleted})
	if e, ok := h.ledger.get(r.laneID); ok && e.LaunchID == r.launchID {
		if e.State == stateClosed && e.PendingExit == nil {
			_ = h.ledger.forget(r.laneID, r.launchID)
			return
		}
		h.markWorktree(r.laneID, r.launchID, worktreeNone)
	}
}

// markWorktree records what became of the worktree in the lane's entry while it is the entry of the launch.
func (h *Handler) markWorktree(laneID, launchID, state string) {
	_ = h.ledger.modify(laneID, func(e *entry) bool {
		if e.LaunchID != launchID {
			return false
		}
		e.Worktree = state
		return true
	})
}

// mainCheckout finds the checkout a worktree belongs to: the directory that holds the repository's .git.
func (h *Handler) mainCheckout(ctx context.Context, env []string, path string) (string, error) {
	out, err := h.git(ctx, env, h.cfg.Timing.GitLimit, path, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	common := strings.TrimSpace(out)
	if filepath.Base(common) != ".git" {
		return "", fmt.Errorf("the repository of %s has no checkout to remove the worktree from", path)
	}
	return filepath.Dir(common), nil
}

// cwdHolder is a process whose working directory is in a worktree.
type cwdHolder struct {
	pid     int
	command string
}

// maxNamedHolders is how many of the processes that keep a worktree in use its detail names (terminal.md,
// "Worktrees").
const maxNamedHolders = 5

// inUseDetail is the detail of a worktree kept in_use: the processes that have their working directory in it, by
// command name and PID, at most maxNamedHolders of them, and how many more there are.
func inUseDetail(holders []cwdHolder) string {
	named := make([]string, 0, min(len(holders), maxNamedHolders))
	for _, p := range holders[:min(len(holders), maxNamedHolders)] {
		command := p.command
		if command == "" {
			command = "a process"
		}
		named = append(named, fmt.Sprintf("%s (pid %d)", command, p.pid))
	}
	detail := "a process has its working directory in the worktree: "
	if len(holders) > 1 {
		detail = "processes have their working directory in the worktree: "
	}
	detail += strings.Join(named, ", ")
	if more := len(holders) - len(named); more > 0 {
		detail += fmt.Sprintf(", and %d more", more)
	}
	return detail
}

// cwdInside lists the processes that have their working directory in dir or below it, in PID order (Linux:
// /proc/*/cwd and /proc/*/comm; macOS: lsof -d cwd -Fpcn).
func (h *Handler) cwdInside(ctx context.Context, dir string) ([]cwdHolder, error) {
	want := resolvePath(dir)
	inside := func(cwd string) bool {
		cwd = filepath.Clean(strings.TrimSuffix(cwd, " (deleted)"))
		return cwd == want || strings.HasPrefix(cwd, want+string(filepath.Separator))
	}
	var holders []cwdHolder
	if runtime.GOOS == "linux" {
		entries, err := os.ReadDir("/proc")
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			pid, err := strconv.Atoi(e.Name())
			if err != nil {
				continue
			}
			if cwd, err := os.Readlink(filepath.Join("/proc", e.Name(), "cwd")); err == nil && inside(cwd) {
				comm, _ := os.ReadFile(filepath.Join("/proc", e.Name(), "comm"))
				holders = append(holders, cwdHolder{pid: pid, command: strings.TrimSpace(string(comm))})
			}
		}
		slices.SortFunc(holders, func(a, b cwdHolder) int { return a.pid - b.pid })
		return holders, nil
	}
	out, err := h.cfg.Run(ctx, "lsof", "-w", "-d", "cwd", "-Fpcn")
	if err != nil && !exitStatus(err) {
		return nil, err
	}
	return lsofHolders(string(out), inside), nil
}

// lsofHolders reads the processes whose working directory passes inside from lsof's -Fpcn output: a p line starts
// each process, and its c and n lines follow.
func lsofHolders(out string, inside func(string) bool) []cwdHolder {
	var holders []cwdHolder
	var current cwdHolder
	for line := range strings.SplitSeq(out, "\n") {
		if line == "" {
			continue
		}
		value := line[1:]
		switch line[0] {
		case 'p':
			pid, err := strconv.Atoi(value)
			if err != nil {
				pid = 0
			}
			current = cwdHolder{pid: pid}
		case 'c':
			current.command = value
		case 'n':
			if current.pid > 0 && strings.HasPrefix(value, "/") && inside(value) {
				holders = append(holders, current)
			}
		}
	}
	slices.SortFunc(holders, func(a, b cwdHolder) int { return a.pid - b.pid })
	return holders
}

func (h *Handler) retainWorktree(lane, launchID string) {
	h.worktreeMu.Lock()
	defer h.worktreeMu.Unlock()
	e, ok := h.ledger.get(lane)
	if !ok || e.LaunchID != launchID || e.Worktree == worktreeNone || e.Worktree == worktreeKept || e.State == stateLive {
		return
	}
	if h.emit(protocol.EventSessionWorktreeKept, lane, e.Generation, protocol.WorktreeKept{Path: e.WorktreePath, Reason: protocol.KeptRetained, Detail: "Retained after an automatic idle stop; remove explicitly when review is complete."}) {
		h.markWorktree(lane, launchID, worktreeKept)
	}
}

// keptDetail is what a kept worktree reports of why: the text with what looks like a credential taken out, then cut
// to the limit, so a credential the cut would split is gone before it.
func keptDetail(text string) string {
	text, _ = redact.Text(text)
	return truncate(text, stderrLimit)
}

// initializingLock is the reason Git gives the lock it holds on a worktree while `git worktree add` runs, and
// leaves behind when that does not finish.
const initializingLock = "initializing"

// ownedWorktreePath says whether path lies below the current worktree root, with links followed on both sides.
func (h *Handler) ownedWorktreePath(path string) bool {
	// Only a path that exists counts: a missing one cannot be checked for links that lead out of the root.
	if _, err := os.Lstat(path); err != nil {
		return false
	}
	root := protocol.WorktreeRoot(h.cfg.Home)
	if provider, ok := h.host.(interface{ WorktreeRoot() string }); ok {
		if configured := provider.WorktreeRoot(); configured != "" {
			root = configured
		}
	}
	rel, err := filepath.Rel(resolvePath(root), resolvePath(path))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// initializingWorktree says whether Git holds the worktree at path locked for exactly the reason "initializing".
func (h *Handler) initializingWorktree(ctx context.Context, env []string, path string) bool {
	dir, err := h.git(ctx, env, h.cfg.Timing.GitLimit, path, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return false
	}
	reason, err := os.ReadFile(filepath.Join(strings.TrimSpace(dir), "locked"))
	return err == nil && strings.TrimSpace(string(reason)) == initializingLock
}

// keyLocks hands out one lock for each key.
type keyLocks struct {
	mu   sync.Mutex
	held map[string]*keyLock
}

type keyLock struct {
	mu    sync.Mutex
	users int
}

// lock waits for the lock of key and returns the function that gives it back.
func (k *keyLocks) lock(key string) (unlock func()) {
	k.mu.Lock()
	if k.held == nil {
		k.held = map[string]*keyLock{}
	}
	l := k.held[key]
	if l == nil {
		l = &keyLock{}
		k.held[key] = l
	}
	l.users++
	k.mu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		k.mu.Lock()
		if l.users--; l.users == 0 {
			delete(k.held, key)
		}
		k.mu.Unlock()
	}
}

// failSpawn reports a launch that failed after its directory was prepared (terminal.md, "Launch flow"). A worktree the
// launch added is removed again, and a branch it made with it deleted: nothing ran in them and no ledger entry records
// them, so left there they would hold the branch with no cleanup or sweep to free it. A worktree the launch found
// already there (a lane's relaunch, or a retried launch that did not add it before atcd restarted) is the lane's and
// stays. When the removal fails, or Git keeps the branch, the failure's detail says so.
func (h *Handler) failSpawn(ctx context.Context, item protocol.LaunchItem, ws workspace, f *failure) {
	if ws.added {
		branchErr, err := h.dropAddedWorktree(ctx, ws)
		switch {
		case err != nil:
			h.cfg.Logger.Warn("the worktree of a failed launch could not be removed", "lane", item.LaneID, "error", err)
			f = &failure{code: f.code, detail: fmt.Sprintf("%s; the worktree %s it added could not be removed (%v): remove it with `git worktree remove %s` in %s",
				f.detail, ws.worktreePath, err, ws.worktreePath, ws.checkout)}
		case branchErr != nil:
			h.cfg.Logger.Warn("the branch of a failed launch was kept", "lane", item.LaneID, "branch", ws.branch, "error", branchErr)
			f = &failure{code: f.code, detail: fmt.Sprintf("%s; the branch %s it made was kept (%v): a later launch on it starts from where it points, not from a fresh base, so review it in %s and delete it if it holds nothing to keep",
				f.detail, ws.branch, branchErr, ws.checkout)}
		}
	}
	h.failLaunch(item, f)
}

// failOpened reports a launch that failed once tmux may have started its session: Open returned an error, or the
// session's pane could not be read and its session not closed. Its worktree is removed only when no session of the
// launch is there, because the CLI may run in it; otherwise it is kept and the failure's detail says so.
func (h *Handler) failOpened(ctx context.Context, item protocol.LaunchItem, ws workspace, name string, f *failure) {
	if ws.added {
		if why := h.sessionMayRun(ctx, item, name); why != "" {
			h.cfg.Logger.Warn("the worktree of a failed launch is kept: its session may still run", "lane", item.LaneID, "reason", why)
			f = &failure{code: f.code, detail: fmt.Sprintf("%s; the worktree %s it added is kept, because %s: once that session is gone, remove it with `git worktree remove %s` in %s",
				f.detail, ws.worktreePath, why, ws.worktreePath, ws.checkout)}
			h.failLaunch(item, f)
			return
		}
	}
	h.failSpawn(ctx, item, ws, f)
}

// sessionMayRun says why a session of the launch may still be there, or "" when tmux shows none: no session carries
// the launch's @lab_launch, and none has the session's name with no @lab_launch (tmux sets the options after it
// creates the session, so a failure in between leaves it unmarked).
func (h *Handler) sessionMayRun(ctx context.Context, item protocol.LaunchItem, name string) string {
	sessions, err := h.listSessions(ctx)
	switch {
	case errors.Is(err, tmux.ErrNotFound):
		return ""
	case err != nil:
		return fmt.Sprintf("tmux cannot list its sessions (%s), so its session may still run there", scrub(err.Error()))
	}
	for _, s := range sessions {
		if s.Launch == item.LaunchID || (s.Name == name && s.Launch == "") {
			return fmt.Sprintf("its tmux session %s is still there", s.Name)
		}
	}
	return ""
}

// dropAddedWorktree removes a worktree the launch added, without --force so Git keeps one that has changes, and
// deletes the branch when the launch made it (-d keeps a branch that is not merged). err is the removal's failure,
// and branchErr the branch deletion's.
func (h *Handler) dropAddedWorktree(ctx context.Context, ws workspace) (branchErr, err error) {
	defer h.lockWorktreePath(ws.worktreePath)()
	env := h.cfg.Environ()
	if _, err := h.git(ctx, env, h.cfg.Timing.GitLimit, ws.checkout, "worktree", "remove", ws.worktreePath); err != nil {
		return nil, err
	}
	if ws.newBranch {
		_, branchErr = h.git(ctx, env, h.cfg.Timing.GitLimit, ws.checkout, "branch", "-d", ws.branch)
	}
	return branchErr, nil
}

// lockWorktreePath waits for the lock of the worktree at path, with paths compared by the real path of their
// directory, and returns the function that gives it back.
func (h *Handler) lockWorktreePath(path string) (unlock func()) {
	return h.worktreePaths.lock(filepath.Join(resolvePath(filepath.Dir(path)), filepath.Base(path)))
}
