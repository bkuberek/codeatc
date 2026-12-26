// Package checkouts is the console's part of Clone here (console-api.md, "Projects, approvals and switches";
// worker-protocol.md, "On-demand relay WebSocket"): the owner asks a machine's atcd to clone a repository of a
// project into its resolved checkout path there, through a clone relay, and watches Git's progress and the outcome.
// Clones live in the console's memory only, like sign-ins: a restart forgets them, and the machine's next report
// shows what is on its disk.
package checkouts

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
)

// Timing of the console's side.
const (
	// OpenWait is how long atcd has to open a relay.
	OpenWait = 10 * time.Second
	// Limit is the hard limit of a clone; atcd kills Git then.
	Limit = 10 * time.Minute
	// Grace is how long after Limit the console waits for atcd's answer before it ends the clone itself.
	Grace = 15 * time.Second
	// Keep is how long a finished clone stays in the views.
	Keep = 10 * time.Minute
	// MaxPerMachine is how many clones of one machine run at once.
	MaxPerMachine = 2
)

// The states of a clone.
const (
	StateStarting = "starting"
	StateCloning  = "cloning"
	StateCloned   = protocol.CloneCloned
	StateRefused  = protocol.CloneRefused
	StateFailed   = protocol.CloneFailed
)

// PathClone is the owner's route of a repository's clone on a machine.
const PathClone = "/v1/projects/{project}/repositories/{repository}/checkouts/{machine}/clone"

// Option adjusts the module (tests).
type Option func(*options)

type options struct{ openWait, limit, grace, keep time.Duration }

// WithTiming shortens the module's waits for tests.
func WithTiming(openWait, limit, grace time.Duration) Option {
	return func(o *options) { o.openWait, o.limit, o.grace = openWait, limit, grace }
}

// View is a clone as the API shows it.
type View struct {
	ID           string `json:"id"`
	ProjectID    string `json:"project_id"`
	RepositoryID string `json:"repository_id"`
	MachineID    string `json:"machine_id"`
	Machine      string `json:"machine"`
	Path         string `json:"path"`
	State        string `json:"state"`
	Phase        string `json:"phase,omitempty"`
	Percent      *int   `json:"percent,omitempty"`
	Reason       string `json:"reason,omitempty"`
	Message      string `json:"message,omitempty"`
	StartedAt    int64  `json:"started_at"`
	FinishedAt   *int64 `json:"finished_at"`
}

// Module is the console's Clone here.
type Module struct {
	opts   options
	routes *console.Routes
	st     *store.Store
	log    *slog.Logger

	mu     sync.Mutex
	clones map[string]*clone // the newest clone of each machine and repository, by key
}

var (
	_ console.Module             = (*Module)(nil)
	_ console.DesiredContributor = (*Module)(nil)
	_ console.RevokeListener     = (*Module)(nil)
	_ console.RelayClaimer       = (*Module)(nil)
)

// New returns the module.
func New(opts ...Option) *Module {
	o := options{openWait: OpenWait, limit: Limit, grace: Grace, keep: Keep}
	for _, opt := range opts {
		opt(&o)
	}
	return &Module{opts: o, clones: map[string]*clone{}}
}

func key(machineID, repositoryID string) string { return machineID + "/" + repositoryID }

// Register adds the owner's routes.
func (m *Module) Register(r *console.Routes) error {
	m.routes, m.st, m.log = r, r.Store(), r.Logger()
	r.Owner("POST "+PathClone, m.start)
	r.Owner("GET "+PathClone, m.get)
	return nil
}

// Latest returns the newest clone of a repository on a machine, or nil: kept Keep after it finished.
func (m *Module) Latest(machineID, repositoryID string) *View {
	m.mu.Lock()
	c := m.clones[key(machineID, repositoryID)]
	m.mu.Unlock()
	if c == nil {
		return nil
	}
	v := c.view()
	if v.FinishedAt != nil && m.st.Now().UnixMilli()-*v.FinishedAt > m.opts.keep.Milliseconds() {
		return nil
	}
	return &v
}

// Desired adds the relays the machine was asked to open and has not opened.
func (m *Module) Desired(_ context.Context, machine store.Machine, d *protocol.DesiredState) error {
	now := m.st.Now().UnixMilli()
	m.mu.Lock()
	var items []protocol.RelayItem
	for _, c := range m.clones {
		if c.machineID == machine.ID && c.item.ExpiresAt > now && c.waitingOpen() {
			items = append(items, c.item)
		}
	}
	m.mu.Unlock()
	slices.SortFunc(items, func(a, b protocol.RelayItem) int { return strings.Compare(a.RelayID, b.RelayID) })
	d.Relays = append(d.Relays, items...)
	return nil
}

// MachineRevoked ends the clones of a machine the owner revoked.
func (m *Module) MachineRevoked(machineID string) {
	m.mu.Lock()
	var ending []*clone
	for _, c := range m.clones {
		if c.machineID == machineID {
			ending = append(ending, c)
		}
	}
	m.mu.Unlock()
	for _, c := range ending {
		c.finish(StateFailed, protocol.CloneReasonRelayLost, "The machine was revoked.")
	}
}

// ClaimRelay hands atcd's socket to the clone that asked for it.
func (m *Module) ClaimRelay(machineID, relayID string) (func(*websocket.Conn) bool, bool) {
	now := m.st.Now().UnixMilli()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.clones {
		if c.relayID == relayID && c.machineID == machineID && c.item.ExpiresAt > now && c.waitingOpen() {
			return c.attach, true
		}
	}
	return nil, false
}

// target is what a route names: the live project, its repository and a machine that is not revoked.
func (m *Module) target(r *http.Request) (store.Project, store.Repository, store.Machine, error) {
	ctx := r.Context()
	ref := r.PathValue("project")
	p, err := m.st.GetProject(ctx, ref)
	if errors.Is(err, store.ErrNotFound) {
		p, err = m.st.GetProjectBySlug(ctx, ref)
	}
	if errors.Is(err, store.ErrNotFound) || (err == nil && p.ArchivedAt != nil) {
		return p, store.Repository{}, store.Machine{}, protocol.NewError(protocol.CodeNotFound, "no such project")
	}
	if err != nil {
		return p, store.Repository{}, store.Machine{}, err
	}
	repo, err := m.st.FindRepository(ctx, p.ID, r.PathValue("repository"))
	if errors.Is(err, store.ErrNotFound) {
		return p, repo, store.Machine{}, protocol.NewError(protocol.CodeNotFound, "the project %s has no repository %s", p.Slug, r.PathValue("repository"))
	}
	if err != nil {
		return p, repo, store.Machine{}, err
	}
	ref = r.PathValue("machine")
	machine, err := m.st.GetMachine(ctx, ref)
	if errors.Is(err, store.ErrNotFound) && store.ValidMachineName(ref) {
		machine, err = m.st.GetLiveMachineByName(ctx, ref)
	}
	if errors.Is(err, store.ErrNotFound) || (err == nil && machine.Revoked()) {
		return p, repo, machine, protocol.NewError(protocol.CodeNotFound, "no such machine: %s", ref)
	}
	return p, repo, machine, err
}

// get is `GET .../checkouts/{machine}/clone`: the newest clone of the repository on the machine.
func (m *Module) get(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	_, repo, machine, err := m.target(r)
	if err != nil {
		return err
	}
	v := m.Latest(machine.ID, repo.ID)
	if v == nil {
		return protocol.NewError(protocol.CodeNotFound, "no clone of %s on %s", repo.Slug, machine.Name)
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"clone": v})
	return nil
}

// start is `POST .../checkouts/{machine}/clone`: Clone here.
func (m *Module) start(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	p, repo, machine, err := m.target(r)
	if err != nil {
		return err
	}
	if !machine.Reachable {
		return protocol.NewError(protocol.CodeMachineUnreachable, "%s is offline: start its atcd, then try again", machine.Name)
	}
	if !slices.Contains(protocol.ManifestFeatures(machine.Manifest), protocol.FeatureCheckouts) {
		return protocol.NewError(protocol.CodeCloneUnsupported, "upgrade atcd on %s to clone from here", machine.Name)
	}
	path, ok, err := m.st.RepositoryCheckoutPath(r.Context(), repo, machine.ID, machine.Home())
	if err != nil {
		return err
	}
	if !ok {
		return protocol.Invalid("%s has no path for %s yet: it has not reported its home directory", machine.Name, repo.Slug)
	}
	now := m.st.Now()
	c := &clone{
		m: m, id: protocol.NewULID(), relayID: protocol.NewULID(), machineID: machine.ID, machine: machine.Name,
		projectID: p.ID, repositoryID: repo.ID, path: path, state: StateStarting, startedAt: now.UnixMilli(),
		opened: make(chan struct{}), done: make(chan struct{}),
	}
	c.item = protocol.RelayItem{
		RelayID: c.relayID, Kind: protocol.RelayClone, ReadOnly: true, ProjectID: p.ID, RepositoryID: repo.ID,
		ExpiresAt: now.Add(m.opts.openWait).UnixMilli(),
	}
	// The answer is the clone as it starts: once it is in the map, its relay is in desired state, and a quick atcd
	// may open it before the answer is written.
	v := c.view()
	m.mu.Lock()
	if cur := m.clones[key(machine.ID, repo.ID)]; cur != nil && !cur.isFinished() {
		m.mu.Unlock()
		return protocol.NewError(protocol.CodeCloneInProgress, "a clone of %s on %s has not finished", repo.Slug, machine.Name)
	}
	running := 0
	for _, other := range m.clones {
		if other.machineID == machine.ID && !other.isFinished() {
			running++
		}
	}
	if running >= MaxPerMachine {
		m.mu.Unlock()
		return protocol.NewError(protocol.CodeCloneInProgress, "%s is running %d clones: wait for one to finish", machine.Name, running)
	}
	m.clones[key(machine.ID, repo.ID)] = c
	m.mu.Unlock()
	m.log.Info("clone here", "project", p.Slug, "repository", repo.Slug, "machine", machine.Name, "by", owner.Login)
	go c.run()
	if _, err := m.st.BumpDesiredRev(context.WithoutCancel(r.Context()), machine.ID); err != nil {
		c.finish(StateFailed, protocol.CloneReasonUnreachable, "The machine could not be asked.")
		return err
	}
	m.routes.Hub().Poke()
	protocol.WriteJSON(w, http.StatusAccepted, map[string]any{"clone": v})
	return nil
}

// clone is one Clone here: the relay to atcd and what it said.
type clone struct {
	m            *Module
	id, relayID  string
	machineID    string
	machine      string
	projectID    string
	repositoryID string
	path         string
	startedAt    int64
	item         protocol.RelayItem

	opened chan struct{}
	done   chan struct{}

	mu         sync.Mutex
	conn       *websocket.Conn
	state      string
	phase      string
	percent    *int
	reason     string
	message    string
	finishedAt *int64
}

func (c *clone) view() View {
	c.mu.Lock()
	defer c.mu.Unlock()
	v := View{
		ID: c.id, ProjectID: c.projectID, RepositoryID: c.repositoryID, MachineID: c.machineID, Machine: c.machine,
		Path: c.path, State: c.state, Phase: c.phase, Reason: c.reason, Message: c.message, StartedAt: c.startedAt,
		FinishedAt: c.finishedAt,
	}
	if c.percent != nil {
		v.Percent = new(*c.percent)
	}
	return v
}

func (c *clone) isFinished() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.finishedAt != nil
}

func (c *clone) waitingOpen() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn == nil && c.finishedAt == nil
}

func (c *clone) attach(conn *websocket.Conn) bool {
	c.mu.Lock()
	if c.finishedAt != nil || c.conn != nil {
		c.mu.Unlock()
		return false
	}
	conn.SetReadLimit(protocol.MaxRelayMessageBytes)
	c.conn, c.state = conn, StateCloning
	close(c.opened)
	c.mu.Unlock()
	go c.read(conn)
	return true
}

// run ends the clone when atcd does not open its relay, or does not answer within the limit.
func (c *clone) run() {
	open := time.NewTimer(c.m.opts.openWait)
	defer open.Stop()
	select {
	case <-c.opened:
	case <-open.C:
		c.finish(StateFailed, protocol.CloneReasonUnreachable, c.machine+" did not open the relay: is it online, and is its atcd running?")
		return
	case <-c.done:
		return
	case <-c.m.routes.Closing():
		c.finish(StateFailed, protocol.CloneReasonRelayLost, "The console is shutting down.")
		return
	}
	limit := time.NewTimer(c.m.opts.limit + c.m.opts.grace)
	defer limit.Stop()
	select {
	case <-limit.C:
		c.finish(StateFailed, protocol.CloneReasonTimedOut, c.machine+" did not answer in time.")
	case <-c.done:
	case <-c.m.routes.Closing():
		c.finish(StateFailed, protocol.CloneReasonRelayLost, "The console is shutting down.")
	}
}

func (c *clone) read(conn *websocket.Conn) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		if err := link.KeepAlive(ctx, conn); err != nil && ctx.Err() == nil {
			_ = conn.CloseNow()
		}
	}()
	for {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			break
		}
		if kind != websocket.MessageText {
			continue
		}
		frame, err := protocol.DecodeDaemonFrame(data)
		if err != nil {
			continue
		}
		switch f := frame.(type) {
		case protocol.CloneProgress:
			c.mu.Lock()
			c.phase, c.percent = f.Phase, new(f.Percent)
			c.mu.Unlock()
			c.m.routes.Hub().Poke()
		case protocol.CloneResult:
			c.finish(f.Outcome, f.Reason, f.Message)
			return
		case protocol.Exit:
			c.finish(StateFailed, protocol.CloneReasonRelayLost, "The relay to the machine ended before it answered.")
			return
		}
	}
	c.finish(StateFailed, protocol.CloneReasonRelayLost, "The relay to the machine ended before it answered.")
}

// finish ends the clone once.
func (c *clone) finish(state, reason, message string) {
	c.mu.Lock()
	if c.finishedAt != nil {
		c.mu.Unlock()
		return
	}
	now := c.m.st.Now().UnixMilli()
	c.state, c.reason, c.message, c.finishedAt = state, reason, message, &now
	conn := c.conn
	close(c.done)
	c.mu.Unlock()
	if conn != nil {
		_ = conn.Close(websocket.StatusNormalClosure, "done")
		_ = conn.CloseNow()
	}
	c.m.routes.Hub().Poke()
}
