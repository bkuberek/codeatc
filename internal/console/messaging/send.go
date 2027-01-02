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
	// viaMachine says the send came through a machine's route. For the owner, that is a caller at a shell that atcd
	// took for the owner, which an agent can pass for (security.md, "Local socket"), so a project message from it
	// is limited as a broadcast (messaging.md, "Why browser only").
	viaMachine bool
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
	var prepared *noteDelivery
	if in.IncludeNotes && from.kind == protocol.FromOwner && !from.viaMachine && from.scheduleID == "" && in.ReplyTo != "" {
		parent, err := m.st.GetMessage(ctx, in.ReplyTo)
		if err != nil {
			return protocol.SendReply{}, err
		}
		if parent.FromKind == store.FromSession {
			drafts, err := m.st.ReplyAnnotationDrafts(ctx, parent, parent.FromID)
			if err != nil {
				return protocol.SendReply{}, err
			}
			prepared, err = m.prepareNotes(ctx, drafts, protocol.MaxAttachments-len(in.Attachments))
			if err != nil {
				return protocol.SendReply{}, err
			}
		}
	}
	var reply protocol.SendReply
	var generated []string
	var notes []ownerNotice // owner notices to raise once the transaction is over
	err := m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		reply, notes, err = m.sendIn(ctx, tx, from, in, body, redacted, answers, &generated, prepared)
		return err
	})
	if err != nil {
		for _, id := range generated {
			m.files.remove(id)
		}
	}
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

// sendIn is the transaction of a send. body is the redacted body, and redacted says the redaction changed it.
func (m *Module) sendIn(ctx context.Context, tx *store.Tx, from sender, in protocol.SendBody, body string, redacted bool, answers []string, generated *[]string, prepared *noteDelivery) (protocol.SendReply, []ownerNotice, error) {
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

	var drafts []store.Annotation
	if from.kind == protocol.FromOwner && !from.viaMachine && from.scheduleID == "" && parent != nil && parent.FromKind == store.FromSession && len(t.sessions) == 1 && t.sessions[0].LaneID == parent.FromID {
		var files []string
		body, files, drafts, err = m.noteFiles(ctx, tx, prepared, body, generated)
		if err != nil {
			return protocol.SendReply{}, nil, err
		}
		in.Attachments = append(in.Attachments, files...)
	}
	base, err := outgoing(ctx, tx, from, in, body)
	if err != nil {
		return protocol.SendReply{}, nil, err
	}
	base.Address = address
	if from.kind != store.FromSession && t.project != nil {
		base.ItemProjectID = t.project.ID
	}
	var stored []store.Message
	if t.owner || t.console {
		msg, _, err := tx.CreateMessage(ctx, base)
		if err != nil {
			return protocol.SendReply{}, nil, err
		}
		stored = []store.Message{msg}
	} else {
		if t.broadcast {
			base.BroadcastID, base.ID = in.ID, ""
			if base.BroadcastID == "" {
				base.BroadcastID = tx.NewID()
			}
		}
		if stored, err = createRows(ctx, tx, base, t.sessions, false); err != nil {
			return protocol.SendReply{}, nil, err
		}
	}
	if err := m.attach(ctx, tx, from, in.Attachments, stored); err != nil {
		return protocol.SendReply{}, nil, err
	}
	if len(drafts) > 0 {
		if err := tx.SendAnnotations(ctx, drafts, stored[0].ID, from.id); err != nil {
			return protocol.SendReply{}, nil, err
		}
	}
	for _, id := range answers {
		if _, _, err := tx.SettleReplied(ctx, id, body, from.actor()); err != nil {
			return protocol.SendReply{}, nil, err
		}
	}
	if t.broadcast && limitedAsBroadcast(from) {
		sent := protocol.BroadcastSent{
			Select: protocol.BroadcastSelectRecord{ProjectID: t.project.ID, Project: t.project.Slug}, Skipped: b.broadcastSkipped(t.skipped),
			Kind: base.Kind, BodyBytes: len(body), Attached: len(in.Attachments), Redacted: redacted, ExpiresAt: base.ExpiresAt,
		}
		if t.stream != nil {
			sent.Select.StreamID, sent.Select.Stream = t.stream.ID, t.stream.Slug
		}
		if err := appendBroadcastSent(ctx, tx, from, base.BroadcastID, sent, stored); err != nil {
			return protocol.SendReply{}, nil, err
		}
	}
	reply := replyOf(stored, t.skipped)
	reply.Attached = len(in.Attachments)
	return reply, notes, nil
}

// outgoing is the message a send stores, before its recipient: the sender's next sequence number, the kind (an
// answer for a reply, an instruction otherwise), the lifetime and the redacted body. Every row of a send, to one
// session or many, starts from it.
func outgoing(ctx context.Context, tx *store.Tx, from sender, in protocol.SendBody, body string) (store.NewMessage, error) {
	seq, err := tx.NextSenderSeq(ctx, from.kind, from.id)
	if err != nil {
		return store.NewMessage{}, err
	}
	kind := in.Kind
	if kind == "" {
		kind = protocol.MessageInstruction
		if in.ReplyTo != "" {
			kind = protocol.MessageAnswer
		}
	}
	if from.session != nil {
		current, err := tx.GetSession(ctx, from.id)
		if err != nil {
			return store.NewMessage{}, err
		}
		from.session = &current
	}
	item := in.Item
	if item == "" && from.session != nil && from.session.Role != store.RoleCoordinator && from.session.HasCurrentProgress() && from.session.IssueRef != nil {
		item = *from.session.IssueRef
	}
	stale, expires := lifetime(tx.Now().UnixMilli(), in.ExpiresInMs)
	return store.NewMessage{
		Item: item, ID: in.ID, FromKind: from.kind, FromID: from.id, SenderSeq: seq, ReplyTo: in.ReplyTo, Kind: kind,
		Body: body, StaleAt: stale, ExpiresAt: expires, Actor: from.actor(), ScheduleID: from.scheduleID,
	}, nil
}

// createRows stores the message for each session, in order: one row to a lane at the generation the session has now,
// with an ID and a thread of its own unless base names an ID (a send to one session). The rows share the sender's
// sequence number and the broadcast. A row's address is base's, or its lane's when toLane is set.
func createRows(ctx context.Context, tx *store.Tx, base store.NewMessage, sessions []store.Session, toLane bool) ([]store.Message, error) {
	stored := make([]store.Message, 0, len(sessions))
	for _, s := range sessions {
		row := base
		if toLane {
			row.Address = protocol.AddressLane + s.LaneID
		}
		row.ToLaneID, row.ToGeneration = s.LaneID, &s.Generation
		msg, _, err := tx.CreateMessage(ctx, row)
		if err != nil {
			return nil, err
		}
		stored = append(stored, msg)
	}
	return stored, nil
}

// lifetime is the stale time and the expiry of a message sent at now (epoch milliseconds): it waits at most
// expiresInMs, 24 hours when that is 0, and is flagged stale after ten minutes or its expiry, whichever is first.
func lifetime(now, expiresInMs int64) (stale, expires int64) {
	expiry := protocol.DefaultMessageExpiry
	if expiresInMs > 0 {
		expiry = time.Duration(expiresInMs) * time.Millisecond
	}
	return now + min(protocol.MessageStaleAfter, expiry).Milliseconds(), now + expiry.Milliseconds()
}

// retried answers a send the console already stored, so that a retry after a lost answer sends once. A message
// ID that another sender used is refused, because the ID is the sender's own.
func (m *Module) retried(ctx context.Context, tx *store.Tx, from sender, id string) (protocol.SendReply, bool, error) {
	if id == "" {
		return protocol.SendReply{}, false, nil
	}
	var stored []store.Message
	var skipped []protocol.SkippedRecipient
	switch msg, err := tx.GetMessage(ctx, id); {
	case err == nil:
		stored = []store.Message{msg}
	case errors.Is(err, store.ErrNotFound):
		if stored, err = tx.MessagesByBroadcast(ctx, id); err != nil {
			return protocol.SendReply{}, false, err
		}
		if stored, skipped, err = inRecordedOrder(ctx, tx, id, stored); err != nil {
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
	reply := replyOf(stored, skipped)
	reply.Duplicate = true
	return reply, true, nil
}

// inRecordedOrder gives the rows of a broadcast the order of its event, when it has one (an owner's project message
// through a machine's route has), and the sessions the event says it skipped, so that a retry answers as the first
// answer did. A session's project message has no event: its rows stay as the store reads them, and it names no
// skipped session.
func inRecordedOrder(ctx context.Context, tx *store.Tx, id string, rows []store.Message) ([]store.Message, []protocol.SkippedRecipient, error) {
	if len(rows) == 0 {
		return rows, nil, nil
	}
	event, err := tx.EventOfSubject(ctx, protocol.EventMessageBroadcastSent, store.Subject{Kind: store.SubjectMessage, ID: id})
	if errors.Is(err, store.ErrNotFound) {
		return rows, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	sent, err := sentOf(event)
	if err != nil {
		return nil, nil, err
	}
	inEventOrder(rows, sent)
	var skipped []protocol.SkippedRecipient
	for _, s := range sent.Skipped {
		skipped = append(skipped, protocol.SkippedRecipient{LaneID: s.LaneID, Reason: s.Reason})
	}
	return rows, skipped, nil
}

// replyOf describes what was stored.
func replyOf(stored []store.Message, skipped []protocol.SkippedRecipient) protocol.SendReply {
	reply := protocol.SendReply{Messages: sentMessages(stored), Skipped: skipped}
	if len(stored) > 0 {
		reply.ThreadID = stored[0].ThreadID
		if stored[0].BroadcastID != nil {
			reply.BroadcastID = *stored[0].BroadcastID
		}
	}
	return reply
}

// sentMessages describes stored rows as a send's answer lists them.
func sentMessages(stored []store.Message) []protocol.SentMessage {
	out := make([]protocol.SentMessage, 0, len(stored))
	for _, s := range stored {
		sent := protocol.SentMessage{ID: s.ID, To: s.Address, State: s.State}
		if s.ToLaneID != nil {
			sent.To, sent.LaneID, sent.ExpiresAt = protocol.AddressLane+*s.ToLaneID, *s.ToLaneID, s.ExpiresAt
		}
		out = append(out, sent)
	}
	return out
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
	// stream narrows a project: address to the sessions of one of its streams.
	stream   *store.Stream
	sessions []store.Session
	skipped  []protocol.SkippedRecipient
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

// resolveCoordinator names a project's live coordinator, or with coordinator:<project>/<stream> the stream's: its own
// live coordinator, else the project's (messaging.md, "Addressing"). A stream's coordinator is never the project's.
func (b *book) resolveCoordinator(ctx context.Context, q *store.Queries, from sender, value string) (target, error) {
	slug, streamSlug, scoped := protocol.SplitStreamTarget(value)
	p, err := projectNamed(ctx, q, slug)
	if err != nil {
		return target{}, err
	}
	if scoped {
		stream, err := streamNamed(ctx, q, p, streamSlug)
		if err != nil {
			return target{}, err
		}
		// As with the project's address, the coordinator the stream names is the recipient when several are live,
		// so when it is the sender, the message is to itself, however many coordinators are live.
		if from.id != "" && stream.CoordinatorLaneID != nil && *stream.CoordinatorLaneID == from.id && b.isCoordinatorOfStream(from.id, p, stream.ID) {
			return target{}, protocol.Invalid("a session cannot message itself")
		}
		if stream.CoordinatorLaneID != nil && *stream.CoordinatorLaneID != from.id {
			for _, s := range b.sessions {
				if s.LaneID == *stream.CoordinatorLaneID {
					return b.direct(s)
				}
			}
		}
		if found := b.liveCoordinators(p, stream.ID, from.id); len(found) > 0 {
			if s, ok := namedCoordinator(found, stream.CoordinatorLaneID); ok {
				return b.direct(s)
			}
			return target{}, protocol.NewError(protocol.CodeAmbiguous, "stream %s of %s has %d live coordinators", stream.Slug, p.Slug, len(found))
		}
	}
	found := b.liveCoordinators(p, "", from.id)
	// The coordinator the project names is the recipient when several are live, so when it is the sender, the
	// message is to itself.
	if len(found) > 0 && from.id != "" && p.CoordinatorLaneID != nil && *p.CoordinatorLaneID == from.id && b.isCoordinatorOf(from.id, p) {
		return target{}, protocol.Invalid("a session cannot message itself")
	}
	switch len(found) {
	case 0:
		if from.id != "" && b.isCoordinatorOf(from.id, p) {
			return target{}, protocol.Invalid("a session cannot message itself")
		}
		return target{}, protocol.NewError(protocol.CodeNotFound, "project %s has no live coordinator", p.Slug)
	}
	if s, ok := namedCoordinator(found, p.CoordinatorLaneID); ok {
		return b.direct(s)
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

// isCoordinatorOf says the lane is a live coordinator of the project p itself, not of one of its streams.
func (b *book) isCoordinatorOf(lane string, p store.Project) bool {
	for _, s := range b.sessions {
		if s.LaneID == lane && s.Role == store.RoleCoordinator && s.ProjectID != nil && *s.ProjectID == p.ID && s.CoordinatedStream(p) == "" {
			return true
		}
	}
	return false
}

// isCoordinatorOfStream says the lane is a live coordinator of the project p's stream streamID.
func (b *book) isCoordinatorOfStream(lane string, p store.Project, streamID string) bool {
	for _, s := range b.sessions {
		if s.LaneID == lane && s.CoordinatedStream(p) == streamID {
			return true
		}
	}
	return false
}

// resolveProject names every live session of the project but the sender, in the order they started. A session
// that has no way to take a message is skipped, and named in the answer, so that one session that cannot
// receive does not stop the others from hearing.
func (b *book) resolveProject(ctx context.Context, q *store.Queries, from sender, value string) (target, error) {
	slug, streamSlug, scoped := protocol.SplitStreamTarget(value)
	p, err := projectNamed(ctx, q, slug)
	if err != nil {
		return target{}, err
	}
	t := target{broadcast: true, project: &p}
	if scoped {
		stream, err := streamNamed(ctx, q, p, streamSlug)
		if err != nil {
			return target{}, err
		}
		t.stream = &stream
	}
	for _, s := range b.sessions {
		if s.ProjectID == nil || *s.ProjectID != p.ID || s.LaneID == from.id || s.State == store.StatePending ||
			t.stream != nil && (s.StreamID == nil || *s.StreamID != t.stream.ID) {
			continue
		}
		if r := receivingOf(s); !r.OK {
			t.skipped = append(t.skipped, protocol.SkippedRecipient{LaneID: s.LaneID, Reason: r.Why})
			continue
		}
		t.sessions = append(t.sessions, s)
	}
	if len(t.sessions) == 0 {
		if t.stream != nil {
			return target{}, protocol.NewError(protocol.CodeNotFound, "stream %s of %s has no other live session that can receive a message", t.stream.Slug, p.Slug)
		}
		return target{}, protocol.NewError(protocol.CodeNotFound, "project %s has no other live session that can receive a message", p.Slug)
	}
	return t, nil
}

// streamNamed finds a stream of the project by its slug or ID; one the project lacks is not_found.
func streamNamed(ctx context.Context, q *store.Queries, p store.Project, name string) (store.Stream, error) {
	if name == "" {
		return store.Stream{}, protocol.NewError(protocol.CodeNotFound, "project %s has no stream \"\": an address with a / names a stream", p.Slug)
	}
	s, err := q.FindStream(ctx, p.ID, name)
	if errors.Is(err, store.ErrNotFound) {
		return store.Stream{}, protocol.NewError(protocol.CodeNotFound, "project %s has no stream %q", p.Slug, name)
	}
	return s, err
}
