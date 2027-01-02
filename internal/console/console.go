package console

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/console/access"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Timing of the console. They are constants of the first release, and Options replace them in tests.
const (
	// SessionTTL is how long a signed-in browser session lasts (security.md).
	SessionTTL = 12 * time.Hour
	// SessionCookie is the name of the session cookie (terminal.md, "Attach relay").
	SessionCookie = "lab_session"
	// StalledAfter is how long a working session may go without activity before the UI flags it (PRD R2).
	StalledAfter = 15 * time.Minute

	// requestBudget bounds a request that is not a stream or an upgrade, a little over atcd's 15-second timeout.
	requestBudget = 20 * time.Second
	// unavailableWait is the Retry-After of a 503: the database could not be reached.
	unavailableWait = 5 * time.Second
	// watchPoll is how often a watch stream looks at its machine's revision between pokes.
	watchPoll = 500 * time.Millisecond
	// sweepEvery is how often the expiry jobs run.
	sweepEvery = 5 * time.Second
	// snapshotGrace spares a lane that changed this recently from the snapshot rule: the snapshot may be older
	// than that change.
	snapshotGrace = 15 * time.Second
)

// Console is the server. Build one with New and serve Handler, or use Serve to run the whole process.
type Console struct {
	cfg  Config
	st   *store.Store
	log  *slog.Logger
	opts options

	mux      *http.ServeMux
	hub      *Hub
	lanes    *laneBook
	register *failureLimiter
	owners   *ownerCache
	// holds are the open streams and sockets of the owner sessions, which end with their session.
	holds *sessionHolds
	// access is the access provider: who may use the console (security.md, "Access to the console").
	access access.Provider
	// signIn is the growing delay of wrong owner tokens (security.md, "Sign-in and sessions").
	signIn *signInLimiter

	// home is the page a module put in place of the plain home page, nil when none did.
	home OwnerHandler

	contributors  []DesiredContributor
	revoked       []RevokeListener
	claimers      []RelayClaimer
	commands      []CommandListener
	settingsHooks []SettingsHook

	// zoneChanged wakes the retention scheduler after a change of the time zone commits.
	zoneChanged chan struct{}

	closing   chan struct{}
	closeOnce sync.Once
	// background holds the modules' loops started with Routes.Go; Serve waits for them after it closes.
	background sync.WaitGroup
}

// options holds what Option can change.
type options struct {
	boundListener   func(string)
	logger          *slog.Logger
	modules         []Module
	watchPoll       time.Duration
	keepalive       time.Duration
	sweepEvery      time.Duration
	snapshotGrace   time.Duration
	startupAttempts int
	startupBackoff  time.Duration
	after           func(time.Duration) <-chan time.Time
	// machineZone is the zone of the console's machine, which a new install with no zone set takes.
	machineZone func() string
	signInFirst time.Duration
	signInMax   time.Duration
	signInWait  func(context.Context, time.Duration) error
	// recheckEvery is how often a hold looks for its session in the store; zero is OwnerCacheFor. afterAuth is a
	// test hook that runs between a streaming route's authentication and its hold.
	recheckEvery time.Duration
	afterAuth    func()
}

// Option adjusts a Console or the process Serve runs.
type Option func(*options)

// WithLogger sets the logger. The default is slog.Default().
func WithLogger(l *slog.Logger) Option { return func(o *options) { o.logger = l } }

// WithModules adds the features that register their own routes.
func WithModules(m ...Module) Option { return func(o *options) { o.modules = append(o.modules, m...) } }

// WithWatchPoll sets how often a watch stream looks at its machine's revision.
func WithWatchPoll(d time.Duration) Option { return func(o *options) { o.watchPoll = d } }

// WithKeepalive sets how long a stream may be silent before the console writes a comment to it.
func WithKeepalive(d time.Duration) Option { return func(o *options) { o.keepalive = d } }

// WithSweepEvery sets how often the expiry jobs run.
func WithSweepEvery(d time.Duration) Option { return func(o *options) { o.sweepEvery = d } }

// WithSnapshotGrace sets how recently a lane must have changed to be spared by the snapshot rule.
func WithSnapshotGrace(d time.Duration) Option { return func(o *options) { o.snapshotGrace = d } }

// WithStartupRetry sets how many times Serve tries to reach the database at start, and the first wait between
// tries, which doubles.
func WithStartupRetry(attempts int, backoff time.Duration) Option {
	return func(o *options) { o.startupAttempts, o.startupBackoff = attempts, backoff }
}

// WithMachineZone replaces the lookup of the machine's time zone (TZ, then /etc/localtime), which a console with
// no zone stored and none in its environment settles on at start.
func WithMachineZone(zone func() string) Option { return func(o *options) { o.machineZone = zone } }

// WithTimer replaces time.After for the retention schedule, so a test can say when the next run is due.
func WithTimer(after func(time.Duration) <-chan time.Time) Option {
	return func(o *options) { o.after = after }
}

// WithSignInDelays sets the delay of a wrong owner token after the first failure and the longest one, which are 1
// and 30 seconds, so a test of the sign-in rate limit does not wait for them.
func WithSignInDelays(first, longest time.Duration) Option {
	return func(o *options) { o.signInFirst, o.signInMax = first, longest }
}

// WithSignInWait replaces the delay wait, so concurrency tests can release it explicitly.
func WithSignInWait(wait func(context.Context, time.Duration) error) Option {
	return func(o *options) { o.signInWait = wait }
}

func newOptions(opts []Option) options {
	o := options{
		watchPoll: watchPoll, keepalive: protocol.WatchKeepalive, sweepEvery: sweepEvery, snapshotGrace: snapshotGrace,
		startupAttempts: startupAttempts, startupBackoff: startupBackoff, after: time.After, machineZone: MachineZone,
		signInFirst: signInFirstDelay, signInMax: signInMaxDelay, signInWait: waitSignIn,
	}
	for _, opt := range opts {
		opt(&o)
	}
	if o.logger == nil {
		o.logger = slog.Default()
	}
	return o
}

// New builds a console on an opened, migrated store. It registers the routes of the core and of every module.
func New(cfg Config, st *store.Store, opts ...Option) (*Console, error) {
	o := newOptions(opts)
	if cfg.Provider() == nil {
		return nil, errors.New("console: the configuration has no access provider: read it with LoadConfig")
	}
	c := &Console{
		cfg: cfg, st: st, log: o.logger, opts: o, access: cfg.Provider(),
		signIn: newSignInLimiter(o.signInFirst, o.signInMax),
		mux:    http.NewServeMux(), hub: newHub(), lanes: newLaneBook(),
		register:    newFailureLimiter(protocol.FailedRegisterLimit, protocol.FailedRegisterWindow),
		owners:      newOwnerCache(),
		holds:       newSessionHolds(),
		closing:     make(chan struct{}),
		zoneChanged: make(chan struct{}, 1),
	}
	st.StartLiveness()
	c.routes()
	routes := &Routes{c: c}
	for _, m := range o.modules {
		if err := m.Register(routes); err != nil {
			return nil, fmt.Errorf("console: register module %T: %w", m, err)
		}
		if d, ok := m.(DesiredContributor); ok {
			c.contributors = append(c.contributors, d)
		}
		if r, ok := m.(RevokeListener); ok {
			c.revoked = append(c.revoked, r)
		}
		if h, ok := m.(SettingsHook); ok {
			c.settingsHooks = append(c.settingsHooks, h)
		}
		if l, ok := m.(CommandListener); ok {
			c.commands = append(c.commands, l)
		}
		if rc, ok := m.(RelayClaimer); ok {
			c.claimers = append(c.claimers, rc)
		}
	}
	// The relay route is the console's once a module asks for relays (worker-protocol.md, "On-demand relay
	// WebSocket").
	if len(c.claimers) > 0 {
		c.handleMachine(protocol.PatternRelay, c.relayRoute, routeConfig{streaming: true, epoch: true})
	}
	c.mux.HandleFunc("/", c.notFound)
	return c, nil
}

// Handler is the whole console as one http.Handler: the routes behind the middleware that recovers from a panic,
// logs the request and sets the headers every answer carries.
func (c *Console) Handler() http.Handler {
	return c.recoverer(c.logRequests(c.securityHeaders(c.admit(c.mux))))
}

// Hub returns the hub that wakes watch streams and the event stream. A module that changes a machine's desired
// state or appends events pokes it after it commits.
func (c *Console) Hub() *Hub { return c.hub }

// Store returns the console's store.
func (c *Console) Store() *store.Store { return c.st }

// Config returns the configuration the console runs on.
func (c *Console) Config() Config { return c.cfg }

// Close tells every stream to end. Serve calls it when the process is asked to stop, before it waits for the
// requests in flight.
func (c *Console) Close() { c.closeOnce.Do(func() { close(c.closing) }) }

// Closing is closed when the console starts to shut down, for a handler that holds a request open.
func (c *Console) Closing() <-chan struct{} { return c.closing }

func (c *Console) notFound(w http.ResponseWriter, _ *http.Request) {
	protocol.WriteError(w, protocol.NewError(protocol.CodeNotFound, "no such route"))
}

// now is the console's clock, which is the store's, so that a test that moves one moves both.
func (c *Console) now() time.Time { return c.st.Now() }

func (c *Console) nowMs() int64 { return c.now().UnixMilli() }

// Sweep runs one pass of the expiry jobs: it marks the machines whose heartbeat went stale, ends the launches no
// machine took, and expires the messages and approvals nobody answered in time. The process runs it every few
// seconds; tests call it after they move the clock.
func (c *Console) Sweep(ctx context.Context) error {
	var errs []error
	if ids, err := c.st.MarkUnreachable(ctx, protocol.MachineStaleAfter); err != nil {
		errs = append(errs, fmt.Errorf("mark unreachable: %w", err))
	} else if len(ids) > 0 {
		c.log.Info("machines went unreachable", "count", len(ids))
		c.hub.Poke()
	}
	if ended, err := c.st.ExpireLaunches(ctx); err != nil {
		errs = append(errs, fmt.Errorf("expire launches: %w", err))
	} else if len(ended) > 0 {
		c.log.Info("launches expired", "count", len(ended))
		c.hub.Poke()
	}
	if n, err := c.st.ExpireMessages(ctx); err != nil {
		errs = append(errs, fmt.Errorf("expire messages: %w", err))
	} else if n > 0 {
		c.log.Info("messages expired", "count", n)
		c.hub.Poke()
	}
	if n, err := c.st.ExpireApprovals(ctx); err != nil {
		errs = append(errs, fmt.Errorf("expire approvals: %w", err))
	} else if n > 0 {
		c.log.Info("approvals expired", "count", n)
		c.hub.Poke()
	}
	// With approvals_in_inbox off, the inbox holds no message that waits on an approval or an owner request: this hides
	// the copies an earlier release wrote, and any a change of the setting left.
	if n, err := c.st.HideApprovalCopies(ctx); err != nil {
		errs = append(errs, fmt.Errorf("hide approval copies: %w", err))
	} else if n > 0 {
		c.log.Info("approvals moved off the inbox", "count", n)
		c.hub.Poke()
	}
	if err := c.SweepDialogNotices(ctx); err != nil {
		errs = append(errs, fmt.Errorf("dialog notices: %w", err))
	}
	return errors.Join(errs...)
}

// RunRetention runs the retention job once: it expires pending approvals, rolls usage up and deletes what the
// retention table of the data model lets go of. Then, on SQLite, it writes the night's copy of the database to
// backups/ (data-model.md, SQLite file); a copy that fails is logged and fails nothing else.
func (c *Console) RunRetention(ctx context.Context) (store.RetentionReport, error) {
	report, err := c.st.RunRetention(ctx)
	if err != nil {
		return report, err
	}
	settings, err := c.st.GetSettings(ctx)
	if err != nil {
		c.log.Error("the database backup did not run", "error", err)
		return report, nil
	}
	day := c.now().In(store.LoadZone(settings.TimeZone)).Format(time.DateOnly)
	if path, err := c.st.Backup(ctx, day); err != nil {
		c.log.Error("the database backup failed", "error", err)
	} else if path != "" {
		c.log.Info("the database was copied", "path", path)
	}
	return report, nil
}
