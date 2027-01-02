// Package work is the console's part of the Work view (work.md): the work relays that read a project's tracker on its
// tracker machine while the owner looks, the join of sessions onto items, the stored summary of each project, Test
// connection, and atc_progress. It stores no item and no tracker credential, and changes no tracker.
package work

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Timing and limits of the console's side (work.md, "The work relay"; worker-protocol.md, "On-demand relay
// WebSocket").
const (
	// OpenWait is how long atcd has to open a relay.
	OpenWait = 10 * time.Second
	// ReadWait bounds the live Work hub's first snapshot or failed read after opening.
	ReadWait = 45 * time.Second
	// IdleClose closes a project's relay after its last viewer left.
	IdleClose = 30 * time.Second
	// MaxWorkRelays is how many work relays a machine holds at once.
	MaxWorkRelays = 4
	// SessionsEvery is the least time between two reads of a project's sessions while it is viewed.
	SessionsEvery = 5 * time.Second
	// RecentDays is how long an ended session stays joined onto items.
	RecentDays = 7
	// ProgressPerHour is how many atc_progress calls a lane makes in an hour.
	ProgressPerHour = 60
)

// Option adjusts the module (tests).
type Option func(*options)

type options struct {
	openWait, idleClose, sessionsEvery, readWait time.Duration
	firstAnswerTimer                             func(time.Duration, func()) func()
	afterRequests                                func()
	afterSummaryRefresh                          func()
	summaryReadStarted                           func()
}

// WithTiming shortens the module's waits for tests.
func WithTiming(openWait, idleClose, sessionsEvery time.Duration) Option {
	return func(o *options) { o.openWait, o.idleClose, o.sessionsEvery = openWait, idleClose, sessionsEvery }
}

// WithReadWait adjusts the live Work hub's initial read deadline for tests.
func WithReadWait(wait time.Duration) Option {
	return func(o *options) { o.readWait = wait }
}

// WithFirstAnswerTimer replaces the live hub's initial-answer timer for tests.
// start schedules expire and returns a function that stops the timer. Each read
// starts its own timer; stopping must be safe to repeat.
func WithFirstAnswerTimer(start func(time.Duration, func()) func()) Option {
	return func(o *options) { o.firstAnswerTimer = start }
}

// WithAfterRequestsRead runs f in every read of a viewed project's sessions, after its requests are read and before
// the rest: a test holds a read there to land a change during it.
func WithAfterRequestsRead(f func()) Option {
	return func(o *options) { o.afterRequests = f }
}

// WithSummaryRefreshObserver observes scheduled relay admission and batch completion (tests).
func WithSummaryRefreshObserver(started, finished func()) Option {
	return func(o *options) { o.summaryReadStarted, o.afterSummaryRefresh = started, finished }
}

// Module is the work feature of the console.
type Module struct {
	refreshing atomic.Bool
	opts       options
	routes     *console.Routes
	st         *store.Store
	log        *slog.Logger

	mu     sync.Mutex
	hubs   map[string]*hub   // by project ID
	relays map[string]*relay // by relay ID

	summaries *summaries
	progress  *rateLimiter
}

var (
	_ console.Module             = (*Module)(nil)
	_ console.DesiredContributor = (*Module)(nil)
	_ console.RevokeListener     = (*Module)(nil)
	_ console.RelayClaimer       = (*Module)(nil)
)

// New returns the module.
func New(opts ...Option) *Module {
	o := options{openWait: OpenWait, idleClose: IdleClose, sessionsEvery: SessionsEvery, readWait: ReadWait, firstAnswerTimer: func(wait time.Duration, expire func()) func() {
		timer := time.AfterFunc(wait, expire)
		return func() { timer.Stop() }
	}}
	for _, opt := range opts {
		opt(&o)
	}
	return &Module{opts: o, hubs: map[string]*hub{}, relays: map[string]*relay{}, progress: newRateLimiter(ProgressPerHour, time.Hour)}
}

// Routes of the work module (work.md, "Owner routes").
const (
	PathStream           = "/v1/projects/{project}/work/stream"
	PathRefresh          = "/v1/projects/{project}/work/refresh"
	PathItem             = "/v1/projects/{project}/work/items/{item}"
	PathTest             = "/v1/projects/{project}/work/test"
	PathSummaries        = "/v1/work/summaries"
	PathSummariesRefresh = "/v1/work/summaries/refresh"
)

// Register adds the owner's routes and atc_progress's machine route.
func (m *Module) Register(r *console.Routes) error {
	m.routes, m.st, m.log = r, r.Store(), r.Logger()
	m.summaries = &summaries{st: m.st}
	r.Owner("GET "+PathStream, m.stream, console.Streaming())
	r.Owner("POST "+PathRefresh, m.refresh)
	r.Owner("GET "+PathItem, m.item)
	r.Owner("POST "+PathTest, m.test)
	r.Owner("GET "+PathSummaries, m.listSummaries)
	r.Owner("POST "+PathSummariesRefresh, m.refreshSummaries)
	r.Owner("POST "+PathFolderCheck, m.checkFolder)
	r.Machine(protocol.PatternProgress, m.postProgress)
	r.Go(m.scheduleSummaries)
	return nil
}

// Desired adds the work relays the machine was asked to open and has not opened.
func (m *Module) Desired(_ context.Context, machine store.Machine, d *protocol.DesiredState) error {
	now := m.st.Now().UnixMilli()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, rel := range m.relays {
		if rel.machineID == machine.ID && rel.item.ExpiresAt > now && !rel.isOpen() && !rel.isOver() {
			d.Relays = append(d.Relays, rel.item)
		}
	}
	slices.SortFunc(d.Relays, func(a, b protocol.RelayItem) int {
		switch {
		case a.RelayID < b.RelayID:
			return -1
		case a.RelayID > b.RelayID:
			return 1
		}
		return 0
	})
	return nil
}

// MachineRevoked ends the relays of a machine the owner revoked.
func (m *Module) MachineRevoked(machineID string) {
	m.mu.Lock()
	var gone []*relay
	for _, rel := range m.relays {
		if rel.machineID == machineID {
			gone = append(gone, rel)
		}
	}
	m.mu.Unlock()
	for _, rel := range gone {
		rel.finish("the machine was revoked")
	}
}

// ClaimRelay hands atcd's socket to a work relay the module asked for.
func (m *Module) ClaimRelay(machineID, relayID string) (func(*websocket.Conn) bool, bool) {
	m.mu.Lock()
	rel, ok := m.relays[relayID]
	m.mu.Unlock()
	if !ok || rel.machineID != machineID || rel.isOpen() || rel.isOver() || rel.item.ExpiresAt <= m.st.Now().UnixMilli() {
		return nil, false
	}
	return rel.attach, true
}

// project reads a live project by ID or slug.
func (m *Module) project(ctx context.Context, ref string) (store.Project, error) {
	p, err := m.st.GetProject(ctx, ref)
	if errors.Is(err, store.ErrNotFound) {
		p, err = m.st.GetProjectBySlug(ctx, ref)
	}
	if errors.Is(err, store.ErrNotFound) || (err == nil && p.ArchivedAt != nil) {
		return p, protocol.NewError(protocol.CodeNotFound, "no such project: %s", ref)
	}
	return p, err
}

// poke raises a machine's desired revision and wakes its watch stream.
func (m *Module) poke(ctx context.Context, machineID string) error {
	if _, err := m.st.BumpDesiredRev(ctx, machineID); err != nil {
		return err
	}
	m.routes.Hub().Poke()
	return nil
}
