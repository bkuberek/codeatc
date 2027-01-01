package coordinators

import (
	"context"
	"errors"
	"fmt"

	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// standing is a standing session of a project that the supervisor looks after (roles.md, "Standing and on demand"):
// the project's coordinator, kept in projects.coordinator_* until phase D, or a standing role, kept in its
// project_roles row. Each has one session at a time, which the console launched (and restarts) or the owner adopted
// (and the console lets go of when it ends).
type standing interface {
	// slug is the role a session of it holds: coordinator, or the role's slug.
	slug() string
	// title names it for the owner at the start of a sentence: "The coordinator of demo", "The planner role of demo".
	title() string
	// lane is its current session, and adopted whether the owner adopted it.
	lane() *string
	adopted() bool
	// setLane names its session in tx; an empty lane clears it.
	setLane(ctx context.Context, tx *store.Tx, lane string, adopted bool, by store.Actor) error
	// reread reads it again through q, inside the caller's transaction.
	reread(ctx context.Context, q *store.Queries) (standing, error)
	// endedNotice tells the owner an adopted session of it ended.
	endedNotice(s store.Session) string
	// atManual is what the supervisor does with its session at the project's manual level.
	atManual(ctx context.Context, m *Module, current store.Session) error
	// restart is the console's own restart of a session it launched that ended.
	restart(ctx context.Context, m *Module, current store.Session) error
}

// coordinatorSpec is the project's coordinator as a standing session.
type coordinatorSpec struct{ p store.Project }

func (c coordinatorSpec) slug() string  { return store.RoleCoordinator }
func (c coordinatorSpec) title() string { return "The coordinator of " + c.p.Slug }
func (c coordinatorSpec) lane() *string { return c.p.CoordinatorLaneID }
func (c coordinatorSpec) adopted() bool { return c.p.CoordinatorAdopted }

func (c coordinatorSpec) setLane(ctx context.Context, tx *store.Tx, lane string, adopted bool, by store.Actor) error {
	return tx.SetProjectCoordinator(ctx, c.p.ID, lane, adopted, by)
}

func (c coordinatorSpec) reread(ctx context.Context, q *store.Queries) (standing, error) {
	p, err := q.GetProject(ctx, c.p.ID)
	return coordinatorSpec{p: p}, err
}

func (c coordinatorSpec) endedNotice(s store.Session) string {
	return fmt.Sprintf(adoptedEndedNotice, c.p.Slug, s.LaneID, sessionLabel(s), c.p.Slug)
}

// atManual stops a coordinator the console launched, and lets an adopted one go: manual has no coordinator.
func (c coordinatorSpec) atManual(ctx context.Context, m *Module, current store.Session) error {
	if c.p.CoordinatorAdopted {
		_, err := m.release(ctx, c.p, store.SystemActor, fmt.Sprintf(releasedManualNotice, c.p.Slug))
		return err
	}
	if current.Live() && current.StopRequestedAt == nil {
		_, _, err := m.term.Stop(ctx, current.LaneID, terminal.StopRequest{Mode: protocol.StopGraceful}, store.SystemActor)
		return err
	}
	return nil
}

func (c coordinatorSpec) restart(ctx context.Context, m *Module, current store.Session) error {
	return m.restartEndedCoordinator(ctx, c.p, c, current)
}

// roleSpec is a standing role of the project.
type roleSpec struct {
	p store.Project
	r store.Role
}

func (s roleSpec) slug() string  { return s.r.Slug }
func (s roleSpec) title() string { return fmt.Sprintf("The %s role of %s", s.r.Slug, s.p.Slug) }
func (s roleSpec) lane() *string { return s.r.LaneID }
func (s roleSpec) adopted() bool { return s.r.Adopted }

func (s roleSpec) setLane(ctx context.Context, tx *store.Tx, lane string, adopted bool, by store.Actor) error {
	return tx.SetRoleLane(ctx, s.r.ID, lane, adopted, by)
}

func (s roleSpec) reread(ctx context.Context, q *store.Queries) (standing, error) {
	r, err := q.GetRole(ctx, s.r.ID)
	return roleSpec{p: s.p, r: r}, err
}

func (s roleSpec) endedNotice(lane store.Session) string {
	return fmt.Sprintf(roleAdoptedEndedNotice, s.r.Slug, s.p.Slug, lane.LaneID, sessionLabel(lane), s.r.Slug, s.r.Slug)
}

// atManual leaves a standing role's session alone: at manual the owner may run one, and the console restarts none
// (roles.md, "Autonomy and kill switches").
func (s roleSpec) atManual(context.Context, *Module, store.Session) error { return nil }

// restart relaunches the role's ended lane, or launches a new one on another machine, once stillRestarts has read the
// role and its project again in the restart's transaction; a restart the owner superseded meanwhile is skipped.
func (s roleSpec) restart(ctx context.Context, m *Module, current store.Session) error {
	in := roleStart{still: func(ctx context.Context, q *store.Queries) error {
		return stillRestarts(ctx, q, s, current.LaneID)
	}}
	var err error
	if s.r.MachineChoice == "choose" {
		_, err = m.restartChosenRole(ctx, s.p, s.r, current, in, store.SystemActor)
	} else {
		_, err = m.relaunchRole(ctx, s.p, s.r, current, in, store.SystemActor)
	}
	if errors.Is(err, errSuperseded) {
		return nil
	}
	return err
}

// roleAdoptedEndedNotice tells the owner an adopted session of a standing role ended.
const roleAdoptedEndedNotice = "The %s role of %s, lane:%s (%s), ended. You made that session the role's session and the console " +
	"did not launch it, so the console does not restart it: %s has no session now. Adopt another session into %s, or start a " +
	"new one, from the project's page."
