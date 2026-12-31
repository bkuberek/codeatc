package console

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// DialogSeenAfter is how long after a managed session's process started the console tells about a dialog that
// discovery reads on its screen (awaiting_dialog) and atcd has not reported: atcd watches a Claude Code launch for 60
// seconds and reports what it leaves at the end of that, so a dialog the console tells about on its own is one that
// came later, or one an atcd restart left unwatched (terminal.md, "First-run dialogs").
const DialogSeenAfter = 75 * time.Second

// ownerAnswersTrustOff says the coordinator is told that only the owner answers a trust dialog the project's setting
// left (cause trust_off), and is given no keys. The owner decided this on 2026-12-30; this is the one place to change.
const ownerAnswersTrustOff = true

// dialogWaiting applies session.dialog_waiting: a Claude Code launch stopped at a dialog before its first prompt that
// atcd did not answer (terminal.md, "First-run dialogs"). A report about an earlier launch of the lane, or about a
// lane that ended, is stored only.
func (a *applier) dialogWaiting(ctx context.Context, tx *store.Tx, p *protocol.DialogWaiting) (err error) {
	s, err := tx.GetSessionByLaunchID(ctx, p.LaunchID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if s.MachineID != a.machine.ID {
		return refuse("the launch belongs to another machine")
	}
	if s.Kind != store.KindManaged || s.LaunchID == nil || *s.LaunchID != p.LaunchID || !s.Live() {
		return nil
	}
	return a.tellDialog(ctx, tx, s, p.Dialog, p.Cause)
}

// dialogSeen tells about a dialog that discovery reads on a live managed session's screen before its first prompt
// (waiting_for_input, awaiting_dialog), once atcd's watch is over and when no one was told in this generation yet.
// Each row and snapshot of the session asks again, so a dialog an atcd restart left unreported is told too.
func (a *applier) dialogSeen(ctx context.Context, tx *store.Tx, s store.Session) error {
	if s.Kind != store.KindManaged || s.LaunchID == nil || !s.Live() || s.State != store.StateWaitingForInput ||
		deref(s.StateReason) != protocol.StateReasonAwaitingDialog || s.ProcessStartedAt == nil ||
		a.c.nowMs()-*s.ProcessStartedAt < DialogSeenAfter.Milliseconds() {
		return nil
	}
	return a.tellDialog(ctx, tx, s, protocol.DialogUnknown, protocol.DialogNotRecognized)
}

// tellDialog tells the owner and the coordinator that launched the worker about a dialog it waits on before its first
// prompt, once per generation of the session (whichever of atcd's report and discovery's state comes first). The
// owner gets an inbox notice about the session and an operational notification (transition worker_dialog). The
// coordinator, while it is live, gets a notice with how to read the dialog, and the keys only for the trust dialog of
// the worker's own worktree or checkout that atcd answered and that stayed: every other dialog is the owner's.
func (a *applier) tellDialog(ctx context.Context, tx *store.Tx, s store.Session, dialog, cause string) error {
	first, err := tx.ClaimDialogNotice(ctx, s.LaneID, s.Generation)
	if err != nil || !first {
		return err
	}
	what, why := dialogFacts(dialog, cause)
	facts := fmt.Sprintf("%s (lane:%s) on %s waits on %s before its first prompt: %s.", SessionRef(s), s.LaneID, a.machine.Name, what, why)
	if s.CoordinatorLaneID != nil && *s.CoordinatorLaneID != s.LaneID && s.Role != store.RoleCoordinator {
		coordinator, err := tx.GetSession(ctx, *s.CoordinatorLaneID)
		switch {
		case err == nil && coordinator.Live():
			body := facts + " " + coordinatorAdvice(dialog, cause, s.LaneID)
			if _, err := a.systemNotice(ctx, tx, store.NewMessage{Address: protocol.AddressLane + coordinator.LaneID, ToLaneID: coordinator.LaneID, Class: store.ClassWake}, body); err != nil {
				return err
			}
		case err != nil && !errors.Is(err, store.ErrNotFound):
			return err
		}
	}
	msg, err := a.systemNotice(ctx, tx, store.NewMessage{Address: protocol.AddressOwner, AboutLaneID: s.LaneID},
		facts+" Open its terminal to read and answer it.")
	if err != nil || s.ProjectID == nil {
		return err
	}
	return tx.OperationalNotification(ctx, *s.ProjectID, msg.ID, "worker_dialog")
}

// coordinatorAdvice is what the coordinator is told to do about a dialog. It gets the trust keys only for a trust
// dialog that atcd found naming the worker's own worktree or checkout, answered, and saw stay (unanswered). A trust
// dialog the project's setting left is the owner's to answer (ownerAnswersTrustOff). A dialog naming another
// directory, one atcd does not know, and the theme, login and API key dialogs are read and left to the owner.
func coordinatorAdvice(dialog, cause, lane string) string {
	screen := fmt.Sprintf("Read it with atc screen lane:%s", lane)
	switch {
	case dialog == protocol.DialogTrust && cause == protocol.DialogUnanswered:
		return screen + "; it names the worker's own worktree or checkout, so atc answer -key 'Down Enter' trusts it, once the screen still shows it."
	case dialog == protocol.DialogTrust && cause == protocol.DialogTrustOff && ownerAnswersTrustOff:
		return "The owner must answer it: do not answer it yourself."
	}
	return screen + " and tell the owner, who decides: do not answer it yourself."
}

// dialogFacts names a dialog and says why atcd left it.
func dialogFacts(dialog, cause string) (what, why string) {
	what = map[string]string{
		protocol.DialogTrust:   "Claude Code's trust dialog",
		protocol.DialogTheme:   "Claude Code's theme picker",
		protocol.DialogLogin:   "Claude Code's login menu",
		protocol.DialogAPIKey:  "Claude Code's question whether to use an API key from its environment",
		protocol.DialogUnknown: "a dialog atcd does not recognize",
	}[dialog]
	why = map[string]string{
		protocol.DialogTrustOff:       "the project's setting \"Trust the project's own worktrees automatically\" is off",
		protocol.DialogOutsideProject: "it names a directory other than the worker's own worktree or checkout",
		protocol.DialogUnanswered:     "atcd answered it and it stayed",
		protocol.DialogNotAnswered:    "atcd answers only the trust dialog",
		protocol.DialogNotRecognized:  "atcd never answers a dialog it does not know",
	}[cause]
	return what, why
}
