package coordinators

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// ownerRelaunchRefusal is atc relaunch at the owner's shell: an agent can pass for the owner there (decision A13),
// and a resume reopens a conversation, so the owner relaunches from the session's page.
const ownerRelaunchRefusal = "the owner relaunches a session from its page in the console, not through atc: an agent can pass for the owner here, " +
	"and a resume reopens a conversation"

// relaunchApproval is what an approval of kind relaunch stores: the coordinator's atc_relaunch with the lane, its
// handle, the generation that ended, the machine and the carried launch options resolved (console-api.md, "GET
// /v1/approvals").
type relaunchApproval struct {
	Kind              string                  `json:"kind"`
	LaneID            string                  `json:"lane_id"`
	Handle            string                  `json:"handle"`
	Generation        int                     `json:"generation"`
	Resume            bool                    `json:"resume"`
	Prompt            *string                 `json:"prompt"`
	ExpiresInMs       int64                   `json:"expires_in_ms,omitempty"`
	Provider          string                  `json:"provider"`
	MachineID         string                  `json:"machine_id"`
	MachineName       string                  `json:"machine_name"`
	ProjectID         string                  `json:"project_id"`
	CoordinatorLaneID string                  `json:"coordinator_lane_id"`
	LaunchOptions     *protocol.LaunchOptions `json:"launch_options,omitempty"`
}

// postLabRelaunch is the route atcd forwards atc_relaunch to (coordinators.md, "How the console applies this",
// Relaunch): a coordinator starts the next generation of an ended worker it launched, with the checks in their
// order, at once (autonomous) or as an approval (supervised).
func (m *Module) postLabRelaunch(w http.ResponseWriter, r *http.Request, machine store.Machine) error {
	var req protocol.LabRelaunchRequest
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
	if c.owner {
		return protocol.NewError(protocol.CodeForbidden, "%s", ownerRelaunchRefusal)
	}
	reply, err := m.coordinatorRelaunch(ctx, c, req.LabRelaunch)
	if err != nil {
		return err
	}
	status := http.StatusOK
	switch {
	case reply.Status == protocol.LabAwaitingApproval:
		status = http.StatusAccepted
	case reply.Created:
		status = http.StatusCreated
	}
	protocol.WriteJSON(w, status, reply)
	return nil
}

// coordinatorRelaunch is atc_relaunch of a coordinator after the shape and the caller's identity.
func (m *Module) coordinatorRelaunch(ctx context.Context, c caller, in protocol.LabRelaunch) (protocol.LabLaunchReply, error) {
	p, err := m.coordinatorProject(ctx, c, "")
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if in.LaunchID == "" {
		in.LaunchID = protocol.NewULID()
	} else if reply, found, err := m.repeatedLaunch(ctx, c, in.LaunchID); found || err != nil {
		return reply, err
	}
	if err := m.gate(ctx, p); err != nil {
		return protocol.LabLaunchReply{}, err
	}
	target, err := m.relaunchTarget(ctx, c, p, in.LaneID)
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if in.Resume {
		if deref(target.ProviderSessionID) == "" {
			return protocol.LabLaunchReply{}, protocol.Invalid("%s has no provider session ID from its last generation, so there is no conversation to resume", target.Handle)
		}
		if err := m.term.CheckConversation(ctx, target.Provider, *target.ProviderSessionID); err != nil {
			return protocol.LabLaunchReply{}, err
		}
	}
	host, err := m.machine(ctx, target.MachineID)
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	permission, err := terminal.CheckRelaunchPermission(target, p)
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	opts := lastOptions(target)
	if err := m.term.CheckOptions(ctx, opts, target.Provider, host, p, true); err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if err := terminal.RequirePermission(target.Provider, permission, host); err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if p.Autonomy == store.AutonomySupervised {
		if err := m.checkLimits(ctx, p, host, target.Provider, deref(target.StreamID), guardLaunch{IssueRef: deref(target.IssueRef)}); err != nil {
			return protocol.LabLaunchReply{}, err
		}
		return m.requestRelaunchApproval(ctx, p, host, c.session, target, in, opts)
	}
	s, err := m.term.Relaunch(ctx, target.LaneID, terminal.RelaunchRequest{
		Resume: in.Resume, Prompt: in.Prompt, ExpiresInMs: in.ExpiresInMs, LaunchID: in.LaunchID, CoordinatorScope: true,
	}, c.actor(m.owner))
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	return m.launchedReply(ctx, s, true)
}

// relaunchTarget is the worker a coordinator names, if it may relaunch it: a managed worker of its project that it
// launched itself (coordinators.md, R1), which has ended.
func (m *Module) relaunchTarget(ctx context.Context, c caller, p store.Project, lane string) (store.Session, error) {
	laneID, err := console.ResolveLane(ctx, m.st, lane)
	if err != nil {
		return store.Session{}, err
	}
	s, err := m.st.GetSession(ctx, laneID)
	if errors.Is(err, store.ErrNotFound) {
		return s, protocol.NewError(protocol.CodeNotFound, "no session %s", lane)
	}
	if err != nil {
		return s, err
	}
	if s.Kind != store.KindManaged || deref(s.ProjectID) != p.ID || s.Role != store.RoleWorker || deref(s.CoordinatorLaneID) != c.session.LaneID {
		return s, protocol.NewError(protocol.CodeForbidden,
			"a coordinator relaunches only the workers it launched itself, and %s is not one of them", s.Handle)
	}
	if err := inReach(c.session, p, s, "relaunches"); err != nil {
		return s, err
	}
	if s.Live() {
		return s, protocol.Invalid("the session is still live: stop it first")
	}
	return s, nil
}

// lastOptions are the launch options of a managed session's last launch.
func lastOptions(s store.Session) protocol.LaunchOptions {
	return lastOptionsItem(s).Options()
}

// lastOptionsItem is a managed session's last launch item, empty when it cannot be read.
func lastOptionsItem(s store.Session) protocol.LaunchItem {
	var item protocol.LaunchItem
	_ = json.Unmarshal(s.LaunchSpec, &item)
	return item
}

// requestRelaunchApproval turns a supervised project's atc_relaunch into an approval of kind relaunch, and asks the
// owner in the inbox, as a launch's approval does.
func (m *Module) requestRelaunchApproval(ctx context.Context, p store.Project, host store.Machine, lane store.Session, target store.Session,
	in protocol.LabRelaunch, opts protocol.LaunchOptions) (protocol.LabLaunchReply, error) {
	req := relaunchApproval{
		Kind: store.ApprovalKindRelaunch, LaneID: target.LaneID, Handle: target.Handle, Generation: target.Generation,
		Resume: in.Resume, Prompt: in.Prompt, ExpiresInMs: in.ExpiresInMs, Provider: target.Provider,
		MachineID: host.ID, MachineName: host.Name, ProjectID: p.ID, CoordinatorLaneID: lane.LaneID,
	}
	if !opts.Empty() {
		req.LaunchOptions = &opts
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	var a store.Approval
	var created bool
	err = m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		a, created, err = tx.CreateApproval(ctx, store.NewApproval{
			ID: m.st.NewID(), ProjectID: p.ID, RequestedByLaneID: lane.LaneID, LaunchID: in.LaunchID, Request: raw,
			Provider: target.Provider, MachineID: host.ID, IssueRef: deref(target.IssueRef),
			Kind: store.ApprovalKindRelaunch, LaneID: target.LaneID, Generation: target.Generation, Resume: in.Resume,
		})
		if err != nil || !created {
			return err
		}
		seq, err := tx.NextSenderSeq(ctx, store.FromSession, lane.LaneID)
		if err != nil {
			return err
		}
		_, _, err = tx.CreateMessage(ctx, store.NewMessage{
			ID: a.ID, Address: protocol.AddressOwner, FromKind: store.FromSession, FromID: lane.LaneID, SenderSeq: seq,
			Kind: store.MsgInstruction, Body: redactedBody(relaunchApprovalText(p, a, req)),
		})
		return err
	})
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	reply, err := m.approvalReply(ctx, a, created)
	reply.Handle = target.Handle
	return reply, err
}

// relaunchApprovalText is the inbox message that asks the owner to decide a relaunch: "Relaunch <handle> as
// generation <n + 1>", whether it resumes, the prompt's size and the launch options.
func relaunchApprovalText(p store.Project, a store.Approval, req relaunchApproval) string {
	resume := "starting a fresh conversation"
	if req.Resume {
		resume = "resuming its conversation"
	}
	prompt := "no opening prompt"
	switch {
	case req.Prompt != nil && *req.Prompt != "":
		prompt = fmt.Sprintf("an opening prompt of %d bytes", len(*req.Prompt))
	case req.Prompt == nil && !req.Resume:
		prompt = "its last opening prompt again"
	}
	return fmt.Sprintf("Relaunch approval %s for %s: Relaunch %s as generation %d on %s, %s, with %s%s.\n"+
		"Approve or deny it in the console (POST /v1/approvals/%s/approve or /deny); it expires at %s.",
		a.ID, p.Slug, req.Handle, req.Generation+1, req.MachineName, resume, prompt, describeOptions(req.LaunchOptions), a.ID,
		time.UnixMilli(a.ExpiresAt).UTC().Format(time.RFC3339))
}

// describeOptions names a launch's options for the owner's inbox, empty when it has none.
func describeOptions(opts *protocol.LaunchOptions) string {
	if opts == nil || opts.Empty() {
		return ""
	}
	var parts []string
	if len(opts.AddDirs) > 0 {
		parts = append(parts, "extra directories "+strings.Join(opts.AddDirs, ", "))
	}
	if len(opts.CodexConfig) > 0 {
		args := protocol.CodexConfigArguments(opts.CodexConfig)
		var settings []string
		for i := 1; i < len(args); i += 2 {
			settings = append(settings, args[i])
		}
		parts = append(parts, "Codex settings "+strings.Join(settings, " "))
	}
	return "; " + strings.Join(parts, "; ")
}

// approveRelaunch starts the relaunch an approval of kind relaunch holds, if the project, the machine and the lane
// still allow it. A lane that went live or moved past the generation the request named cancels the approval.
func (m *Module) approveRelaunch(ctx context.Context, a store.Approval, d ownerDecision) (*store.Session, store.Approval, error) {
	var req relaunchApproval
	if err := json.Unmarshal(a.Request, &req); err != nil || req.LaneID == "" {
		return nil, a, protocol.Invalid("the approval's request cannot be read")
	}
	p, err := m.liveProject(ctx, a.ProjectID)
	if err != nil {
		return nil, a, err
	}
	if p.Paused {
		return nil, a, protocol.NewError(protocol.CodePaused, "%s is paused: resume it before approving its relaunches", p.Slug)
	}
	lane, err := m.st.GetSession(ctx, req.LaneID)
	if err != nil {
		return nil, a, err
	}
	decision := store.Decision{Approve: true, By: d.By, Note: d.Note, Source: d.Source, RelaunchFrom: req.Generation}
	if lane.Live() || lane.Generation != req.Generation {
		// The store cancels the approval with lane_changed in the decision's transaction.
		decision.Relaunch = &store.Relaunch{LaneID: lane.LaneID}
		decided, s, err := m.st.DecideApproval(ctx, a.ID, decision)
		return s, decided, err
	}
	prepared, err := m.term.PrepareRelaunch(ctx, lane.LaneID, terminal.RelaunchRequest{
		Resume: req.Resume, Prompt: req.Prompt, ExpiresInMs: req.ExpiresInMs, LaunchID: a.LaunchID, CoordinatorScope: true,
	}, store.OwnerActor(d.By))
	if err != nil {
		return nil, a, err
	}
	decision.Relaunch = &prepared.Relaunch
	decided, s, err := m.st.DecideApproval(ctx, a.ID, decision)
	return s, decided, err
}
