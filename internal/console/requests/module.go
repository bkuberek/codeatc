// Package requests is the console's owner requests (owner-requests.md): a question a session asks with 2 to 6
// options, which goes to its coordinator or to the owner, waits for one of its options, and comes back to the asker
// as a message. It is a console.Module: the machine routes atcd forwards atc_ask, atc_answer_request, atc_escalate
// and atc_cancel_request to, the owner's routes of the Approvals page, and the expiry timer.
//
// The store writes a request's moves with their messages, in one transaction each, and the hooks that escalate or
// cancel a request when its coordinator or its asker goes away live in the transactions that end a lane or change a
// coordinator. This package checks who may do what, routes an ask, and keeps the open requests' deadlines in
// memory.
package requests

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The limits of one asking lane (owner-requests.md, "Limits"). They are constants, not settings.
const (
	maxOpenRequests    = 3
	maxRequestsPerHour = 10
	requestWindow      = time.Hour
	// noticeEvery is how often the owner hears that one lane is at its limit.
	noticeEvery = time.Hour
)

// Module is the owner requests feature of the console.
type Module struct {
	msgs *messaging.Module

	st    *store.Store
	log   *slog.Logger
	hub   *console.Hub
	owner string
	now   func() time.Time

	// expiry is what the expiry loop reads and writes: the store, unless a test counts it.
	expiry expiryStore
	// after is the timer of the expiry loop; tests replace it with a fake clock's.
	after func(time.Duration) <-chan time.Time
	// maxSleep is the longest the expiry loop sleeps before it looks at the clock again.
	maxSleep time.Duration

	mu        sync.Mutex
	deadlines deadlines
	wake      chan struct{}
	noticed   map[string]time.Time
	// loaded is closed once the expiry loop has read the open requests at start.
	loaded chan struct{}
}

// Option adjusts a Module.
type Option func(*Module)

// WithTimer sets the timer the expiry loop sleeps on, for tests with a fake clock.
func WithTimer(after func(time.Duration) <-chan time.Time) Option {
	return func(m *Module) { m.after = after }
}

// New returns the module. It gives the copies of a request's files their bytes through the messaging module, which
// keeps the files of every message.
func New(msgs *messaging.Module, opts ...Option) *Module {
	m := &Module{
		msgs: msgs, after: time.After, maxSleep: maxExpirySleep, wake: make(chan struct{}, 1),
		noticed: map[string]time.Time{}, loaded: make(chan struct{}),
	}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

var _ console.Module = (*Module)(nil)

// Register adds the module's routes and starts the expiry timer, which stops when the console closes.
func (m *Module) Register(r *console.Routes) error {
	m.st, m.log, m.hub, m.owner, m.now = r.Store(), r.Logger(), r.Hub(), r.Config().OwnerLogin, r.Store().Now
	if m.expiry == nil {
		m.expiry = m.st
	}

	r.Machine(protocol.PatternAskRequest, m.postAsk)
	r.Machine(protocol.PatternAnswerRequest, m.postAnswer)
	r.Machine(protocol.PatternEscalateRequest, m.postEscalate)
	r.Machine(protocol.PatternCancelRequest, m.postCancel)

	r.Owner("GET "+protocol.PathRequests, m.getRequests)
	r.Owner("GET "+protocol.PathRequests+"/{id}", m.getRequest)
	r.Owner("POST "+protocol.PathRequests+"/{id}/answer", m.postOwnerAnswer)

	r.Go(m.expiryLoop)
	return nil
}

// caller is a session that calls a machine route, as the console checks it: a live lane of the machine that
// forwards the call.
func (m *Module) caller(ctx context.Context, machine store.Machine, from protocol.SendFrom, ownerRefusal *protocol.Error) (store.Session, error) {
	return callerIn(ctx, m.st.Queries, machine, from, ownerRefusal)
}

// callerIn is caller read through q, which an ask's transaction passes to read the caller again where it acts.
func callerIn(ctx context.Context, q *store.Queries, machine store.Machine, from protocol.SendFrom, ownerRefusal *protocol.Error) (store.Session, error) {
	if from.Kind == protocol.FromOwner {
		return store.Session{}, ownerRefusal
	}
	s, err := q.GetSession(ctx, from.LaneID)
	switch {
	case errors.Is(err, store.ErrNotFound), err == nil && s.MachineID != machine.ID:
		return store.Session{}, protocol.NewError(protocol.CodeForbidden, "lane:%s is not a session of this machine", from.LaneID)
	case err != nil:
		return store.Session{}, err
	case s.State == store.StateEnded:
		return store.Session{}, protocol.NewError(protocol.CodeLaneEnded, "lane:%s has ended", from.LaneID)
	}
	return s, nil
}

// loadRequest reads a request, 404 when there is none.
func (m *Module) loadRequest(ctx context.Context, id string) (store.Request, error) {
	if !protocol.ValidULID(id) {
		return store.Request{}, protocol.NewError(protocol.CodeNotFound, "there is no request %s", id)
	}
	r, err := m.st.GetRequest(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.Request{}, protocol.NewError(protocol.CodeNotFound, "there is no request %s", id)
	}
	return r, err
}

// closedRefusal is the 409 of a request that is closed, with its outcome.
func closedRefusal(r store.Request) *protocol.Error {
	return protocol.NewError(protocol.CodeRequestClosed, "request %s is closed: %s", r.ID, r.Outcome())
}

// escalatedRefusal is the 409 of a request that waits on the owner, which its coordinator can no longer act on.
func escalatedRefusal(r store.Request) *protocol.Error {
	return protocol.NewError(protocol.CodeRequestEscalated, "request %s waits on the owner now", r.ID)
}

// moveRefusal maps what a move of the store refused to the protocol's refusal.
func moveRefusal(r store.Request, err error) error {
	switch {
	case errors.Is(err, store.ErrRequestClosed):
		return closedRefusal(r)
	case errors.Is(err, store.ErrRequestEscalated):
		return escalatedRefusal(r)
	}
	return err
}

// noticeDue says whether the owner may hear of a lane's limit now, and counts the notice as raised.
func (m *Module) noticeDue(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	for k, at := range m.noticed {
		if now.Sub(at) >= noticeEvery {
			delete(m.noticed, k)
		}
	}
	if _, ok := m.noticed[key]; ok {
		return false
	}
	m.noticed[key] = now
	return true
}

// notifyOwner puts a notice of the console in the owner's inbox, naming the session it is about. A notice that cannot
// be written is logged: the refusal it reports has been answered anyway.
func (m *Module) notifyOwner(ctx context.Context, about, text string) {
	err := m.st.InTx(context.WithoutCancel(ctx), func(ctx context.Context, tx *store.Tx) error {
		seq, err := tx.NextSenderSeq(ctx, store.FromSystem, store.SystemActor.ID)
		if err != nil {
			return err
		}
		_, _, err = tx.CreateMessage(ctx, store.NewMessage{
			Address: protocol.AddressOwner, FromKind: store.FromSystem, FromID: store.SystemActor.ID, SenderSeq: seq,
			Kind: store.MsgNotice, Body: text, AboutLaneID: about,
		})
		return err
	})
	if err != nil {
		m.log.Warn("an owner notice could not be written", "error", err)
		return
	}
	m.poke()
}

// poke wakes the watch streams and the browsers' live feed after a change committed.
func (m *Module) poke() {
	if m.hub != nil {
		m.hub.Poke()
	}
}
