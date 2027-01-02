package messaging

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Party is one end of a message as the owner reads it.
type Party struct {
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Address  string `json:"address,omitempty"`
	Provider string `json:"provider,omitempty"`
	Machine  string `json:"machine,omitempty"`
	// Ended is true for a session that is no longer live.
	Ended bool `json:"ended,omitempty"`
}

// MessageView is a message as the owner's browser reads it (console-api.md, "Messages"). Times are epoch
// milliseconds.
type MessageView struct {
	Project     string `json:"project,omitempty"`
	Item        string `json:"item,omitempty"`
	ID          string `json:"id"`
	ThreadID    string `json:"thread_id"`
	ReplyTo     string `json:"reply_to,omitempty"`
	BroadcastID string `json:"broadcast_id,omitempty"`
	// ReplyToBroadcastID is the broadcast of the row that this message answers (messaging.md, "Replies, grouped").
	ReplyToBroadcastID string `json:"reply_to_broadcast_id,omitempty"`
	Address            string `json:"address"`
	From               Party  `json:"from"`
	To                 Party  `json:"to"`
	Kind               string `json:"kind"`
	Body               string `json:"body"`
	State              string `json:"state"`
	Reason             string `json:"reason,omitempty"`
	Reply              string `json:"reply,omitempty"`
	DeliveredVia       string `json:"delivered_via,omitempty"`
	CreatedAt          int64  `json:"created_at"`
	StaleAt            int64  `json:"stale_at"`
	ExpiresAt          int64  `json:"expires_at,omitempty"`
	UpdatedAt          int64  `json:"updated_at"`
	// Stale is true for a message that has waited past its stale time without being admitted.
	Stale bool `json:"stale,omitempty"`
	// NeedsAnswer marks an instruction of a coordinator in the owner's inbox that the owner has not answered, for
	// example the approval of a supervised launch.
	NeedsAnswer bool `json:"needs_answer,omitempty"`
	// Unread marks a message of the owner's inbox that the owner has not read.
	Unread bool `json:"unread,omitempty"`
	// Resolution says how the owner closed a message of the inbox without a reply: answered (elsewhere, such as in
	// the session's terminal) or dismissed. It is read from the event that closed it.
	Resolution string `json:"resolution,omitempty"`
	// ApprovalPending marks the request of a launch approval that is still pending: only the approval's decision
	// answers it, so it is not marked or answered with others.
	ApprovalPending bool `json:"approval_pending,omitempty"`
	// Attachments are the files of the message that the console still keeps. The owner's message of a request shows
	// the request's own files.
	Attachments []AttachmentView `json:"attachments,omitempty"`
	// RequestID is the owner request the message carries, answers or settles, and RequestState that request's state
	// now (owner-requests.md): the inbox links an open request's message to its card on the Approvals page.
	RequestID    string `json:"request_id,omitempty"`
	RequestState string `json:"request_state,omitempty"`
	// NoticeReply says where the owner's reply to a notice of the console in the inbox goes (messaging.md, "Replies to
	// notices of the console"). It is left out for any other message.
	NoticeReply *NoticeReplyView `json:"notice_reply,omitempty"`
}

// NoticeReplyView is where the owner's reply to a notice of the console goes: To, the session the console names, or
// Unavailable, why the notice takes no reply, in words the inbox shows.
type NoticeReplyView struct {
	To          *Party `json:"to,omitempty"`
	Unavailable string `json:"unavailable,omitempty"`
	Note        string `json:"note,omitempty"`
}

// AttachmentView is a file of a message as the owner's browser reads it, with the route that serves its bytes.
type AttachmentView struct {
	SourcePath *string `json:"source_path,omitempty"`
	protocol.Attachment
	URL string `json:"url"`
	// ArtifactURL is the route that runs an HTML file in its sandbox (messaging.md, "HTML artifacts").
	ArtifactURL string `json:"artifact_url,omitempty"`
}

func attachmentView(a store.Attachment) AttachmentView {
	v := AttachmentView{SourcePath: a.SourcePath, Attachment: attachmentOf(a), URL: protocol.PathOwnerAttachments + "/" + a.ID}
	if a.MediaType == protocol.MediaHTML {
		v.ArtifactURL = v.URL + protocol.PathArtifactSuffix
	}
	return v
}

// viewer builds views, remembering the sessions it has read.
type viewer struct {
	ctx    context.Context
	q      *store.Queries
	book   *book
	now    int64
	lookup map[string]*store.Session
}

func newViewer(ctx context.Context, q *store.Queries) (*viewer, error) {
	b, err := loadBook(ctx, q)
	if err != nil {
		return nil, err
	}
	return &viewer{ctx: ctx, q: q, book: b, now: q.Now().UnixMilli(), lookup: map[string]*store.Session{}}, nil
}

// session finds a lane, live or ended, or nil when it is gone.
func (v *viewer) session(lane string) (*store.Session, error) {
	if s, ok := v.lookup[lane]; ok {
		return s, nil
	}
	s, err := v.q.GetSession(v.ctx, lane)
	if errors.Is(err, store.ErrNotFound) {
		v.lookup[lane] = nil
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v.lookup[lane] = &s
	return &s, nil
}

func (v *viewer) party(kind, id string) (Party, error) {
	switch kind {
	case store.FromOwner:
		return Party{Kind: kind, ID: id, Name: "owner", Address: protocol.AddressOwner}, nil
	case store.FromSystem:
		return Party{Kind: kind, ID: id, Name: "the console"}, nil
	}
	p := Party{Kind: store.FromSession, ID: id, Address: protocol.AddressLane + id}
	s, err := v.session(id)
	if err != nil || s == nil {
		return p, err
	}
	p.Name, p.Provider, p.Machine, p.Ended = title(*s), s.Provider, v.book.machineName(*s), s.State == store.StateEnded
	if p.Name == "" {
		p.Name = s.Provider + " session"
	}
	if !p.Ended {
		p.Address = v.book.bestAddress(*s)
	}
	return p, nil
}

func (v *viewer) view(m store.Message) (MessageView, error) {
	from, err := v.party(m.FromKind, m.FromID)
	if err != nil {
		return MessageView{}, err
	}
	to := Party{Kind: store.FromOwner, ID: m.Address, Name: "owner", Address: protocol.AddressOwner}
	switch {
	case m.ToLaneID != nil:
		if to, err = v.party(store.FromSession, *m.ToLaneID); err != nil {
			return MessageView{}, err
		}
	case m.Address == protocol.AddressConsole:
		to = Party{Kind: store.FromSystem, ID: store.SystemActor.ID, Name: "the console"}
	}
	out := MessageView{
		ID: m.ID, ThreadID: m.ThreadID, Address: m.Address, From: from, To: to, Kind: m.Kind, Body: m.Body, State: m.State,
		CreatedAt: m.CreatedAt, StaleAt: m.StaleAt, UpdatedAt: m.UpdatedAt,
		Stale: m.ToLaneID != nil && v.now >= m.StaleAt && (m.State == store.MsgQueued || m.State == store.MsgAtWorker || m.State == store.MsgHandedOff),
	}
	lane := m.FromID
	if m.FromKind != store.FromSession && m.ToLaneID != nil {
		lane = *m.ToLaneID
	}
	if m.FromKind == store.FromSession || m.ToLaneID != nil {
		session, err := v.session(lane)
		if err != nil {
			return MessageView{}, err
		}
		if session != nil {
			out.Project = v.book.projectSlug(*session)
		}
	}
	if m.Item != nil {
		out.Project = ""
		if m.ItemProjectID != nil {
			out.Project = v.book.projects[*m.ItemProjectID].Slug
		}
		out.Item = *m.Item
	}
	if m.ToLaneID != nil {
		out.ExpiresAt = m.ExpiresAt
	}
	if m.ReplyTo != nil {
		out.ReplyTo = *m.ReplyTo
	}
	if m.BroadcastID != nil {
		out.BroadcastID = *m.BroadcastID
	}
	if m.Reason != nil {
		out.Reason = *m.Reason
	}
	if m.Reply != nil {
		out.Reply = *m.Reply
	}
	if m.DeliveredVia != nil {
		out.DeliveredVia = *m.DeliveredVia
	}
	if m.RequestID != nil {
		out.RequestID = *m.RequestID
	}
	inbox := m.ToLaneID == nil && m.Address == protocol.AddressOwner
	out.Unread = inbox && m.ReadAt == nil
	if inbox && m.Kind == store.MsgInstruction && m.State == store.MsgAdmitted && m.FromKind == store.FromSession {
		if s, err := v.session(m.FromID); err == nil && s != nil && s.Role == store.RoleCoordinator {
			out.NeedsAnswer = true
		}
	}
	if ownerNoticeOf(m) {
		if out.NoticeReply, err = v.noticeReply(m); err != nil {
			return MessageView{}, err
		}
	}
	return out, nil
}

// noticeReply says where the owner's reply to a notice of the console goes, as a send of it would decide
// (noticeRecipient), or why it takes none. Only a failure of the store is an error.
func (v *viewer) noticeReply(m store.Message) (*NoticeReplyView, error) {
	recipient, err := noticeRecipient(m, v.session, v.book.projects)
	var refusal *protocol.Error
	if errors.As(err, &refusal) {
		return &NoticeReplyView{Unavailable: upperFirst(refusal.Detail.Message) + "."}, nil
	}
	if err != nil {
		return nil, err
	}
	to, err := v.party(store.FromSession, recipient.session.LaneID)
	if err != nil {
		return nil, err
	}
	return &NoticeReplyView{To: &to, Note: recipient.note}, nil
}

// upperFirst gives a sentence its capital.
func upperFirst(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError {
		return s
	}
	return strings.ToUpper(string(r)) + s[size:]
}

func (v *viewer) views(messages []store.Message) ([]MessageView, error) {
	out := make([]MessageView, 0, len(messages))
	for _, m := range messages {
		view, err := v.view(m)
		if err != nil {
			return nil, err
		}
		out = append(out, view)
	}
	if err := v.attach(out); err != nil {
		return nil, err
	}
	if err := v.requestState(out); err != nil {
		return nil, err
	}
	if err := v.repliedBroadcasts(out); err != nil {
		return nil, err
	}
	return out, v.inboxState(out)
}

// repliedBroadcasts adds the broadcast that each answer's parent belongs to: one read for the parents of every view
// that has one, made only when a view has a parent.
func (v *viewer) repliedBroadcasts(views []MessageView) error {
	var parents []string
	for _, view := range views {
		if view.ReplyTo != "" {
			parents = append(parents, view.ReplyTo)
		}
	}
	if len(parents) == 0 {
		return nil
	}
	broadcasts, err := v.q.BroadcastsOfMessages(v.ctx, parents)
	if err != nil {
		return err
	}
	for i := range views {
		views[i].ReplyToBroadcastID = broadcasts[views[i].ReplyTo]
	}
	return nil
}

// requestState adds the state of the request each message carries, and gives the owner's message of a request its
// files and needs_answer while the request waits on the owner, whoever sent it. It is one read for the requests and
// one for their files, made only when a view carries a request.
func (v *viewer) requestState(views []MessageView) error {
	var ids, toOwner []string
	for _, view := range views {
		if view.RequestID == "" {
			continue
		}
		ids = append(ids, view.RequestID)
		if view.To.Kind == store.FromOwner && view.Kind == store.MsgInstruction && view.From.Kind == store.FromSession {
			toOwner = append(toOwner, view.RequestID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	states, err := v.q.RequestStates(v.ctx, ids)
	if err != nil {
		return err
	}
	files, err := v.q.RequestFiles(v.ctx, toOwner)
	if err != nil {
		return err
	}
	for i := range views {
		view := &views[i]
		if view.RequestID == "" {
			continue
		}
		view.RequestState = states[view.RequestID]
		if view.To.Kind != store.FromOwner || view.Kind != store.MsgInstruction || view.From.Kind != store.FromSession {
			continue
		}
		view.NeedsAnswer = view.State == store.MsgAdmitted && view.RequestState == store.RequestAtOwner
		if len(view.Attachments) == 0 {
			for _, a := range files[view.RequestID] {
				view.Attachments = append(view.Attachments, attachmentView(a))
			}
		}
	}
	return nil
}

// inboxState adds what the inbox shows of a session's message to the owner beyond its row: how the owner closed it
// without a reply (a replied message with no reply text), and whether it asks for a pending approval (an admitted
// instruction). Each is one read for all the views, made only when a view can need it, and neither writes.
func (v *viewer) inboxState(views []MessageView) error {
	var closed, open []string
	for _, view := range views {
		if view.To.Kind != store.FromOwner || view.From.Kind != store.FromSession {
			continue
		}
		switch {
		case view.State == store.MsgReplied && view.Reply == "":
			closed = append(closed, view.ID)
		case view.State == store.MsgAdmitted && view.Kind == store.MsgInstruction:
			open = append(open, view.ID)
		}
	}
	if len(closed) == 0 && len(open) == 0 {
		return nil
	}
	resolutions, err := v.q.InboxResolutions(v.ctx, closed)
	if err != nil {
		return err
	}
	pending, err := v.q.PendingApprovals(v.ctx, open)
	if err != nil {
		return err
	}
	for i := range views {
		views[i].Resolution, views[i].ApprovalPending = resolutions[views[i].ID], pending[views[i].ID]
	}
	return nil
}

// attach adds the files of each message to its view.
func (v *viewer) attach(views []MessageView) error {
	ids := make([]string, 0, len(views))
	for _, view := range views {
		ids = append(ids, view.ID)
	}
	attached, err := v.q.MessageAttachments(v.ctx, ids)
	if err != nil {
		return err
	}
	for i := range views {
		for _, a := range attached[views[i].ID] {
			views[i].Attachments = append(views[i].Attachments, attachmentView(a))
		}
	}
	return nil
}

func (m *Module) getMessage(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	msg, err := m.st.GetMessage(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	v, err := newViewer(r.Context(), m.st.Queries)
	if err != nil {
		return err
	}
	views, err := v.views([]store.Message{msg})
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, views[0])
	return nil
}

// getInbox answers the owner's inbox, newest first, as the filter of the query keeps it: with the number of
// instructions still waiting for an answer and of messages the owner has not read (the badge of the inbox), and the
// cursor of the next page when this one is full.
func (m *Module) getInbox(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	limit, err := intParam(r, "limit")
	if err != nil {
		return err
	}
	filter, err := m.filterOf(r)
	if err != nil {
		return err
	}
	after, err := cursorParam(r)
	if err != nil {
		return err
	}
	messages, err := m.st.ListInboxFiltered(r.Context(), filter, int(limit), after)
	if err != nil {
		return err
	}
	awaiting, err := m.st.CountInboxAwaiting(r.Context())
	if err != nil {
		return err
	}
	unread, err := m.st.CountInboxUnread(r.Context())
	if err != nil {
		return err
	}
	v, err := newViewer(r.Context(), m.st.Queries)
	if err != nil {
		return err
	}
	views, err := v.views(messages)
	if err != nil {
		return err
	}
	answer := map[string]any{"messages": views, "awaiting": awaiting, "unread": unread}
	if n := len(messages); n > 0 && n == pageSize(limit) {
		answer["next"] = cursorOf(messages[n-1].CreatedAt, messages[n-1].ID)
	}
	protocol.WriteJSON(w, http.StatusOK, answer)
	return nil
}

// postInboxRead marks messages of the inbox read: {"ids": [...]} or {"all": true}. It answers how many it marked
// and how many are left unread.
func (m *Module) postInboxRead(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	var in struct {
		IDs []string `json:"ids"`
		All bool     `json:"all"`
	}
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	if len(in.IDs) > 1000 {
		return protocol.Invalid("at most 1000 ids at once")
	}
	marked, err := m.st.MarkInboxRead(r.Context(), in.IDs, in.All)
	if err != nil {
		return err
	}
	unread, err := m.st.CountInboxUnread(r.Context())
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"marked": marked, "unread": unread})
	return nil
}

// filterOf reads the filter of the inbox and the threads: project (an ID or a slug), lane, and unread=1.
func (m *Module) filterOf(r *http.Request) (store.MessageFilter, error) {
	q := r.URL.Query()
	if err := protocol.CheckRequestItem(q.Get("item")); err != nil {
		return store.MessageFilter{}, err
	}
	f := store.MessageFilter{Item: q.Get("item"), LaneID: q.Get("lane"), Unread: q.Get("unread") == "1" || q.Get("unread") == "true"}
	if f.LaneID != "" && !protocol.ValidULID(f.LaneID) {
		return f, protocol.Invalid("lane is a lane ID")
	}
	if name := q.Get("project"); name != "" {
		p, err := projectNamed(r.Context(), m.st.Queries, name)
		if err != nil {
			return f, err
		}
		f.ProjectID, f.ProjectSlug = p.ID, p.Slug
	}
	return f, nil
}

// cursorOf is the cursor of a page's last item: its time and its ID.
func cursorOf(at int64, id string) string { return strconv.FormatInt(at, 10) + "." + id }

// cursorParam reads the cursor of the query, the zero cursor when there is none.
func cursorParam(r *http.Request) (store.Cursor, error) {
	raw := r.URL.Query().Get("cursor")
	if raw == "" {
		return store.Cursor{}, nil
	}
	at, id, ok := strings.Cut(raw, ".")
	n, err := strconv.ParseInt(at, 10, 64)
	if !ok || err != nil || n < 0 || id == "" || len(id) > 64 {
		return store.Cursor{}, protocol.Invalid("cursor is the next of an earlier answer")
	}
	return store.Cursor{At: n, ID: id}, nil
}

// pageSize is the size of a page that a limit asks for, as the store clamps it.
func pageSize(limit int64) int {
	switch {
	case limit <= 0:
		return 100
	case limit > 1000:
		return 1000
	}
	return int(limit)
}

// ThreadView is one thread in a list.
type ThreadView struct {
	ThreadID  string `json:"thread_id"`
	Messages  int    `json:"messages"`
	Open      int    `json:"open"`
	Awaiting  int    `json:"awaiting"`
	Unread    int    `json:"unread"`
	CreatedAt int64  `json:"created_at"`
	LastAt    int64  `json:"last_at"`
	// Root is the first message of the thread, with its body cut to a preview.
	Root *MessageView `json:"root,omitempty"`
}

// previewRunes is how much of the first message a thread list shows.
const previewRunes = 200

func (m *Module) getThreads(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	limit, err := intParam(r, "limit")
	if err != nil {
		return err
	}
	before, err := intParam(r, "before")
	if err != nil {
		return err
	}
	filter, err := m.filterOf(r)
	if err != nil {
		return err
	}
	after, err := cursorParam(r)
	if err != nil {
		return err
	}
	if after.At == 0 {
		after.At = before
	}
	threads, err := m.st.ListThreadsFiltered(r.Context(), filter, int(limit), after)
	if err != nil {
		return err
	}
	v, err := newViewer(r.Context(), m.st.Queries)
	if err != nil {
		return err
	}
	out := make([]ThreadView, 0, len(threads))
	roots := make([]store.Message, 0, len(threads))
	for _, t := range threads {
		out = append(out, ThreadView{ThreadID: t.ThreadID, Messages: t.Messages, Open: t.Open, Awaiting: t.Awaiting, Unread: t.Unread, CreatedAt: t.CreatedAt, LastAt: t.LastAt})
		switch root, err := m.st.GetMessage(r.Context(), t.ThreadID); {
		case err == nil:
			roots = append(roots, root)
		case !errors.Is(err, store.ErrNotFound):
			return err
		}
	}
	// The roots are viewed together, so their files and their inbox state are one read each for the page.
	views, err := v.views(roots)
	if err != nil {
		return err
	}
	byThread := make(map[string]MessageView, len(views))
	for _, view := range views {
		byThread[view.ID] = view
	}
	for i := range out {
		if view, ok := byThread[out[i].ThreadID]; ok {
			view.Body = preview(view.Body)
			view.Reply = ""
			out[i].Root = &view
		}
	}
	answer := map[string]any{"threads": out}
	if n := len(threads); n > 0 && n == pageSize(limit) {
		answer["next"] = cursorOf(threads[n-1].LastAt, threads[n-1].ThreadID)
	}
	protocol.WriteJSON(w, http.StatusOK, answer)
	return nil
}

func (m *Module) getThread(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	id := r.PathValue("id")
	messages, err := m.st.ListThread(r.Context(), id)
	if err != nil {
		return err
	}
	if len(messages) == 0 {
		return store.ErrNotFound
	}
	v, err := newViewer(r.Context(), m.st.Queries)
	if err != nil {
		return err
	}
	views, err := v.views(messages)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"thread_id": id, "messages": views})
	return nil
}

// preview cuts a body to previewRunes characters.
func preview(body string) string {
	if utf8.RuneCountInString(body) <= previewRunes {
		return body
	}
	runes := []rune(body)
	return string(runes[:previewRunes]) + "..."
}

// intParam reads a non-negative integer query parameter, 0 when it is absent.
func intParam(r *http.Request, name string) (int64, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0, protocol.Invalid("%s is a non-negative number", name)
	}
	return n, nil
}
