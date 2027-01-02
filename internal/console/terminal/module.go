// Package terminal is the terminal feature of the console: the attach relay that carries a browser's terminal
// to a machine's tmux and back, the pane view for a phone or a dashboard tile, and the owner's routes to launch,
// stop and clean up sessions (terminal.md; worker-protocol.md, "On-demand relay WebSocket").
//
// It is a console.Module. The console never opens a connection to a machine, so a relay is asked for through
// desired state: the module records the relay in memory, raises the machine's revision, and the machine's atcd
// dials the relay route, which joins its socket to the browser's.
package terminal

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Module is the terminal feature. Build one with New and list it among the console's modules.
type Module struct {
	launchLimits func(context.Context, *store.Queries, store.Project, store.Machine, string, string, string, string, int, bool) error
	queueLaunch  func(context.Context, LaunchRequest, store.Actor) (protocol.LabLaunchReply, error)
	expiries     chan store.Terminal

	opts options

	routes *console.Routes

	mu       sync.Mutex
	relays   map[string]*relay
	panes    map[string]*paneHub
	removals map[string]*removalRequest
}

var (
	_ console.Module             = (*Module)(nil)
	_ console.DesiredContributor = (*Module)(nil)
	_ console.RevokeListener     = (*Module)(nil)
)

// options hold the timing of the module; tests shorten it.
type options struct {
	// openWait is how long a viewer waits for atcd to open a relay (10 seconds).
	openWait time.Duration
	// idleClose is how long a pane relay stays open after its last viewer left (30 seconds).
	idleClose time.Duration
	// pingEvery and pongWithin are the keepalive of a relay socket and of a browser's (15 and 30 seconds).
	pingEvery, pongWithin time.Duration
	// requestWait is how long a request for atcd's pane waits for its answer (10 seconds).
	requestWait time.Duration
	// paneKeepalive is the silence after which the pane stream writes a comment (15 seconds).
	paneKeepalive time.Duration
	// commandQuiet and commandLimit time ReadCommandScreen: how long what a screen says stays the same before it is
	// decided on (a second), and the longest it waits for that (five seconds).
	commandQuiet, commandLimit time.Duration
}

// Option adjusts a Module.
type Option func(*options)

// WithOpenWait sets how long a viewer waits for atcd to open a relay.
func WithOpenWait(d time.Duration) Option { return func(o *options) { o.openWait = d } }

// WithIdleClose sets how long a pane relay stays open after its last viewer left.
func WithIdleClose(d time.Duration) Option { return func(o *options) { o.idleClose = d } }

// WithKeepalive sets the ping interval and the time a socket may go without a pong.
func WithKeepalive(every, within time.Duration) Option {
	return func(o *options) { o.pingEvery, o.pongWithin = every, within }
}

// WithRequestWait sets how long a request for a pane waits for atcd's answer.
func WithRequestWait(d time.Duration) Option { return func(o *options) { o.requestWait = d } }

// WithPaneKeepalive sets the silence after which the pane stream writes a comment.
func WithPaneKeepalive(d time.Duration) Option { return func(o *options) { o.paneKeepalive = d } }

// WithCommandCheck sets how long ReadCommandScreen waits for a screen that says the same, and at most.
func WithCommandCheck(quiet, limit time.Duration) Option {
	return func(o *options) { o.commandQuiet, o.commandLimit = quiet, limit }
}

// New returns the terminal module.
func New(opts ...Option) *Module {
	o := options{
		openWait: protocol.RelayOpenWait, idleClose: protocol.RelayIdleClose, pingEvery: protocol.RelayPingEvery,
		pongWithin: protocol.RelayPongWithin, requestWait: protocol.RelayOpenWait, paneKeepalive: protocol.PaneKeepalive,
		commandQuiet: commandCheckQuiet, commandLimit: commandCheckLimit,
	}
	for _, opt := range opts {
		opt(&o)
	}
	return &Module{opts: o, relays: map[string]*relay{}, panes: map[string]*paneHub{}, removals: map[string]*removalRequest{}}
}

// Register adds the routes of the terminal: the browser's attach socket, the pane view, and the owner's launch, stop
// and worktree routes. The console owns the relay route atcd dials, and hands the module its sockets (ClaimRelay).
func (m *Module) Register(r *console.Routes) error {
	m.routes = r
	m.registerTerminals(r)
	m.registerFiles(r)
	r.Owner(protocol.PatternAttach, m.attach, console.Streaming())
	r.Owner("GET "+protocol.PanePath, m.paneStream, console.Streaming())
	r.Owner("POST "+protocol.PaneInputPath, m.paneInput)
	r.Owner("POST /v1/panes/{lane_id}/clear", m.clearInput)
	r.Owner("GET "+protocol.PaneScrollbackPath, m.paneScrollback)
	r.Owner("POST "+PathLaunches, m.postLaunch)
	r.Owner("POST "+PathStop, m.postStop)
	r.Owner("POST "+PathRename, m.postRename)
	r.Owner("POST "+PathWorktreeRemoval, m.postWorktreeRemoval)
	r.Owner("POST "+PathResumeHere, m.postResumeHere)
	return nil
}

// Routes of the owner's launch, stop and worktree removal. The relay and pane routes are in internal/protocol.
const (
	// PathLaunches starts a managed session on a machine.
	PathLaunches = "/v1/launches"
	// PathStop asks for a session to stop.
	PathStop = "/v1/sessions/{lane_id}/stop"
	// PathRename is the owner's rename of a session: {"name"}.
	PathRename = "/v1/sessions/{lane_id}/rename"
	// PathWorktreeRemoval asks atcd to remove the worktree of an ended session.
	PathWorktreeRemoval = "/v1/sessions/{lane_id}/worktree/remove"
)

// Desired adds the module's items to a machine's desired state: the relays atcd is asked to open and has not
// opened yet, and the worktree removals the owner asked for that atcd has not settled.
func (m *Module) Desired(ctx context.Context, machine store.Machine, d *protocol.DesiredState) error {
	d.Relays = append(d.Relays, m.pendingRelays(machine.ID)...)
	removals, err := m.pendingRemovals(ctx, machine.ID)
	if err != nil {
		return err
	}
	d.WorktreeRemovals = append(d.WorktreeRemovals, removals...)
	return nil
}

// MachineRevoked lets go of the relays of a machine the owner revoked: its sockets close, and its viewers hear that
// the relay failed.
func (m *Module) MachineRevoked(machineID string) {
	m.mu.Lock()
	var gone []*relay
	for _, rel := range m.relays {
		if rel.machineID == machineID {
			gone = append(gone, rel)
		}
	}
	for id, req := range m.removals {
		if req.machineID == machineID {
			delete(m.removals, id)
		}
	}
	m.mu.Unlock()
	for _, rel := range gone {
		rel.finish(protocol.CloseRelayFailed, "the machine was revoked")
	}
}

// poke raises a machine's desired revision and wakes the watch streams, after the module changed what the machine
// is asked to do.
func (m *Module) poke(ctx context.Context, machineID string) error {
	if _, err := m.routes.Store().BumpDesiredRev(ctx, machineID); err != nil {
		return err
	}
	m.routes.Hub().Poke()
	return nil
}

// clearDeadlines removes the deadlines the server set for reading a request, which would end a socket that
// lives for hours. A connection that is hijacked keeps the deadline it had.
func clearDeadlines(w http.ResponseWriter) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
}

// SetQueueLaunch connects the coordinators queue to the browser launch route during registration.
func (m *Module) SetQueueLaunch(fn func(context.Context, LaunchRequest, store.Actor) (protocol.LabLaunchReply, error)) {
	m.queueLaunch = fn
}

// SetLaunchLimits installs the project and role policy checked inside every launch transaction: it gets the role
// slug, the provider, the issue, the stream ID and the lead of the launch.
func (m *Module) SetLaunchLimits(fn func(context.Context, *store.Queries, store.Project, store.Machine, string, string, string, string, int, bool) error) {
	m.launchLimits = fn
}
