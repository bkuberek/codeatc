package coordinators

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// A pending command that waits past the command_wait_notice_minutes setting gets one notice to the coordinator that
// queued it, saying why it waits as its worker's machine last said (coordinators.md, "Commands when idle"). The
// reason and the notice live in the module's memory, beside the command's expiry: a waiting command costs the
// database no read until its notice is due.

// commandWait is what the module keeps of a pending command for its wait notice.
type commandWait struct {
	queuedBy string
	command  string
	queuedAt int64
	// generation is the worker's generation the command was queued for: a worker in another one gets no notice.
	generation int
	// reason is the last session.command_waiting its machine sent, zero while none came.
	reason protocol.CommandWaiting
	// noticed says the coordinator was told, or need not be: once per command.
	noticed bool
}

// newCommandWait is the wait of a pending command. One read at start whose notice was already due then may have been
// sent before the restart, so it is not sent again: the notice goes at most once. A command queued now passes a bound
// of 0.
func newCommandWait(pc store.PendingCommand, boundMs, now int64) commandWait {
	return commandWait{
		queuedBy: pc.QueuedByLaneID, command: pc.Command, queuedAt: pc.QueuedAt, generation: pc.Generation,
		noticed: boundMs > 0 && pc.QueuedAt+boundMs <= now,
	}
}

var _ console.SettingsCommitter = (*Module)(nil)

// CommandWaiting keeps the reason a machine gave for a pending command that waits. It is the module's
// console.CommandListener.
func (m *Module) CommandWaiting(report console.CommandWaitingReport) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if due, ok := m.commandDue[report.LaneID]; ok && due.id == report.CommandID {
		due.wait.reason = report.CommandWaiting
		m.commandDue[report.LaneID] = due
	}
}

// SettingsChanged is the settings hook; the module keeps nothing in the database for a setting.
func (m *Module) SettingsChanged(context.Context, *store.Tx, console.SettingsChange) error {
	return nil
}

// SettingsCommitted keeps the wait notice's bound once a change of it committed, reading the settings once: the
// change it is told of names the keys only. A read that fails keeps the bound it had, and is logged.
func (m *Module) SettingsCommitted(change console.SettingsChange) {
	if !change.Has(store.SettingCommandWaitNoticeMinutes) || m.st == nil {
		return
	}
	settings, err := m.st.GetSettings(context.Background())
	if err != nil {
		m.log.Warn("the wait notice's bound could not be read", "error", err)
		return
	}
	m.mu.Lock()
	m.waitNoticeMs = int64(settings.CommandWaitNoticeMinutes) * time.Minute.Milliseconds()
	m.mu.Unlock()
}

// noticeWaitingCommands tells each coordinator whose pending command has waited past the bound, and not expired,
// why it waits. It runs on the tick, after the commands are loaded.
func (m *Module) noticeWaitingCommands(ctx context.Context) {
	type due struct {
		lane string
		cmd  pendingDue
	}
	var notices []due
	m.mu.Lock()
	now, bound := m.nowMs(), m.waitNoticeMs
	if m.commandsLoaded && bound > 0 {
		for lane, d := range m.commandDue {
			if d.wait.noticed || d.wait.queuedAt+bound > now || d.at <= now {
				continue
			}
			d.wait.noticed = true
			m.commandDue[lane] = d
			notices = append(notices, due{lane, d})
		}
	}
	m.mu.Unlock()
	for _, n := range notices {
		m.noticeWaitingCommand(ctx, n.lane, n.cmd, now)
	}
}

// noticeWaitingCommand sends one command's wait notice to its coordinator while that coordinator is live, and while
// the command's worker is still a live worker in the command's generation: a worker that ended, moved on (/clear) or
// was adopted into another role had its command dropped, or will have at its expiry, so it waits for nothing. A
// notice that cannot be sent is logged: the command waits either way.
func (m *Module) noticeWaitingCommand(ctx context.Context, lane string, d pendingDue, now int64) {
	worker, err := m.st.GetSession(ctx, lane)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("a pending command's worker could not be read", "lane", lane, "command_id", d.id, "error", err)
		}
		return
	}
	if !worker.Live() || worker.Generation != d.wait.generation || worker.Role != store.RoleWorker {
		m.log.Info("a pending command's worker moved on: no wait notice", "lane", lane, "command_id", d.id)
		return
	}
	coord, err := m.st.GetSession(ctx, d.wait.queuedBy)
	if err != nil || !coord.Live() {
		if err != nil && ctx.Err() == nil {
			m.log.Warn("a pending command's coordinator could not be read", "lane", lane, "command_id", d.id, "error", err)
		}
		return
	}
	ref := console.SessionRef(worker)
	waited := time.Duration(now-d.wait.queuedAt) * time.Millisecond
	left := time.Duration(d.at-now) * time.Millisecond
	m.notifyLaneAs(ctx, coord, store.ClassWake, fmt.Sprintf("Your %s for %s has waited %s and is not typed yet: %s. It stays queued for %s more, "+
		"then expires; atc screen %s shows its terminal.", d.wait.command, ref, roundMinutes(waited), waitingWhy(d.wait.reason, ref),
		roundMinutes(left), ref))
	m.log.Info("a pending command's coordinator was told why it waits", "lane", lane, "command_id", d.id, "reason", d.wait.reason.Reason)
}

// waitingWhy says a reason of session.command_waiting in words, without any text of the command or the input.
func waitingWhy(r protocol.CommandWaiting, ref string) string {
	switch r.Reason {
	case protocol.CommandWaitingNotAtPrompt:
		return fmt.Sprintf("the worker is %s, not at its prompt", strings.ReplaceAll(r.State, "_", " "))
	case protocol.CommandWaitingTurnRunning:
		return "the worker's screen shows a running turn"
	case protocol.CommandWaitingInputNotEmpty:
		return fmt.Sprintf("the worker's input holds unsent text, which atc command %s --clear clears", ref)
	case protocol.CommandWaitingHistorySearch:
		return "the worker's history search is open"
	case protocol.CommandWaitingUnrecognized:
		return "the worker's screen shows no prompt atcd recognizes"
	case protocol.CommandWaitingNoPane:
		return "atcd cannot find or read the worker's pane"
	}
	return "its machine has not said why (it may be unreachable, or its atcd older than this report)"
}

// roundMinutes writes a duration in whole minutes, at least one.
func roundMinutes(d time.Duration) string {
	n := max(int64(d.Round(time.Minute)/time.Minute), 1)
	if n == 1 {
		return "1 minute"
	}
	return fmt.Sprintf("%d minutes", n)
}
