package coordinators

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/redact"
	"github.com/bkuberek/codeatc/internal/store"
)

// approvalRequest is what an approval stores of an atc_launch: the arguments as sent, and what the console resolved
// them to.
type approvalRequest struct {
	QueuedRequest *queueRequest `json:"queued_request,omitempty"`
	protocol.LabLaunch
	MachineID         string `json:"machine_id"`
	MachineName       string `json:"machine_name"`
	ProjectID         string `json:"project_id"`
	CoordinatorLaneID string `json:"coordinator_lane_id"`
	InheritedStream   string `json:"inherited_stream,omitempty"`
}

// promptExcerpt bounds how much of an opening prompt the approval's inbox message quotes.
const promptExcerpt = 1500

// requestApproval turns a supervised project's atc_launch into an approval request, and asks the owner in the inbox.
// The inbox message has the approval's ID, so the decision can answer it.
func (m *Module) requestApproval(ctx context.Context, p store.Project, target store.Machine, lane store.Session, in protocol.LabLaunch, queued ...*queueRequest) (protocol.LabLaunchReply, error) {
	var queuedRequest *queueRequest
	if len(queued) > 0 {
		queuedRequest = queued[0]
	}
	in, stream, err := m.approvalStream(ctx, p, in)
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	inheritedStream := ""
	if stream != nil && in.Stream == "" {
		inheritedStream = stream.Name
	}
	raw, err := json.Marshal(approvalRequest{
		InheritedStream: inheritedStream,
		QueuedRequest:   queuedRequest,
		LabLaunch:       in, MachineID: target.ID, MachineName: target.Name, ProjectID: p.ID, CoordinatorLaneID: lane.LaneID,
	})
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	var a store.Approval
	var created bool
	err = m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		a, created, err = tx.CreateApproval(ctx, store.NewApproval{
			ID: m.st.NewID(), ProjectID: p.ID, RequestedByLaneID: lane.LaneID, LaunchID: in.LaunchID, Request: raw,
			Provider: in.Provider, MachineID: target.ID, IssueRef: in.IssueRef,
		})
		if err != nil || !created {
			return err
		}
		return writeInboxCopy(ctx, tx, a, lane, redactedBody(approvalText(p, target, a, in, stream)+queueApprovalText(in)))
	})
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	return m.approvalReply(ctx, a, created)
}

// approvalText is the inbox message that asks the owner to decide. stream is the stream the launch works for, named or inherited
// from the lane it serves, nil for none.
func approvalText(p store.Project, target store.Machine, a store.Approval, in protocol.LabLaunch, stream *store.Stream) string {
	// Redact before the cut: a token that crosses it would leave its first part, too short for any pattern.
	prompt := redactedBody(in.Prompt)
	if len(prompt) > promptExcerpt {
		cut := promptExcerpt
		for cut > 0 && !utf8.RuneStart(prompt[cut]) {
			cut--
		}
		prompt = prompt[:cut] + " [...]"
	}
	issue, branch := in.IssueRef, in.Branch
	named := ""
	if name := strings.TrimSpace(in.Name); name != "" {
		named = fmt.Sprintf(" (session name %q)", name)
	}
	if issue == "" {
		issue = "no issue"
	}
	if branch == "" {
		branch = "the default branch name"
	}
	repository := in.Repository
	if repository == "" {
		repository = "the home repository"
	}
	if in.Directory != "" {
		repository, branch = "the directory "+in.Directory, "its own branch"
	}
	forStream := ""
	switch {
	case stream != nil && in.Stream == "":
		forStream = ", for the stream " + stream.Name + " (" + stream.Slug + ") of the session it serves"
	case stream != nil:
		forStream = ", for the stream " + stream.Name + " (" + stream.Slug + ")"
	}
	opts := in.Options()
	if in.Role != "" {
		serves := ""
		if in.ForLane != "" {
			serves = " to serve " + in.ForLane
		}
		return fmt.Sprintf("Launch approval %s for %s: the coordinator asks to start a %s session of the role %s on %s%s%s, in the role's home%s.\n"+
			"Approve or deny it in the console (POST /v1/approvals/%s/approve or /deny); it expires at %s.\n\nOpening prompt:\n%s",
			a.ID, p.Slug, in.Provider, in.Role, target.Name, serves, named, forStream+describeOptions(&opts), a.ID,
			time.UnixMilli(a.ExpiresAt).UTC().Format(time.RFC3339), cmpOr(prompt, "(the role's brief)"))
	}
	kind := "worker"
	if in.Lead {
		// A lead's approval names its stream first (coordinators.md, "Leads").
		kind = "lead of the stream " + stream.Name + " (" + stream.Slug + ")"
		forStream = ""
	}
	return fmt.Sprintf("Launch approval %s for %s: the coordinator asks to start a %s %s on %s for %s%s, in %s on %s%s%s.\n"+
		"Approve or deny it in the console (POST /v1/approvals/%s/approve or /deny); it expires at %s.\n\nOpening prompt:\n%s",
		a.ID, p.Slug, in.Provider, kind, target.Name, issue, named, repository, branch, describePermission(p, in), forStream+describeOptions(&opts), a.ID,
		time.UnixMilli(a.ExpiresAt).UTC().Format(time.RFC3339), prompt)
}

// approvalStream is the stream of a launch the owner is asked to approve: the one it names, which the stored request
// then names by its slug, never its ID, since a slug never changes and the approval card and the inbox show it; or, for
// a role launch that serves a lane, that lane's, which the launch inherits and the stored request names separately. nil for none.
func (m *Module) approvalStream(ctx context.Context, p store.Project, in protocol.LabLaunch) (protocol.LabLaunch, *store.Stream, error) {
	id := ""
	switch {
	case in.Stream != "":
		s, err := m.st.FindStream(ctx, p.ID, in.Stream)
		if errors.Is(err, store.ErrNotFound) {
			return in, nil, protocol.NewError(protocol.CodeNotFound, "the project %s has no stream %s", p.Slug, in.Stream)
		}
		if err != nil {
			return in, nil, err
		}
		in.Stream = s.Slug
		return in, &s, nil
	case in.ForLane != "":
		served, err := m.forLane(ctx, p, in.ForLane)
		if err != nil {
			return in, nil, err
		}
		if served != nil {
			id = deref(served.StreamID)
		}
	}
	if id == "" {
		return in, nil, nil
	}
	streams, err := m.st.StreamsByID(ctx, []string{id})
	if err != nil {
		return in, nil, err
	}
	if s, ok := streams[id]; ok && s.ProjectID == p.ID {
		return in, &s, nil
	}
	return in, nil, nil
}

// describePermission is what the approval's message says of a permission mode the launch names, beside the project's
// for the provider, "" when it names none.
func describePermission(p store.Project, in protocol.LabLaunch) string {
	if in.PermissionMode == "" {
		return ""
	}
	projectMode := p.ClaudePermissionMode
	if in.Provider == protocol.ProviderCodex {
		projectMode = p.CodexPermissionMode
	}
	return fmt.Sprintf("; permission mode %s (project default %s)", in.PermissionMode, projectMode)
}

// approvalReply is atc_launch's answer for an approval: waiting, or what the owner's decision made of it.
func (m *Module) approvalReply(ctx context.Context, a store.Approval, created bool) (protocol.LabLaunchReply, error) {
	if a.State == store.ApprovalApproved && a.ResultingLaneID == nil {
		if entry, err := m.st.GetQueuedLaunchByLaunchID(ctx, a.LaunchID); err == nil {
			return m.queuedReply(ctx, entry)
		}
	}
	if a.State == store.ApprovalApproved && a.ResultingLaneID != nil {
		s, err := m.st.GetSession(ctx, *a.ResultingLaneID)
		if err == nil {
			return m.launchedReply(ctx, s, false)
		}
	}
	var req approvalRequest
	_ = json.Unmarshal(a.Request, &req)
	reply := protocol.LabLaunchReply{
		Status: protocol.LabAwaitingApproval, LaunchID: a.LaunchID, ApprovalID: a.ID, Machine: req.MachineName,
		ExpiresAt: a.ExpiresAt, Created: created, State: a.State,
	}
	if p, err := m.st.GetProject(ctx, a.ProjectID); err == nil {
		reply.Project = p.Slug
	}
	return reply, nil
}

// ApprovalView is an approval as the owner's API answers it.
type ApprovalView struct {
	ID                string          `json:"id"`
	ProjectID         string          `json:"project_id"`
	Project           string          `json:"project"`
	Kind              string          `json:"kind"`
	RequestedByLaneID *string         `json:"requested_by_lane_id"`
	LaunchID          string          `json:"launch_id"`
	Request           json.RawMessage `json:"request"`
	State             string          `json:"state"`
	DecidedBy         *string         `json:"decided_by"`
	DecidedAt         *int64          `json:"decided_at"`
	Note              *string         `json:"note"`
	CreatedAt         int64           `json:"created_at"`
	ExpiresAt         int64           `json:"expires_at"`
	ResultingLaneID   *string         `json:"resulting_lane_id"`
}

func (m *Module) approvalView(ctx context.Context, a store.Approval, slugs map[string]string) ApprovalView {
	v := ApprovalView{
		ID: a.ID, ProjectID: a.ProjectID, Project: slugs[a.ProjectID], Kind: a.Kind, RequestedByLaneID: a.RequestedByLaneID,
		LaunchID: a.LaunchID, Request: a.Request, State: a.State, DecidedBy: a.DecidedBy, DecidedAt: a.DecidedAt,
		Note: a.Note, CreatedAt: a.CreatedAt, ExpiresAt: a.ExpiresAt, ResultingLaneID: a.ResultingLaneID,
	}
	if v.Project == "" {
		if p, err := m.st.GetProject(ctx, a.ProjectID); err == nil {
			v.Project = p.Slug
		}
	}
	return v
}

// listApprovals is `GET /v1/approvals`: oldest first, or newest first with order=desc, filtered by state (every state
// when absent or all), project (an ID or a slug) and closed_since (the ones settled since then), at most limit (1000,
// 100 by default).
func (m *Module) listApprovals(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	ctx := r.Context()
	q := r.URL.Query()
	f := store.ApprovalFilter{State: q.Get("state"), Limit: 100}
	switch q.Get("order") {
	case "", "asc":
	case "desc":
		f.Newest = true
	default:
		return protocol.Invalid("order is asc or desc")
	}
	if text := q.Get("closed_since"); text != "" {
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil || n < 1 {
			return protocol.Invalid("closed_since is a time in epoch milliseconds")
		}
		f.SettledSince = n
	}
	switch f.State {
	case "", "all":
		f.State = ""
	case store.ApprovalPending, store.ApprovalApproved, store.ApprovalDenied, store.ApprovalExpired, store.ApprovalCanceled:
	default:
		return protocol.Invalid("state is pending, approved, denied, expired, canceled or all")
	}
	if text := q.Get("limit"); text != "" {
		n, err := strconv.Atoi(text)
		if err != nil || n < 1 || n > 1000 {
			return protocol.Invalid("limit is from 1 to 1000")
		}
		f.Limit = n
	}
	if named := q.Get("project"); named != "" {
		p, err := m.project(ctx, named)
		if err != nil {
			return err
		}
		f.ProjectID = p.ID
	}
	approvals, err := m.st.ListApprovals(ctx, f)
	if err != nil {
		return err
	}
	slugs := map[string]string{}
	views := make([]ApprovalView, 0, len(approvals))
	for _, a := range approvals {
		v := m.approvalView(ctx, a, slugs)
		slugs[a.ProjectID] = v.Project
		views = append(views, v)
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"approvals": views})
	return nil
}

// getApproval is `GET /v1/approvals/{id}`.
func (m *Module) getApproval(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	a, err := m.st.GetApproval(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"approval": m.approvalView(r.Context(), a, nil)})
	return nil
}

// decide is `POST /v1/approvals/{id}/approve` and `/deny`, with an optional {"note": "...", "source": "notification"}. Approving checks the
// switches and the limits again, as they are now, and starts the launch in the same transaction as the decision; a
// limit that fails leaves the approval pending and says why.
func (m *Module) decide(approve bool) console.OwnerHandler {
	return func(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
		var in struct {
			Note string `json:"note"`
			// Override is refused: an approval is a coordinator's launch, which the project's limits bind, and only
			// the owner's own launch goes over a machine's safeties (terminal.md, "Owner override").
			Override bool `json:"override"`
			// Source is where the decision came from: absent, or "notification" for a button of a Web Push alert
			// (notifications.md, "Answering from an alert").
			Source string `json:"source"`
		}
		if r.ContentLength != 0 {
			if err := protocol.DecodeBody(w, r, &in); err != nil {
				return err
			}
		}
		if in.Override {
			return protocol.NewError(protocol.CodeForbidden, "an approval cannot launch over a machine's safeties: only the owner's own launch from the console can")
		}
		if err := protocol.CheckAnswerSource(in.Source); err != nil {
			return err
		}
		if len(in.Note) > 2000 {
			return protocol.Invalid("note is at most 2000 bytes")
		}
		// The note goes to the approval row, approval.decided and the coordinator's notice: what looks like a
		// credential is taken out first, as from an owner request's note (security.md, "Secrets in data").
		if note, redacted := redact.Text(in.Note); redacted {
			if len(note) > 2000 {
				return protocol.Invalid("note is at most 2000 bytes once credentials are redacted")
			}
			in.Note = note
		}
		ctx := r.Context()
		if in.Source == protocol.AnswerSourceNotification {
			if err := m.checkNotificationActions(ctx); err != nil {
				return err
			}
		}
		a, err := m.st.GetApproval(ctx, r.PathValue("id"))
		if err != nil {
			return err
		}
		var lane *store.Session
		if approve {
			lane, a, err = m.approve(ctx, a, ownerDecision{By: owner.Login, Note: in.Note, Source: in.Source})
		} else {
			a, _, err = m.st.DecideApproval(ctx, a.ID, store.Decision{Approve: false, By: owner.Login, Note: in.Note, Source: in.Source})
		}
		switch {
		case errors.Is(err, store.ErrApprovalNotPending):
			return protocol.NewError(protocol.CodeApprovalClosed, "the approval was already %s", a.State)
		case errors.Is(err, store.ErrApprovalExpired):
			m.settleNotices(ctx)
			return protocol.NewError(protocol.CodeApprovalClosed, "the approval expired before the decision")
		case errors.Is(err, store.ErrApprovalLaneChanged):
			m.settleNotices(ctx)
			return protocol.NewError(protocol.CodeApprovalClosed,
				"the session was relaunched or is live again since the coordinator asked, so the approval is canceled")
		case err != nil:
			return err
		}
		m.settleNotices(ctx)
		answer := map[string]any{"approval": m.approvalView(ctx, a, nil)}
		if lane != nil {
			answer["lane_id"] = lane.LaneID
			m.hub.Poke()
		}
		status := http.StatusOK
		if approve && a.State == store.ApprovalApproved && lane == nil {
			if entry, err := m.st.GetQueuedLaunchByLaunchID(ctx, a.LaunchID); err == nil && entry.State == "queued" {
				queued, err := m.queuedReply(ctx, entry)
				if err != nil {
					return err
				}
				answer["queued"], answer["queue_id"], answer["position"], answer["expires_at"], answer["reasons"] = true, queued.QueueID, queued.Position, queued.ExpiresAt, queued.Reasons
				status = http.StatusAccepted
			}
		}
		protocol.WriteJSON(w, status, answer)
		return nil
	}
}

// ownerDecision is the owner's decision of an approval: the login, the note and where it came from (empty, or
// protocol.AnswerSourceNotification for a button of a Web Push alert).
type ownerDecision struct {
	By, Note, Source string
}

// approve starts the launch an approval holds, if the project and the machine still allow it.
func (m *Module) approve(ctx context.Context, a store.Approval, d ownerDecision) (*store.Session, store.Approval, error) {
	if a.State != store.ApprovalPending {
		return nil, a, store.ErrApprovalNotPending
	}
	if a.Kind == store.ApprovalKindRelaunch {
		return m.approveRelaunch(ctx, a, d)
	}
	var req approvalRequest
	if err := json.Unmarshal(a.Request, &req); err != nil {
		return nil, a, protocol.Invalid("the approval's request cannot be read")
	}
	if req.QueuedRequest != nil {
		return m.approveQueued(ctx, a, req, d)
	}
	p, err := m.liveProject(ctx, a.ProjectID)
	if err != nil {
		return nil, a, err
	}
	if p.Paused {
		return nil, a, protocol.NewError(protocol.CodePaused, "%s is paused: resume it before approving its launches", p.Slug)
	}
	target, err := m.machine(ctx, req.MachineID)
	if err != nil {
		return nil, a, err
	}
	var launch terminal.LaunchRequest
	if req.Role != "" {
		// A role's launch is checked against the role as it is now, and launched as the role's session.
		role, err := m.roleForLaunch(ctx, p, req.Role, true)
		if err != nil {
			return nil, a, err
		}
		start := labRoleStart(req.LabLaunch)
		start.resolvedProvider = true
		start.approved = true
		start.coordinatorLane = deref(a.RequestedByLaneID)
		if launch, _, err = m.roleRequest(ctx, p, role, start); err != nil {
			return nil, a, err
		}
	} else {
		lead := notLead
		if req.Lead {
			if lead, err = m.approvalLeadLevel(ctx, a); err != nil {
				return nil, a, err
			}
		}
		launch = launchRequest(p, target, deref(a.RequestedByLaneID), req.LabLaunch, lead)
	}
	launch.LaunchID, launch.ApprovalID = a.LaunchID, a.ID
	prepared, err := m.term.Prepare(ctx, launch, store.OwnerActor(d.By))
	if err != nil {
		return nil, a, err
	}
	decided, s, err := m.st.DecideApproval(ctx, a.ID, store.Decision{Approve: true, By: d.By, Note: d.Note, Source: d.Source, Launch: prepared})
	return s, decided, err
}

// settleNotices answers the inbox message of every approval that is no longer pending, and tells the coordinator
// that asked what became of its launch. The owner's decision, an expiry and a cancellation by a switch all end
// here; the loop calls it too, for the expiries and cancellations the store makes on its own.
func (m *Module) settleNotices(ctx context.Context) {
	approvals, err := m.st.ApprovalsAwaitingNotice(ctx, 100)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("the settled approvals could not be read", "error", err)
		}
		return
	}
	if m.noticesRead != nil {
		m.noticesRead()
	}
	for _, a := range approvals {
		outcome := outcomeText(a)
		// An approval has an inbox message only when approvals_in_inbox was on when it was asked, or it was settled
		// as hidden already: a message that is missing or moved is no reason to hold the coordinator's notice back.
		if _, _, err := m.st.TransitionMessage(ctx, a.ID, store.MsgReplied, store.Transition{Reply: outcome, Actor: store.SystemActor}); err != nil && !errors.Is(err, store.ErrNotFound) {
			if ctx.Err() == nil {
				m.log.Warn("an approval's inbox message could not be answered", "approval", a.ID, "error", err)
			}
			continue
		}
		wrote := false
		err := m.st.InTx(context.WithoutCancel(ctx), func(ctx context.Context, tx *store.Tx) error {
			wrote = false
			noticed, err := tx.MarkApprovalNoticed(ctx, a.ID)
			if err != nil || !noticed || a.RequestedByLaneID == nil {
				return err
			}
			coordinator, err := tx.GetSession(ctx, *a.RequestedByLaneID)
			if errors.Is(err, store.ErrNotFound) {
				return nil
			}
			if err != nil || !coordinator.Live() {
				return err
			}
			wrote = true
			what := "launch"
			if a.Kind == store.ApprovalKindRelaunch {
				what = "relaunch"
			}
			// A grant needs nothing of the coordinator: the console has launched or queued the launch itself. A denial or an
			// expiry leaves the work to it, so it wakes; a cancellation follows a switch, whose own notice wakes it.
			class := store.ClassWake
			switch a.State {
			case store.ApprovalApproved:
				class = store.DigestApprovalGranted
			case store.ApprovalCanceled:
				class = store.DigestCancellation
			}
			return writeNotice(ctx, tx, store.NewMessage{Address: protocol.AddressLane + coordinator.LaneID, ToLaneID: coordinator.LaneID, ToGeneration: &coordinator.Generation, Class: class}, fmt.Sprintf("Your %s request %s (approval %s): %s", what, a.LaunchID, a.ID, outcome))
		})
		if err != nil {
			m.log.Warn("an approval's notice could not be recorded", "approval", a.ID, "error", err)
			continue
		}
		if wrote {
			if m.noticeCommitted != nil {
				m.noticeCommitted()
			}
			m.hub.Poke()
		}
	}
}

// outcomeText says what became of an approval.
func outcomeText(a store.Approval) string {
	note := ""
	if a.Note != nil && *a.Note != "" {
		note = " Note: " + *a.Note
	}
	relaunch := a.Kind == store.ApprovalKindRelaunch
	switch {
	case relaunch && a.State == store.ApprovalApproved:
		return fmt.Sprintf("approved by the owner; lane:%s runs as its next generation.%s", deref(a.ResultingLaneID), note)
	case relaunch && a.State == store.ApprovalCanceled:
		return "canceled: the session was relaunched or is live again, the project was paused, removed or set to manual, or hands-off was turned on."
	}
	switch a.State {
	case store.ApprovalApproved:
		if a.ResultingLaneID == nil {
			return "approved by the owner; the launch is queued for capacity." + note
		}
		return fmt.Sprintf("approved by the owner; the worker is lane:%s.%s", deref(a.ResultingLaneID), note)
	case store.ApprovalDenied:
		return "denied by the owner." + note
	case store.ApprovalExpired:
		return "expired after 2 hours without a decision."
	default:
		return "canceled: the project was paused, removed or set to manual, or hands-off was turned on."
	}
}

func queueApprovalText(in protocol.LabLaunch) string {
	if !in.Queue {
		return ""
	}
	ttl, _ := protocol.QueueTTL(true, in.TTL)
	return fmt.Sprintf("\n\nIf approved while capacity or limits block it, queue this launch for up to %s. The wait starts after approval.", ttl)
}

// writeInboxCopy puts the message that asks the owner to decide an approval in the owner's inbox, with the approval's
// ID, when the approvals_in_inbox setting is on. With it off the approval shows on the Approvals page alone
// (owner-requests.md, "Where an approval shows").
func writeInboxCopy(ctx context.Context, tx *store.Tx, a store.Approval, lane store.Session, body string) error {
	on, err := tx.ApprovalsInInboxNow(ctx)
	if err != nil || !on {
		return err
	}
	seq, err := tx.NextSenderSeq(ctx, store.FromSession, lane.LaneID)
	if err != nil {
		return err
	}
	_, _, err = tx.CreateMessage(ctx, store.NewMessage{
		ID: a.ID, Address: protocol.AddressOwner, FromKind: store.FromSession, FromID: lane.LaneID, SenderSeq: seq,
		Kind: store.MsgInstruction, Body: body,
	})
	return err
}

// redactedBody is the body of an approval's inbox message as it is stored: a message of the coordinator's session
// that quotes the prompt it wrote, so what looks like a credential is taken out, as from every other session's
// message (security.md, "Secrets in data").
func redactedBody(body string) string {
	out, _ := redact.Text(body)
	return out
}

// checkNotificationActions refuses a decision from an alert's button while the owner's notification_actions setting
// is off (notifications.md, "Answering from an alert").
func (m *Module) checkNotificationActions(ctx context.Context) error {
	s, err := m.st.GetSettings(ctx)
	if err != nil {
		return err
	}
	if !s.NotificationActions {
		return protocol.NewError(protocol.CodeForbidden, "answering from notifications is off: turn on Answer from notifications in Settings")
	}
	return nil
}
