// Package logins is the console's part of provider sign-in (console-api.md, "Subscriptions and provider sign-in";
// terminal.md, "Provider sign-in"): the owner's view of each machine's provider accounts, a refresh that asks the
// machine's atcd to check its CLIs now, and the sign-in that runs a provider CLI's login on the machine and shows
// its link in the browser. Logins live in the console's memory only. The code the owner pastes passes through to
// atcd once and is never kept, logged, stored or echoed.
package logins

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Timing of the console's side.
const (
	// OpenWait is how long atcd has to open a relay.
	OpenWait = 10 * time.Second
	// AnswerWait is how long a providers check waits for atcd's answer once the relay is open.
	AnswerWait = 60 * time.Second
	// Limit is the hard limit of a sign-in; atcd kills the CLI then.
	Limit = 10 * time.Minute
	// Grace is how long after Limit the console waits for atcd's answer before it ends the login itself.
	Grace = 15 * time.Second
	// Keep is how long a finished login stays in the views.
	Keep = 10 * time.Minute
)

// Option adjusts the module (tests).
type Option func(*options)

type options struct {
	openWait, answerWait, limit, grace, keep time.Duration
}

// WithTiming shortens the module's waits for tests.
func WithTiming(openWait, answerWait, limit, grace time.Duration) Option {
	return func(o *options) { o.openWait, o.answerWait, o.limit, o.grace = openWait, answerWait, limit, grace }
}

// Module is the console's provider sign-in.
type Module struct {
	opts   options
	routes *console.Routes
	st     *store.Store
	log    *slog.Logger

	mu     sync.Mutex
	logins map[string]*login // by login ID
	byKey  map[string]*login // the newest login of a machine and provider
	checks map[string]*check // the running check of a machine
}

var (
	_ console.Module             = (*Module)(nil)
	_ console.DesiredContributor = (*Module)(nil)
	_ console.RevokeListener     = (*Module)(nil)
	_ console.RelayClaimer       = (*Module)(nil)
)

// New returns the module.
func New(opts ...Option) *Module {
	o := options{openWait: OpenWait, answerWait: AnswerWait, limit: Limit, grace: Grace, keep: Keep}
	for _, opt := range opts {
		opt(&o)
	}
	return &Module{opts: o, logins: map[string]*login{}, byKey: map[string]*login{}, checks: map[string]*check{}}
}

// Routes of the module: owner routes of the browser only.
const (
	PathSubscriptions = "/v1/machines/{id}/subscriptions"
	PathRefresh       = "/v1/machines/{id}/subscriptions/refresh"
	PathLogins        = "/v1/machines/{id}/logins"
	PathLogin         = "/v1/machines/{id}/logins/{login_id}"
	PathCode          = "/v1/machines/{id}/logins/{login_id}/code"
	PathCancel        = "/v1/machines/{id}/logins/{login_id}/cancel"
)

// Register adds the owner's routes.
func (m *Module) Register(r *console.Routes) error {
	m.routes, m.st, m.log = r, r.Store(), r.Logger()
	r.Owner("GET "+PathSubscriptions, m.subscriptions)
	r.Owner("POST "+PathRefresh, m.refresh)
	r.Owner("POST "+PathLogins, m.start)
	r.Owner("GET "+PathLogin, m.get)
	r.Owner("POST "+PathCode, m.code)
	r.Owner("POST "+PathCancel, m.cancel)
	return nil
}

// Desired adds the relays the machine was asked to open and has not opened.
func (m *Module) Desired(_ context.Context, machine store.Machine, d *protocol.DesiredState) error {
	now := m.st.Now().UnixMilli()
	m.mu.Lock()
	var items []protocol.RelayItem
	for _, l := range m.logins {
		if l.machineID == machine.ID && l.item.ExpiresAt > now && l.waitingOpen() {
			items = append(items, l.item)
		}
	}
	for _, c := range m.checks {
		if c.machineID == machine.ID && c.item.ExpiresAt > now && c.waitingOpen() {
			items = append(items, c.item)
		}
	}
	m.mu.Unlock()
	slices.SortFunc(items, func(a, b protocol.RelayItem) int { return strings.Compare(a.RelayID, b.RelayID) })
	d.Relays = append(d.Relays, items...)
	return nil
}

// MachineRevoked ends the logins and checks of a machine the owner revoked.
func (m *Module) MachineRevoked(machineID string) {
	m.mu.Lock()
	var logins []*login
	for _, l := range m.logins {
		if l.machineID == machineID {
			logins = append(logins, l)
		}
	}
	var checks []*check
	for _, c := range m.checks {
		if c.machineID == machineID {
			checks = append(checks, c)
		}
	}
	m.mu.Unlock()
	for _, l := range logins {
		l.finish(protocol.LoginFailed, protocol.LoginReasonRelayLost, "The machine was revoked.", "", store.Actor{})
	}
	for _, c := range checks {
		c.finish(nil, protocol.NewError(protocol.CodeNotFound, "the machine was revoked"))
	}
}

// ClaimRelay hands atcd's socket to the login or check that asked for it.
func (m *Module) ClaimRelay(machineID, relayID string) (func(*websocket.Conn) bool, bool) {
	now := m.st.Now().UnixMilli()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, l := range m.logins {
		if l.relayID == relayID && l.machineID == machineID && l.item.ExpiresAt > now && l.waitingOpen() {
			return l.attach, true
		}
	}
	for _, c := range m.checks {
		if c.relayID == relayID && c.machineID == machineID && c.item.ExpiresAt > now && c.waitingOpen() {
			return c.attach, true
		}
	}
	return nil, false
}

// machine finds a machine that is not revoked by ID or name.
func (m *Module) machine(ctx context.Context, ref string) (store.Machine, error) {
	machine, err := m.st.GetMachine(ctx, ref)
	if errors.Is(err, store.ErrNotFound) && store.ValidMachineName(ref) {
		machine, err = m.st.GetLiveMachineByName(ctx, ref)
	}
	if errors.Is(err, store.ErrNotFound) || (err == nil && machine.Revoked()) {
		return machine, protocol.NewError(protocol.CodeNotFound, "no such machine: %s", ref)
	}
	return machine, err
}

// poke raises a machine's desired revision and wakes its watch stream.
func (m *Module) poke(ctx context.Context, machineID string) error {
	if _, err := m.st.BumpDesiredRev(ctx, machineID); err != nil {
		return err
	}
	m.routes.Hub().Poke()
	return nil
}

// supported says whether the machine's atcd serves providers and login relays.
func supported(machine store.Machine) bool {
	return slices.Contains(protocol.ManifestFeatures(machine.Manifest), protocol.FeatureProviderLogin)
}

// usable refuses a machine that cannot take a relay now.
func usable(machine store.Machine) error {
	if !machine.Reachable {
		return protocol.NewError(protocol.CodeMachineUnreachable, "%s is offline: start its atcd, then try again", machine.Name)
	}
	if !supported(machine) {
		return protocol.NewError(protocol.CodeLoginUnsupported, "upgrade atcd on %s to sign in or check its providers from here", machine.Name)
	}
	return nil
}
