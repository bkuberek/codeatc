package messaging

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// sender is who sends, as the console has checked it. A session is a live lane of the machine that forwarded the
// send; the owner is the configured login; the console speaks as the system, for its notices.
type sender struct {
	kind    string
	id      string
	session *store.Session
	// scheduleID names the schedule an owner's message comes from (schedules.md, "Actions").
	scheduleID string
}

func (s sender) actor() store.Actor {
	switch s.kind {
	case protocol.FromOwner:
		return store.OwnerActor(s.id)
	case protocol.FromSession:
		return store.SessionActor(s.id)
	}
	return store.SystemActor
}

// limited says a guard refused the send, and carries what to tell the owner about it. The refusal rolls the
// transaction back, so the notice is written after it, on its own.
type limited struct {
	err *protocol.Error
	// notice is the owner's notice, with an empty text when the guard raises none.
	notice ownerNotice
}

func (l *limited) Error() string { return l.err.Error() }

// send stores one message, or the rows of one project broadcast, for a verified sender. The whole decision runs in
// one transaction, and every write of a transaction holds the store's events lock, so the guards count what the
// transaction then adds to: two sends of one sender cannot both pass a limit that only one fits.
//
// answers names more messages that the reply answers besides the one in reply_to: the owner's one answer to several
// messages of the inbox (postInboxReply). Each moves to replied with the reply's text in the same transaction, so the
// send and every move commit together or not at all.
func (m *Module) send(ctx context.Context, from sender, in protocol.SendBody, answers ...string) (protocol.SendReply, error) {
	body, redacted := Redact(in.Body)
	if len(body) > protocol.MaxMessageBody {
		return protocol.SendReply{}, protocol.NewError(protocol.CodeTooLarge,
			"the body is at most %d bytes, and is %d after credentials are taken out", protocol.MaxMessageBody, len(body))
	}
	var reply protocol.SendReply
	var notes []ownerNotice // owner notices to raise once the transaction is over
	err := m.st.InTx(ctx, func(tx *store.Tx) error {
		var err error
		reply, notes, err = m.sendIn(ctx, tx, from, in, body, answers)
		return err
	})
	var refused *limited
	if errors.As(err, &refused) {
		m.notify(ctx, refused.notice)
		return protocol.SendReply{}, refused.err
	}
	if err != nil {
		return protocol.SendReply{}, err
	}
	for _, n := range notes {
		m.notify(ctx, n)
	}
	reply.Redacted = redacted
	return reply, nil
}

// sendIn is the transaction of a send.
func (m *Module) sendIn(ctx context.Context, tx *store.Tx, from sender, in protocol.SendBody, body string, answers []string) (protocol.SendReply, []ownerNotice, error) {
	if dup, ok, err := m.retried(ctx, tx, from, in.ID); err != nil || ok {
		return dup, nil, err
	}
	parent, err := m.parentOf(ctx, tx, from, in.ReplyTo)
	if err != nil {
		return protocol.SendReply{}, nil, err
	}
	b, err := loadBook(ctx, tx.Queries)
	if err != nil {
		return protocol.SendReply{}, nil, err
	}
	// A bare handle is stored as the handle: address it reads as.
	address := protocol.NormalizeAddress(in.To)
	var t target
	routed := false
	if parent != nil && parent.FromKind == store.FromSystem {
		var r noticeRoute
		if r, routed, err = routeNoticeReply(ctx, tx.Queries, from, *parent, address, body, b.projects); err != nil {
			return protocol.SendReply{}, nil, err
		}
		if routed {
			address, body, t = r.address, r.body, r.target
		}
	}
	if !routed {
		if address == "" {
			if address, err = answerAddress(parent); err != nil {
				return protocol.SendReply{}, nil, err
			}
		}
		if t, err = b.resolve(ctx, tx.Queries, from, address); err != nil {
			return protocol.SendReply{}, nil, err
		}
	}
	if in.ReplyTo != "" && t.broadcast {
		return protocol.SendReply{}, nil, protocol.Invalid("a reply goes to one recipient, not to a project")
	}
	notes, err := m.guard(ctx, tx.Queries, b, from, address, &t)
	if err != nil {
		return protocol.SendReply{}, nil, err
	}

	now := tx.Now().UnixMilli()
	expiry := protocol.DefaultMessageExpiry
	if in.ExpiresInMs > 0 {
		expiry = time.Duration(in.ExpiresInMs) * time.Millisecond
	}
	kind := in.Kind
	if kind == "" {
		kind = protocol.MessageInstruction
		if in.ReplyTo != "" {
			kind = protocol.MessageAnswer
		}
	}
	seq, err := tx.NextSenderSeq(ctx, from.kind, from.id)
	if err != nil {
		return protocol.SendReply{}, nil, err
	}
	base := store.NewMessage{
		ID: in.ID, Address: address, FromKind: from.kind, FromID: from.id, SenderSeq: seq, ReplyTo: in.ReplyTo, Kind: kind,
		Body: body, StaleAt: now + min(protocol.MessageStaleAfter, expiry).Milliseconds(), ExpiresAt: now + expiry.Milliseconds(),
		Actor: from.actor(), ScheduleID: from.scheduleID,
	}
	var stored []store.Message
	switch {
	case t.owner || t.console:
		msg, _, err := tx.CreateMessage(ctx, base)
		if err != nil {
			return protocol.SendReply{}, nil, err
		}
		stored = []store.Message{msg}
	case t.broadcast:
		base.BroadcastID, base.ID = in.ID, ""
		if base.BroadcastID == "" {
			base.BroadcastID = tx.NewID()
		}
		// One row for each recipient, which names the generation it was addressed to; they share the sender's
		// sequence number and the broadcast.
		for _, s := range t.sessions {
			row := base
			row.ToLaneID, row.ToGeneration = s.LaneID, &s.Generation
			msg, _, err := tx.CreateMessage(ctx, row)
			if err != nil {
				return protocol.SendReply{}, nil, err
			}
			stored = append(stored, msg)
		}
	default:
		s := t.sessions[0]
		base.ToLaneID, base.ToGeneration = s.LaneID, &s.Generation
		msg, _, err := tx.CreateMessage(ctx, base)
		if err != nil {
			return protocol.SendReply{}, nil, err
		}
		stored = []store.Message{msg}
	}
	if err := m.attach(ctx, tx, from, in.Attachments, stored); err != nil {
		return protocol.SendReply{}, nil, err
	}
	for _, id := range answers {
		if _, _, err := tx.SettleReplied(ctx, id, body, from.actor()); err != nil {
			return protocol.SendReply{}, nil, err
		}
	}
	reply := replyOf(stored, t.skipped)
	reply.Attached = len(in.Attachments)
	return reply, notes, nil
}

// retried answers a send the console already stored, so that a retry after a lost answer sends once. A message
// ID that another sender used is refused, because the ID is the sender's own.
func (m *Module) retried(ctx context.Context, tx *store.Tx, from sender, id string) (protocol.SendReply, bool, error) {
	if id == "" {
		return protocol.SendReply{}, false, nil
	}
	var stored []store.Message
	switch msg, err := tx.GetMessage(ctx, id); {
	case err == nil:
		stored = []store.Message{msg}
	case errors.Is(err, store.ErrNotFound):
		if stored, err = tx.MessagesByBroadcast(ctx, id); err != nil {
			return protocol.SendReply{}, false, err
		}
	default:
		return protocol.SendReply{}, false, err
	}
	if len(stored) == 0 {
		return protocol.SendReply{}, false, nil
	}
	if stored[0].FromKind != from.kind || stored[0].FromID != from.id {
		return protocol.SendReply{}, false, protocol.Invalid("this message ID is in use")
	}
	reply := replyOf(stored, nil)
	reply.Duplicate = true
	return reply, true, nil
}

// replyOf describes what was stored.
func replyOf(stored []store.Message, skipped []protocol.SkippedRecipient) protocol.SendReply {
	reply := protocol.SendReply{Messages: make([]protocol.SentMessage, 0, len(stored)), Skipped: skipped}
	if len(stored) > 0 {
		reply.ThreadID = stored[0].ThreadID
		if stored[0].BroadcastID != nil {
			reply.BroadcastID = *stored[0].BroadcastID
		}
	}
	for _, s := range stored {
		sent := protocol.SentMessage{ID: s.ID, To: s.Address, State: s.State}
		if s.ToLaneID != nil {
			sent.To, sent.LaneID, sent.ExpiresAt = protocol.AddressLane+*s.ToLaneID, *s.ToLaneID, s.ExpiresAt
		}
		reply.Messages = append(reply.Messages, sent)
	}
	return reply
}

// parentOf reads the message that a reply answers, and checks that the sender is the one it was sent to: a reply
// is the recipient's answer, and moves the message it answers to replied. A reply to the console has the console as
// its recipient, so nobody replies to it.
func (m *Module) parentOf(ctx context.Context, tx *store.Tx, from sender, id string) (*store.Message, error) {
	if id == "" {
		return nil, nil
	}
	parent, err := tx.GetMessage(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, protocol.NewError(protocol.CodeNotFound, "there is no message to reply to with this ID")
	}
	if err != nil {
		return nil, err
	}
	var recipient bool
	switch {
	case parent.ToLaneID != nil:
		recipient = from.kind == protocol.FromSession && from.id == *parent.ToLaneID
	case parent.Address == protocol.AddressOwner:
		recipient = from.kind == protocol.FromOwner
	}
	if !recipient {
		return nil, protocol.NewError(protocol.CodeForbidden, "only the recipient of a message can reply to it")
	}
	return &parent, nil
}

// answerAddress is where a reply with no address goes: back to the sender of the message it answers. A reply to a
// notice of the console goes where routeNoticeReply sends it.
func answerAddress(parent *store.Message) (string, error) {
	switch parent.FromKind {
	case store.FromSession:
		return protocol.AddressLane + parent.FromID, nil
	case store.FromOwner:
		return protocol.AddressOwner, nil
	}
	// System parents are handled by routeNoticeReply before answerAddress is called.
	return "", protocol.Invalid("unknown message sender")
}

// target is the recipients an address names. console is the console itself, which only a session's reply to one of
// its notices reaches.
type target struct {
	owner     bool
	console   bool
	broadcast bool
	project   *store.Project
	sessions  []store.Session
	skipped   []protocol.SkippedRecipient
}

// resolve turns an address into recipients (messaging.md, "Addressing"). An address that names nothing is
// not_found, a name that names two sessions is ambiguous, a session that has ended is lane_ended, and one that has
// no way to take a message is undeliverable.
func (b *book) resolve(ctx context.Context, q *store.Queries, from sender, address string) (target, error) {
	address = protocol.NormalizeAddress(address)
	switch {
	case address == protocol.AddressOwner:
		if from.kind == protocol.FromOwner {
			return target{}, protocol.Invalid("the owner cannot message the owner")
		}
		return target{owner: true}, nil
	case strings.HasPrefix(address, protocol.AddressLane):
		return b.resolveLane(ctx, q, from, strings.TrimPrefix(address, protocol.AddressLane))
	case strings.HasPrefix(address, protocol.AddressHandle):
		return b.resolveHandle(ctx, q, from, strings.TrimPrefix(address, protocol.AddressHandle))
	case strings.HasPrefix(address, protocol.AddressName):
		return b.resolveName(from, address)
	case strings.HasPrefix(address, protocol.AddressCoordinator):
		return b.resolveCoordinator(ctx, q, from, strings.TrimPrefix(address, protocol.AddressCoordinator))
	case strings.HasPrefix(address, protocol.AddressProject):
		return b.resolveProject(ctx, q, from, strings.TrimPrefix(address, protocol.AddressProject))
	}
	if role, project, ok := protocol.SplitRoleAddress(address); ok {
		return b.resolveRole(ctx, q, from, role, project)
	}
	return target{}, protocol.Invalid("%q is not an address", address)
}

func (b *book) resolveLane(ctx context.Context, q *store.Queries, from sender, lane string) (target, error) {
	if lane == from.id {
		return target{}, protocol.Invalid("a session cannot message itself")
	}
	if !protocol.ValidULID(lane) {
		return target{}, protocol.NewError(protocol.CodeNotFound, "lane:%s is no session", lane)
	}
	s, err := q.GetSession(ctx, lane)
	if errors.Is(err, store.ErrNotFound) {
		return target{}, protocol.NewError(protocol.CodeNotFound, "lane:%s is no session", lane)
	}
	if err != nil {
		return target{}, err
	}
	return b.direct(s)
}

// resolveHandle names a session by its handle, live or ended, as resolveLane does by its lane ID (messaging.md,
// "Addressing"): one lookup on sessions_handle.
func (b *book) resolveHandle(ctx context.Context, q *store.Queries, from sender, handle string) (target, error) {
	if protocol.ValidHandle(handle) != nil {
		return target{}, protocol.NewError(protocol.CodeNotFound, "handle:%s is no session", handle)
	}
	s, err := q.GetSessionByHandle(ctx, handle)
	if errors.Is(err, store.ErrNotFound) {
		return target{}, protocol.NewError(protocol.CodeNotFound, "handle:%s is no session", handle)
	}
	if err != nil {
		return target{}, err
	}
	if s.LaneID == from.id {
		return target{}, protocol.Invalid("a session cannot message itself")
	}
	return b.direct(s)
}

// direct checks that one session can take a message.
func (b *book) direct(s store.Session) (target, error) {
	if s.State == store.StateEnded {
		return target{}, protocol.NewError(protocol.CodeLaneEnded, "lane:%s has ended", s.LaneID)
	}
	if r := receivingOf(s); !r.OK {
		return target{}, protocol.NewError(protocol.CodeUndeliverable, "lane:%s cannot receive messages: %s", s.LaneID, r.Why)
	}
	return target{sessions: []store.Session{s}}, nil
}

func (b *book) resolveName(from sender, address string) (target, error) {
	name, machine := b.splitName(strings.TrimPrefix(address, protocol.AddressName))
	var found []store.Session
	collect := func(match func(string) bool) {
		for _, s := range b.sessions {
			if s.LaneID == from.id || !match(title(s)) {
				continue
			}
			if machine == "" || b.machineName(s) == machine {
				found = append(found, s)
			}
		}
	}
	collect(func(t string) bool { return t == name })
	if len(found) == 0 {
		collect(func(t string) bool { return t != "" && strings.EqualFold(t, name) })
	}
	switch len(found) {
	case 0:
		return target{}, protocol.NewError(protocol.CodeNotFound, "no live session is named %q", name)
	case 1:
		return b.direct(found[0])
	}
	options := make([]string, 0, len(found))
	for _, s := range found {
		options = append(options, fmt.Sprintf("name:%s@%s or lane:%s", name, b.machineName(s), s.LaneID))
	}
	return target{}, protocol.NewError(protocol.CodeAmbiguous, "%d live sessions are named %q: use %s", len(found), name, strings.Join(options, "; "))
}

// splitName splits "<name>@<machine>" at its last @ when what follows names a machine, so that a name that holds
// an @ of its own stays whole.
func (b *book) splitName(text string) (name, machine string) {
	if i := strings.LastIndex(text, "@"); i > 0 {
		for _, m := range b.machines {
			if m.RevokedAt == nil && m.Name == text[i+1:] {
				return text[:i], m.Name
			}
		}
	}
	return text, ""
}

// projectNamed finds a project by its slug, or by its ID.
func projectNamed(ctx context.Context, q *store.Queries, name string) (store.Project, error) {
	p, err := q.GetProjectBySlug(ctx, name)
	if errors.Is(err, store.ErrNotFound) && protocol.ValidULID(name) {
		p, err = q.GetProject(ctx, name)
	}
	if errors.Is(err, store.ErrNotFound) || err == nil && p.ArchivedAt != nil {
		return store.Project{}, protocol.NewError(protocol.CodeNotFound, "there is no project %q", name)
	}
	return p, err
}

func (b *book) resolveCoordinator(ctx context.Context, q *store.Queries, from sender, slug string) (target, error) {
	p, err := projectNamed(ctx, q, slug)
	if err != nil {
		return target{}, err
	}
	var found []store.Session
	for _, s := range b.sessions {
		if s.Role == store.RoleCoordinator && s.ProjectID != nil && *s.ProjectID == p.ID && s.LaneID != from.id {
			found = append(found, s)
		}
	}
	switch len(found) {
	case 0:
		if from.id != "" && b.isCoordinatorOf(from.id, p.ID) {
			return target{}, protocol.Invalid("a session cannot message itself")
		}
		return target{}, protocol.NewError(protocol.CodeNotFound, "project %s has no live coordinator", p.Slug)
	case 1:
		return b.direct(found[0])
	}
	if p.CoordinatorLaneID != nil {
		for _, s := range found {
			if s.LaneID == *p.CoordinatorLaneID {
				return b.direct(s)
			}
		}
	}
	return target{}, protocol.NewError(protocol.CodeAmbiguous, "project %s has %d live coordinators", p.Slug, len(found))
}

// resolveRole names a project role's live session (roles.md, "Addresses"): the only one, or the oldest of several.
// A project with no such role, and a role with no live session, are not_found: a message never starts a session.
func (b *book) resolveRole(ctx context.Context, q *store.Queries, from sender, role, slug string) (target, error) {
	p, err := projectNamed(ctx, q, slug)
	if err != nil {
		return target{}, err
	}
	if !slices.ContainsFunc(b.roles, func(r store.Role) bool { return r.ProjectID == p.ID && r.Slug == role }) {
		return target{}, protocol.NewError(protocol.CodeNotFound, "project %s has no role %s", p.Slug, role)
	}
	self := false
	for _, s := range b.sessions { // oldest first
		if s.Role != role || s.ProjectID == nil || *s.ProjectID != p.ID {
			continue
		}
		if s.LaneID == from.id {
			self = true
			continue
		}
		return b.direct(s)
	}
	if self {
		return target{}, protocol.Invalid("a session cannot message itself")
	}
	return target{}, protocol.NewError(protocol.CodeNotFound,
		"the role %s of %s has no live session; a message starts none: the coordinator or the owner launches one", role, p.Slug)
}

func (b *book) isCoordinatorOf(lane, projectID string) bool {
	for _, s := range b.sessions {
		if s.LaneID == lane && s.Role == store.RoleCoordinator && s.ProjectID != nil && *s.ProjectID == projectID {
			return true
		}
	}
	return false
}

// resolveProject names every live session of the project but the sender, in the order they started. A session
// that has no way to take a message is skipped, and named in the answer, so that one session that cannot
// receive does not stop the others from hearing.
func (b *book) resolveProject(ctx context.Context, q *store.Queries, from sender, slug string) (target, error) {
	p, err := projectNamed(ctx, q, slug)
	if err != nil {
		return target{}, err
	}
	t := target{broadcast: true, project: &p}
	for _, s := range b.sessions {
		if s.ProjectID == nil || *s.ProjectID != p.ID || s.LaneID == from.id || s.State == store.StatePending {
			continue
		}
		if r := receivingOf(s); !r.OK {
			t.skipped = append(t.skipped, protocol.SkippedRecipient{LaneID: s.LaneID, Reason: r.Why})
			continue
		}
		t.sessions = append(t.sessions, s)
	}
	if len(t.sessions) == 0 {
		return target{}, protocol.NewError(protocol.CodeNotFound, "project %s has no other live session that can receive a message", p.Slug)
	}
	return t, nil
}
