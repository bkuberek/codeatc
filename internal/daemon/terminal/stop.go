package terminal

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// stopPoll is how often a stop looks at the process it waits for.
const stopPoll = 50 * time.Millisecond

var errIdleStopChanged = errors.New("automatic idle stop evidence changed")

// stopProgress records how far a stop got: signaled is set once a signal has gone out or is about to, or the process
// was already gone, which is when a retention stops being takeable back.
type stopProgress struct{ signaled atomic.Bool }

// stopResult is how a stopped process ended.
type stopResult struct {
	endReason string
	exitCode  *int
	signal    string
	// foreign is a pane that runs a process other than the one the console tracks. The stop leaves it alone, and
	// its tmux session and worktree with it: closing the session would signal that process.
	foreign bool
	// session is the ID of the lane's tmux session, which the stop closes once it has reported the end. It is empty
	// when the lane has no session any more.
	session string
	// reported is a launch whose end is already reported: by its start watch, as session.launch_failed with
	// exited_at_start, or by the upkeep, as session.process_exited. The stop ends nothing, cleans the children and closes the
	// session, and writes no second account of the end.
	reported bool
	// launchID is the launch the stop ended, as the lane's entry named it under the lane's cleanup lock: the stop
	// closes that launch's entry and no other. It is empty when the lane has no entry.
	launchID string
}

// stop applies one stop item (terminal.md, "Stop"). A managed session ends its process and then its tmux session
// and cleans its worktree; an observed session loses its provider process and nothing else: atcd never kills a tmux
// session, a pane or the shell around an observed process, and never touches its working directory.
func (h *Handler) stop(item protocol.StopItem) {
	ctx := h.ctx
	if !h.idleStopAllowed(item) {
		return
	}
	var result stopResult
	var err error
	if item.Kind == protocol.KindManaged {
		result, err = h.stopManaged(ctx, item)
	} else {
		result, err = h.stopObserved(ctx, item)
	}
	if err != nil {
		if ctx.Err() == nil && !errors.Is(err, errIdleStopChanged) {
			h.cfg.Logger.Error("a stop could not be carried out; it is tried again with the next snapshot", "lane", item.LaneID, "error", err)
		}
		return
	}
	if result.reported {
		// The watch's session.launch_failed ended the lane at the console: of two accounts of one end, one is
		// written (terminal.md, "Exit reports").
		h.markApplied(stopKey(item.LaneID, item.Generation), endReportedAtStart)
		h.cfg.Logger.Info("stopped a lane whose launch was already reported failed", "lane", item.LaneID)
	} else if !h.reportStopped(item, result) {
		return
	}
	if item.Kind == protocol.KindManaged && !result.foreign {
		// The console ended the lane on the event. The session is the one found by @lab_lane when the stop began,
		// closed by its ID (the same session whatever a rename did to its name meanwhile); closing a session that is
		// not there is not an error.
		if result.session != "" {
			if err := h.console.Close(ctx, result.session); err != nil && ctx.Err() == nil {
				h.cfg.Logger.Warn("the tmux session of a stopped lane could not be closed", "lane", item.LaneID, "error", err)
			}
		}
		if h.stopClosing != nil {
			h.stopClosing(item.LaneID, "close")
		}
		// Only the stopped launch's entry is closed: once the event is out, the console may relaunch the lane, and
		// the relaunch's live entry is never closed by this stop (terminal.md, "Launch flow").
		if e, ok := h.ledger.get(item.LaneID); ok && result.launchID != "" && e.LaunchID == result.launchID {
			h.closeEntry(ctx, e)
		}
		if h.stopClosing != nil {
			h.stopClosing(item.LaneID, "closed")
		}
	}
}

// markRetention records an idle stop's retention on the lane's entry before any signal. It returns the launch ID of
// the entry it marked, or "" when there is no entry or the launch was already retained, so that a refused stop takes
// back only the mark it set itself.
func (h *Handler) markRetention(laneID string) (string, error) {
	launchID := ""
	err := h.ledger.modify(laneID, func(e *entry) bool {
		if e.KeepWorktree {
			return false
		}
		e.KeepWorktree, launchID = true, e.LaunchID
		return true
	})
	if err != nil {
		return "", err
	}
	return launchID, nil
}

// unmarkRetention takes back the retention markRetention set for a launch, when the idle guard refused the stop
// before any signal. Another launch of the lane is left alone.
func (h *Handler) unmarkRetention(laneID, launchID string) {
	err := h.ledger.modify(laneID, func(e *entry) bool {
		if e.LaunchID != launchID || !e.KeepWorktree {
			return false
		}
		e.KeepWorktree = false
		return true
	})
	if err != nil {
		h.cfg.Logger.Error("launches.json could not be written", "error", err)
	}
}

// endReportedAtStart is the journal outcome of a stop whose launch its start watch had already reported failed.
const endReportedAtStart = "reported_at_start"

// reportStopped journals session.stopped for a stop that was carried out and records the stop applied. It reports
// whether the event was journaled.
func (h *Handler) reportStopped(item protocol.StopItem, result stopResult) bool {
	stopped := protocol.SessionStopped{Mode: item.Mode, EndReason: result.endReason, ExitCode: result.exitCode, Signal: result.signal}
	if !h.emit(protocol.EventSessionStopped, item.LaneID, item.Generation, stopped) {
		return false
	}
	h.markApplied(stopKey(item.LaneID, item.Generation), result.endReason)
	h.cfg.Logger.Info("stopped", "lane", item.LaneID, "kind", item.Kind, "end_reason", result.endReason)
	return true
}

// stopManaged is steps 1 to 3 for a managed session: find the lane's session by @lab_lane, read its pane, signal the
// process atcd started, wait. The session is addressed by its ID from there on, so a rename during the wait of up to
// 12 seconds does not read as a session that is gone. It holds the lane's cleanup lock throughout, so a start watch
// that finds the pane dead meanwhile waits and then leaves the end to the stop. A watch that took the lock first and
// reported the CLI dead has written the end's account; the stop then cleans the children and reports nothing.
//
// An idle stop records its retention and, when it ends before any signal, takes it back under the same lock. Another
// stop of the lane, of any generation, waits for the lock, so it finds the mark already taken back and records its
// own before its signal: no stop relies on a mark another stop may take back.
func (h *Handler) stopManaged(ctx context.Context, item protocol.StopItem) (stopResult, error) {
	unlock := h.laneCleanups.lock(item.LaneID)
	defer unlock()
	retained := ""
	if item.KeepWorktree {
		var err error
		if retained, err = h.markRetention(item.LaneID); err != nil {
			return stopResult{}, fmt.Errorf("idle-stop retention could not be persisted: %w", err)
		}
	}
	began := time.Now()
	progress := &stopProgress{}
	result, err := h.stopManagedProcess(ctx, item, progress)
	if err != nil {
		if retained != "" && !progress.signaled.Load() {
			// The stop failed before any signal, whatever the failure: the worker carries on, and the console
			// withdraws the stop once work reaches it, so nothing retries it. Its later ordinary stop or exit follows
			// the ordinary cleanup policy (terminal.md, "Retention of idle-stopped worktrees").
			h.unmarkRetention(item.LaneID, retained)
		}
		return result, err
	}
	// A pane that was dead or gone before any signal keeps the mark: the process is ended, so the retention stands.
	if result.foreign {
		return result, nil
	}
	if result.endReason == protocol.EndExited {
		result.reported = h.endReported(item.LaneID)
	}
	if e, ok := h.ledger.get(item.LaneID); ok {
		result.launchID = e.LaunchID
		// A pane that was dead or gone before any signal still leaves its children; the mark holds the upkeep back
		// until their cleanup succeeds.
		if err := h.setCleanupPending(e.LaneID, e.LaunchID, true); err != nil {
			return stopResult{}, err
		}
		if err := h.stopChildren(ctx, e, item.Mode, began); err != nil {
			return stopResult{}, err
		}
		if err := h.setCleanupPending(e.LaneID, e.LaunchID, false); err != nil {
			return stopResult{}, err
		}
	}
	return result, nil
}

func (h *Handler) stopManagedProcess(ctx context.Context, item protocol.StopItem, progress *stopProgress) (stopResult, error) {
	if h.tmuxMissing() {
		return stopResult{endReason: protocol.EndExited}, nil
	}
	var pane tmux.Pane
	info, err := h.laneSession(ctx, item.LaneID)
	if err == nil {
		pane, err = h.console.Pane(ctx, info.ID)
	}
	switch {
	case errors.Is(err, tmux.ErrNotFound):
		// The session is gone, so is its process.
		return stopResult{endReason: protocol.EndExited}, nil
	case err != nil:
		return stopResult{}, err
	case pane.Dead:
		result := deadResult(pane, protocol.EndExited)
		result.session = info.ID
		return result, nil
	}
	table, err := h.cfg.Procs.Table(ctx)
	if err != nil {
		return stopResult{}, err
	}
	if pane.PID != item.PID {
		h.executables.ResolveAncestors(ctx, h.cfg.Procs, table, item.PID)
	}
	owner, alive := table.Get(item.PID)
	if !alive || !sameStart(owner.StartedAt(), item.ProcessStartedAt) ||
		pane.PID != item.PID && !table.LauncherPath(pane.PID, item.PID) {
		// The process the console tracks is not in the pane any more: it ended, and this one is no business of the
		// stop, nor is the session around it. Upkeep closes the session once its pane dies.
		return stopResult{endReason: protocol.EndExited, foreign: true}, nil
	}
	if !h.idleStopAllowed(item) {
		return stopResult{}, errIdleStopChanged
	}
	e, tracked := h.ledger.get(item.LaneID)
	if tracked {
		if err := h.rememberChildren(table, e); err != nil {
			return stopResult{}, err
		}
		// Recorded before any signal, so that neither a failed cleanup nor a restart lets the upkeep report the end
		// and remove the worktree while children run (terminal.md, "Stop").
		if err := h.setCleanupPending(e.LaneID, e.LaunchID, true); err != nil {
			return stopResult{}, err
		}
	}
	initiated := false
	send := func(signal syscall.Signal) error {
		signalIt := func() error {
			progress.signaled.Store(true)
			return signalProcess(item.PID, signal)
		}
		if initiated || item.IdleStateAt == 0 {
			return signalIt()
		}
		guard, ok := h.host.(interface {
			WithIdleStop(context.Context, string, int, int64, func() error) (bool, error)
		})
		if !ok {
			return errIdleStopChanged
		}
		allowed, err := guard.WithIdleStop(ctx, item.LaneID, item.Generation, item.IdleStateAt, signalIt)
		if err != nil {
			return err
		}
		if !allowed {
			return errIdleStopChanged
		}
		initiated = true
		return nil
	}
	end, err := h.terminate(ctx, item.Mode, item.PID, func() bool {
		p, err := h.console.Pane(ctx, info.ID)
		return err != nil || p.Dead || !h.processExists(item.PID)
	}, send)
	if err != nil {
		if tracked && errors.Is(err, errIdleStopChanged) {
			// The idle guard refused the first signal: nothing was signaled, so no cleanup is pending.
			if clearErr := h.setCleanupPending(e.LaneID, e.LaunchID, false); clearErr != nil {
				h.cfg.Logger.Error("launches.json could not be written", "error", clearErr)
			}
		}
		return stopResult{}, err
	}
	// The pane learns how its process ended when tmux reaps it, a moment after the process is gone.
	if p, err := h.console.Pane(ctx, info.ID); err == nil && p.Dead {
		result := deadResult(p, end)
		result.session = info.ID
		return result, nil
	}
	return stopResult{endReason: end, session: info.ID}, nil
}

// endReported says whether the lane's launch has ended and an account of that end is already written: its start watch
// journaled it as session.launch_failed with exited_at_start, or the upkeep retired the entry with a
// session.process_exited report. The caller holds the lane's cleanup lock: the watch writes its mark under it, and the
// upkeep retires an entry only while no stop of the lane runs, in one write with the mark, so the answer cannot change
// meanwhile.
func (h *Handler) endReported(laneID string) bool {
	e, ok := h.ledger.get(laneID)
	return ok && e.State != stateLive && (e.FailedAtStart || e.ExitReported)
}

// deadResult describes a dead pane's process.
func deadResult(pane tmux.Pane, endReason string) stopResult {
	result := stopResult{endReason: endReason}
	if pane.Exit.Signal != "" {
		result.signal = string(pane.Exit.Signal)
		return result
	}
	code := pane.Exit.Code
	result.exitCode = &code
	return result
}

// stopObserved is steps 2 to 4 applied to the provider process alone.
func (h *Handler) stopObserved(ctx context.Context, item protocol.StopItem) (stopResult, error) {
	if !h.processExists(item.PID) || !h.startMatches(ctx, item.PID, item.ProcessStartedAt) {
		return stopResult{endReason: protocol.EndExited}, nil
	}
	end, err := h.terminate(ctx, item.Mode, item.PID, func() bool { return !h.processExists(item.PID) })
	if err != nil {
		return stopResult{}, err
	}
	return stopResult{endReason: end}, nil
}

// terminate sends SIGTERM (a graceful stop), waits StopGrace, sends SIGKILL, and waits KillWait; a "kill" stop
// sends SIGKILL at once. It returns the end reason: stopped after SIGTERM, killed after SIGKILL.
func (h *Handler) terminate(ctx context.Context, mode string, pid int, gone func() bool, signals ...func(syscall.Signal) error) (string, error) {
	send := func(signal syscall.Signal) error { return signalProcess(pid, signal) }
	if len(signals) > 0 {
		send = signals[0]
	}
	if mode != protocol.StopKill {
		if err := send(syscall.SIGTERM); err != nil {
			return "", err
		}
		if h.waitFor(ctx, h.cfg.Timing.StopGrace, gone) {
			return protocol.EndStopped, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	if err := send(syscall.SIGKILL); err != nil {
		return "", err
	}
	if !h.waitFor(ctx, h.cfg.Timing.KillWait, gone) && ctx.Err() != nil {
		return "", ctx.Err()
	}
	return protocol.EndKilled, nil
}

// signalProcess signals a process. One that is gone already is not an error.
func signalProcess(pid int, signal syscall.Signal) error {
	if err := syscall.Kill(pid, signal); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

// waitFor polls until done is true or the limit passes, and reports whether it was true.
func (h *Handler) waitFor(ctx context.Context, limit time.Duration, done func() bool) bool {
	return h.waitEvery(ctx, limit, stopPoll, done)
}

// waitEvery is waitFor with its own polling interval.
func (h *Handler) waitEvery(ctx context.Context, limit, poll time.Duration, done func() bool) bool {
	deadline := time.Now().Add(limit)
	for {
		if done() {
			return true
		}
		if time.Now().After(deadline) || !h.sleep(ctx, poll) {
			return false
		}
	}
}

// processExists says whether a process with this ID is there to be signaled.
func (h *Handler) processExists(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// startMatches says whether the process with this ID started when the console says it did, so that a PID
// another process reused is never signaled (terminal.md, "Stop", step 2).
func (h *Handler) startMatches(ctx context.Context, pid int, startedAt int64) bool {
	table, err := h.cfg.Procs.Table(ctx)
	if err != nil {
		return false
	}
	p, ok := table.Get(pid)
	return ok && sameStart(p.StartedAt(), startedAt)
}
