// Package files is the console's part of the file browser (files.md): the files relays that read a project's roots
// on a machine while the owner looks, and the owner's routes over them. It stores nothing and writes nothing: a
// listing or a file passes from atcd to the owner's browser and is not kept.
package files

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

// Timing of the console's side (files.md, "The files relay").
const (
	// OpenWait is how long atcd has to open a relay.
	OpenWait = 10 * time.Second
	// IdleClose closes a relay after its last request finished.
	IdleClose = 30 * time.Second
	// AnswerWait is how long a request waits for atcd's answer to begin.
	AnswerWait = 30 * time.Second
)

// Option adjusts the module (tests).
type Option func(*options)

type options struct {
	openWait, idleClose, answerWait time.Duration
}

// WithTiming shortens the module's waits for tests.
func WithTiming(openWait, idleClose, answerWait time.Duration) Option {
	return func(o *options) { o.openWait, o.idleClose, o.answerWait = openWait, idleClose, answerWait }
}

// Module is the file browser of the console.
type Module struct {
	opts   options
	routes *console.Routes
	st     *store.Store
	log    *slog.Logger

	mu     sync.Mutex
	relays map[string]*relay // by relay ID
	byKey  map[string]*relay // by project and machine, while not over
}

var (
	_ console.Module             = (*Module)(nil)
	_ console.DesiredContributor = (*Module)(nil)
	_ console.RevokeListener     = (*Module)(nil)
	_ console.RelayClaimer       = (*Module)(nil)
)

// New returns the module.
func New(opts ...Option) *Module {
	o := options{openWait: OpenWait, idleClose: IdleClose, answerWait: AnswerWait}
	for _, opt := range opts {
		opt(&o)
	}
	return &Module{opts: o, relays: map[string]*relay{}, byKey: map[string]*relay{}}
}

// Routes of the files module (files.md, "Owner routes").
const (
	PathMachines = "/v1/projects/{project}/files/machines"
	PathRoots    = "/v1/projects/{project}/files/roots"
	PathList     = "/v1/projects/{project}/files/list"
	PathRaw      = "/v1/projects/{project}/files/raw"
	PathArtifact = "/v1/projects/{project}/files/artifact"
	PathResolve  = "/v1/files/resolve"
)

// Register adds the owner's routes: the browser's only.
func (m *Module) Register(r *console.Routes) error {
	m.routes, m.st, m.log = r, r.Store(), r.Logger()
	r.Owner("GET "+PathMachines, m.machines)
	r.Owner("GET "+PathRoots, m.roots)
	r.Owner("GET "+PathList, m.list)
	r.Owner("GET "+PathRaw, m.raw, console.Streaming())
	r.Owner("GET "+PathArtifact, m.artifact, console.Streaming())
	r.Owner("GET "+PathResolve, m.resolve)
	return nil
}

// Desired adds the files relays the machine was asked to open and has not opened.
func (m *Module) Desired(_ context.Context, machine store.Machine, d *protocol.DesiredState) error {
	now := m.st.Now().UnixMilli()
	m.mu.Lock()
	var items []protocol.RelayItem
	for _, rel := range m.relays {
		if rel.machineID == machine.ID && rel.item.ExpiresAt > now && !rel.isOpen() && !rel.isOver() {
			items = append(items, rel.item)
		}
	}
	m.mu.Unlock()
	slices.SortFunc(items, func(a, b protocol.RelayItem) int { return strings.Compare(a.RelayID, b.RelayID) })
	d.Relays = append(d.Relays, items...)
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

// ClaimRelay hands atcd's socket to a files relay the module asked for.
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

// machine finds a machine that is not revoked by ID or name.
func (m *Module) machine(ctx context.Context, ref string) (store.Machine, error) {
	if ref == "" {
		return store.Machine{}, protocol.Invalid("name a machine")
	}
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

// machineStatus is how the view names a machine's state.
func machineStatus(machine store.Machine) string {
	switch {
	case machine.Revoked():
		return "revoked"
	case machine.Reachable:
		return "online"
	}
	return "offline"
}
