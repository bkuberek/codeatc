package console

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Module is a feature that adds routes to the console from a package of its own: the terminal relay, messaging and
// metrics. cmd/atc-tower lists the modules, so this package imports none of them. A module may also implement
// DesiredContributor, CommandListener, RevokeListener and SettingsHook.
type Module interface {
	// Register adds the module's routes.
	Register(r *Routes) error
}

// DesiredContributor is a module that adds items to a machine's desired state, such as the relays that live in
// its memory. It is called while the snapshot is built, with the machine whose state it is.
type DesiredContributor interface {
	Desired(ctx context.Context, m store.Machine, d *protocol.DesiredState) error
}

// CommandListener is a module that keeps the coordinators' pending commands in memory: the console tells it, after
// the transaction commits, of each one a machine reported typed, whose row the console then deleted, and of
// each reason a machine gave for one that waits.
type CommandListener interface {
	CommandTyped(laneID, commandID string)
	// CommandWaiting tells it why a pending command waits, as its machine last said (session.command_waiting).
	CommandWaiting(report CommandWaitingReport)
}

// CommandWaitingReport is a session.command_waiting the console stored: the worker's lane and what atcd said.
type CommandWaitingReport struct {
	LaneID string
	protocol.CommandWaiting
}

// RevokeListener is a module that must let go of a machine the owner revoked, such as the relays of its sockets.
type RevokeListener interface {
	MachineRevoked(machineID string)
}

// Owner is the signed-in owner of a browser request.
type Owner struct {
	// Login is the owner's login as the access provider gives it: the configured spelling of ATC_TOWER_OWNER_LOGIN.
	Login string
	// sessionDigest is the digest of the session token, empty before sign-in.
	sessionDigest string
	// sessionExpiresAt is when the session ends, in Unix milliseconds.
	sessionExpiresAt int64
}

// OwnerHandler answers a request of the signed-in owner. A returned error is answered as the error envelope.
type OwnerHandler func(w http.ResponseWriter, r *http.Request, owner Owner) error

// MachineHandler answers a request of a daemon, authenticated as the machine in the route. A returned error is
// answered as the error envelope.
type MachineHandler func(w http.ResponseWriter, r *http.Request, m store.Machine) error

// Routes is what a module registers its routes on. Every route has a gate, so that a module cannot forget one.
type Routes struct{ c *Console }

// RouteOption adjusts a route.
type RouteOption func(*routeConfig)

type routeConfig struct {
	// streaming routes hold the request open (a stream or an upgraded socket), so no request budget applies.
	streaming bool
	// epoch routes carry the session epoch in the Lab-Epoch header and are refused with 409 stale_epoch when it
	// is not the machine's current one.
	epoch bool
}

// Streaming marks a route that keeps the request open, so it gets no request budget.
func Streaming() RouteOption { return func(c *routeConfig) { c.streaming = true } }

// EpochHeader makes a machine route check the Lab-Epoch header against the machine's epoch. The routes that
// read (desired state, the watch stream, relays) use it; a POST carries its epoch in the body and checks it itself.
func EpochHeader() RouteOption { return func(c *routeConfig) { c.epoch = true } }

func routeOptions(opts []RouteOption) routeConfig {
	var cfg routeConfig
	for _, opt := range opts {
		opt(&cfg)
	}
	return cfg
}

// Owner registers a route of the browser. The access provider must give the request the owner's identity, and it
// must carry a valid session cookie and, when it changes state or upgrades to a WebSocket, come from the console's
// own origin.
func (r *Routes) Owner(pattern string, h OwnerHandler, opts ...RouteOption) {
	r.c.handleOwner(pattern, h, true, routeOptions(opts))
}

// Identity registers a route of the browser that needs the owner's identity from the access provider but no session
// cookie: what a browser fetches without credentials, such as the web app manifest and its icons, which Chrome's
// installer fetches on its own. Use it only for files that hold no data.
func (r *Routes) Identity(pattern string, h OwnerHandler, opts ...RouteOption) {
	r.c.handleOwner(pattern, h, false, routeOptions(opts))
}

// Home replaces the home page (GET /) with the module's, which the console serves to a signed-in owner only: a
// browser with no session is sent to the sign-in page before the handler runs. One module may do this.
func (r *Routes) Home(h OwnerHandler) { r.c.home = h }

// Machine registers a route of a daemon. The request must carry the Bearer credential of the machine named by
// {id} in the pattern.
func (r *Routes) Machine(pattern string, h MachineHandler, opts ...RouteOption) {
	r.c.handleMachine(pattern, h, routeOptions(opts))
}

// Store is the console's store.
func (r *Routes) Store() *store.Store { return r.c.st }

// Config is the configuration the console runs on.
func (r *Routes) Config() Config { return r.c.cfg }

// Logger is the console's logger.
func (r *Routes) Logger() *slog.Logger { return r.c.log }

// Hub wakes the watch streams: poke it after a change of a machine's desired state commits.
func (r *Routes) Hub() *Hub { return r.c.hub }

// Closing is closed when the console starts to shut down.
func (r *Routes) Closing() <-chan struct{} { return r.c.closing }

// Go runs a module's background loop. Its context ends when the console closes, and Serve waits for the loop to
// return before it returns, so nothing a module runs outlives the console or its database.
func (r *Routes) Go(loop func(ctx context.Context)) {
	ctx, cancel := context.WithCancel(context.Background())
	r.c.background.Add(1)
	go func() {
		<-r.c.closing
		cancel()
	}()
	go func() {
		defer r.c.background.Done()
		loop(ctx)
	}()
}
