package terminal

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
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
	entries := h.ledger.all()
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
		for _, e := range entries {
			if e.State == stateLive {
				h.endGone(ctx, e)
			}
		}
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
		if h.stopping(e.LaneID, e.Generation) {
			continue
		}
		pane, found := byLane[e.LaneID+"|"+e.LaunchID]
		switch e.State {
		case stateLive:
			switch {
			case serverGone || !found:
				h.endGone(ctx, e)
			case pane.Dead:
				h.markDead(ctx, e, now)
			}
		case stateDead:
			switch {
			case serverGone || !found:
				h.closeEntry(ctx, e)
			case now.Sub(time.UnixMilli(e.DeadAt)) >= h.cfg.Timing.DeadPaneKept:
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

// markDead records that a session's process ended and its pane stays, and cleans its worktree.
func (h *Handler) markDead(ctx context.Context, e entry, now time.Time) {
	if _, err := h.ledger.update(e.LaneID, func(e *entry) { e.State, e.DeadAt = stateDead, now.UnixMilli() }); err != nil {
		h.cfg.Logger.Error("launches.json could not be written", "error", err)
	}
	h.cleanWorktree(ctx, e.LaneID)
}

// endGone reports a managed session whose tmux session is gone with its process, and cleans its worktree. It is
// the case of a machine that rebooted: every live managed lane in the ledger ends with process_gone.
func (h *Handler) endGone(ctx context.Context, e entry) {
	now := h.cfg.Now().UnixMilli()
	row := protocol.SessionRow{
		LaneID: protocol.NullString(e.LaneID), Generation: e.Generation, Provider: e.Provider, Kind: protocol.KindManaged,
		LaunchID: e.LaunchID, PID: e.PID, ProcessStartedAt: e.ProcessStartedAt, ProjectID: e.ProjectID, CWD: e.CWD,
		Branch: e.Branch, WorktreePath: e.WorktreePath, TmuxSocket: e.TmuxSocket, TmuxConsole: true, TmuxTarget: e.TmuxTarget,
		TerminalKind: protocol.TerminalTmux, CLIVersion: e.CLIVersion,
		State: protocol.StateEnded, StateReason: "process_exited", StateSource: protocol.SourceProcess, StateAt: now,
		StartedAt: e.StartedAt,
	}
	ended := protocol.SessionEnded{SessionRow: row, SessionEndInfo: protocol.SessionEndInfo{EndReason: protocol.EndProcessGone}}
	if !h.emit(protocol.EventSessionEnded, e.LaneID, e.Generation, ended) {
		return
	}
	h.cfg.Logger.Warn("a managed session is gone from tmux", "lane", e.LaneID, "provider", e.Provider)
	h.closeEntry(ctx, e)
}

// closeEntry ends the ledger entry of a session whose tmux session is closed, cleans its worktree and drops the
// entry when nothing is left to clean.
func (h *Handler) closeEntry(ctx context.Context, e entry) {
	if _, err := h.ledger.update(e.LaneID, func(e *entry) { e.State = stateClosed }); err != nil {
		h.cfg.Logger.Error("launches.json could not be written", "error", err)
	}
	h.cleanWorktree(ctx, e.LaneID)
	if again, ok := h.ledger.get(e.LaneID); ok && again.Worktree == worktreeNone {
		_ = h.ledger.forget(e.LaneID)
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
		h.cleanWorktree(ctx, e.LaneID)
		if again, ok := h.ledger.get(e.LaneID); ok && again.State == stateClosed && again.Worktree == worktreeNone {
			_ = h.ledger.forget(e.LaneID)
		}
	}
}
