package messaging

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// An owner broadcast is the owner's message to many sessions with one action (messaging.md, "Owner broadcasts").
// Each recipient gets a row of its own, stored as the owner's send to lane:<id> stores it, so redaction, size,
// files, expiry, delivery and the project hold are the send's. The routes are the browser's: Register lists them
// as owner routes, which need the session cookie and, on POST, the Origin check, and nothing of atcd reaches them.

// resolved is a selection read against the live sessions.
type resolved struct {
	// recipients are the sessions that receive, in the order of messaging.md, "Selecting the recipients".
	recipients []store.Session
	skipped    []protocol.BroadcastSkipped
	record     protocol.BroadcastSelectRecord
}

// recipientsChanged refuses a send whose confirmed recipients are not those that would receive now. It carries the
// preview that shows the owner what would.
type recipientsChanged struct{ preview protocol.BroadcastPreview }

func (*recipientsChanged) Error() string {
	return "recipients_changed: the sessions that would receive are not the ones that were confirmed"
}

// resolveSelection reads a selection against the live sessions of the book. A filter that names an unknown or
// archived project, or an unknown or revoked machine, is not_found.
func resolveSelection(ctx context.Context, q *store.Queries, b *book, sel protocol.BroadcastSelect) (resolved, error) {
	if sel.Chosen() {
		return resolveChosen(ctx, q, b, sel)
	}
	res := resolved{record: protocol.BroadcastSelectRecord{
		Role: sel.Role, RoleSlug: sel.RoleSlug, States: slices.Clone(sel.States), IncludeNested: sel.IncludeNested,
	}}
	var projectID, machineID string
	if sel.Project != "" {
		p, err := projectNamed(ctx, q, sel.Project)
		if err != nil {
			return resolved{}, err
		}
		projectID, res.record.ProjectID, res.record.Project = p.ID, p.ID, p.Slug
	}
	var streamID string
	if sel.Stream != "" {
		stream, err := streamNamed(ctx, q, store.Project{ID: projectID, Slug: res.record.Project}, sel.Stream)
		if err != nil {
			return resolved{}, err
		}
		streamID, res.record.StreamID, res.record.Stream = stream.ID, stream.ID, stream.Slug
	}
	if sel.Machine != "" {
		machine, ok := b.machineNamed(sel.Machine)
		if !ok {
			return resolved{}, protocol.NewError(protocol.CodeNotFound, "there is no machine %q", sel.Machine)
		}
		machineID, res.record.MachineID, res.record.Machine = machine.ID, machine.ID, machine.Name
	}
	var matching []store.Session
	for _, s := range b.sessions {
		switch {
		case !roleMatches(s, sel.Role, sel.RoleSlug),
			projectID != "" && (s.ProjectID == nil || *s.ProjectID != projectID),
			streamID != "" && (s.StreamID == nil || *s.StreamID != streamID),
			machineID != "" && s.MachineID != machineID,
			len(sel.States) > 0 && !slices.Contains(sel.States, s.State),
			!sel.IncludeNested && s.ParentLaneID != nil:
			continue
		}
		matching = append(matching, s)
	}
	b.order(matching)
	for _, s := range matching {
		if skip, ok := b.skipOf(s); ok {
			res.skipped = append(res.skipped, skip)
			continue
		}
		res.recipients = append(res.recipients, s)
	}
	return res, nil
}

// roleMatches says whether a session's role is the filter's. All is every role but driven: the owner's own
// sessions are reached by naming them (the role driven, or lanes).
func roleMatches(s store.Session, role, slug string) bool {
	switch role {
	case "", protocol.BroadcastRoleAll:
		return s.Role != store.RoleDriven
	case protocol.BroadcastRoleCoordinators:
		return s.Role == store.RoleCoordinator
	case protocol.BroadcastRoleWorkers:
		return s.Role == store.RoleWorker
	case protocol.BroadcastRoleDriven:
		return s.Role == store.RoleDriven
	case protocol.BroadcastRoleRoles:
		return !protocol.BuiltinRole(s.Role) && (slug == "" || s.Role == slug)
	}
	return false
}

// resolveChosen reads the sessions a selection names. A session that is gone, ended or cannot receive is skipped
// with its code, in the order the owner named them; the sessions that receive are in the order of every selection. The
// record keeps each session's lane ID, and the text given for a name that finds no session. Two names of one session
// (its lane ID and its handle) are invalid.
func resolveChosen(ctx context.Context, q *store.Queries, b *book, sel protocol.BroadcastSelect) (resolved, error) {
	res := resolved{}
	live := make(map[string]store.Session, len(b.sessions))
	for _, s := range b.sessions {
		live[s.LaneID] = s
	}
	seen := make(map[string]bool, len(sel.Lanes))
	for _, text := range sel.Lanes {
		lane, err := q.ResolveLaneID(ctx, text)
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				return resolved{}, err
			}
			res.skipped = append(res.skipped, notFound(text))
			res.record.Lanes = append(res.record.Lanes, text)
			continue
		}
		s, ok := live[lane]
		if !ok {
			switch s, err = q.GetSession(ctx, lane); {
			case errors.Is(err, store.ErrNotFound):
				res.skipped = append(res.skipped, notFound(text))
				res.record.Lanes = append(res.record.Lanes, text)
				continue
			case err != nil:
				return resolved{}, err
			}
		}
		if seen[lane] {
			return resolved{}, protocol.Invalid("lanes names %s twice", lane)
		}
		seen[lane] = true
		res.record.Lanes = append(res.record.Lanes, lane)
		if skip, ok := b.skipOf(s); ok {
			res.skipped = append(res.skipped, skip)
			continue
		}
		res.recipients = append(res.recipients, s)
	}
	b.order(res.recipients)
	return res, nil
}

func notFound(text string) protocol.BroadcastSkipped {
	return protocol.BroadcastSkipped{LaneID: text, Code: protocol.SkipNotFound, Reason: "no session has this lane ID or handle"}
}

// skipOf says whether a session gets no message, and why (messaging.md, "Who receives, and who is skipped").
func (b *book) skipOf(s store.Session) (protocol.BroadcastSkipped, bool) {
	skip := protocol.BroadcastSkipped{LaneID: s.LaneID, Handle: s.Handle}
	switch r := receivingOf(s); {
	case s.State == store.StateEnded:
		skip.Code, skip.Reason = protocol.SkipEnded, "the session has ended"
	case s.State == store.StatePending:
		skip.Code, skip.Reason = protocol.SkipNotStarted, "the launch has not started"
	case !r.OK:
		skip.Code, skip.Reason = protocol.SkipNoRoute, r.Why
	default:
		return skip, false
	}
	return skip, true
}

// order sorts sessions by project slug (sessions with none last), then role (the coordinator, project roles by
// slug, the worker, the owner's own), then handle.
func (b *book) order(sessions []store.Session) {
	rank := func(role string) int {
		switch role {
		case store.RoleCoordinator:
			return 0
		case store.RoleWorker:
			return 2
		case store.RoleDriven:
			return 3
		}
		return 1
	}
	slices.SortStableFunc(sessions, func(x, y store.Session) int {
		px, py := b.projectSlug(x), b.projectSlug(y)
		if (px == "") != (py == "") {
			if px == "" {
				return 1
			}
			return -1
		}
		return cmp.Or(cmp.Compare(px, py), cmp.Compare(rank(x.Role), rank(y.Role)), cmp.Compare(x.Role, y.Role),
			cmp.Compare(x.Handle, y.Handle), cmp.Compare(x.LaneID, y.LaneID))
	})
}

// machineNamed finds a machine that is not revoked by its name or its ID.
func (b *book) machineNamed(name string) (store.Machine, bool) {
	if m, ok := b.machines[name]; ok && !m.Revoked() {
		return m, true
	}
	for _, m := range b.machines {
		if m.Name == name && !m.Revoked() {
			return m, true
		}
	}
	return store.Machine{}, false
}

// recipientOf is a session as a preview lists it.
func (b *book) recipientOf(s store.Session) protocol.BroadcastRecipient {
	name := title(s)
	if name == "" {
		name = s.Handle
	}
	r := protocol.BroadcastRecipient{
		LaneID: s.LaneID, Handle: s.Handle, Name: name, Role: s.Role, Project: b.projectSlug(s), Machine: b.machineName(s),
		Provider: s.Provider, State: s.State, Route: receivingOf(s).Route,
		Unreachable: !b.machines[s.MachineID].Reachable,
	}
	if s.ProjectID != nil {
		r.Paused = b.projects[*s.ProjectID].Paused
	}
	return r
}

// rateOf reads how many broadcasts the owner sent in the last hour from the newest message.broadcast_sent events:
// one more than the limit is enough to know the limit is reached, so the read is bounded.
func rateOf(ctx context.Context, q *store.Queries) (protocol.BroadcastRate, error) {
	events, err := q.RecentEventsOfType(ctx, protocol.EventMessageBroadcastSent, 0, protocol.MaxBroadcastsPerWindow+1)
	if err != nil {
		return protocol.BroadcastRate{}, err
	}
	now := q.Now().UnixMilli()
	since := now - protocol.BroadcastRateWindow.Milliseconds()
	rate := protocol.BroadcastRate{Max: protocol.MaxBroadcastsPerWindow}
	for _, e := range events { // newest first
		if e.RecordedAt <= since {
			break
		}
		rate.Used++
	}
	if rate.Used >= rate.Max {
		// The next broadcast goes once the newest of those that must leave the window has left it.
		rate.RetryAfterMs = events[rate.Max-1].RecordedAt + protocol.BroadcastRateWindow.Milliseconds() - now
	}
	return rate, nil
}

// previewOf is what the owner sees of a resolved selection.
func previewOf(b *book, res resolved, handsOff bool, rate protocol.BroadcastRate) protocol.BroadcastPreview {
	p := protocol.BroadcastPreview{
		Recipients: make([]protocol.BroadcastRecipient, 0, len(res.recipients)), Skipped: res.skipped,
		Count: len(res.recipients), Cap: protocol.MaxBroadcastRecipients, OverCap: len(res.recipients) > protocol.MaxBroadcastRecipients,
		HandsOff: handsOff, Rate: rate,
	}
	if p.Skipped == nil {
		p.Skipped = []protocol.BroadcastSkipped{}
	}
	for _, s := range res.recipients {
		p.Recipients = append(p.Recipients, b.recipientOf(s))
	}
	return p
}

// preview resolves a selection in the given queries, which may be a transaction's.
func (m *Module) preview(ctx context.Context, q *store.Queries, sel protocol.BroadcastSelect) (resolved, *book, protocol.BroadcastPreview, error) {
	b, err := loadBook(ctx, q)
	if err != nil {
		return resolved{}, nil, protocol.BroadcastPreview{}, err
	}
	res, err := resolveSelection(ctx, q, b, sel)
	if err != nil {
		return resolved{}, nil, protocol.BroadcastPreview{}, err
	}
	handsOff, err := q.HandsOff(ctx)
	if err != nil {
		return resolved{}, nil, protocol.BroadcastPreview{}, err
	}
	rate, err := rateOf(ctx, q)
	if err != nil {
		return resolved{}, nil, protocol.BroadcastPreview{}, err
	}
	return res, b, previewOf(b, res, handsOff, rate), nil
}

// postBroadcastPreview is `POST /v1/broadcasts/preview`: it resolves a selection and stores nothing.
func (m *Module) postBroadcastPreview(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	var in protocol.BroadcastPreviewRequest
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	if err := in.Select.Validate(); err != nil {
		return protocol.Invalid("%s", err)
	}
	_, _, preview, err := m.preview(r.Context(), m.st.Queries, in.Select)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, preview)
	return nil
}

// postBroadcast is `POST /v1/broadcasts`.
func (m *Module) postBroadcast(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	var in protocol.BroadcastRequest
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	if refusal := in.Refusal(); refusal != nil {
		return refusal
	}
	reply, err := m.broadcast(r.Context(), in)
	var changed *recipientsChanged
	if errors.As(err, &changed) {
		refused := protocol.NewError(protocol.CodeRecipientsChanged,
			"%d sessions would receive this broadcast now, and the confirmed list was %d: look at the new list and confirm it", changed.preview.Count, len(in.Recipients))
		protocol.WriteJSON(w, refused.Status, struct {
			Error   protocol.ErrorDetail      `json:"error"`
			Preview protocol.BroadcastPreview `json:"preview"`
		}{refused.Detail, changed.preview})
		return nil
	}
	if err != nil {
		return err
	}
	status := http.StatusCreated
	if reply.Duplicate {
		status = http.StatusOK
	} else {
		m.hub.Poke()
	}
	protocol.WriteJSON(w, status, reply)
	return nil
}

// broadcast stores an owner broadcast. The whole decision runs in one transaction, and every transaction of the
// store holds its events lock, so the count of broadcasts and the recipients it checks are those the rows then
// join.
func (m *Module) broadcast(ctx context.Context, in protocol.BroadcastRequest) (protocol.BroadcastReply, error) {
	body, redacted := Redact(in.Body)
	if len(body) > protocol.MaxMessageBody {
		return protocol.BroadcastReply{}, protocol.NewError(protocol.CodeTooLarge,
			"the body is at most %d bytes, and is %d after credentials are taken out", protocol.MaxMessageBody, len(body))
	}
	var reply protocol.BroadcastReply
	var notes []ownerNotice
	err := m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		reply, notes, err = m.broadcastIn(ctx, tx, in, body, redacted)
		return err
	})
	if err != nil {
		return protocol.BroadcastReply{}, err
	}
	for _, n := range notes {
		m.notify(ctx, n)
	}
	return reply, nil
}

func (m *Module) broadcastIn(ctx context.Context, tx *store.Tx, in protocol.BroadcastRequest, body string, redacted bool) (protocol.BroadcastReply, []ownerNotice, error) {
	if dup, ok, err := m.retriedBroadcast(ctx, tx, in.ID); err != nil || ok {
		return dup, nil, err
	}
	rate, err := rateOf(ctx, tx.Queries)
	if err != nil {
		return protocol.BroadcastReply{}, nil, err
	}
	if err := rateRefusal(rate); err != nil {
		return protocol.BroadcastReply{}, nil, err
	}
	res, b, preview, err := m.preview(ctx, tx.Queries, in.Select)
	if err != nil {
		return protocol.BroadcastReply{}, nil, err
	}
	if err := capRefusal(preview.Count, "narrow it"); err != nil {
		return protocol.BroadcastReply{}, nil, err
	}
	switch {
	case preview.Count == 0:
		return protocol.BroadcastReply{}, nil, protocol.NewError(protocol.CodeNotFound, "no matching session can receive a message")
	case !sameLanes(res.recipients, in.Recipients):
		return protocol.BroadcastReply{}, nil, &recipientsChanged{preview: preview}
	}

	from := sender{kind: protocol.FromOwner, id: m.owner}
	notes, err := m.holdProjects(ctx, tx.Queries, b, res.recipients, tx.Now().UnixMilli())
	if err != nil {
		return protocol.BroadcastReply{}, nil, err
	}
	base, err := outgoing(ctx, tx, from, protocol.SendBody{Kind: in.Kind, ExpiresInMs: in.ExpiresInMs}, body)
	if err != nil {
		return protocol.BroadcastReply{}, nil, err
	}
	base.BroadcastID = in.ID
	stored, err := createRows(ctx, tx, base, res.recipients, true)
	if err != nil {
		return protocol.BroadcastReply{}, nil, err
	}
	if err := m.attach(ctx, tx, from, in.Attachments, stored); err != nil {
		return protocol.BroadcastReply{}, nil, err
	}
	sent := protocol.BroadcastSent{
		Select: res.record, Skipped: res.skipped, Kind: base.Kind, BodyBytes: len(body), Attached: len(in.Attachments),
		Redacted: redacted, ExpiresAt: base.ExpiresAt,
	}
	if err := appendBroadcastSent(ctx, tx, from, in.ID, sent, stored); err != nil {
		return protocol.BroadcastReply{}, nil, err
	}
	return protocol.BroadcastReply{
		BroadcastID: in.ID, Messages: sentMessages(stored), Skipped: res.skipped, Redacted: redacted, Attached: len(in.Attachments),
	}, notes, nil
}

// rateRefusal is the refusal of a broadcast sent while the owner is at the limit of the hour, and nil below it.
func rateRefusal(rate protocol.BroadcastRate) error {
	if rate.Used < rate.Max {
		return nil
	}
	return protocol.NewError(protocol.CodeLimitReached,
		"you sent %d broadcasts in the last hour, and the limit is %d: wait", rate.Used, rate.Max).
		WaitFor(time.Duration(rate.RetryAfterMs) * time.Millisecond)
}

// capRefusal is the refusal of a broadcast that reaches more sessions than one may, and nil within the cap. hint says
// what the owner can do about it.
func capRefusal(count int, hint string) error {
	if count <= protocol.MaxBroadcastRecipients {
		return nil
	}
	return protocol.Invalid("a broadcast reaches at most %d sessions, and this one matches %d: %s", protocol.MaxBroadcastRecipients, count, hint)
}

// appendBroadcastSent writes the event of an owner broadcast that has been stored: sent holds the selection and the
// sizes, and the rows give the recipients and their IDs, in the order they were stored. The event is what the rate
// of the owner's broadcasts counts.
func appendBroadcastSent(ctx context.Context, tx *store.Tx, from sender, id string, sent protocol.BroadcastSent, rows []store.Message) error {
	sent.Recipients, sent.MessageIDs = make([]string, len(rows)), make([]string, len(rows))
	for i, row := range rows {
		sent.Recipients[i], sent.MessageIDs[i] = *row.ToLaneID, row.ID
	}
	_, err := tx.AppendEvent(ctx, store.NewEvent{
		Type: protocol.EventMessageBroadcastSent, Actor: from.actor(), Subject: store.Subject{Kind: store.SubjectMessage, ID: id}, Data: sent,
	})
	return err
}

// broadcastSkipped names the sessions a project message left out as a broadcast's record does: none can receive, so
// each has the code no_route.
func (b *book) broadcastSkipped(skipped []protocol.SkippedRecipient) []protocol.BroadcastSkipped {
	var out []protocol.BroadcastSkipped
	for _, s := range skipped {
		skip := protocol.BroadcastSkipped{LaneID: s.LaneID, Code: protocol.SkipNoRoute, Reason: s.Reason}
		if i := slices.IndexFunc(b.sessions, func(live store.Session) bool { return live.LaneID == s.LaneID }); i >= 0 {
			skip.Handle = b.sessions[i].Handle
		}
		out = append(out, skip)
	}
	return out
}

// sameLanes says whether the sessions are exactly the lanes, as sets.
func sameLanes(sessions []store.Session, lanes []string) bool {
	if len(sessions) != len(lanes) {
		return false
	}
	want := make(map[string]bool, len(lanes))
	for _, l := range lanes {
		want[l] = true
	}
	for _, s := range sessions {
		if !want[s.LaneID] {
			return false
		}
	}
	return true
}

// holdProjects applies the hourly limit of each project the recipients belong to, as the owner's send to one of its
// sessions does: the rows are stored all the same, and wait, queued, until the hour has room. It returns the
// notices to raise once the transaction commits.
func (m *Module) holdProjects(ctx context.Context, q *store.Queries, b *book, sessions []store.Session, now int64) ([]ownerNotice, error) {
	byProject := map[string][]store.Session{}
	var order []string
	for _, s := range sessions {
		if s.ProjectID == nil {
			continue
		}
		if _, ok := byProject[*s.ProjectID]; !ok {
			order = append(order, *s.ProjectID)
		}
		byProject[*s.ProjectID] = append(byProject[*s.ProjectID], s)
	}
	var notes []ownerNotice
	for _, id := range order {
		p, ok := b.projects[id]
		if !ok {
			continue
		}
		got, err := m.holdProject(ctx, q, b, &target{broadcast: true, project: &p, sessions: byProject[id]}, now)
		if err != nil {
			return nil, err
		}
		notes = append(notes, got...)
	}
	return notes, nil
}

// retriedBroadcast answers a broadcast the console already stored, so that a retry after a lost answer sends once.
// An ID that another sender used, or that names rows no broadcast of the owner made, is refused: the ID is the
// owner's broadcast, and nothing else.
func (m *Module) retriedBroadcast(ctx context.Context, tx *store.Tx, id string) (protocol.BroadcastReply, bool, error) {
	rows, err := tx.MessagesByBroadcast(ctx, id)
	if err != nil {
		return protocol.BroadcastReply{}, false, err
	}
	event, err := tx.EventOfSubject(ctx, protocol.EventMessageBroadcastSent, store.Subject{Kind: store.SubjectMessage, ID: id})
	switch {
	case errors.Is(err, store.ErrNotFound):
		event = store.Event{}
	case err != nil:
		return protocol.BroadcastReply{}, false, err
	}
	if len(rows) == 0 && event.ID == "" {
		if _, err := tx.GetMessage(ctx, id); err == nil {
			return protocol.BroadcastReply{}, false, protocol.Invalid("this broadcast ID is in use")
		} else if !errors.Is(err, store.ErrNotFound) {
			return protocol.BroadcastReply{}, false, err
		}
		return protocol.BroadcastReply{}, false, nil
	}
	if event.ID == "" || event.ActorKind != store.ActorOwner || event.ActorID != m.owner || (len(rows) > 0 && rows[0].FromID != m.owner) {
		return protocol.BroadcastReply{}, false, protocol.Invalid("this broadcast ID is in use")
	}
	sent, err := sentOf(event)
	if err != nil {
		return protocol.BroadcastReply{}, false, err
	}
	inEventOrder(rows, sent)
	return protocol.BroadcastReply{
		BroadcastID: id, Messages: sentMessages(rows), Skipped: sent.Skipped, Redacted: sent.Redacted, Attached: sent.Attached, Duplicate: true,
	}, true, nil
}

// inEventOrder puts the rows of a broadcast in the order its event recorded them, the order of its recipients. The
// store cannot say it: the rows of one transaction share their creation time, and their IDs are not monotonic.
// Rows the event does not name come last.
func inEventOrder(rows []store.Message, sent protocol.BroadcastSent) {
	position := make(map[string]int, len(sent.MessageIDs))
	for i, id := range sent.MessageIDs {
		position[id] = i
	}
	at := func(m store.Message) int {
		if i, ok := position[m.ID]; ok {
			return i
		}
		return len(position)
	}
	slices.SortStableFunc(rows, func(a, b store.Message) int { return cmp.Compare(at(a), at(b)) })
}

// sentOf reads what a message.broadcast_sent event recorded.
func sentOf(e store.Event) (protocol.BroadcastSent, error) {
	var sent protocol.BroadcastSent
	if err := json.Unmarshal(e.Data, &sent); err != nil {
		return sent, fmt.Errorf("the event of broadcast %s is unreadable: %w", e.SubjectID, err)
	}
	return sent, nil
}
