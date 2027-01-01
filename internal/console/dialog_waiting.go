package console

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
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

// DialogBatchWindow is how long the console holds an owner notice about a dialog once it is due, so the sessions of one
// machine and project that wait on a dialog within that minute are told in one notice (terminal.md, "First-run
// dialogs").
const DialogBatchWindow = time.Minute

// tellDialog tells about a dialog a managed session waits on before its first prompt, once per generation of the
// session (whichever of atcd's report and discovery's state comes first). The coordinator that launched the worker,
// while it is live, is told at once, with how to read the dialog, and the keys only for the trust dialog of the
// worker's own worktree or checkout that atcd answered and that stayed: every other dialog is the owner's. The owner is
// told later, by the sweep (SweepDialogNotices): once the dialog has stayed for the grace period
// (dialog_owner_grace_minutes) after the coordinator was told, or when no coordinator was told. What was told is kept
// in the session's launch_spec (store.DialogNotice).
func (a *applier) tellDialog(ctx context.Context, tx *store.Tx, s store.Session, dialog, cause string) error {
	first, err := tx.ClaimDialogNotice(ctx, s.LaneID, s.Generation)
	if err != nil || !first {
		return err
	}
	notice := store.DialogNotice{Generation: s.Generation, Dialog: dialog, Cause: cause, At: a.c.nowMs()}
	if s.CoordinatorLaneID != nil && *s.CoordinatorLaneID != s.LaneID && s.Role != store.RoleCoordinator {
		coordinator, err := tx.GetSession(ctx, *s.CoordinatorLaneID)
		switch {
		case err == nil && coordinator.Live():
			body := dialogFactsLine(s, a.machine.Name, dialog, cause) + " " + coordinatorAdvice(dialog, cause, s.LaneID)
			if _, err := systemNotice(ctx, tx, store.NewMessage{Address: protocol.AddressLane + coordinator.LaneID, ToLaneID: coordinator.LaneID, Class: store.ClassWake}, body); err != nil {
				return err
			}
			notice.Coordinator = true
		case err != nil && !errors.Is(err, store.ErrNotFound):
			return err
		}
	}
	return tx.SetDialogNotice(ctx, s.LaneID, notice)
}

// dialogFactsLine says which session waits on which dialog, and why atcd left it.
func dialogFactsLine(s store.Session, machine, dialog, cause string) string {
	what, why := dialogFacts(dialog, cause)
	if cause == protocol.DialogModeChanged {
		return fmt.Sprintf("%s (lane:%s) on %s stopped at %s before its first prompt: %s.", SessionRef(s), s.LaneID, machine, what, why)
	}
	return fmt.Sprintf("%s (lane:%s) on %s waits on %s before its first prompt: %s.", SessionRef(s), s.LaneID, machine, what, why)
}

// waitsOnDialog says a session is still where a dialog stops it: live, and not past its first prompt (starting, or
// waiting on a dialog discovery reads).
func waitsOnDialog(s store.Session) bool {
	return s.Live() && (s.State == store.StateStarting || s.State == store.StatePending ||
		s.State == store.StateWaitingForInput && deref(s.StateReason) == protocol.StateReasonAwaitingDialog)
}

// owedOwner says the owner is still owed a notice about the session's dialog: it still waits on it, or atcd saw the
// auto mode offer's "Yes" taken (mode_changed), which the owner hears of though the session went on past it.
func owedOwner(s store.Session, n store.DialogNotice) bool {
	if n.Cause == protocol.DialogModeChanged {
		return s.Live()
	}
	return waitsOnDialog(s)
}

// dialogOwed is a session the owner may be owed a dialog notice about.
type dialogOwed struct {
	s      store.Session
	notice store.DialogNotice
	due    int64
	// atOnce says the notice is not held for the grace period: no coordinator was told, the grace is 0, the
	// coordinator that was told has ended, or the cause is mode_changed.
	atOnce bool
	// coordinatorGone says the coordinator that was told ended before the grace period was over.
	coordinatorGone bool
}

// SweepDialogNotices tells the owner about the dialogs sessions still wait on (terminal.md, "First-run dialogs"). A
// notice is due at once when the console learned of the dialog with no coordinator told, with
// dialog_owner_grace_minutes 0, or for mode_changed; when the coordinator that was told has ended; and otherwise
// dialog_owner_grace_minutes after it told the coordinator. The due notices of one machine and project go as one owner
// notice, with one operational notification, listing every session of theirs still waiting: at once when every one of
// them was due at once, else held for DialogBatchWindow after the first of them was due. A session past its dialog,
// ended, or in a later generation is settled without telling the owner.
func (c *Console) SweepDialogNotices(ctx context.Context) error {
	settings, err := c.st.GetSettings(ctx)
	if err != nil {
		return err
	}
	sessions, err := c.st.DialogNoticeSessions(ctx)
	if err != nil {
		return err
	}
	now, grace := c.nowMs(), int64(settings.DialogOwnerGraceMinutes)*time.Minute.Milliseconds()
	groups := map[string][]dialogOwed{}
	var keys []string
	for _, s := range sessions {
		n, ok := store.SessionDialogNotice(s)
		if !ok || n.OwnerSettled {
			continue
		}
		if !owedOwner(s, n) {
			n.OwnerSettled = true
			if err := c.st.SetDialogNotice(ctx, s.LaneID, n); err != nil {
				return err
			}
			continue
		}
		o := dialogOwed{s: s, notice: n, due: n.At, atOnce: true}
		if n.Coordinator && grace > 0 && n.Cause != protocol.DialogModeChanged {
			gone, err := c.coordinatorGone(ctx, s)
			if err != nil {
				return err
			}
			o.atOnce, o.coordinatorGone = gone, gone
			if !gone {
				o.due += grace
			}
		}
		if o.due > now {
			continue
		}
		key := s.MachineID + "/" + deref(s.ProjectID)
		if _, ok := groups[key]; !ok {
			keys = append(keys, key)
		}
		groups[key] = append(groups[key], o)
	}
	sort.Strings(keys)
	var errs []error
	for _, key := range keys {
		group := groups[key]
		first, atOnce := group[0].due, true
		for _, o := range group {
			first, atOnce = min(first, o.due), atOnce && o.atOnce
		}
		if !atOnce && now < first+DialogBatchWindow.Milliseconds() {
			continue
		}
		if err := c.tellOwnerDialogs(ctx, group); err != nil {
			errs = append(errs, err)
			continue
		}
		c.hub.Poke()
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return nil
}

// coordinatorGone says the coordinator that was told about the session's dialog is no longer live: no one handles the
// dialog, so the owner is told without waiting out the grace period.
func (c *Console) coordinatorGone(ctx context.Context, s store.Session) (bool, error) {
	if s.CoordinatorLaneID == nil {
		return true, nil
	}
	coordinator, err := c.st.GetSession(ctx, *s.CoordinatorLaneID)
	if errors.Is(err, store.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return !coordinator.Live(), nil
}

// tellOwnerDialogs sends the owner one notice about sessions of one machine and project that still wait on a dialog,
// with an operational notification (transition worker_dialog) when they have a project, and settles them. The notice is
// about the session when there is one, and lists them when there are several.
func (c *Console) tellOwnerDialogs(ctx context.Context, group []dialogOwed) error {
	return c.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		var owed []dialogOwed
		for _, o := range group {
			s, err := tx.GetSession(ctx, o.s.LaneID)
			if err != nil {
				return err
			}
			n, ok := store.SessionDialogNotice(s)
			if ok && !n.OwnerSettled && owedOwner(s, n) {
				owed = append(owed, dialogOwed{s: s, notice: n, coordinatorGone: o.coordinatorGone})
			}
		}
		if len(owed) == 0 {
			return nil
		}
		machine := owed[0].s.MachineID
		if m, err := tx.GetMachine(ctx, machine); err == nil {
			machine = m.Name
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		msg := store.NewMessage{Address: protocol.AddressOwner}
		var body string
		if len(owed) == 1 {
			o := owed[0]
			msg.AboutLaneID = o.s.LaneID
			body = dialogFactsLine(o.s, machine, o.notice.Dialog, o.notice.Cause)
			changed := o.notice.Cause == protocol.DialogModeChanged
			switch {
			case o.notice.Coordinator && o.coordinatorGone:
				body += " Its coordinator was told and has ended."
			case o.notice.Coordinator && changed:
				body += " Its coordinator was told."
			case o.notice.Coordinator:
				body += " Its coordinator was told and it is still waiting."
			}
			if changed {
				body += " Open its terminal to check its permission mode."
			} else {
				body += " Open its terminal to read and answer it."
			}
		} else {
			var b strings.Builder
			fmt.Fprintf(&b, "%d sessions on %s wait on a dialog before their first prompt:", len(owed), machine)
			for _, o := range owed {
				what, why := dialogFacts(o.notice.Dialog, o.notice.Cause)
				fmt.Fprintf(&b, "\n- %s (lane:%s): %s: %s.", SessionRef(o.s), o.s.LaneID, what, why)
			}
			b.WriteString("\nOpen their terminals to read and answer them.")
			body = b.String()
		}
		created, err := systemNotice(ctx, tx, msg, body)
		if err != nil {
			return err
		}
		for _, o := range owed {
			o.notice.OwnerSettled = true
			if err := tx.SetDialogNotice(ctx, o.s.LaneID, o.notice); err != nil {
				return err
			}
		}
		if project := owed[0].s.ProjectID; project != nil {
			return tx.OperationalNotification(ctx, *project, created.ID, "worker_dialog")
		}
		return nil
	})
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
	case cause == protocol.DialogModeChanged:
		return "The owner is told and decides: do not change its permission mode yourself."
	}
	return screen + " and tell the owner, who decides: do not answer it yourself."
}

// dialogFacts names a dialog and says why atcd left it.
func dialogFacts(dialog, cause string) (what, why string) {
	what = map[string]string{
		protocol.DialogTrust:    "Claude Code's trust dialog",
		protocol.DialogTheme:    "Claude Code's theme picker",
		protocol.DialogLogin:    "Claude Code's login menu",
		protocol.DialogAPIKey:   "Claude Code's question whether to use an API key from its environment",
		protocol.DialogAutoMode: "Claude Code's offer to make auto mode the default permission mode",
		protocol.DialogBypass:   "Claude Code's Bypass Permissions mode warning",
		protocol.DialogUnknown:  "a dialog atcd does not recognize",
	}[dialog]
	why = map[string]string{
		protocol.DialogTrustOff:       "the project's setting \"Trust the project's own worktrees automatically\" is off",
		protocol.DialogOutsideProject: "it names a directory other than the worker's own worktree or checkout",
		protocol.DialogUnanswered:     "atcd answered it and it stayed",
		protocol.DialogAnswersOff:     "the setting \"atcd answers Claude's first-run dialogs to match the console's permission mode\" is off",
		protocol.DialogModeChanged:    "atcd declined it, and the session then showed auto mode instead of the mode the console gave it",
		protocol.DialogNotAnswered:    "atcd never answers it",
		protocol.DialogNotRecognized:  "atcd never answers a dialog it does not know",
	}[cause]
	return what, why
}
