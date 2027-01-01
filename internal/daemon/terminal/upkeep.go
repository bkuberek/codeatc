package terminal

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/redact"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// upkeep looks after the panes and worktrees of the sessions atcd launched: it runs at start, every ReapEvery, and
// the worktree sweep runs daily at SweepHour local time (terminal.md, "Worktrees" and "Failure cases").
func (h *Handler) upkeep(ctx context.Context) {
	h.reap(ctx)
	h.sweepWorktrees(ctx)

	ticker := time.NewTicker(h.cfg.Timing.ReapEvery)
	defer ticker.Stop()
	var sweep <-chan time.Time
	var sweepTimer *time.Timer
	if h.cfg.Timing.SweepHour >= 0 {
		sweepTimer = time.NewTimer(untilNextSweep(h.cfg.Now(), h.cfg.Timing.SweepHour))
		defer sweepTimer.Stop()
		sweep = sweepTimer.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			h.reap(ctx)
		case <-sweep:
			h.sweepWorktrees(ctx)
			sweepTimer.Reset(untilNextSweep(h.cfg.Now(), h.cfg.Timing.SweepHour))
		}
	}
}

// untilNextSweep is how long it is to the next hour:00 in local time.
func untilNextSweep(now time.Time, hour int) time.Duration {
	next := time.Date(now.Year(), now.Month(), now.Day(), hour, 0, 0, 0, now.Location())
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next.Sub(now)
}

// reap looks at the panes of the managed sessions in the ledger. A session whose server or pane is gone has ended
// (atcd reports a lane the machine's reboot took as process_gone, which is what the console would otherwise infer
// from the next snapshot as exited); one whose process ended keeps its dead pane for DeadPaneKept so the owner can
// read it, and is then closed. atcd tries to bring back a tmux socket that macOS deleted before it calls any session gone.
func (h *Handler) reap(ctx context.Context) {
	h.reapShells(ctx)
	h.flushExits(ctx)
	entries := h.ledger.all()
	h.rememberAllChildren(ctx, entries)
	earlierFailed := h.retryEarlierCleanups(ctx, entries)
	watching := false
	for _, e := range entries {
		if e.State == stateLive || e.State == stateDead {
			watching = true
		}
	}
	if !watching {
		return
	}
	if h.tmuxMissing() {
		// tmux that cannot be found on PATH is no evidence that a session is gone: its server and panes may run
		// on. Discovery still ends a lane whose process it sees go (terminal.md, "Failure cases").
		return
	}
	var panes []tmux.PaneInfo
	err := h.withRecovery(ctx, func() error {
		var err error
		panes, err = h.console.ListPanes(ctx)
		return err
	})
	serverGone := errors.Is(err, tmux.ErrNotFound)
	if err != nil && !serverGone {
		if ctx.Err() == nil {
			h.cfg.Logger.Warn("the panes of the managed sessions could not be listed", "error", err)
		}
		return
	}
	byLane := map[string]tmux.PaneInfo{}
	for _, p := range panes {
		if p.Lane != "" {
			byLane[p.Lane+"|"+p.Launch] = p
		}
	}
	now := h.cfg.Now()
	for _, e := range entries {
		// A stop of the lane reports how it ended, and a launch in its start watch is the watch's to report. Both are
		// checked again, with the entry as it is then, when the upkeep retires a live entry (claimExit). A lane whose
		// earlier launches' cleanup failed earlier in this pass waits for the next one: its end waits for that cleanup.
		if h.stopping(e.LaneID) || (e.State == stateLive && h.inStartWatch(e.LaneID, e.LaunchID)) || earlierFailed[e.LaneID] {
			continue
		}
		pane, found := byLane[e.LaneID+"|"+e.LaunchID]
		switch e.State {
		case stateLive:
			switch {
			case serverGone || !found:
				if !h.finishCleanup(ctx, e) {
					continue
				}
				h.endGone(ctx, e, serverGone)
			case pane.Dead:
				if !h.finishCleanup(ctx, e) {
					continue
				}
				h.exited(ctx, e, pane, now)
			}
		case stateDead:
			switch {
			case serverGone || !found:
				h.closeEntry(ctx, e)
			case now.Sub(time.UnixMilli(e.DeadAt)) >= h.cfg.Timing.DeadPaneKept:
				if !h.finishCleanup(ctx, e) {
					continue
				}
				// The pane found by @lab_lane names its session, whatever a rename called it since the launch.
				if err := h.console.Close(ctx, cmp.Or(pane.SessionID, pane.Session)); err != nil && ctx.Err() == nil {
					h.cfg.Logger.Warn("a dead pane could not be closed", "lane", e.LaneID, "error", err)
					continue
				}
				h.closeEntry(ctx, e)
			}
		}
	}
}

// exitTailLines is how many of a dead pane's last lines an exit report carries, as a launch failure does.
const exitTailLines = maxScreenTailLines

// exited handles the dead pane of a live session that no stop is ending: it reads the pane's exit status or signal
// and its last lines, and records, in one write of launches.json, that the process ended (the pane stays) and the
// exit report to send. Then it cleans the worktree and journals the report (terminal.md, "Exit reports").
func (h *Handler) exited(ctx context.Context, e entry, info tmux.PaneInfo, now time.Time) {
	report := protocol.ProcessExited{LaunchID: e.LaunchID, Generation: max(e.Generation, 1), Cause: protocol.ExitCausePaneDead}
	session := cmp.Or(info.SessionID, info.Session)
	if pane, err := h.console.Pane(ctx, session); err == nil && pane.Dead {
		result := deadResult(pane, protocol.EndExited)
		report.ExitCode, report.Signal = result.exitCode, result.signal
	} else if err != nil && ctx.Err() == nil {
		h.cfg.Logger.Warn("the exit status of a dead pane could not be read", "lane", e.LaneID, "error", err)
	}
	if tail, err := h.console.Tail(ctx, session, exitTailLines); err == nil {
		report.ScreenTail = exitTail(tail)
	}
	pending := &pendingExit{ID: protocol.NewULIDAt(now), Report: report, At: now.UnixMilli()}
	if !h.claimExit(e, func(e *entry) {
		e.State, e.DeadAt, e.PendingExit, e.ExitReported = stateDead, now.UnixMilli(), pending, true
	}) {
		return
	}
	h.flushExit(ctx, e.LaneID)
}

// claimExit retires a live entry with its exit report, unless something else is reporting the end of its launch: a
// start watch that is still running (it reports a CLI that dies then, as exited_at_start), a stop, or either of them
// having retired the entry since the upkeep read it. The upkeep reads its entries before it lists the panes, which
// can take seconds on a loaded machine, so the checks run again here, and retire commits only a live entry of the
// same launch: a watch marks the entry dead before it ends, so a watch that ended meanwhile leaves no live entry.
func (h *Handler) claimExit(e entry, change func(*entry)) bool {
	if h.stopping(e.LaneID) || h.inStartWatch(e.LaneID, e.LaunchID) {
		return false
	}
	ok, err := h.ledger.retire(e.LaneID, e.LaunchID, change)
	if err != nil {
		// The entry stays live in the file, so the next upkeep finds the pane again and tries once more.
		h.cfg.Logger.Error("launches.json could not be written", "error", err)
		return false
	}
	return ok
}

// exitTail is the pane's last lines as an exit report carries them: what looks like a credential is redacted before
// the lines are written to launches.json or journaled, and the whole is bounded (security.md, "Secrets in data").
func exitTail(tail string) string {
	redacted, _ := redact.Text(tail)
	return tailBytes(redacted, protocol.MaxScreenTail)
}

// flushExits journals the exit report every entry still holds: one whose journaling failed, or one an atcd that
// stopped before it journaled the report left in launches.json.
func (h *Handler) flushExits(ctx context.Context) {
	for _, e := range h.ledger.all() {
		if e.PendingExit != nil && ctx.Err() == nil {
			h.flushExit(ctx, e.LaneID)
		}
	}
}

// flushExit finishes an entry's exit report: it cleans the worktree once and records the outcome in the report, then
// journals the report under the event ID chosen when the exit was seen, so a report journaled before a crash is not
// journaled twice, logs the end, and drops the report. A report that cannot be journaled stays for the next upkeep.
func (h *Handler) flushExit(ctx context.Context, laneID string) {
	e, ok := h.ledger.get(laneID)
	if !ok || e.PendingExit == nil {
		return
	}
	if !h.finishCleanup(ctx, e) {
		return
	}
	if !e.PendingExit.WorktreeDone {
		worktree := h.cleanWorktree(ctx, laneID, e.LaunchID)
		if ctx.Err() != nil {
			// atcd is stopping: the cleanup may have been cut short, and its outcome says nothing. The next atcd
			// runs it again.
			return
		}
		if _, err := h.ledger.update(laneID, func(e *entry) {
			if e.PendingExit != nil {
				e.PendingExit.Report.Worktree, e.PendingExit.WorktreeDone = worktree, true
			}
		}); err != nil {
			h.cfg.Logger.Error("launches.json could not be written", "error", err)
			return
		}
		if e, ok = h.ledger.get(laneID); !ok || e.PendingExit == nil {
			return
		}
	}
	pending := e.PendingExit
	if _, err := h.host.Emit(ctx, daemon.EventSpec{
		Type: protocol.EventSessionProcessExited, ID: pending.ID, At: time.UnixMilli(pending.At),
		LaneID: laneID, Generation: pending.Report.Generation, Data: pending.Report,
	}); err != nil {
		if ctx.Err() == nil && !h.exitFailing[laneID] {
			if h.exitFailing == nil {
				h.exitFailing = map[string]bool{}
			}
			h.exitFailing[laneID] = true
			h.cfg.Logger.Error("an exit report could not be journaled; every upkeep tries it again", "lane", laneID, "error", err)
		}
		return
	}
	delete(h.exitFailing, laneID)
	h.logExit(e, pending.Report)
	if _, err := h.ledger.update(laneID, func(e *entry) { e.PendingExit = nil }); err != nil {
		h.cfg.Logger.Error("launches.json could not be written", "error", err)
		return
	}
	if again, ok := h.ledger.get(laneID); ok && again.State == stateClosed && again.Worktree == worktreeNone {
		_ = h.ledger.forget(laneID, again.LaunchID)
	}
}

// logExit logs a managed lane's end with what atcd saw of it. The pane's lines go to the console only, never to the
// log.
func (h *Handler) logExit(e entry, report protocol.ProcessExited) {
	attrs := []any{"lane", e.LaneID, "launch", report.LaunchID, "generation", report.Generation, "provider", e.Provider,
		"pid", e.PID, "process_started_at", e.ProcessStartedAt, "cause", report.Cause}
	switch {
	case report.Signal != "":
		attrs = append(attrs, "signal", report.Signal)
	case report.ExitCode != nil:
		attrs = append(attrs, "exit_code", *report.ExitCode)
	}
	if w := report.Worktree; w != nil {
		attrs = append(attrs, "worktree", w.Outcome)
		if w.Reason != "" {
			attrs = append(attrs, "worktree_reason", w.Reason)
		}
	}
	attrs = append(attrs, "screen_tail_bytes", len(report.ScreenTail))
	h.cfg.Logger.Info("a managed session's process ended without a stop", attrs...)
}

// endGone reports a managed session whose tmux session is gone with its process, then records the entry closed with
// its exit report in one write of launches.json, cleans the worktree and journals the report. It is the case of a
// machine that rebooted: every live managed lane in the ledger ends with process_gone. serverGone says the server
// itself is gone; otherwise it answered and holds no session of the lane.
func (h *Handler) endGone(ctx context.Context, e entry, serverGone bool) {
	now := h.cfg.Now()
	row := protocol.SessionRow{
		LaneID: protocol.NullString(e.LaneID), Generation: e.Generation, Provider: e.Provider, Kind: protocol.KindManaged,
		LaunchID: e.LaunchID, PID: e.PID, ProcessStartedAt: e.ProcessStartedAt, ProjectID: e.ProjectID, CWD: e.CWD,
		Branch: e.Branch, WorktreePath: e.WorktreePath, TmuxSocket: e.TmuxSocket, TmuxConsole: true, TmuxTarget: e.TmuxTarget,
		TerminalKind: protocol.TerminalTmux, CLIVersion: e.CLIVersion,
		State: protocol.StateEnded, StateReason: "process_exited", StateSource: protocol.SourceProcess, StateAt: now.UnixMilli(),
		StartedAt: e.StartedAt,
	}
	ended := protocol.SessionEnded{SessionRow: row, SessionEndInfo: protocol.SessionEndInfo{EndReason: protocol.EndProcessGone}}
	pending := &pendingExit{
		ID: protocol.NewULIDAt(now), At: now.UnixMilli(),
		Report: protocol.ProcessExited{LaunchID: e.LaunchID, Generation: max(e.Generation, 1), Cause: protocol.ExitCauseTmuxGone},
	}
	// The entry is retired, with its report, before the end is journaled: a report that is journaled ends the lane
	// at the console all the same (process_gone), and an end journaled for an entry that something else retired
	// meanwhile would be a second account of it.
	if !h.claimExit(e, func(e *entry) { e.State, e.PendingExit, e.ExitReported = stateClosed, pending, true }) {
		return
	}
	if !h.emit(protocol.EventSessionEnded, e.LaneID, e.Generation, ended) {
		h.cfg.Logger.Warn("the end of a managed session could not be journaled; its exit report ends the lane", "lane", e.LaneID)
	}
	evidence := "the console's tmux server answered and holds no session of the lane"
	if serverGone {
		evidence = "the console's tmux server is gone"
	}
	h.cfg.Logger.Info("session ended", "lane", e.LaneID, "kind", protocol.KindManaged, "provider", e.Provider, "pid", e.PID,
		"process_started_at", e.ProcessStartedAt, "end_reason", protocol.EndProcessGone, "evidence", evidence)
	h.flushExit(ctx, e.LaneID)
}

// closeEntry ends the ledger entry of a session whose tmux session is closed, cleans its worktree and drops the
// entry when nothing is left to clean or to report.
func (h *Handler) closeEntry(ctx context.Context, e entry) {
	if !h.finishCleanup(ctx, e) {
		return
	}
	// e may be a copy read before a relaunch of the lane replaced its entry: only the entry of e's launch is closed,
	// cleaned and forgotten, never the relaunch's (terminal.md, "Exit reports").
	closed, err := h.ledger.closeIf(e.LaneID, e.LaunchID)
	if err != nil {
		h.cfg.Logger.Error("launches.json could not be written", "error", err)
	} else if !closed {
		return
	}
	h.cleanWorktree(ctx, e.LaneID, e.LaunchID)
	if again, ok := h.ledger.get(e.LaneID); ok && again.Worktree == worktreeNone && again.PendingExit == nil {
		_ = h.ledger.forget(e.LaneID, e.LaunchID)
	}
}

// sweepWorktrees cleans the worktrees of every session that is no longer live: at atcd's start, and daily, so that
// a worktree kept earlier (its owner pushed since) is removed once it passes the checks.
func (h *Handler) sweepWorktrees(ctx context.Context) {
	for _, e := range h.ledger.all() {
		if ctx.Err() != nil {
			return
		}
		if e.State == stateLive || e.Worktree == worktreeNone {
			continue
		}
		if !h.finishCleanup(ctx, e) {
			continue
		}
		h.cleanWorktree(ctx, e.LaneID, e.LaunchID)
		if again, ok := h.ledger.get(e.LaneID); ok && again.State == stateClosed && again.Worktree == worktreeNone && again.PendingExit == nil {
			_ = h.ledger.forget(e.LaneID, e.LaunchID)
		}
	}
}

// rememberAllChildren retains the descendants of every live launch from one read of the process table.
func (h *Handler) rememberAllChildren(ctx context.Context, entries []entry) {
	var table *proc.Table
	for _, e := range entries {
		if e.State != stateLive {
			continue
		}
		if table == nil {
			var err error
			if table, err = h.cfg.Procs.Table(ctx); err != nil {
				if ctx.Err() == nil {
					h.cfg.Logger.Warn("launch children could not be recorded", "error", err)
				}
				return
			}
		}
		if err := h.rememberChildren(table, e); err != nil {
			h.cfg.Logger.Warn("launch children could not be recorded", "lane", e.LaneID, "error", err)
		}
	}
}
