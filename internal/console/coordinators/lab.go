package coordinators

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// caller is who atcd says is asking: the owner at a shell of the machine, or a live session of it.
type caller struct {
	owner   bool
	session store.Session
}

// callerOf checks the identity a daemon names, as messaging checks a sender: a session acts only as a live lane of
// the machine that forwards it.
func (m *Module) callerOf(ctx context.Context, machine store.Machine, from protocol.SendFrom) (caller, error) {
	if from.Kind == protocol.FromOwner {
		return caller{owner: true}, nil
	}
	s, err := m.st.GetSession(ctx, from.LaneID)
	switch {
	case errors.Is(err, store.ErrNotFound), err == nil && s.MachineID != machine.ID:
		return caller{}, protocol.NewError(protocol.CodeForbidden, "lane:%s is not a session of this machine", from.LaneID)
	case err != nil:
		return caller{}, err
	case s.State == store.StateEnded:
		return caller{}, protocol.NewError(protocol.CodeLaneEnded, "lane:%s has ended", from.LaneID)
	}
	return caller{session: s}, nil
}

// actor is the caller as the actor of the events its request writes.
func (c caller) actor(owner string) store.Actor {
	if c.owner {
		return store.OwnerActor(owner)
	}
	return store.SessionActor(c.session.LaneID)
}

// coordinatorProject is the project a coordinator acts on: its own. A session that is no project's coordinator
// launches, stops and commands nothing, and a coordinator never acts on another project.
func (m *Module) coordinatorProject(ctx context.Context, c caller, named string) (store.Project, error) {
	s := c.session
	if s.Role != store.RoleCoordinator || s.ProjectID == nil {
		return store.Project{}, protocol.NewError(protocol.CodeForbidden,
			"only a project's coordinator launches, stops and sends commands to workers, and this session is a %s", s.Role)
	}
	p, err := m.liveProject(ctx, *s.ProjectID)
	if err != nil {
		return p, err
	}
	if named != "" && named != p.ID && named != p.Slug {
		return p, protocol.NewError(protocol.CodeForbidden, "a coordinator acts only on its own project, %s", p.Slug)
	}
	return p, nil
}

// gate refuses a coordinator's launch that the project's autonomy level or a kill switch forbids.
func (m *Module) gate(ctx context.Context, p store.Project) error {
	return gateWith(ctx, m.st.Queries, p)
}

// gateWith is gate reading hands-off through q. The launch transaction calls it with the project it read itself, so a
// switch whose request returned before the launch is stored still refuses it (coordinators.md, "Kill switches").
func gateWith(ctx context.Context, q *store.Queries, p store.Project) error {
	if p.Autonomy == store.AutonomyManual {
		return protocol.NewError(protocol.CodeForbidden, "%s is at the manual level: only the owner launches", p.Slug)
	}
	return switchedOffWith(ctx, q, p, "launch nothing")
}

// switchedOff refuses what a coordinator asks for while the owner paused its project or turned hands-off on; what
// says what the coordinator should not do meanwhile.
func (m *Module) switchedOff(ctx context.Context, p store.Project, what string) error {
	return switchedOffWith(ctx, m.st.Queries, p, what)
}

func switchedOffWith(ctx context.Context, q *store.Queries, p store.Project, what string) error {
	if p.Paused {
		return protocol.NewError(protocol.CodePaused, "the owner paused %s: %s, and wait until the owner resumes it", p.Slug, what)
	}
	handsOff, err := q.HandsOff(ctx)
	if err != nil {
		return err
	}
	if handsOff {
		return protocol.NewError(protocol.CodePaused, "hands-off is on: every coordinator is paused until the owner turns it off")
	}
	return nil
}

// postLabLaunch is the route atcd forwards atc_launch to.
func (m *Module) postLabLaunch(w http.ResponseWriter, r *http.Request, machine store.Machine) error {
	var req protocol.LabLaunchRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		return err
	}
	if err := req.Validate(); err != nil {
		return protocol.Invalid("%s", err)
	}
	if req.Epoch != machine.Epoch {
		return store.ErrStaleEpoch
	}
	ctx := r.Context()
	c, err := m.callerOf(ctx, machine, req.From)
	if err != nil {
		return err
	}
	if req.Override {
		// Only the owner's browser launches over a machine's safeties: an agent can fake the owner's request at a
		// shell, so atc and its MCP tools never can (terminal.md, "Owner override").
		return protocol.NewError(protocol.CodeForbidden, "atc_launch cannot launch over a machine's safeties: only the owner can, from the console")
	}
	if req.LaunchID == "" {
		req.LaunchID = protocol.NewULID()
	}
	req.LabLaunch = req.WithIssueAliases()
	if req.Role != "" && req.Machine == protocol.MachineAuto {
		// A role's launch keeps its own rule: auto is the same as no machine (coordinators.md, "Automatic placement").
		req.Machine = ""
	}
	var reply protocol.LabLaunchReply
	if req.Queue {
		reply, err = m.labQueueLaunch(ctx, c, req.LabLaunch)
	} else if c.owner {
		reply, err = m.ownerLaunch(ctx, req.LabLaunch)
	} else if queued, found, qerr := m.guardQueued(ctx, c, req.LabLaunch); found || qerr != nil {
		reply, err = queued, qerr
	} else {
		reply, err = m.coordinatorLaunch(ctx, c, req.LabLaunch)
		if hold := asGuardHold(err); hold != nil && !hold.refuse && !req.Lead {
			// The budget guard queues what it holds, though the launch did not ask to (coordinators.md, "Budget guard"). A
			// lead is launched now or not at all, so one the guard holds is refused with the hold's facts, as a relaunch is.
			queued := req.LabLaunch
			queued.Queue, queued.TTL = true, queueTTLFor(hold, m.nowMs()).String()
			reply, err = m.queueLabLaunch(ctx, c, queued, true)
		}
	}
	if err != nil {
		return err
	}
	status := http.StatusOK
	switch {
	case reply.Queued || reply.Status == protocol.LabAwaitingApproval:
		status = http.StatusAccepted
	case reply.Created:
		status = http.StatusCreated
	}
	protocol.WriteJSON(w, status, reply)
	return nil
}

// ownerLaunch is `atc launch` at the owner's shell: the owner's launch, as the console's own launch route makes it.
// The limits and switches bind coordinators, not the owner.
func (m *Module) ownerLaunch(ctx context.Context, in protocol.LabLaunch) (protocol.LabLaunchReply, error) {
	if in.Project == "" {
		return protocol.LabLaunchReply{}, protocol.Invalid("the owner's launch names the project")
	}
	if in.Lead {
		return protocol.LabLaunchReply{}, protocol.Invalid("a lead is launched by the project's coordinator, not by the owner")
	}
	if in.Role != "" {
		return m.ownerRoleLaunch(ctx, in)
	}
	placement := ""
	if protocol.AutoMachine(in.Machine) {
		if s, err := m.st.GetSessionByLaunchID(ctx, in.LaunchID); err == nil {
			// A retry of a placed launch answers the session it made, wherever it was placed.
			return m.launchedReply(ctx, s, false)
		} else if !errors.Is(err, store.ErrNotFound) {
			return protocol.LabLaunchReply{}, err
		}
		p, err := m.liveProject(ctx, in.Project)
		if err != nil {
			return protocol.LabLaunchReply{}, err
		}
		// Placed once: the owner's launch is not held to the limits when it is made, so no race for a last place refuses it.
		target, line, err := m.placeWorker(ctx, p, in, "")
		if err != nil {
			return protocol.LabLaunchReply{}, err
		}
		in.Machine, placement = target.ID, line
	}
	launched, err := m.term.Launch(ctx, terminal.LaunchRequest{
		LaunchID: in.LaunchID, Machine: in.Machine, Project: in.Project, Repository: in.Repository, Provider: in.Provider,
		Mode: in.Mode, Directory: in.Directory, Branch: in.Branch, Name: in.Name, IssueRef: in.IssueRef, BeadsIssue: in.BeadsIssue, Prompt: in.Prompt, Model: in.Model, Effort: in.Effort, PermissionMode: in.PermissionMode,
		AddDirs: in.AddDirs, CodexConfig: in.CodexConfig, Folder: in.Folder, Folders: in.Folders, Stream: in.Stream, Tier: in.Tier, TierReason: in.TierReason,
		Escalates: in.Escalates, Findings: in.Findings,
	}, store.OwnerActor(m.owner))
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	reply, err := m.launchedReply(ctx, launched.Session, launched.Created)
	reply.Placement = placement
	return reply, err
}

// coordinatorLaunch is atc_launch of a coordinator: its project's autonomy level and switches, then the limits,
// then a launch (autonomous) or an approval request (supervised).
func (m *Module) coordinatorLaunch(ctx context.Context, c caller, in protocol.LabLaunch) (protocol.LabLaunchReply, error) {
	p, err := m.coordinatorProject(ctx, c, in.Project)
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if reply, found, err := m.repeatedLaunch(ctx, c, in.LaunchID); found || err != nil {
		return reply, err
	}
	if err := m.gate(ctx, p); err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if err := checkTierChoice(p, in.Tier, in.Escalates); err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if in.Stream, err = m.launchStream(ctx, c.session, p, in.Stream); err != nil {
		return protocol.LabLaunchReply{}, err
	}
	lead := notLead
	switch {
	case in.Lead:
		if lead, err = leadLaunchLevel(c.session, p, in.Stream); err != nil {
			return protocol.LabLaunchReply{}, err
		}
	case c.session.Lead == subLeadLevel && in.Role != "":
		return protocol.LabLaunchReply{}, protocol.NewError(protocol.CodeForbidden, "a sub-lead launches workers only, not a session of the role %s", in.Role)
	}
	if in.Role != "" {
		return m.coordinatorRoleLaunch(ctx, c, p, in)
	}
	if err := checkFixedOptions(p, in.Provider, in.Model, in.Effort); err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if !protocol.AutoMachine(in.Machine) {
		target, err := m.machine(ctx, in.Machine)
		if err != nil {
			return protocol.LabLaunchReply{}, err
		}
		return m.coordinatorLaunchOn(ctx, c, p, target, in, lead)
	}
	var reply protocol.LabLaunchReply
	placement, err := m.placeAndLaunch(ctx, p, in, c.session.LaneID, func(target store.Machine) error {
		in.Machine = target.ID
		var err error
		reply, err = m.coordinatorLaunchOn(ctx, c, p, target, in, lead)
		return err
	})
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	reply.Placement = placement
	return reply, nil
}

// coordinatorLaunchOn is the rest of a coordinator's launch of a worker, or of a lead (lead above 0), once its machine
// is known: the checks, then the limits, then a launch (autonomous) or an approval request (supervised).
func (m *Module) coordinatorLaunchOn(ctx context.Context, c caller, p store.Project, target store.Machine, in protocol.LabLaunch, lead int) (protocol.LabLaunchReply, error) {
	if in.Repository != "" {
		if _, err := m.repository(ctx, p, in.Repository); err != nil {
			return protocol.LabLaunchReply{}, err
		}
	}
	// The permission mode and the options are checked before the limits and before an approval is made
	// (coordinators.md, "Launch options").
	permission, err := m.term.CheckPermission(ctx, launchRequest(p, target, c.session.LaneID, in, lead), target, p)
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if err := m.term.CheckOptions(ctx, in.Options(), in.Provider, target, p, true); err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if err := terminal.RequirePermission(in.Provider, permission, target); err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if err := terminal.ValidateIssue(p.TrackerKind, in.IssueRef); err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if p.Autonomy == store.AutonomySupervised {
		if err := m.checkLimitsWith(ctx, m.st.Queries, p, nil, lead, target, in.Provider, in.Stream, guardLaunch{IssueRef: in.IssueRef}); err != nil {
			return protocol.LabLaunchReply{}, err
		}
		return m.requestApproval(ctx, p, target, c.session, in)
	}
	launched, err := m.term.Launch(ctx, launchRequest(p, target, c.session.LaneID, in, lead), c.actor(m.owner))
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	return m.launchedReply(ctx, launched.Session, launched.Created)
}

// workerRequest is the terminal's launch of a coordinator's worker.
func workerRequest(p store.Project, target store.Machine, coordinatorLane string, in protocol.LabLaunch) terminal.LaunchRequest {
	return terminal.LaunchRequest{
		LaunchID: in.LaunchID, Machine: target.ID, Project: p.ID, Repository: in.Repository, Provider: in.Provider,
		Role: protocol.RoleWorker, Mode: in.Mode, Directory: in.Directory, Branch: in.Branch, Name: in.Name, IssueRef: in.IssueRef, BeadsIssue: in.BeadsIssue, Prompt: in.Prompt, Model: in.Model, Effort: in.Effort, PermissionMode: in.PermissionMode,
		CoordinatorLaneID: coordinatorLane, AddDirs: in.AddDirs, CodexConfig: in.CodexConfig, CoordinatorScope: true,
		Folder: in.Folder, Folders: in.Folders, Stream: in.Stream, Tier: in.Tier, TierReason: in.TierReason,
		Escalates: in.Escalates, Findings: in.Findings,
	}
}

// launchRequest is the terminal's launch of a coordinator's worker, or of a lead (level above 0), which holds the
// coordinator role in the stream the launch names (coordinators.md, "Leads").
func launchRequest(p store.Project, target store.Machine, coordinatorLane string, in protocol.LabLaunch, lead int) terminal.LaunchRequest {
	req := workerRequest(p, target, coordinatorLane, in)
	if lead > notLead {
		req.Role, req.Lead = protocol.RoleCoordinator, lead
	}
	return req
}

// repeatedLaunch answers a launch ID the console has seen: the session it made, or the approval it waits on. A
// launch ID of another coordinator is refused.
func (m *Module) repeatedLaunch(ctx context.Context, c caller, launchID string) (protocol.LabLaunchReply, bool, error) {
	s, err := m.st.GetSessionByLaunchID(ctx, launchID)
	switch {
	case err == nil:
		if deref(s.CoordinatorLaneID) != c.session.LaneID {
			return protocol.LabLaunchReply{}, true, protocol.NewError(protocol.CodeLaunchIDConflict, "the launch ID was used for another launch")
		}
		reply, err := m.launchedReply(ctx, s, false)
		return reply, true, err
	case !errors.Is(err, store.ErrNotFound):
		return protocol.LabLaunchReply{}, true, err
	}
	a, err := m.st.GetApprovalByLaunchID(ctx, launchID)
	switch {
	case err == nil:
		if deref(a.RequestedByLaneID) != c.session.LaneID {
			return protocol.LabLaunchReply{}, true, protocol.NewError(protocol.CodeLaunchIDConflict, "the launch ID was used for another launch")
		}
		reply, err := m.approvalReply(ctx, a, false)
		return reply, true, err
	case !errors.Is(err, store.ErrNotFound):
		return protocol.LabLaunchReply{}, true, err
	}
	return protocol.LabLaunchReply{}, false, nil
}

// launchedReply is the answer for a session a launch made.
func (m *Module) launchedReply(ctx context.Context, s store.Session, created bool) (protocol.LabLaunchReply, error) {
	reply := protocol.LabLaunchReply{
		Status: protocol.LabLaunched, MachineID: s.MachineID, LaunchID: deref(s.LaunchID), LaneID: s.LaneID, Handle: s.Handle, ApprovalID: deref(s.ApprovalID),
		State: s.State, Generation: s.Generation, ExpiresAt: deref(s.LaunchExpiresAt), Created: created,
	}
	reply.WorktreePath = deref(s.WorktreePath)
	if reply.WorktreePath == "" {
		var item protocol.LaunchItem
		if json.Unmarshal(s.LaunchSpec, &item) == nil && item.Worktree != nil {
			reply.WorktreePath = item.Worktree.Path
		}
	}
	names, err := m.machineNames(ctx)
	if err != nil {
		return reply, err
	}
	reply.Machine = names[s.MachineID]
	if s.ProjectID != nil {
		if p, err := m.st.GetProject(ctx, *s.ProjectID); err == nil {
			reply.Project = p.Slug
		}
	}
	return reply, nil
}

// postLabStop is the route atcd forwards atc_stop to. A coordinator stops the managed workers of its own project;
// the owner stops any session, an observed one with observed_confirmed.
func (m *Module) postLabStop(w http.ResponseWriter, r *http.Request, machine store.Machine) error {
	var req protocol.LabStopRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		return err
	}
	if err := req.Validate(); err != nil {
		return protocol.Invalid("%s", err)
	}
	if req.Epoch != machine.Epoch {
		return store.ErrStaleEpoch
	}
	ctx := r.Context()
	c, err := m.callerOf(ctx, machine, req.From)
	if err != nil {
		return err
	}
	if req.LaneID, err = console.ResolveLane(ctx, m.st, req.LaneID); err != nil {
		return err
	}
	if !c.owner {
		p, err := m.coordinatorProject(ctx, c, "")
		if err != nil {
			return err
		}
		target, err := m.st.GetSession(ctx, req.LaneID)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.NewError(protocol.CodeNotFound, "no session lane:%s", req.LaneID)
		}
		if err != nil {
			return err
		}
		launch, err := m.launchOf(ctx, target)
		if err != nil {
			return err
		}
		launchedRole, err := m.launchedRoleSession(ctx, c.session, p, launch)
		if err != nil {
			return err
		}
		if deref(target.ProjectID) != p.ID || deref(launch.ProjectID) != p.ID || launch.Kind != store.KindManaged ||
			launch.Role != store.RoleWorker && !launchedRole && !stopsLead(c.session, p, launch) {
			return protocol.NewError(protocol.CodeForbidden,
				"a coordinator stops only the workers the console launched for its project, %s, the on-demand role sessions it launched, and the leads it may stop", p.Slug)
		}
		if err := inReach(c.session, p, launch, "stops"); err != nil {
			return err
		}
		// The launch is the coordinator's to stop, and so is the observed session its process became when the
		// console ended the lane while the process ran: its lineage stands for the owner's confirmation.
		req.ObservedConfirmed = target.Kind == store.KindObserved
	}
	s, changed, err := m.term.Stop(ctx, req.LaneID, terminal.StopRequest{Mode: req.Mode, ObservedConfirmed: req.ObservedConfirmed}, c.actor(m.owner))
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, protocol.LabStopReply{
		LaneID: s.LaneID, State: s.State, StopMode: deref(s.StopMode), EndReason: deref(s.EndReason), Changed: changed,
	})
	return nil
}

// launchOf is the launch a session descends from: the session itself, or, for an observed session, the managed lane
// that the console ended as gone while its process ran and whose process it adopted (worker-protocol.md,
// "Heartbeat"), while the session still holds that lane's role and coordinator: one the owner gave another role, or
// released, is the owner's now. A session with no launch is returned as it is, and the rules that read the launch
// refuse it.
func (m *Module) launchOf(ctx context.Context, s store.Session) (store.Session, error) {
	if s.Kind != store.KindObserved {
		return s, nil
	}
	launch, err := m.st.FindLaunchLineage(ctx, s)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return s, nil
	case err != nil:
		return s, err
	case s.Role != launch.Role || deref(s.CoordinatorLaneID) != deref(launch.CoordinatorLaneID):
		return s, nil
	}
	return launch, nil
}

// postLabProject is the route atcd forwards atc_project to. A session reads its own project unless it names
// another; the owner names one.
func (m *Module) postLabProject(w http.ResponseWriter, r *http.Request, machine store.Machine) error {
	var req protocol.LabProjectRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		return err
	}
	if err := req.Validate(); err != nil {
		return protocol.Invalid("%s", err)
	}
	if req.Epoch != machine.Epoch {
		return store.ErrStaleEpoch
	}
	ctx := r.Context()
	c, err := m.callerOf(ctx, machine, req.From)
	if err != nil {
		return err
	}
	named := req.Project
	if named == "" {
		if c.owner || c.session.ProjectID == nil {
			return protocol.Invalid("name the project: this caller has none of its own")
		}
		named = *c.session.ProjectID
	}
	p, err := m.liveProject(ctx, named)
	if err != nil {
		return err
	}
	settings, err := m.settings(ctx, p)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, settings)
	return nil
}

// towardStoppingOnly is the refusal of a switch through atc that would let things run again (decision A13): atcd
// takes a caller with a terminal and no session above it for the owner, which an agent can fake, and a kill switch
// an agent could undo protects nothing.
const towardStoppingOnly = "resuming a project and turning hands-off off are done in the console's page, not through atc: " +
	"an agent can pass for the owner here, and a kill switch it could undo protects nothing"

// postLabSwitch is the route atcd forwards the owner's kill switches from `atc` to. Only the owner flips them, and
// only toward stopping: pause, stop workers, hands-off on. Resuming a project and turning hands-off off are the
// browser's owner routes only (coordinators.md, "Kill switches").
func (m *Module) postLabSwitch(w http.ResponseWriter, r *http.Request, machine store.Machine) error {
	var req protocol.LabSwitchRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		return err
	}
	if err := req.Validate(); err != nil {
		return protocol.Invalid("%s", err)
	}
	if req.Epoch != machine.Epoch {
		return store.ErrStaleEpoch
	}
	if req.From.Kind != protocol.FromOwner {
		return protocol.NewError(protocol.CodeForbidden, "only the owner flips a kill switch")
	}
	if req.Switch == protocol.SwitchResume || (req.Switch == protocol.SwitchHandsOff && !*req.On) {
		return protocol.NewError(protocol.CodeForbidden, "%s", towardStoppingOnly)
	}
	state, err := m.flip(r.Context(), req.LabSwitch, m.owner)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, state)
	return nil
}
