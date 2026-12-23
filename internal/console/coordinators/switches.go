package coordinators

import (
	"context"
	"fmt"
	"net/http"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The notices a switch sends to the sessions it affects (coordinators.md, "Kill switches").
const (
	pausedNotice = "The owner paused the project %s. Finish your current turn, stop at a clean point, and wait: " +
		"launch nothing and start no new work until the owner resumes it. Messages from this project's sessions are held until then."
	resumedNotice  = "The owner resumed the project %s. Carry on with the work cycle."
	stoppedNotice  = "The owner stopped every worker of the project %s (%d). Their worktrees stay for inspection; launch nothing until you know why."
	handsOffNotice = "The owner turned hands-off on: every coordinator is paused. Finish your current turn and wait; " +
		"launch nothing, and your messages are held until the owner turns it off."
	handsOnNotice = "The owner turned hands-off off: coordinators may work again."
)

// flip applies one kill switch as the owner, and answers the switches as they are after it.
func (m *Module) flip(ctx context.Context, sw protocol.LabSwitch, by string) (protocol.Switches, error) {
	var stopped []string
	switch sw.Switch {
	case protocol.SwitchHandsOff:
		if err := m.setHandsOff(ctx, *sw.On, by); err != nil {
			return protocol.Switches{}, err
		}
	default:
		p, err := m.liveProject(ctx, sw.Project)
		if err != nil {
			return protocol.Switches{}, err
		}
		switch sw.Switch {
		case protocol.SwitchPause:
			err = m.pause(ctx, p, by)
		case protocol.SwitchResume:
			err = m.resume(ctx, p, by)
		case protocol.SwitchStopWorkers:
			stopped, err = m.stopWorkers(ctx, p, by)
		}
		if err != nil {
			return protocol.Switches{}, err
		}
	}
	return m.switches(ctx, stopped)
}

// switches is the state of every switch.
func (m *Module) switches(ctx context.Context, stopped []string) (protocol.Switches, error) {
	out := protocol.Switches{Projects: []protocol.ProjectSwitch{}, StoppedLanes: stopped}
	var err error
	if out.HandsOff, err = m.st.HandsOff(ctx); err != nil {
		return out, err
	}
	projects, err := m.st.ListProjects(ctx, false)
	if err != nil {
		return out, err
	}
	for _, p := range projects {
		out.Projects = append(out.Projects, protocol.ProjectSwitch{Slug: p.Slug, Paused: p.Paused})
	}
	return out, nil
}

// pause pauses a project: its coordinator launches nothing, the launches it asked for that no machine has started end,
// its pending approvals are canceled, its sessions' messages are held, and its sessions are told to stop at a clean
// point. Each machine reads its desired state again, so the effect is within seconds.
func (m *Module) pause(ctx context.Context, p store.Project, by string) error {
	updated, err := m.st.SetPaused(ctx, p.ID, true, by)
	if err != nil {
		return err
	}
	if err := m.endPendingLaunches(ctx, p.ID, store.OwnerActor(by)); err != nil {
		return err
	}
	if err := m.st.BumpAllDesiredRevs(ctx); err != nil {
		return err
	}
	m.hub.Poke()
	if !p.Paused && updated.Paused {
		m.notifyProject(ctx, p.ID, m.projectRoles(ctx, p.ID, store.RoleCoordinator, store.RoleWorker), fmt.Sprintf(pausedNotice, p.Slug))
	}
	m.settleNotices(ctx)
	return nil
}

// resume lifts a project's pause; the store offers the held messages to their machines again.
func (m *Module) resume(ctx context.Context, p store.Project, by string) error {
	updated, err := m.st.SetPaused(ctx, p.ID, false, by)
	if err != nil {
		return err
	}
	m.hub.Poke()
	if p.Paused && !updated.Paused {
		m.notifyProject(ctx, p.ID, m.projectRoles(ctx, p.ID, store.RoleCoordinator), fmt.Sprintf(resumedNotice, p.Slug))
	}
	m.kick()
	return nil
}

// stopWorkers stops every managed worker of a project at once; worktrees stay. The coordinator is told.
func (m *Module) stopWorkers(ctx context.Context, p store.Project, by string) ([]string, error) {
	lanes, err := m.st.StopProjectWorkers(ctx, p.ID, by)
	if err != nil {
		return nil, err
	}
	m.hub.Poke()
	m.notifyProject(ctx, p.ID, []string{store.RoleCoordinator}, fmt.Sprintf(stoppedNotice, p.Slug, len(lanes)))
	return lanes, nil
}

// setHandsOff turns the global switch on or off. On, it pauses every coordinator: their launches are refused, the
// launches they asked for that no machine started end, every pending approval is canceled and their messages are
// held. Sessions the owner drives are not affected.
func (m *Module) setHandsOff(ctx context.Context, on bool, by string) error {
	was, err := m.st.HandsOff(ctx)
	if err != nil {
		return err
	}
	if err := m.st.SetHandsOff(ctx, on, by); err != nil {
		return err
	}
	if on {
		if err := m.endPendingLaunches(ctx, "", store.OwnerActor(by)); err != nil {
			return err
		}
	}
	if err := m.st.BumpAllDesiredRevs(ctx); err != nil {
		return err
	}
	m.hub.Poke()
	switch {
	case on && !was:
		m.notifyCoordinators(ctx, handsOffNotice)
		m.notifyStandingRoles(ctx, handsOffNotice)
	case !on && was:
		m.notifyCoordinators(ctx, handsOnNotice)
		m.notifyStandingRoles(ctx, handsOnNotice)
		m.kick()
	}
	m.settleNotices(ctx)
	return nil
}

// endPendingLaunches ends the launches a coordinator asked for that no machine has started yet, in a project or in
// every project: a switch means no new launch happens after it.
func (m *Module) endPendingLaunches(ctx context.Context, projectID string, by store.Actor) error {
	pending, err := m.st.ListSessions(ctx, store.SessionFilter{
		ProjectID: projectID, CapCounted: true, Kind: store.KindManaged, States: []string{store.StatePending}, Limit: 1000,
	})
	if err != nil {
		return err
	}
	for _, s := range pending {
		if s.CoordinatorLaneID == nil {
			continue
		}
		if _, _, err := m.term.Stop(ctx, s.LaneID, terminal.StopRequest{Mode: protocol.StopGraceful}, by); err != nil {
			return err
		}
	}
	return nil
}

// postSwitch is `POST /v1/projects/{project}/pause`, `/resume` and `/stop-workers`.
func (m *Module) postSwitch(kind string) console.OwnerHandler {
	return func(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
		state, err := m.flip(r.Context(), protocol.LabSwitch{Switch: kind, Project: r.PathValue("project")}, owner.Login)
		if err != nil {
			return err
		}
		protocol.WriteJSON(w, http.StatusOK, state)
		return nil
	}
}

// getHandsOff is `GET /v1/hands-off`: {"on": bool}, with every project's pause.
func (m *Module) getHandsOff(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	state, err := m.switches(r.Context(), nil)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, handsOffAnswer(state))
	return nil
}

// postHandsOff is `POST /v1/hands-off` with {"on": bool}.
func (m *Module) postHandsOff(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var in struct {
		On *bool `json:"on"`
	}
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	if in.On == nil {
		return protocol.Invalid("on is true or false")
	}
	state, err := m.flip(r.Context(), protocol.LabSwitch{Switch: protocol.SwitchHandsOff, On: in.On}, owner.Login)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, handsOffAnswer(state))
	return nil
}

func handsOffAnswer(state protocol.Switches) map[string]any {
	return map[string]any{"on": state.HandsOff, "projects": state.Projects}
}
