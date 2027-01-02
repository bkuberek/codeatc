// Package messaging is the console's message routing (messaging.md): it takes a send from a session or the owner,
// resolves the address, applies the guards, takes credentials out of the body, stores one message for each
// recipient, and answers the owner's questions about them: the inbox, the threads, the directory of addresses.
// It is a console.Module. The console core imports nothing of it; cmd/atc-tower lists it.
//
// What it stores reaches the recipient's machine through desired state (the core builds the messages item from
// what the store holds, and this module adds the sender's address to each item), and what atcd reports comes back
// as message.report events, which the core applies. This package only decides who gets a message and whether it
// may be sent.
package messaging

import (
	"context"
	"errors"
	"image"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// DefaultReleaseEvery is how often the module looks for messages that a project's hourly limit held back and
// that the passing of time has freed.
const DefaultReleaseEvery = 30 * time.Second

// Module is the messaging feature of the console.
type Module struct {
	releaseEvery time.Duration
	sweepEvery   time.Duration
	files        files
	renders      chan struct{}
	decodeImage  func(io.Reader) (image.Image, string, error)

	st    *store.Store
	log   *slog.Logger
	hub   *console.Hub
	owner string
	now   func() time.Time

	mu      sync.Mutex
	noticed map[string]time.Time
}

// Option adjusts a Module.
type Option func(*Module)

// WithReleaseEvery sets how often held messages are looked for. The default is DefaultReleaseEvery.
func WithReleaseEvery(d time.Duration) Option { return func(m *Module) { m.releaseEvery = d } }

// WithAttachmentSweepEvery sets how often the files whose time is up are deleted. The default is
// DefaultAttachmentSweepEvery; 0 turns the job off, for tests that call SweepAttachments.
func WithAttachmentSweepEvery(d time.Duration) Option { return func(m *Module) { m.sweepEvery = d } }

// New returns the module.
func New(opts ...Option) *Module {
	m := &Module{renders: make(chan struct{}, 2), releaseEvery: DefaultReleaseEvery, sweepEvery: DefaultAttachmentSweepEvery, noticed: map[string]time.Time{}}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

var (
	_ console.Module             = (*Module)(nil)
	_ console.DesiredContributor = (*Module)(nil)
)

// Register adds the module's routes, and starts the job that releases held messages until the console closes.
func (m *Module) Register(r *console.Routes) error {
	m.st, m.log, m.hub, m.owner, m.now = r.Store(), r.Logger(), r.Hub(), r.Config().OwnerLogin, r.Store().Now
	if dir := r.Config().DataDir; dir != "" {
		m.files = files{dir: filepath.Join(dir, "attachments")}
	}

	r.Machine(protocol.PatternSendMessage, m.postSend)
	r.Machine(protocol.PatternDirectory, m.getDirectory, console.EpochHeader())

	r.Owner("POST "+protocol.PathOwnerMessages, m.postOwnerSend)
	r.Owner("GET "+protocol.PathOwnerMessages+"/{id}", m.getMessage)
	r.Owner("GET "+protocol.PathInbox, m.getInbox)
	r.Owner("GET "+protocol.PathThreads, m.getThreads)
	r.Owner("GET "+protocol.PathThreads+"/{id}", m.getThread)
	r.Owner("GET "+protocol.PathOwnerDirectory, m.getOwnerDirectory)
	r.Owner("POST "+protocol.PathInboxRead, m.postInboxRead)
	r.Owner("POST "+protocol.PathInboxMark, m.postInboxMark)
	r.Owner("POST "+protocol.PathInboxReply, m.postInboxReply)
	r.Owner("GET "+protocol.PathSessionMessages, m.getConversation)
	r.Owner("POST "+protocol.PathSessionDigest, m.postDeliverNow)

	// The owner's broadcasts are the browser's alone: no machine route, and nothing of atcd, carries them.
	r.Owner("POST "+protocol.PathBroadcastPreview, m.postBroadcastPreview)
	r.Owner("POST "+protocol.PathBroadcasts, m.postBroadcast)
	r.Owner("GET "+protocol.PathBroadcasts, m.getBroadcasts)
	r.Owner("GET "+protocol.PathBroadcasts+"/{id}", m.getBroadcast)

	r.Machine(protocol.PatternUploadAttachments, m.postMachineAttachments, console.EpochHeader(), console.Streaming())
	r.Machine(protocol.PatternDownloadAttachment, m.getMachineAttachment, console.EpochHeader(), console.Streaming())
	r.Owner("POST "+protocol.PathOwnerAttachments, m.postOwnerAttachments, console.Streaming())
	r.Owner("GET "+protocol.PathOwnerAttachments+"/{id}", m.getOwnerAttachment, console.Streaming())
	r.Owner("GET "+protocol.PathOwnerAttachments+"/{id}"+protocol.PathArtifactSuffix, m.getArtifact, console.Streaming())

	r.Owner("GET /v1/attachments/{id}/notes", m.getNotes)
	r.Owner("POST /v1/attachments/{id}/notes", m.saveNote)
	r.Owner("PUT /v1/attachments/{id}/notes/{note_id}", m.saveNote)
	r.Owner("DELETE /v1/attachments/{id}/notes/{note_id}", m.deleteNote)

	r.Go(m.releaseLoop)
	r.Go(m.sweepLoop)
	return nil
}

// postSend is the route atcd forwards a send to. It carries the identity atcd found for the caller, which the
// console checks against its own rows: a session sends only as a live lane of the machine that forwards it.
func (m *Module) postSend(w http.ResponseWriter, r *http.Request, machine store.Machine) error {
	var req protocol.SendRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		return err
	}
	if refusal := req.Refusal(); refusal != nil {
		return refusal
	}
	if err := req.Validate(); err != nil {
		return protocol.Invalid("%s", err)
	}
	if req.Epoch != machine.Epoch {
		return store.ErrStaleEpoch
	}
	from, err := m.senderOf(r.Context(), machine, req.From)
	if err != nil {
		return err
	}
	return m.answer(r.Context(), w, from, req.SendBody)
}

// senderOf checks the identity a daemon names.
func (m *Module) senderOf(ctx context.Context, machine store.Machine, from protocol.SendFrom) (sender, error) {
	if from.Kind == protocol.FromOwner {
		return sender{kind: protocol.FromOwner, id: m.owner, viaMachine: true}, nil
	}
	s, err := m.st.GetSession(ctx, from.LaneID)
	switch {
	case errors.Is(err, store.ErrNotFound), err == nil && s.MachineID != machine.ID:
		return sender{}, protocol.NewError(protocol.CodeForbidden, "lane:%s is not a session of this machine", from.LaneID)
	case err != nil:
		return sender{}, err
	case s.State == store.StateEnded:
		return sender{}, protocol.NewError(protocol.CodeLaneEnded, "lane:%s has ended, and cannot send", from.LaneID)
	}
	return sender{kind: protocol.FromSession, id: s.LaneID, session: &s}, nil
}

// postOwnerSend is the browser's send: the owner, from the console's UI.
func (m *Module) postOwnerSend(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	var in protocol.SendBody
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	if refusal := in.Refusal(); refusal != nil {
		return refusal
	}
	return m.answer(r.Context(), w, sender{kind: protocol.FromOwner, id: m.owner}, in)
}

// answer sends and writes the answer. It pokes the watch streams, so a machine hears of its new message at once.
func (m *Module) answer(ctx context.Context, w http.ResponseWriter, from sender, in protocol.SendBody) error {
	reply, err := m.send(ctx, from, in)
	if err != nil {
		return err
	}
	if !reply.Duplicate {
		m.hub.Poke()
	}
	status := http.StatusCreated
	if reply.Duplicate {
		status = http.StatusOK
	}
	protocol.WriteJSON(w, status, reply)
	return nil
}

func (m *Module) getDirectory(w http.ResponseWriter, r *http.Request, _ store.Machine) error {
	d, err := m.directory(r.Context())
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, d)
	return nil
}

func (m *Module) getOwnerDirectory(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	d, err := m.directory(r.Context())
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, d)
	return nil
}

// directory is the directory with each session's context use, which a coordinator reads to compact a worker.
func (m *Module) directory(ctx context.Context) (protocol.Directory, error) {
	b, err := loadBook(ctx, m.st.Queries)
	if err != nil {
		return protocol.Directory{}, err
	}
	// Only the directory lists streams, so a send does not read them.
	if b.streams, err = m.st.ListStreams(ctx, liveProjectIDs(b)...); err != nil {
		return protocol.Directory{}, err
	}
	d := b.directory()
	lanes := make([]string, len(d.Sessions))
	for i, s := range d.Sessions {
		lanes[i] = s.LaneID
	}
	if err := escalatedHandles(ctx, m.st.Queries, d.Sessions); err != nil {
		return protocol.Directory{}, err
	}
	use, err := m.st.LatestContextUse(ctx, lanes)
	if err != nil {
		return protocol.Directory{}, err
	}
	for i := range d.Sessions {
		if u, ok := use[d.Sessions[i].LaneID]; ok {
			d.Sessions[i].ContextPct, d.Sessions[i].ContextUsedTokens = u.Pct, u.UsedTokens
		}
	}
	return d, nil
}

// Desired gives each message of a machine's desired state the address of its sender, which the wrapper line of
// messaging.md, "What the recipient sees", names ("from coordinator:ropeshift"), and the files it carries, which
// atcd fetches before it delivers. The core fills in who the sender is; the address is the module's, because it is
// the one a reply can use.
func (m *Module) Desired(ctx context.Context, _ store.Machine, d *protocol.DesiredState) error {
	if len(d.Messages) == 0 {
		return nil
	}
	b, err := loadBook(ctx, m.st.Queries)
	if err != nil {
		return err
	}
	live := make(map[string]store.Session, len(b.sessions))
	for _, s := range b.sessions {
		live[s.LaneID] = s
	}
	ids := make([]string, 0, len(d.Messages))
	for _, item := range d.Messages {
		ids = append(ids, item.ID)
	}
	riders, err := m.st.DigestRiders(ctx, ids)
	if err != nil {
		return err
	}
	withRiders := slices.Clone(ids)
	for _, rows := range riders {
		for _, r := range rows {
			withRiders = append(withRiders, r.ID)
		}
	}
	attached, err := m.st.MessageAttachments(ctx, withRiders)
	if err != nil {
		return err
	}
	for i := range d.Messages {
		for _, a := range attached[d.Messages[i].ID] {
			d.Messages[i].Attachments = append(d.Messages[i].Attachments, attachmentOf(a))
		}
		if carriedRows := riders[d.Messages[i].ID]; len(carriedRows) > 0 {
			// The held messages ride along in the body (messaging.md, "Digest").
			carriedText := make([]carried, len(carriedRows))
			for j, r := range carriedRows {
				carriedText[j] = carried{id: r.ID, from: b.carriedFrom(r), kind: r.Kind, body: r.Body}
				// Its files come with the carrier, which takes at most protocol.MaxAttachments; the rest stay in the thread.
				for _, a := range attached[r.ID] {
					if len(d.Messages[i].Attachments) < protocol.MaxAttachments {
						d.Messages[i].Attachments = append(d.Messages[i].Attachments, attachmentOf(a))
					}
				}
			}
			d.Messages[i].Body = withCarried(d.Messages[i].Body, carriedText)
		}
		from := &d.Messages[i].From
		if from.Kind != protocol.FromSession {
			continue
		}
		from.Address = protocol.AddressLane + from.ID
		if s, ok := live[from.ID]; ok {
			from.Address = b.senderAddress(s)
			from.Provider, from.Machine = s.Provider, b.machineName(s)
		}
	}
	return nil
}

// releaseLoop offers held messages to their machines again once an hourly limit has room. A message becomes
// eligible by time alone, which no write announces (store.DesiredMessages), so the loop tells the machines that
// have queued messages in a project that is at its limit, and once more after the project is not: the window can
// empty between two looks. At its first look it tells every machine with a queued message, because what the
// console held back before it restarted may have become eligible while it was down.
func (m *Module) releaseLoop(ctx context.Context) {
	if m.releaseEvery <= 0 {
		return
	}
	tick := time.NewTicker(m.releaseEvery)
	defer tick.Stop()
	var before []string
	first := true
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		m.flushDigests(ctx)
		saturated, err := m.st.SaturatedProjects(ctx, m.now().Add(-store.ProjectMessageWindow).UnixMilli(), store.ProjectMessageLimit)
		if err != nil {
			m.releaseFailed(ctx, "projects at their message limit could not be looked for", err)
			continue
		}
		watch := append(slices.Clone(saturated), before...)
		var machines []string
		switch {
		case first:
			machines, err = m.st.MachinesWithQueued(ctx)
		case len(watch) > 0:
			machines, err = m.st.MachinesWithQueued(ctx, watch...)
		}
		if err != nil {
			m.releaseFailed(ctx, "machines with held messages could not be looked for", err)
			continue
		}
		before, first = saturated, false
		for _, id := range machines {
			if _, err := m.st.BumpDesiredRev(ctx, id); err != nil {
				m.releaseFailed(ctx, "a machine could not be told of released messages", err)
			}
		}
		if len(machines) > 0 {
			m.hub.Poke()
		}
	}
}

func (m *Module) releaseFailed(ctx context.Context, what string, err error) {
	if ctx.Err() == nil {
		m.log.Warn(what, "error", err)
	}
}

// escalatedHandles names each escalation's failed attempt by its handle, which the book of live sessions does not
// hold once that attempt ended; a lane with no handle stays named by its lane ID.
func escalatedHandles(ctx context.Context, q *store.Queries, sessions []protocol.DirectorySession) error {
	var lanes []string
	for _, s := range sessions {
		if s.EscalatedFrom != "" {
			lanes = append(lanes, s.EscalatedFrom)
		}
	}
	if len(lanes) == 0 {
		return nil
	}
	handles, err := q.SessionHandles(ctx, lanes)
	if err != nil {
		return err
	}
	for i := range sessions {
		if h := handles[sessions[i].EscalatedFrom]; h != "" {
			sessions[i].EscalatedFrom = h
		}
	}
	return nil
}
