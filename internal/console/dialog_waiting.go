package console

import (
	"context"
	"errors"
	"fmt"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// dialogWaiting applies session.dialog_waiting: a Claude Code launch stopped at a dialog before its first prompt that
// atcd did not answer (terminal.md, "First-run dialogs"). Nobody else sees it: the session shows starting, or
// waiting_for_input with awaiting_dialog once discovery reads the pane. So the owner gets an inbox notice about the
// session and an operational notification (transition worker_dialog), and the coordinator that launched it, while it
// is live, a notice that says how to read and answer the dialog. A report about an earlier launch of the lane, or
// about a lane that ended, is stored only.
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
	what, why := dialogFacts(p)
	ref := SessionRef(s)
	facts := fmt.Sprintf("%s (lane:%s) on %s waits on %s before its first prompt: %s.", ref, s.LaneID, a.machine.Name, what, why)
	if s.CoordinatorLaneID != nil && *s.CoordinatorLaneID != s.LaneID && s.Role != store.RoleCoordinator {
		coordinator, err := tx.GetSession(ctx, *s.CoordinatorLaneID)
		switch {
		case err == nil && coordinator.Live():
			body := facts + fmt.Sprintf(" Read it with atc screen lane:%s and answer it with atc answer, or ask the owner.", s.LaneID)
			if p.Dialog == protocol.DialogTrust {
				body += " Answer the trust dialog only when it names the worker's own worktree or checkout: -key 'Down Enter' trusts it; Enter on \"No, exit\" ends the worker."
			}
			if _, err := a.systemNotice(ctx, tx, store.NewMessage{Address: protocol.AddressLane + coordinator.LaneID, ToLaneID: coordinator.LaneID}, body); err != nil {
				return err
			}
		case err != nil && !errors.Is(err, store.ErrNotFound):
			return err
		}
	}
	msg, err := a.systemNotice(ctx, tx, store.NewMessage{Address: protocol.AddressOwner, AboutLaneID: s.LaneID},
		facts+" Open its terminal to answer it.")
	if err != nil || s.ProjectID == nil {
		return err
	}
	return tx.OperationalNotification(ctx, *s.ProjectID, msg.ID, "worker_dialog")
}

// dialogFacts names a dialog and says why atcd left it.
func dialogFacts(p *protocol.DialogWaiting) (what, why string) {
	what = map[string]string{
		protocol.DialogTrust:  "Claude Code's trust dialog",
		protocol.DialogTheme:  "Claude Code's theme picker",
		protocol.DialogLogin:  "Claude Code's login menu",
		protocol.DialogAPIKey: "Claude Code's question whether to use an API key from its environment",
	}[p.Dialog]
	why = map[string]string{
		protocol.DialogTrustOff:       "the project's setting \"Trust the project's own worktrees automatically\" is off",
		protocol.DialogOutsideProject: "it names a directory other than the worker's own worktree or checkout",
		protocol.DialogUnanswered:     "atcd answered it and it stayed",
		protocol.DialogNotAnswered:    "atcd answers only the trust dialog",
	}[p.Cause]
	return what, why
}
