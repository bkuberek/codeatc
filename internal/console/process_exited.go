package console

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/redact"
	"github.com/bkuberek/codeatc/internal/store"
)

// processExited applies session.process_exited, what atcd saw when a managed lane's process ended without a stop
// (terminal.md, "Exit reports"). The report names the launch whose process ended: a /clear raises the lane's
// generation and keeps its launch, and a relaunch makes a new launch, so a report is about the lane's current process
// exactly when its launch ID is the lane's. A live lane then ends: as exited, with the exit code or signal, when its
// pane died, and as process_gone when its tmux session went away. When the lane ended without a stop request, the
// coordinator that launched it and the owner are told (coordinators.md, "Unrequested ends"). A report about an earlier
// launch is stored only.
func (a *applier) processExited(ctx context.Context, tx *store.Tx, ev protocol.Event, p *protocol.ProcessExited) error {
	s, err := a.owned(ctx, tx, string(ev.LaneID))
	if err != nil {
		return err
	}
	if s.Kind != store.KindManaged || s.LaunchID == nil || *s.LaunchID != p.LaunchID {
		return nil
	}
	if s.Live() && s.State != store.StatePending {
		params := store.EndParams{Reason: protocol.EndExited, ExitCode: p.ExitCode, Signal: p.Signal, At: ev.OccurredAt,
			Source: store.StateSourceProcess, Actor: a.actor()}
		if p.Cause == protocol.ExitCauseTmuxGone {
			params = store.EndParams{Reason: protocol.EndProcessGone, At: ev.OccurredAt, Source: store.StateSourceProcess, Actor: a.actor()}
		}
		if s, _, err = tx.EndSession(ctx, s.LaneID, params); err != nil {
			return err
		}
		a.ended = append(a.ended, s.LaneID)
	}
	if !unrequestedEnd(s) {
		return nil
	}
	return a.tellUnrequestedEnd(ctx, tx, s, p)
}

// redactTail takes what looks like a credential out of the pane's lines a report carries, before the console stores
// the event or sends a notice (security.md, "Secrets in data"). atcd redacts them before it journals them; this is
// the same net again, for an atcd that did not. A placeholder can be longer than what it replaces, so the lines are
// bounded again, keeping their end.
func redactTail(tail string) string {
	out, _ := redact.Text(tail)
	for len(out) > protocol.MaxScreenTail {
		_, size := utf8.DecodeRuneInString(out)
		out = out[size:]
	}
	return out
}

func (a *applier) tellLaunchFailure(ctx context.Context, tx *store.Tx, s store.Session, p *protocol.LaunchFailed) error {
	if s.CoordinatorLaneID == nil || *s.CoordinatorLaneID == s.LaneID || s.Role == store.RoleCoordinator {
		return nil
	}
	coordinator, err := tx.GetSession(ctx, *s.CoordinatorLaneID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil || !coordinator.Live() {
		return err
	}
	body := fmt.Sprintf("Worker %s (lane:%s) on %s failed to launch: %s", s.Handle, s.LaneID, a.machine.Name, p.Code)
	if p.Detail != "" {
		body += ": " + p.Detail
	}
	_, err = a.systemNotice(ctx, tx, store.NewMessage{Address: protocol.AddressLane + coordinator.LaneID, ToLaneID: coordinator.LaneID, Class: store.ClassWake}, body)
	return err
}

// unrequestedEnd says a lane is a worker a coordinator launched that ended on its own: no stop was asked of it, and it
// ended as exited or process_gone.
func unrequestedEnd(s store.Session) bool {
	reason := deref(s.EndReason)
	return s.State == store.StateEnded && s.Kind == store.KindManaged && s.CoordinatorLaneID != nil &&
		*s.CoordinatorLaneID != s.LaneID && s.Role != store.RoleCoordinator && s.StopRequestedAt == nil &&
		(reason == protocol.EndExited || reason == protocol.EndProcessGone)
}

// tellUnrequestedEnd sends the coordinator that launched the worker a notice with what atcd saw, the pane's last lines
// included, while the coordinator is live, and the owner an inbox notice without the pane's lines and an operational
// notification of the project.
func (a *applier) tellUnrequestedEnd(ctx context.Context, tx *store.Tx, s store.Session, p *protocol.ProcessExited) error {
	facts := unrequestedEndFacts(s, a.machine.Name, p)
	coordinator, err := tx.GetSession(ctx, *s.CoordinatorLaneID)
	switch {
	case err == nil && coordinator.Live():
		body := facts
		if tail := strings.TrimSpace(p.ScreenTail); tail != "" {
			body += "\n\nThe last lines of its pane:\n" + tail
		}
		if _, err := a.systemNotice(ctx, tx, store.NewMessage{Address: protocol.AddressLane + coordinator.LaneID, ToLaneID: coordinator.LaneID, Class: store.ClassWake}, body); err != nil {
			return err
		}
	case err != nil && !errors.Is(err, store.ErrNotFound):
		return err
	}
	msg, err := a.systemNotice(ctx, tx, store.NewMessage{Address: protocol.AddressOwner, AboutLaneID: s.LaneID}, facts)
	if err != nil {
		return err
	}
	if s.ProjectID == nil {
		return nil
	}
	return tx.OperationalNotification(ctx, *s.ProjectID, msg.ID, "worker_ended")
}

// systemNotice stores one notice of the console's to the address the message names.
func (a *applier) systemNotice(ctx context.Context, tx *store.Tx, m store.NewMessage, body string) (store.Message, error) {
	return systemNotice(ctx, tx, m, body)
}

// systemNotice sends a notice of the console's own.
func systemNotice(ctx context.Context, tx *store.Tx, m store.NewMessage, body string) (store.Message, error) {
	seq, err := tx.NextSenderSeq(ctx, store.FromSystem, store.SystemActor.ID)
	if err != nil {
		return store.Message{}, err
	}
	m.FromKind, m.FromID, m.SenderSeq, m.Kind, m.Body = store.FromSystem, store.SystemActor.ID, seq, store.MsgNotice, body
	msg, _, err := tx.CreateMessage(ctx, m)
	return msg, err
}

// unrequestedEndFacts is the text of an unrequested-end notice: the worker, its machine, how it ended and what became
// of its worktree.
func unrequestedEndFacts(s store.Session, machine string, p *protocol.ProcessExited) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Worker %s (lane:%s) on %s ended without a stop request: %s", s.Handle, s.LaneID, machine, deref(s.EndReason))
	switch {
	case p.Signal != "":
		fmt.Fprintf(&b, ", killed by %s", p.Signal)
	case p.ExitCode != nil:
		fmt.Fprintf(&b, ", exit status %d", *p.ExitCode)
	case p.Cause == protocol.ExitCauseTmuxGone:
		b.WriteString(", its tmux session is gone")
	}
	b.WriteString(".")
	switch w := p.Worktree; {
	case w == nil:
		b.WriteString(" It had no worktree to clean.")
	case w.Outcome == protocol.WorktreeOutcomeRemoved:
		fmt.Fprintf(&b, " Its worktree %s was clean and pushed, and was removed.", w.Path)
	default:
		fmt.Fprintf(&b, " Its worktree %s was kept (%s).", w.Path, keptReasonText(w.Reason))
	}
	if s.Branch != nil && *s.Branch != "" {
		fmt.Fprintf(&b, " Branch: %s.", *s.Branch)
	}
	return b.String()
}

// keptReasonText says why a worktree was kept, in words a coordinator acts on.
func keptReasonText(reason string) string {
	switch reason {
	case protocol.KeptUncommitted:
		return "uncommitted changes are waiting in it"
	case protocol.KeptUnpushed:
		return "it has commits on no remote"
	case protocol.KeptInUse:
		return "a process still has its working directory in it"
	case protocol.KeptRetained:
		return "retained"
	default:
		return "it could not be removed"
	}
}

// redactReply takes what looks like a credential out of a reply atcd reports, before the console stores it: it is
// text a session wrote, as a reply sent with POST /v1/send is (security.md, "Secrets in data"). A placeholder can be
// longer than what it replaces, so the reply is bounded again to a message body's size, keeping its start.
func redactReply(reply string) string {
	out, _ := redact.Text(reply)
	if len(out) <= protocol.MaxMessageBody {
		return out
	}
	cut := protocol.MaxMessageBody
	for cut > 0 && !utf8.RuneStart(out[cut]) {
		cut--
	}
	return out[:cut]
}
