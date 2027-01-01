package terminal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// maxRecordedChildren bounds the descendants a ledger entry retains (terminal.md, "Stop").
const maxRecordedChildren = 256

// childPoll is how often a child cleanup reads the process table again: each look reads every process.
const childPoll = 200 * time.Millisecond

// rememberChildren retains identities before their parent can exit and lose its ancestry. It prunes identities whose
// process is gone or whose PID another process reused, and writes launches.json only when the set changed.
func (h *Handler) rememberChildren(table *proc.Table, e entry) error {
	found := launchDescendants(table, e)
	return h.ledger.modify(e.LaneID, func(current *entry) bool {
		if current.LaunchID != e.LaunchID {
			return false
		}
		next := make([]protocol.ProcessKey, 0, len(current.Children)+len(found))
		for _, child := range current.Children {
			if p, ok := table.Get(child.PID); ok && p.StartedAt() == child.ProcessStartedAt {
				next = append(next, child)
			}
		}
		for _, child := range found {
			if len(next) >= maxRecordedChildren {
				break
			}
			if !slices.Contains(next, child) {
				next = append(next, child)
			}
		}
		if slices.Equal(next, current.Children) {
			return false
		}
		current.Children = next
		return true
	})
}

func launchDescendants(table *proc.Table, e entry) []protocol.ProcessKey {
	root, ok := table.Get(e.PID)
	if !ok || root.StartedAt() != e.ProcessStartedAt {
		return nil
	}
	var children []protocol.ProcessKey
	for _, pid := range table.Descendants(e.PID) {
		p, _ := table.Get(pid)
		children = append(children, protocol.ProcessKey{PID: pid, ProcessStartedAt: p.StartedAt()})
	}
	return children
}

// ownedChildren joins recorded ancestry with exact inherited launch markers. The source checks the process's user and
// retains only the lane allowlist. It lists candidates only: cleanupPlan leaves the protected ones alone.
func (h *Handler) ownedChildren(ctx context.Context, table *proc.Table, e entry) []proc.Proc {
	known := append(slices.Clone(e.Children), launchDescendants(table, e)...)
	reader, canRead := h.cfg.Procs.(proc.LaneEnvironmentSource)
	var owned []proc.Proc
	for _, p := range table.All() {
		if p.PID <= 1 || p.PID == os.Getpid() || p.StartedAt() < e.ProcessStartedAt {
			continue
		}
		key := protocol.ProcessKey{PID: p.PID, ProcessStartedAt: p.StartedAt()}
		if slices.Contains(known, key) {
			owned = append(owned, p)
			continue
		}
		if canRead {
			lane, err := reader.LaneEnvironment(ctx, p.PID)
			if err == nil && lane.LaneID == e.LaneID && lane.Generation == strconv.Itoa(e.Generation) {
				owned = append(owned, p)
			}
		}
	}
	return owned
}

// cleanupPlan is one look at what a launch's child cleanup still has to do.
type cleanupPlan struct {
	// kill holds the launch's processes a stop ends one by one, by PID and start time.
	kill []protocol.ProcessKey
	// scopeAlive says the launch's dedicated scope still holds a process, and unitKill that it holds no protected one,
	// so the stop may end it as a unit.
	scopeAlive, unitKill bool
}

// done says nothing is left that the cleanup may end.
func (p cleanupPlan) done() bool { return len(p.kill) == 0 && (!p.scopeAlive || !p.unitKill) }

// cleanupPlan reads the process table once and sorts the launch's children and scope members into those a stop ends
// and those it must leave (terminal.md, "Stop").
func (h *Handler) cleanupPlan(ctx context.Context, e entry, run *cleanupRun) (cleanupPlan, error) {
	table, err := h.cfg.Procs.Table(ctx)
	if err != nil {
		return cleanupPlan{}, err
	}
	protect := h.protector(ctx, table)
	var plan cleanupPlan
	add := func(p proc.Proc) {
		key := protocol.ProcessKey{PID: p.PID, ProcessStartedAt: p.StartedAt()}
		if run.skipped[key] || slices.Contains(plan.kill, key) {
			return
		}
		if reason := protect(p); reason != "" {
			run.protected(h, e, key, reason)
			return
		}
		plan.kill = append(plan.kill, key)
	}
	for _, p := range h.ownedChildren(ctx, table, e) {
		add(p)
	}
	if plan.scopeAlive = h.cfg.Scopes.Alive(e.Scope); plan.scopeAlive {
		members, err := h.cfg.Scopes.Members(e.Scope)
		if err != nil {
			return cleanupPlan{}, fmt.Errorf("read the launch scope's processes: %w", err)
		}
		plan.unitKill = true
		var lane []proc.Proc
		for _, pid := range members {
			p, ok := table.Get(pid)
			if !ok {
				// It ended, or started, after the table was read: unknown, so no unit kill this time.
				plan.unitKill = false
				continue
			}
			if reason := protect(p); reason != "" || p.StartedAt() < e.ProcessStartedAt {
				// A protected process in the scope forbids ending the scope as a unit; its other members are ended one
				// by one.
				plan.unitKill = false
				continue
			}
			lane = append(lane, p)
		}
		if !plan.unitKill {
			for _, p := range lane {
				add(p)
			}
		}
	}
	return plan, ctx.Err()
}

// protector returns the reason a process must outlive a stop, or "" for a process the stop may end. It reads atcd's
// ancestry from the table once.
func (h *Handler) protector(ctx context.Context, table *proc.Table) func(proc.Proc) string {
	self := map[int]bool{os.Getpid(): true}
	for _, p := range table.Ancestors(os.Getpid(), table.Len()) {
		self[p.PID] = true
	}
	return func(p proc.Proc) string {
		switch {
		case p.PID <= 1 || self[p.PID]:
			return "atcd or its ancestor"
		case isTmux(p):
			return "tmux"
		}
		if owner, ok := h.cfg.Procs.(proc.OwnerSource); ok {
			uid, err := owner.Owner(ctx, p.PID)
			switch {
			case err != nil:
				return h.unreadableChild(ctx, p.PID, err, "unreadable owner")
			case uid != os.Getuid():
				return "another user"
			}
		}
		flags, err := h.cfg.Procs.Flags(ctx, p.PID)
		if err != nil {
			return h.unreadableChild(ctx, p.PID, err, "unreadable command line")
		}
		if !h.codexHelper(p, flags) {
			return ""
		}
		reader, ok := h.cfg.Procs.(proc.LaneEnvironmentSource)
		if !ok {
			return "Codex helper with an unreadable environment"
		}
		lane, err := reader.LaneEnvironment(ctx, p.PID)
		if err != nil {
			return "Codex helper with an unreadable environment"
		}
		if h.sharedCodexHome(lane) {
			return "shared Codex helper"
		}
		return ""
	}
}

func (h *Handler) unreadableChild(ctx context.Context, pid int, err error, reason string) string {
	// Only an error that says the process is gone counts by itself; any other (a missing file, such as a missing ps)
	// needs a fresh probe to say so, so a live process is never logged as exited.
	if errors.Is(err, proc.ErrGone) || errors.Is(err, syscall.ESRCH) {
		return "already exited"
	}
	if reader, ok := h.cfg.Procs.(proc.Prober); ok {
		if _, probeErr := reader.Probe(ctx, pid); errors.Is(probeErr, proc.ErrGone) {
			return "already exited"
		}
	}
	return reason
}

// isTmux says a process is tmux: a server started from a lane serves sessions that outlive it.
func isTmux(p proc.Proc) bool {
	return filepath.Base(p.Comm) == "tmux" || strings.HasPrefix(p.Comm, "tmux:") || filepath.Base(p.Exe) == "tmux"
}

// codexHelper says a process is a Codex app-server or its pid-update loop.
func (h *Handler) codexHelper(p proc.Proc, flags []string) bool {
	if slices.Contains(flags, "app-server") || slices.Contains(flags, "pid-update-loop") {
		return true
	}
	for _, home := range []string{filepath.Join(h.cfg.Home, ".codex"), h.cfg.CodexHome} {
		if home != "" && strings.HasPrefix(p.Exe, filepath.Join(home, "packages", "app-server-daemon")+"/") {
			return true
		}
	}
	name := filepath.Base(p.Exe)
	codex := name == "codex" || strings.HasPrefix(name, "codex-") || p.Comm == "codex"
	return codex && (slices.Contains(flags, "--listen") || slices.Contains(flags, "--managed-daemon"))
}

// sharedCodexHome says a Codex helper serves the user's real CODEX_HOME: unset, empty, not absolute, or the same
// directory as atcd's. Any other CODEX_HOME is private to the lane.
func (h *Handler) sharedCodexHome(lane proc.LaneEnvironment) bool {
	if !lane.CodexHomeSet || !filepath.IsAbs(lane.CodexHome) {
		return true
	}
	home := sameDir(lane.CodexHome)
	for _, shared := range []string{filepath.Join(h.cfg.Home, ".codex"), h.cfg.CodexHome} {
		if shared != "" && sameDir(shared) == home {
			return true
		}
	}
	return false
}

func sameDir(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return filepath.Clean(path)
}

// cleanupRun is what one child cleanup remembers between its looks at the process table.
type cleanupRun struct {
	// skipped holds processes a signal was refused for, and logged those already logged as left running.
	skipped, logged map[protocol.ProcessKey]bool
}

func newCleanupRun() *cleanupRun {
	return &cleanupRun{skipped: map[protocol.ProcessKey]bool{}, logged: map[protocol.ProcessKey]bool{}}
}

// protected logs, once per cleanup, a process the stop leaves running.
func (r *cleanupRun) protected(h *Handler, e entry, key protocol.ProcessKey, reason string) {
	if r.logged[key] {
		return
	}
	r.logged[key] = true
	if reason == "already exited" {
		h.cfg.Logger.Debug("a process of the launch already exited", "lane", e.LaneID, "pid", key.PID,
			"process_started_at", key.ProcessStartedAt)
		return
	}
	h.cfg.Logger.Info("a stop leaves a process of the launch running", "lane", e.LaneID, "pid", key.PID,
		"process_started_at", key.ProcessStartedAt, "reason", reason)
}

// stopChildren never reports success while a killable child or a dedicated scope without protected processes runs.
func (h *Handler) stopChildren(ctx context.Context, e entry, mode string, began time.Time) error {
	run := newCleanupRun()
	if mode != protocol.StopKill {
		// The provider's graceful window covers its children; the wait ends once none is left.
		if remaining := time.Until(began.Add(h.cfg.Timing.StopGrace)); remaining > 0 {
			h.waitEvery(ctx, remaining, childPoll, func() bool {
				plan, err := h.cleanupPlan(ctx, e, run)
				return err == nil && plan.done()
			})
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
	}
	plan, err := h.cleanupPlan(ctx, e, run)
	if err != nil {
		return err
	}
	if plan.done() {
		return nil
	}
	if plan.scopeAlive && plan.unitKill {
		if err := h.cfg.Scopes.Stop(ctx, e.Scope); err != nil {
			return err
		}
	}
	var cleanupErr error
	finished := h.waitEvery(ctx, h.cfg.Timing.KillWait, childPoll, func() bool {
		plan, cleanupErr = h.cleanupPlan(ctx, e, run)
		if cleanupErr != nil {
			return false
		}
		for _, child := range plan.kill {
			// Recheck after reading markers: that read may race a process exiting and PID reuse.
			if !h.childMatches(ctx, child) {
				continue
			}
			err := h.signalChild(child.PID, syscall.SIGKILL)
			if errors.Is(err, syscall.EPERM) {
				// Not this user's to end: never let it block the stop.
				run.skipped[child] = true
				h.cfg.Logger.Warn("a stop could not signal a process of the launch", "lane", e.LaneID, "pid", child.PID, "error", err)
				continue
			}
			if err != nil {
				cleanupErr = err
				return false
			}
		}
		return plan.done()
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if cleanupErr != nil {
		return cleanupErr
	}
	if !finished {
		return fmt.Errorf("launch children did not exit before the cleanup deadline")
	}
	return nil
}

func (h *Handler) signalChild(pid int, signal syscall.Signal) error {
	if h.childSignal != nil {
		return h.childSignal(pid, signal)
	}
	return signalProcess(pid, signal)
}

func (h *Handler) childMatches(ctx context.Context, child protocol.ProcessKey) bool {
	table, err := h.cfg.Procs.Table(ctx)
	if err != nil {
		return false
	}
	p, ok := table.Get(child.PID)
	return ok && p.StartedAt() == child.ProcessStartedAt
}

// setCleanupPending records, before a stop signals a launch, that its child cleanup is pending, and clears the mark
// once cleanup succeeds.
func (h *Handler) setCleanupPending(laneID, launchID string, pending bool) error {
	return h.ledger.modify(laneID, func(e *entry) bool {
		if e.LaunchID != launchID || e.CleanupPending == pending {
			return false
		}
		e.CleanupPending = pending
		return true
	})
}

// finishCleanup retries the child cleanup a failed stop left pending, for a launch whose process has ended. It
// reports whether the launch may now be reported ended and its worktree cleaned. It waits for the lane's cleanup lock,
// so it never runs beside a stop of the lane or another retry.
func (h *Handler) finishCleanup(ctx context.Context, e entry) bool {
	if !e.CleanupPending && len(e.EarlierCleanups) == 0 {
		return true
	}
	unlock := h.laneCleanups.lock(e.LaneID)
	defer unlock()
	return h.finishCleanupLocked(ctx, e)
}

// finishCleanupLocked is finishCleanup for a caller that holds the lane's cleanup lock. A cleanup that another holder
// of the lock finished since e was read is not run again: it works from the launch's current entry, and a lane with
// no entry has nothing pending, because an entry is forgotten only after its cleanup finished. The pending cleanups
// of the lane's earlier launches run first: their children may run in the worktree this launch's end would remove.
// When e is a stale copy of a launch that a new launch of the lane replaced since, its own cleanup is not run from it:
// a cleanup pending at the replacement was carried into the new entry and has just run as an earlier one, under the
// guards that apply to it there, and one that was not pending has nothing to do.
func (h *Handler) finishCleanupLocked(ctx context.Context, e entry) bool {
	cur, ok := h.ledger.get(e.LaneID)
	if !ok {
		return true
	}
	if !h.finishEarlierLocked(ctx, cur) {
		return false
	}
	if cur.LaunchID != e.LaunchID {
		return true
	}
	e = cur
	if !e.CleanupPending {
		return true
	}
	if err := h.stopChildren(ctx, e, protocol.StopKill, time.Time{}); err != nil {
		if ctx.Err() == nil {
			h.cfg.Logger.Warn("a stop's child cleanup failed again; the exit report and the worktree wait for it",
				"lane", e.LaneID, "error", err)
		}
		return false
	}
	if err := h.setCleanupPending(e.LaneID, e.LaunchID, false); err != nil {
		h.cfg.Logger.Error("launches.json could not be written", "error", err)
		return false
	}
	return true
}

// finishEarlierLocked retries, as a kill, the pending child cleanups of the lane's earlier launches that cur, the lane's
// entry, holds, and drops each one that succeeds. It reports whether none is left. The caller holds the lane's cleanup
// lock.
func (h *Handler) finishEarlierLocked(ctx context.Context, cur entry) bool {
	done := true
	for _, c := range cur.EarlierCleanups {
		if err := h.stopChildren(ctx, c.entry(cur.LaneID), protocol.StopKill, time.Time{}); err != nil {
			if ctx.Err() == nil {
				h.cfg.Logger.Warn("the child cleanup of an earlier launch of the lane failed again; it is retried",
					"lane", cur.LaneID, "launch", c.LaunchID, "error", err)
			}
			done = false
			continue
		}
		if err := h.ledger.modify(cur.LaneID, func(e *entry) bool {
			n := len(e.EarlierCleanups)
			e.EarlierCleanups = slices.DeleteFunc(e.EarlierCleanups, func(k earlierCleanup) bool { return k.LaunchID == c.LaunchID })
			if len(e.EarlierCleanups) == 0 {
				e.EarlierCleanups = nil
			}
			return len(e.EarlierCleanups) != n
		}); err != nil {
			h.cfg.Logger.Error("launches.json could not be written", "error", err)
			done = false
		}
	}
	return done
}

// retryEarlierCleanups is the upkeep's retry of the earlier launches' pending child cleanups, whatever the state of
// the lane's current launch: a relaunch can run for hours, and the children of the launch it replaced must not run
// that long. A closed entry kept only for them leaves once they succeed. A lane being stopped is skipped: the stop
// holds the lane's cleanup lock for its whole run, and its end runs the earlier cleanups itself. It returns the lanes
// whose earlier cleanups failed in this pass, which the rest of the pass leaves alone rather than try them again.
func (h *Handler) retryEarlierCleanups(ctx context.Context, entries []entry) (failed map[string]bool) {
	failed = map[string]bool{}
	for _, e := range entries {
		if len(e.EarlierCleanups) == 0 || ctx.Err() != nil || h.stopping(e.LaneID) {
			continue
		}
		unlock := h.laneCleanups.lock(e.LaneID)
		cur, ok := h.ledger.get(e.LaneID)
		switch {
		case !ok:
		case !h.finishEarlierLocked(ctx, cur):
			failed[e.LaneID] = true
		default:
			if again, ok := h.ledger.get(e.LaneID); ok && again.State == stateClosed && !again.CleanupPending &&
				again.Worktree == worktreeNone && again.PendingExit == nil {
				_ = h.ledger.forget(e.LaneID, again.LaunchID)
			}
		}
		unlock()
	}
	return failed
}
