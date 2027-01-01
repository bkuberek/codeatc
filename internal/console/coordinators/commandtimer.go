package coordinators

import (
	"context"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

// pendingDue is a pending command as the module keeps it in memory: which one the lane has, and when it expires,
// with what the wait notice needs (commandwait.go).
type pendingDue struct {
	id   string
	at   int64
	wait commandWait
}

// The console is the only writer of pending_commands, so the module keeps each lane's pending command and its
// expiry in memory (coordinators.md, "Commands when idle"): it reads the table once at start, arms a timer for the
// earliest expiry, re-arms it when a command is queued, replaced, typed or expired, and reads the table again only
// when the timer fires. While commands wait, nothing reads the database for them.

// loadCommands reads the pending commands once, at start, and arms the timer. It tries again on the next tick
// until the read succeeds.
func (m *Module) loadCommands(ctx context.Context) {
	m.mu.Lock()
	loaded := m.commandsLoaded
	m.mu.Unlock()
	if loaded {
		return
	}
	m.commandReads.Add(1)
	pending, err := m.st.ListPendingCommands(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("the pending commands could not be read", "error", err)
		}
		return
	}
	// The wait notice's bound is read with them, and kept in memory from then on (SettingsCommitted).
	settings, err := m.st.GetSettings(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("the settings could not be read", "error", err)
		}
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.commandsLoaded = true
	m.waitNoticeMs = int64(settings.CommandWaitNoticeMinutes) * time.Minute.Milliseconds()
	for _, pc := range pending {
		m.commandDue[pc.LaneID] = pendingDue{id: pc.ID, at: pc.ExpiresAt, wait: newCommandWait(pc, m.waitNoticeMs, m.nowMs())}
	}
	m.armCommandTimerLocked()
}

// scheduleCommand notes a lane's new pending command, in place of the one it had, and re-arms the timer.
func (m *Module) scheduleCommand(pc store.PendingCommand) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.commandDue[pc.LaneID] = pendingDue{id: pc.ID, at: pc.ExpiresAt, wait: commandWait{queuedBy: pc.QueuedByLaneID, command: pc.Command, queuedAt: pc.QueuedAt}}
	m.armCommandTimerLocked()
}

// CommandTyped forgets a pending command a machine reported typed, once its row is deleted, and re-arms the timer.
// It is the module's console.CommandListener.
func (m *Module) CommandTyped(laneID, commandID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if due, ok := m.commandDue[laneID]; ok && due.id == commandID {
		delete(m.commandDue, laneID)
		m.armCommandTimerLocked()
	}
}

// armCommandTimerLocked sets the timer to the earliest expiry held, or stops it when none is, with m.mu held.
func (m *Module) armCommandTimerLocked() {
	earliest := int64(0)
	for _, due := range m.commandDue {
		if earliest == 0 || due.at < earliest {
			earliest = due.at
		}
	}
	if m.commandTimer != nil {
		m.commandTimer.Stop()
		m.commandTimer = nil
	}
	m.commandArmedAt = earliest
	if earliest == 0 {
		return
	}
	m.commandTimer = time.AfterFunc(time.Duration(max(earliest-m.nowMs(), 0))*time.Millisecond, m.fireCommandTimer)
}

// fireCommandTimer hands the expiry to the loop, which runs it beside the module's other work.
func (m *Module) fireCommandTimer() {
	select {
	case m.commandFire <- struct{}{}:
	default:
	}
}

// retryCommandTimer arms the timer to try the expiry again in a tick's time rather than at once, when a try failed.
func (m *Module) retryCommandTimer() {
	m.mu.Lock()
	if m.commandTimer != nil {
		m.commandTimer.Stop()
	}
	m.commandTimer = time.AfterFunc(m.tick, m.fireCommandTimer)
	m.mu.Unlock()
}

// expireCommands runs when the timer fires: when the earliest expiry held is due, it reads the table, drops what is
// due there (and the commands of workers that ended or moved on meanwhile), and re-arms the timer. A timer that
// fired early, or a clock that has not reached the expiry, reads nothing and re-arms.
func (m *Module) expireCommands(ctx context.Context) {
	defer m.commandFires.Add(1)
	m.mu.Lock()
	due := m.commandArmedAt != 0 && m.commandArmedAt <= m.nowMs()
	if !due {
		m.armCommandTimerLocked()
	}
	m.mu.Unlock()
	if !due {
		return
	}
	m.commandReads.Add(1)
	expired, asOf, err := m.st.ExpirePendingCommands(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("pending commands could not be expired", "error", err)
		}
		m.retryCommandTimer()
		return
	}
	m.mu.Lock()
	for _, pc := range expired {
		if cur, ok := m.commandDue[pc.LaneID]; ok && cur.id == pc.ID {
			delete(m.commandDue, pc.LaneID)
		}
	}
	// One due by the read's time that the read did not expire left the table already (typed or replaced meanwhile).
	// One due after it, even if due by now, the read did not look at: it stays, and the timer fires for it at once.
	for lane, d := range m.commandDue {
		if d.at <= asOf {
			delete(m.commandDue, lane)
		}
	}
	m.armCommandTimerLocked()
	m.mu.Unlock()
	if len(expired) == 0 {
		return
	}
	m.hub.Poke()
	for _, pc := range expired {
		m.log.Info("a pending command expired untyped", "lane", pc.LaneID, "command", pc.Command, "command_id", pc.ID)
	}
}
