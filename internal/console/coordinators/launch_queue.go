package coordinators

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// queueRequest freezes provider selection and the machine, while retaining the caller's input for idempotency.
type queueRequest struct {
	Launch terminal.LaunchRequest `json:"launch"`
	Input  json.RawMessage        `json:"input"`
	TTL    string                 `json:"ttl"`
	// ServedLaneID is the role launch's resolved for_lane: the launch request never serializes it, so the entry and
	// the approval keep it here and prepareQueued sets it back (roles.md, atc_launch {role}).
	ServedLaneID string `json:"served_lane_id,omitempty"`
	// Guard says the budget guard queued the launch on its own, though it did not ask to queue: a repeat of its
	// launch ID answers the entry whatever its queue and TTL say (sameRetry).
	Guard bool `json:"guard,omitempty"`
}

// newQueueRequest is the stored form of a launch the queue or an approval holds.
func newQueueRequest(launch terminal.LaunchRequest, input json.RawMessage, ttl string) queueRequest {
	return queueRequest{Launch: launch, Input: input, TTL: ttl, ServedLaneID: launch.ServedLaneID}
}

func queueableBlock(code string) bool {
	switch code {
	case protocol.BlockUnreachable, protocol.BlockNoReport, protocol.BlockNoCapacity,
		protocol.BlockMemoryLow, protocol.BlockMemoryPressure, protocol.BlockDiskLow,
		protocol.BlockWorkerCap, "max_workers", "max_sessions", "launches_per_hour", "subscription_ceiling", protocol.CodeLimitReached,
		protocol.BlockSubscriptionPace, protocol.BlockDailySpendCap:
		return true
	}
	return false
}

func (m *Module) browserQueueLaunch(ctx context.Context, req terminal.LaunchRequest, by store.Actor) (protocol.LabLaunchReply, error) {
	m.queueMu.Lock()
	defer m.queueMu.Unlock()
	if req.Role != "" && req.Role != protocol.RoleWorker {
		return protocol.LabLaunchReply{}, protocol.Invalid("queue launches workers or on-demand roles through atc_launch")
	}
	if req.CoordinatorLaneID != "" || req.ApprovalID != "" || req.ResumeProviderSessionID != "" {
		return protocol.LabLaunchReply{}, protocol.Invalid("queue cannot name a coordinator, approval or resumed conversation")
	}
	if req.LaunchID == "" {
		req.LaunchID = protocol.NewULID()
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if reply, found, err := m.repeatQueued(ctx, req.LaunchID, raw, by); found || err != nil {
		return reply, err
	}
	if _, err := m.st.GetSessionByLaunchID(ctx, req.LaunchID); err == nil {
		req.Safety = terminal.SafetyUnchecked
		launched, err := m.term.Launch(ctx, req, by)
		if err != nil {
			return protocol.LabLaunchReply{}, err
		}
		return m.launchedReply(ctx, launched.Session, false)
	} else if !errors.Is(err, store.ErrNotFound) {
		return protocol.LabLaunchReply{}, err
	}
	return m.submitQueue(ctx, newQueueRequest(req, raw, req.TTL), by, nil, ownerDecision{})
}

func (m *Module) labQueueLaunch(ctx context.Context, c caller, in protocol.LabLaunch) (protocol.LabLaunchReply, error) {
	return m.queueLabLaunch(ctx, c, in, false)
}

// queueLabLaunch queues a launch of atc_launch; guard is set when the budget guard queues it on its own.
func (m *Module) queueLabLaunch(ctx context.Context, c caller, in protocol.LabLaunch, guard bool) (protocol.LabLaunchReply, error) {
	m.queueMu.Lock()
	defer m.queueMu.Unlock()
	raw, err := json.Marshal(in)
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	by := c.actor(m.owner)
	if reply, found, err := m.repeatQueued(ctx, in.LaunchID, raw, by); found || err != nil {
		return reply, err
	}
	if _, err := m.st.GetSessionByLaunchID(ctx, in.LaunchID); err == nil {
		if c.owner {
			return m.ownerLaunch(ctx, in)
		}
		return m.coordinatorLaunch(ctx, c, in)
	} else if !errors.Is(err, store.ErrNotFound) {
		return protocol.LabLaunchReply{}, err
	}
	if a, err := m.st.GetApprovalByLaunchID(ctx, in.LaunchID); err == nil {
		var stored approvalRequest
		if err := json.Unmarshal(a.Request, &stored); err != nil {
			return protocol.LabLaunchReply{}, err
		}
		if stored.QueuedRequest == nil || !sameRetry(*stored.QueuedRequest, raw) || deref(a.RequestedByLaneID) != by.ID || c.owner {
			return protocol.LabLaunchReply{}, protocol.NewError(protocol.CodeLaunchIDConflict, "launch_id was used for a different request or actor")
		}
		return m.approvalReply(ctx, a, false)
	} else if !errors.Is(err, store.ErrNotFound) {
		return protocol.LabLaunchReply{}, err
	}
	var p store.Project
	if c.owner {
		if in.Project == "" {
			return protocol.LabLaunchReply{}, protocol.Invalid("the owner's launch names the project")
		}
		p, err = m.liveProject(ctx, in.Project)
	} else {
		p, err = m.coordinatorProject(ctx, c, in.Project)
	}
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if !c.owner {
		if err := m.gate(ctx, p); err != nil {
			return protocol.LabLaunchReply{}, err
		}
		if err := checkTierChoice(p, in.Tier, in.Escalates); err != nil {
			return protocol.LabLaunchReply{}, err
		}
		if in.Stream, err = m.launchStream(ctx, c.session, p, in.Stream); err != nil {
			return protocol.LabLaunchReply{}, err
		}
	}
	var req terminal.LaunchRequest
	var target store.Machine
	placement := ""
	if in.Role != "" {
		if in.Folder != "" {
			return protocol.LabLaunchReply{}, protocol.Invalid("a role's session runs in its role's home")
		}
		role, err := m.roleForLaunch(ctx, p, in.Role, !c.owner)
		if err != nil {
			return protocol.LabLaunchReply{}, err
		}
		start := labRoleStart(in)
		if !c.owner {
			start.coordinatorLane = c.session.LaneID
		}
		req, target, err = m.roleRequest(ctx, p, role, start)
		if err != nil {
			return protocol.LabLaunchReply{}, err
		}
	} else {
		lane := ""
		if !c.owner {
			lane = c.session.LaneID
		}
		if protocol.AutoMachine(in.Machine) {
			// Placed once, when accepted: the entry queues on the machine placed (coordinators.md, "Launch queue").
			target, placement, err = m.placeWorker(ctx, p, in, lane)
		} else {
			target, err = m.machine(ctx, in.Machine)
		}
		if err != nil {
			return protocol.LabLaunchReply{}, err
		}
		if !c.owner {
			if err := checkFixedOptions(p, in.Provider, in.Model, in.Effort); err != nil {
				return protocol.LabLaunchReply{}, err
			}
		}
		req = workerRequest(p, target, lane, in)
		req.CoordinatorScope = !c.owner
	}
	queued := newQueueRequest(req, raw, in.TTL)
	queued.Guard = guard
	// Validate the full launch before a limit can cause it to be queued or approved.
	if _, _, _, err := m.prepareQueued(ctx, queued, by); err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if !c.owner && p.Autonomy == store.AutonomySupervised {
		in.Machine, in.Provider, in.Model = target.Name, req.Provider, req.Model
		reply, err := m.requestApproval(ctx, p, target, c.session, in, &queued)
		reply.Placement = placement
		return reply, err
	}
	reply, err := m.submitQueue(ctx, queued, by, nil, ownerDecision{})
	reply.Placement = placement
	return reply, err
}

func (m *Module) repeatQueued(ctx context.Context, launchID string, input json.RawMessage, by store.Actor) (protocol.LabLaunchReply, bool, error) {
	entry, err := m.st.GetQueuedLaunchByLaunchID(ctx, launchID)
	if errors.Is(err, store.ErrNotFound) {
		return protocol.LabLaunchReply{}, false, nil
	}
	if err != nil {
		return protocol.LabLaunchReply{}, false, err
	}
	var req queueRequest
	if err := json.Unmarshal(entry.Request, &req); err != nil {
		return protocol.LabLaunchReply{}, true, err
	}
	if entry.RequestedByKind != by.Kind || entry.RequestedByID != by.ID || !sameRetry(req, input) {
		return protocol.LabLaunchReply{}, true, protocol.NewError(protocol.CodeLaunchIDConflict, "launch_id was used for a different request or actor")
	}
	reply, err := m.queuedReply(ctx, entry)
	return reply, true, err
}

// prepareQueued validates permanent conditions before checking any temporary limit.
func (m *Module) prepareQueued(ctx context.Context, req queueRequest, by store.Actor) (store.LaunchRequest, store.Project, store.Machine, error) {
	launch := req.Launch
	launch.ServedLaneID = cmpOr(launch.ServedLaneID, req.ServedLaneID)
	if launch.ExpiresInMs < 0 || launch.ExpiresInMs > store.MaxLaunchTTL.Milliseconds() {
		return store.LaunchRequest{}, store.Project{}, store.Machine{}, protocol.Invalid("expires_in_ms is positive and at most 24h")
	}
	if launch.Machine == "any" {
		return store.LaunchRequest{}, store.Project{}, store.Machine{}, protocol.Invalid("machine any is not supported; name a machine, or auto to let the console place the worker")
	}
	p, err := m.liveProject(ctx, launch.Project)
	if err != nil {
		return store.LaunchRequest{}, p, store.Machine{}, err
	}
	target, err := m.machine(ctx, launch.Machine)
	if err != nil {
		return store.LaunchRequest{}, p, target, err
	}
	if !slices.Contains(p.AllowedMachineIDs, target.ID) {
		return store.LaunchRequest{}, p, target, protocol.NewError(protocol.CodeForbidden, "the project may not use %s", target.Name)
	}
	if by.Kind == store.ActorSession && !target.AllowWorkers {
		return store.LaunchRequest{}, p, target, protocol.NewError(protocol.CodeForbidden, "%s is not marked available for workers", target.Name)
	}
	if launch.Role != "" && launch.Role != protocol.RoleWorker {
		if _, err := m.roleForLaunch(ctx, p, launch.Role, by.Kind == store.ActorSession); err != nil {
			return store.LaunchRequest{}, p, target, err
		}
	}
	// Only an explicit absent CLI is permanent; old manifests may omit provider discovery entirely.
	var manifest protocol.Manifest
	if json.Unmarshal(target.Manifest, &manifest) == nil {
		providers := manifest.Providers
		if report := report(target); report != nil && len(report.Providers) > 0 {
			providers = report.Providers
		}
		for _, provider := range providers {
			if provider.Provider == launch.Provider && provider.SignIn == protocol.SignedOut {
				return store.LaunchRequest{}, p, target, protocol.Invalid("%s is not signed in on %s", launch.Provider, target.Name)
			}
			if provider.Provider == launch.Provider && !provider.Present {
				return store.LaunchRequest{}, p, target, protocol.Invalid("%s is missing on %s", launch.Provider, target.Name)
			}
		}
	}
	launch.Safety = terminal.SafetyUnchecked
	launch.CoordinatorScope = by.Kind == store.ActorSession
	prepared, err := m.term.Prepare(ctx, launch, by)
	return prepared, p, target, err
}

func (m *Module) queueBlocks(ctx context.Context, q *store.Queries, p store.Project, target store.Machine, req terminal.LaunchRequest, by store.Actor) ([]protocol.LaunchBlock, error) {
	blocks, err := m.term.MachineSafetiesWith(ctx, q, target, p, cmpOr(req.Role, protocol.RoleWorker))
	if err != nil {
		return nil, err
	}
	if !target.Reachable {
		blocks = append(blocks, protocol.LaunchBlock{Code: protocol.BlockUnreachable, Message: target.Name + " is unreachable"})
	}
	for _, b := range blocks {
		if !queueableBlock(b.Code) {
			return nil, protocol.Blocked(blocks, false, "%s", b.Message)
		}
	}
	var role *store.Role
	if req.Role != "" && req.Role != protocol.RoleWorker {
		r, err := m.roleForLaunch(ctx, p, req.Role, req.CoordinatorLaneID != "")
		if err != nil {
			return nil, err
		}
		role = &r
	}
	if by.Kind != store.ActorSession {
		// The owner is bound by no project limit, but by the role's max_sessions (roles.md, "Limits"): a block that
		// queues, not a refusal CreateLaunch would make in the transaction.
		if role != nil {
			live, err := m.liveRoleSessions(ctx, q, p, *role)
			if err != nil {
				return nil, err
			}
			if live >= role.MaxSessions {
				blocks = append(blocks, protocol.LaunchBlock{Code: protocol.CodeLimitReached,
					Message: fmt.Sprintf("%s: the role %s has %d live sessions, its max_sessions; stop a finished one or wait", p.Slug, role.Slug, live)})
			}
		}
		return blocks, nil
	}
	if err := m.projectLimitsOf(ctx, q, p, role, notLead, target, req.Provider, req.Stream, guardLaunch{IssueRef: req.IssueRef}); err != nil {
		if hold := asGuardHold(err); hold != nil {
			if hold.refuse {
				return nil, hold
			}
			return append(blocks, hold.block), nil
		}
		var refusal *protocol.Error
		if !errors.As(err, &refusal) || refusal.Code() != protocol.CodeLimitReached {
			return nil, err
		}
		blocks = append(blocks, protocol.LaunchBlock{Code: protocol.CodeLimitReached, Message: refusal.Detail.Message})
	}
	return blocks, nil
}

// submitQueue is called with queueMu held. It stores either a pending session or an entry, with an approval when supplied.
func (m *Module) submitQueue(ctx context.Context, req queueRequest, by store.Actor, approval *store.Approval, decision ownerDecision) (protocol.LabLaunchReply, error) {
	ttl, err := protocol.QueueTTL(true, req.TTL)
	if err != nil {
		return protocol.LabLaunchReply{}, protocol.Invalid("%s", err)
	}
	prepared, p, target, err := m.prepareQueued(ctx, req, by)
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	var entry *store.QueuedLaunch
	var session store.Session
	created := true
	approvalID := ""
	if approval != nil {
		approvalID = approval.ID
	}
	// An approval past its expiry is settled expired by DecideApproval; the settlement commits and the error is
	// returned after the transaction, so the approval does not stay pending.
	var closed error
	err = m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		closed = nil
		// Resolve again under the events lock so a settings or policy change cannot slip between checks and storage.
		prepared, p, target, err = m.prepareQueued(ctx, req, by)
		if err != nil {
			return err
		}
		if err := m.queueGate(ctx, p, by, approvalID); err != nil {
			return err
		}
		blocks, err := m.queueBlocks(ctx, tx.Queries, p, target, req.Launch, by)
		if err != nil {
			return err
		}
		if len(blocks) != 0 {
			reasons, err := json.Marshal(blocks)
			if err != nil {
				return err
			}
			queued := store.QueuedLaunch{ID: m.st.NewID(), LaunchID: req.Launch.LaunchID, ProjectID: p.ID, MachineID: &target.ID,
				Request: raw, RequestedByKind: by.Kind, RequestedByID: by.ID, ExpiresAt: m.nowMs() + guardTTL(blocks, ttl, m.nowMs()).Milliseconds(), LastReasons: reasons}
			if approval != nil {
				_, _, err = tx.DecideApproval(ctx, approval.ID, store.Decision{Approve: true, By: decision.By, Note: decision.Note, Source: decision.Source, Queue: &queued})
				if errors.Is(err, store.ErrApprovalExpired) {
					closed = err
					return nil
				}
			} else {
				_, err = tx.QueueLaunch(ctx, queued)
			}
			if err != nil {
				return err
			}
			stored, err := tx.GetQueuedLaunchByLaunchID(ctx, queued.LaunchID)
			entry = &stored
			return err
		}
		if approval != nil {
			_, s, err := tx.DecideApproval(ctx, approval.ID, store.Decision{Approve: true, By: decision.By, Note: decision.Note, Source: decision.Source, Launch: prepared})
			if errors.Is(err, store.ErrApprovalExpired) {
				closed = err
				return nil
			}
			if s != nil {
				session = *s
			}
			return err
		}
		session, created, err = tx.CreateLaunch(ctx, prepared)
		return err
	})
	if errors.Is(err, store.ErrQueueFull) {
		refusal := protocol.NewError(protocol.CodeLimitReached, "%s", err)
		refusal.Status = http.StatusBadRequest
		return protocol.LabLaunchReply{}, refusal
	}
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if closed != nil {
		return protocol.LabLaunchReply{}, closed
	}
	m.hub.Poke()
	if entry != nil {
		return m.queuedReply(ctx, *entry)
	}
	return m.launchedReply(ctx, session, created)
}

func (m *Module) approveQueued(ctx context.Context, a store.Approval, req approvalRequest, decision ownerDecision) (*store.Session, store.Approval, error) {
	m.queueMu.Lock()
	defer m.queueMu.Unlock()
	actor := store.SessionActor(deref(a.RequestedByLaneID))
	reply, err := m.submitQueue(ctx, *req.QueuedRequest, actor, &a, decision)
	if err != nil {
		return nil, a, err
	}
	decided, err := m.st.GetApproval(ctx, a.ID)
	if err != nil || reply.Queued {
		return nil, decided, err
	}
	s, err := m.st.GetSession(ctx, reply.LaneID)
	return &s, decided, err
}

func (m *Module) queuedReply(ctx context.Context, entry store.QueuedLaunch) (protocol.LabLaunchReply, error) {
	if entry.State == "started" && entry.LaneID != nil {
		session, err := m.st.GetSession(ctx, *entry.LaneID)
		if err != nil {
			return protocol.LabLaunchReply{}, err
		}
		return m.launchedReply(ctx, session, false)
	}

	entries, err := m.st.ListLaunchQueue(ctx, "", deref(entry.MachineID))
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	position := 0
	for i, e := range entries {
		if e.ID == entry.ID {
			position = i + 1
			break
		}
	}
	var reasons []protocol.LaunchBlock
	if err := json.Unmarshal(entry.LastReasons, &reasons); err != nil {
		return protocol.LabLaunchReply{}, err
	}
	machine, err := m.st.GetMachine(ctx, deref(entry.MachineID))
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	project, err := m.st.GetProject(ctx, entry.ProjectID)
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	return protocol.LabLaunchReply{Status: entry.State, LaunchID: entry.LaunchID, QueueID: entry.ID, Queued: entry.State == "queued",
		Machine: machine.Name, MachineID: machine.ID, Project: project.Slug,
		Position: position, State: entry.State, ExpiresAt: entry.ExpiresAt, Reasons: reasons, ApprovalID: deref(entry.ApprovalID)}, nil
}

func (m *Module) runLaunchQueue(ctx context.Context) {
	m.queueMu.Lock()
	defer m.queueMu.Unlock()
	entries, err := m.st.ListLaunchQueue(ctx, "", "")
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("launch queue could not be read", "error", err)
		}
		return
	}
	heldMachines, heldProjects := map[string]bool{}, map[string]bool{}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return
		}
		machine := deref(entry.MachineID)
		if entry.ExpiresAt <= m.nowMs() {
			err = m.endQueued(ctx, entry, "expired", "", nil, store.SystemActor)
		} else if heldMachines[machine] || entry.RequestedByKind == store.ActorSession && heldProjects[entry.ProjectID] {
			continue
		} else {
			var hold queueHold
			hold, err = m.retryQueued(ctx, entry)
			if err == nil {
				heldMachines[machine] = heldMachines[machine] || hold.machine
				// Only a coordinator's entry sets a project hold: the owner is bound by no project limit, so its role-full block
				// must not hold the coordinators' younger entries (launch_queue_ownerhold_test.go).
				heldProjects[entry.ProjectID] = heldProjects[entry.ProjectID] || hold.project && entry.RequestedByKind == store.ActorSession
			}
		}
		if err != nil && ctx.Err() == nil {
			m.log.Warn("queued launch could not be checked", "queue_id", entry.ID, "error", err)
		}
	}
}

func (m *Module) retryQueued(ctx context.Context, entry store.QueuedLaunch) (queueHold, error) {
	var req queueRequest
	if err := json.Unmarshal(entry.Request, &req); err != nil {
		return queueHold{}, m.endQueued(ctx, entry, "failed", "", []protocol.LaunchBlock{{Code: "invalid", Message: "stored launch cannot be read"}}, store.SystemActor)
	}
	by := store.Actor{Kind: entry.RequestedByKind, ID: entry.RequestedByID}
	p, err := m.liveProject(ctx, entry.ProjectID)
	if err == nil {
		if hold := m.queueGate(ctx, p, by, deref(entry.ApprovalID)); hold != nil {
			var refusal *protocol.Error
			if errors.As(hold, &refusal) {
				block := queuePolicyBlock(refusal)
				return holdForQueueBlocks([]protocol.LaunchBlock{block}), checkQueuedReasons(ctx, m.st.Queries, entry, []protocol.LaunchBlock{block})
			}
			return queueHold{}, hold
		}
	}
	prepared, p, target, err := m.prepareQueued(ctx, req, by)
	if err != nil {
		var refusal *protocol.Error
		if errors.As(err, &refusal) || errors.Is(err, store.ErrNotFound) {
			code := protocol.CodeNotFound
			if refusal != nil {
				code = refusal.Code()
			}
			return queueHold{}, m.endQueued(ctx, entry, "failed", "", []protocol.LaunchBlock{{Code: code, Message: err.Error()}}, store.SystemActor)
		}
		return queueHold{}, err
	}
	prepared.ApprovalID, prepared.QueueID = deref(entry.ApprovalID), entry.ID
	var held bool
	var scope queueHold
	err = m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		prepared, p, target, err = m.prepareQueued(ctx, req, by)
		if err != nil {
			return err
		}
		prepared.ApprovalID, prepared.QueueID = deref(entry.ApprovalID), entry.ID
		// The write lock keeps limit reads and the resulting pending session together.
		if err := m.queueGate(ctx, p, by, deref(entry.ApprovalID)); err != nil {
			held = true
			var refusal *protocol.Error
			if !errors.As(err, &refusal) {
				return err
			}
			block := queuePolicyBlock(refusal)
			scope = holdForQueueBlocks([]protocol.LaunchBlock{block})
			return checkQueuedReasons(ctx, tx.Queries, entry, []protocol.LaunchBlock{block})
		}
		blocks, err := m.queueBlocks(ctx, tx.Queries, p, target, req.Launch, by)
		if err != nil {
			var refusal *protocol.Error
			if !errors.As(err, &refusal) {
				return err
			}
			return m.finishQueued(ctx, tx, entry, "failed", "", []protocol.LaunchBlock{{Code: refusal.Code(), Message: refusal.Detail.Message}}, store.SystemActor)
		}
		if len(blocks) > 0 {
			held = true
			scope = holdForQueueBlocks(blocks)
			if err := extendGuardHold(ctx, tx.Queries, entry, blocks); err != nil {
				return err
			}
			return checkQueuedReasons(ctx, tx.Queries, entry, blocks)
		}
		if entry.ExpiresAt <= m.nowMs() {
			return m.finishQueued(ctx, tx, entry, "expired", "", nil, store.SystemActor)
		}
		session, _, err := tx.CreateLaunch(ctx, prepared)
		if err != nil {
			return err
		}
		return m.finishQueued(ctx, tx, entry, "started", session.LaneID, nil, store.SystemActor)
	})
	if err == nil && !held {
		m.hub.Poke()
	}
	return scope, err
}

func (m *Module) endQueued(ctx context.Context, entry store.QueuedLaunch, state, lane string, reasons []protocol.LaunchBlock, by store.Actor) error {
	err := m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		return m.finishQueued(ctx, tx, entry, state, lane, reasons, by)
	})
	if err == nil {
		m.hub.Poke()
	}
	return err
}

func queueLabel(req terminal.LaunchRequest) string {
	label := strings.TrimSpace(req.Name)
	if label == "" {
		label, _, _ = strings.Cut(strings.TrimSpace(req.Prompt), "\n")
	}
	if label == "" {
		label = "worker"
	}
	// Notices and list responses need only a short label, never a complete prompt.
	runes := []rune(label)
	if len(runes) > 160 {
		label = string(runes[:160]) + "…"
	}
	return label
}

func (m *Module) finishQueued(ctx context.Context, tx *store.Tx, entry store.QueuedLaunch, state, lane string, reasons []protocol.LaunchBlock, by store.Actor) error {
	if reasons == nil {
		_ = json.Unmarshal(entry.LastReasons, &reasons)
	}
	changed, err := tx.FinishQueuedLaunch(ctx, entry.ID, state, lane, reasons, by)
	if err != nil || !changed {
		return err
	}
	if state == "canceled" && by.Kind == entry.RequestedByKind && by.ID == entry.RequestedByID {
		return nil
	}
	var req queueRequest
	if err := json.Unmarshal(entry.Request, &req); err != nil {
		return err
	}
	machine := deref(entry.MachineID)
	if target, err := tx.GetMachine(ctx, machine); err == nil {
		machine = target.Name
	}
	text := ""
	switch state {
	case "started":
		s, err := tx.GetSession(ctx, lane)
		if err != nil {
			return err
		}
		text = fmt.Sprintf("queued session %s started on %s after %s", s.Handle, machine, (time.Duration(m.nowMs()-entry.CreatedAt) * time.Millisecond).Round(time.Second))
	case "expired":
		why := make([]string, len(reasons))
		for i, r := range reasons {
			why[i] = r.Message
		}
		ttl := time.Duration(entry.ExpiresAt-entry.CreatedAt) * time.Millisecond
		text = fmt.Sprintf("%s did not start on %s within %s: %s.", queueLabel(req.Launch), machine, ttl, strings.Join(why, "; "))
	default:
		text = fmt.Sprintf("queued launch %s on %s was %s", queueLabel(req.Launch), machine, state)
		for _, r := range reasons {
			text += ": " + r.Message
		}
	}
	// A start and a cancellation by another actor need nothing of the coordinator (messaging.md, "Digest"); an expiry or
	// a failure leaves the work undone, so it wakes.
	class := store.ClassWake
	switch state {
	case "started":
		class = store.DigestLaunchStarted
	case "canceled":
		class = store.DigestCancellation
	}
	if state != "started" {
		lane = ""
	}
	return m.queueNotice(ctx, tx, entry, lane, class, text)
}

// queueNotice tells the launcher while it is live, else the project's coordinator, else the owner, of a queued launch's
// end. A notice of a start is about the session that started, which the owner's reply to it reaches.
func (m *Module) queueNotice(ctx context.Context, tx *store.Tx, entry store.QueuedLaunch, started, class, text string) error {
	msg := store.NewMessage{Address: protocol.AddressOwner, AboutLaneID: started, Class: class}
	if entry.RequestedByKind == store.ActorSession {
		s, err := tx.GetSession(ctx, entry.RequestedByID)
		if err != nil || !s.Live() {
			p, err := tx.GetProject(ctx, entry.ProjectID)
			if err == nil && p.CoordinatorLaneID != nil {
				s, _ = tx.GetSession(ctx, *p.CoordinatorLaneID)
			}
		}
		if s.Live() && s.LaneID != "" {
			generation := s.Generation
			msg.Address, msg.ToLaneID, msg.ToGeneration, msg.AboutLaneID = protocol.AddressLane+s.LaneID, s.LaneID, &generation, ""
		}
	}
	seq, err := tx.NextSenderSeq(ctx, store.FromSystem, store.SystemActor.ID)
	if err != nil {
		return err
	}
	msg.FromKind, msg.FromID, msg.SenderSeq, msg.Kind, msg.Body = store.FromSystem, store.SystemActor.ID, seq, store.MsgNotice, text
	_, _, err = tx.CreateMessage(ctx, msg)
	return err
}

// queueViews lists the queue, filtered by project and machine; a stream's ID lists only the launches into that stream
// (coordinators.md, "Launch queue").
func (m *Module) queueViews(ctx context.Context, project, machine, stream string) (protocol.QueueReply, error) {
	entries, err := m.st.ListLaunchQueue(ctx, project, machine)
	reply := protocol.QueueReply{Entries: []protocol.QueueEntry{}}
	if err != nil {
		return reply, err
	}
	for _, entry := range entries {
		in, err := m.queuedInStream(ctx, entry, stream)
		if err != nil {
			return reply, err
		}
		if !in {
			continue
		}
		var req queueRequest
		if err := json.Unmarshal(entry.Request, &req); err != nil {
			return reply, err
		}
		var reasons []protocol.LaunchBlock
		if err := json.Unmarshal(entry.LastReasons, &reasons); err != nil {
			return reply, err
		}
		name := deref(entry.MachineID)
		if target, err := m.st.GetMachine(ctx, name); err == nil {
			name = target.Name
		}
		who := "owner"
		if entry.RequestedByKind == store.ActorSession {
			who = "lane:" + entry.RequestedByID
			if s, err := m.st.GetSession(ctx, entry.RequestedByID); err == nil {
				who = s.Handle
			}
		}
		reply.Entries = append(reply.Entries, protocol.QueueEntry{ID: entry.ID, LaunchID: entry.LaunchID, ProjectID: entry.ProjectID,
			MachineID: entry.MachineID, Machine: name, Label: queueLabel(req.Launch), RequestedByKind: entry.RequestedByKind,
			RequestedByID: entry.RequestedByID, RequestedBy: who, CreatedAt: entry.CreatedAt, ExpiresAt: entry.ExpiresAt, LastReasons: reasons})
	}
	return reply, nil
}

func (m *Module) queueFilters(ctx context.Context, project, machine string) (string, string, error) {
	if project != "" {
		p, err := m.project(ctx, project)
		if err != nil {
			return "", "", err
		}
		project = p.ID
	}
	if machine != "" {
		target, err := m.machine(ctx, machine)
		if err != nil {
			return "", "", err
		}
		machine = target.ID
	}
	return project, machine, nil
}

func (m *Module) listQueue(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	project, machine, err := m.queueFilters(r.Context(), r.URL.Query().Get("project"), r.URL.Query().Get("machine"))
	if err != nil {
		return err
	}
	reply, err := m.queueViews(r.Context(), project, machine, "")
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, reply)
	return nil
}

func (m *Module) deleteQueue(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	reply, err := m.cancelQueued(r.Context(), r.PathValue("queue_id"), "", "", store.OwnerActor(owner.Login))
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, reply)
	return nil
}

// cancelQueued cancels a queued launch. A coordinator names its project, and a stream's coordinator its stream's ID:
// it cancels only the launches into that stream (coordinators.md, "Launch queue").
func (m *Module) cancelQueued(ctx context.Context, id, project, stream string, by store.Actor) (protocol.QueueReply, error) {
	m.queueMu.Lock()
	defer m.queueMu.Unlock()
	entry, err := m.st.GetQueuedLaunch(ctx, id)
	if err != nil {
		return protocol.QueueReply{}, err
	}
	if project != "" && entry.ProjectID != project {
		return protocol.QueueReply{}, protocol.NewError(protocol.CodeForbidden, "a coordinator cancels only its own project's queued launches")
	}
	in, err := m.queuedInStream(ctx, entry, stream)
	if err != nil {
		return protocol.QueueReply{}, err
	}
	if !in {
		return protocol.QueueReply{}, protocol.NewError(protocol.CodeForbidden, "a stream's coordinator cancels only the queued launches into its own stream")
	}
	if entry.State == "queued" {
		if err := m.endQueued(ctx, entry, "canceled", "", nil, by); err != nil {
			return protocol.QueueReply{}, err
		}
	}
	return protocol.QueueReply{ID: id, Canceled: entry.State == "queued" || entry.State == "canceled", Entries: []protocol.QueueEntry{}}, nil
}

func (m *Module) postLabQueue(w http.ResponseWriter, r *http.Request, machine store.Machine) error {
	var req protocol.LabQueueRequest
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
	project, stream := req.Project, ""
	if !c.owner {
		p, err := m.coordinatorProject(ctx, c, project)
		if err != nil {
			return err
		}
		project, stream = p.ID, c.session.CoordinatedStream(p)
	}
	project, target, err := m.queueFilters(ctx, project, req.Machine)
	if err != nil {
		return err
	}
	var reply protocol.QueueReply
	if req.ID != "" {
		reply, err = m.cancelQueued(ctx, req.ID, project, stream, c.actor(m.owner))
	} else {
		reply, err = m.queueViews(ctx, project, target, stream)
	}
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, reply)
	return nil
}

// JSONB can reorder object keys; compare the decoded input rather than its storage encoding.
func sameQueueInput(a, b json.RawMessage) bool {
	var left, right any
	if json.Unmarshal(a, &left) != nil || json.Unmarshal(b, &right) != nil {
		return false
	}
	l, _ := json.Marshal(left)
	r, _ := json.Marshal(right)
	return bytes.Equal(l, r)
}

// queueGate applies project policy only to coordinator requests. An existing
// unapproved entry cannot bypass a later change to supervised autonomy.
func (m *Module) queueGate(ctx context.Context, p store.Project, by store.Actor, approval string) error {
	if by.Kind != store.ActorSession {
		return nil
	}
	if err := m.gate(ctx, p); err != nil {
		return err
	}
	if p.Autonomy == store.AutonomySupervised && approval == "" {
		return protocol.NewError(protocol.CodeApprovalRequired, "supervised launches require owner approval")
	}
	return nil
}

type queueHold struct{ machine, project bool }

func queuePolicyBlock(refusal *protocol.Error) protocol.LaunchBlock {
	code := protocol.BlockProjectPolicy
	if refusal.Code() == protocol.CodeApprovalRequired {
		code = protocol.BlockApprovalRequired
	}
	return protocol.LaunchBlock{Code: code, Message: refusal.Detail.Message}
}

func holdForQueueBlocks(blocks []protocol.LaunchBlock) queueHold {
	var hold queueHold
	for _, block := range blocks {
		switch block.Code {
		// The budget guard holds one launch: it checks each entry with its own item, so a younger entry may proceed.
		case protocol.BlockApprovalRequired, protocol.BlockSubscriptionPace, protocol.BlockDailySpendCap:
		case protocol.BlockProjectPolicy, protocol.CodeLimitReached:
			hold.project = true
		default:
			hold.machine = true
		}
	}
	return hold
}

func checkQueuedReasons(ctx context.Context, q *store.Queries, entry store.QueuedLaunch, blocks []protocol.LaunchBlock) error {
	raw, err := json.Marshal(blocks)
	if err != nil {
		return err
	}
	if sameQueueInput(entry.LastReasons, raw) {
		return nil
	}
	return q.CheckQueuedLaunch(ctx, entry.ID, blocks)
}

// queuedInStream says whether a queued launch goes into the stream, an ID: its stored request names that stream, by
// ID or slug. No stream admits every entry; a request without a stream, or with a stream since deleted, is in none.
func (m *Module) queuedInStream(ctx context.Context, entry store.QueuedLaunch, stream string) (bool, error) {
	if stream == "" {
		return true, nil
	}
	var req queueRequest
	if err := json.Unmarshal(entry.Request, &req); err != nil {
		return false, err
	}
	if req.Launch.Stream == "" {
		return false, nil
	}
	s, err := m.st.FindStream(ctx, entry.ProjectID, req.Launch.Stream)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return s.ID == stream, nil
}
