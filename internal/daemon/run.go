package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/journal"
	"github.com/bkuberek/codeatc/internal/daemon/localsock"
	"github.com/bkuberek/codeatc/internal/otel"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/version"
)

// Config is everything `atcd run` needs. The zero value is the production configuration: the default state
// directory, the receiver on 127.0.0.1:7319, no discovery, and every wait as the spec sets it. The fields are
// seams for the parts that later tasks add and for tests.
type Config struct {
	// Paths is the state directory. The default is DefaultPaths.
	Paths Paths
	// OTLPAddr is where the telemetry receiver listens. The default is otel.DefaultAddr, and "off" starts none.
	OTLPAddr string
	// Source discovers sessions. The default is NoSource, which finds nothing: `atcd run` puts session discovery
	// here (internal/daemon/discover, built by cmd/atcd), and a test of the loops puts its own.
	Source SessionSource
	// Handler applies desired state. The default says what it was asked and does nothing.
	Handler DesiredHandler
	// Telemetry takes the batches the receiver accepts. The default is Metrics' sink when Metrics is set, and
	// otherwise one that counts them.
	Telemetry otel.Sink
	// Metrics labels and rolls up the telemetry and reads the provider limit files (metrics.md). The default is
	// none.
	Metrics Metrics
	// Delivery puts the console's messages into this machine's sessions (messaging.md). It also handles the
	// messages item of desired state, beside Handler. The default is none, and atcd then says it was asked to
	// deliver and does not.
	Delivery Delivery
	// Logger is where atcd logs. The default is slog's default logger.
	Logger *slog.Logger
	// Home is the home directory whose provider credentials atcd never attaches to a message. The default is the
	// user's.
	Home string
	// Version is atcd's version. The default is the build's.
	Version string

	// Timing scales every wait; tests of the loops set it.
	Timing Timing
	// Wake delivers a token when the machine woke from sleep. The default is the detector of atcd.
	Wake <-chan struct{}
	// Sampler measures the machine, and Prober finds its tools. The defaults read this machine.
	Sampler Sampler
	Prober  *Prober
	// Procs reads the process table for the walk of the local socket. The default is this machine's.
	Procs localsock.ProcReader
	// Dial builds the link to the console. The default is the HTTP client of internal/protocol/link.
	Dial func(Identity, string) (link.Link, error)
	// Now is the clock. The default is time.Now.
	Now func() time.Time
	// JournalOptions adjust the journal (caps and retention, for tests).
	JournalOptions []journal.Option
	// Facts replace what the manifest says of the host. The default reads this host; only the demo sets them.
	Facts *Facts
}

func (c Config) withDefaults() (Config, error) {
	if c.Paths.Dir == "" {
		paths, err := DefaultPaths()
		if err != nil {
			return c, &ExitError{Code: ExitFailure, Err: err}
		}
		c.Paths = paths
	}
	if c.OTLPAddr == "" {
		c.OTLPAddr = otel.DefaultAddr
	}
	if c.Source == nil {
		c.Source = NoSource{}
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	if c.Handler == nil {
		c.Handler = logDesired{log: c.Logger, delivers: c.Delivery != nil}
	}
	if c.Delivery != nil {
		c.Handler = Handlers{c.Handler, c.Delivery}
	}
	if c.Telemetry == nil && c.Metrics != nil {
		c.Telemetry = c.Metrics.Sink()
	}
	if c.Telemetry == nil {
		c.Telemetry = countingSink(c.Logger)
	}
	if c.Version == "" {
		c.Version = version.Version
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	home, _ := os.UserHomeDir()
	if c.Home == "" {
		c.Home = home
	}
	if c.Sampler == nil {
		c.Sampler = NewSystemSampler(home)
	}
	if c.Prober == nil {
		c.Prober = NewProber(home)
	}
	if c.Procs == nil {
		c.Procs = localsock.SystemProcs()
	}
	if c.Dial == nil {
		c.Dial = defaultDial
	}
	return c, nil
}

// defaultDial builds the HTTP link to the console of an identity.
func defaultDial(identity Identity, credential string) (link.Link, error) {
	client, err := link.New(link.ServerLink{URL: identity.ConsoleURL, CASHA256: identity.CASHA256})
	if err != nil {
		return nil, err
	}
	return client.WithIdentity(identity.MachineID, credential), nil
}

// countingSink is the telemetry sink of a daemon that has none of its own: it takes every batch and says
// nothing of it beyond a debug line.
func countingSink(log *slog.Logger) otel.Sink {
	return otel.SinkFunc(func(batch otel.Batch) error {
		log.Debug("telemetry received", "signal", batch.Signal, "records", len(batch.Records))
		return nil
	})
}

// daemon is a running atcd.
type daemon struct {
	idleStopLocks sync.Map
	cfg           Config
	log           *slog.Logger
	startedAt     time.Time

	identity Identity
	journal  *journal.Journal
	queue    *Queue
	machine  *Machine
	loop     *linkLoop
	state    *linkState
	resolver *localsock.Resolver

	otlpMu   sync.Mutex
	otlpAddr string
	otlpUp   bool
}

// Run is `atcd run`. It takes the daemon's lock, loads the identity that `atcd join` wrote, opens the journal,
// and then keeps the link to the console, the local socket and the telemetry receiver until the context ends.
// It returns nil after a clean shutdown, and an error that ExitCode turns into the status of atcd: 4 for a lock
// another atcd holds or a second stale epoch, 3 for a console that does not accept this protocol, and 1 for
// anything atcd cannot start with.
func Run(ctx context.Context, cfg Config) error {
	cfg, err := cfg.withDefaults()
	if err != nil {
		return err
	}
	d := &daemon{cfg: cfg, log: cfg.Logger, startedAt: cfg.Now()}
	if err := cfg.Paths.EnsureDir(); err != nil {
		return &ExitError{Code: ExitFailure, Err: err}
	}
	lock, err := acquireLock(cfg.Paths.Lock)
	if err != nil {
		if errors.Is(err, ErrAlreadyRunning) {
			return &ExitError{Code: ExitDuplicateProcess, Err: fmt.Errorf("%w (the lock is %s)", err, cfg.Paths.Lock)}
		}
		return &ExitError{Code: ExitFailure, Err: err}
	}
	defer lock.release()
	// A labd from before the rename to CodeATC that still runs holds the old lock in the same directory, which the
	// move kept (deployment.md, "Old directories").
	if err := checkOldLock(filepath.Join(cfg.Paths.Dir, OldLockFile)); err != nil {
		if errors.Is(err, ErrAlreadyRunning) {
			return &ExitError{Code: ExitDuplicateProcess, Err: fmt.Errorf("a labd from before the rename still runs (it holds %s/%s): stop it first", cfg.Paths.Dir, OldLockFile)}
		}
		return &ExitError{Code: ExitFailure, Err: err}
	}

	identity, credential, err := cfg.Paths.LoadIdentity()
	if err != nil {
		return &ExitError{Code: ExitFailure, Err: err}
	}
	d.identity = identity
	client, err := cfg.Dial(identity, credential)
	if err != nil {
		return &ExitError{Code: ExitFailure, Err: fmt.Errorf("the console address in %s is unusable: %w", cfg.Paths.Identity, err)}
	}
	if closer, ok := client.(interface{ Close() }); ok {
		defer closer.Close()
	}
	if err := d.openJournal(ctx); err != nil {
		return &ExitError{Code: ExitFailure, Err: err}
	}
	defer d.journal.Close()
	server, err := localsock.Listen(cfg.Paths.Socket, localsock.WithLogger(d.log))
	if err != nil {
		return &ExitError{Code: ExitFailure, Err: fmt.Errorf("the local socket: %w", err)}
	}
	if err := linkOldSocket(cfg.Paths); err != nil {
		d.log.Warn("the old socket path does not reach atcd: a lab mcp from before the rename cannot connect", "err", err)
	}

	d.queue = NewQueue(d.journal, cfg.Now)
	d.machine = NewMachine(cfg.Prober, cfg.Sampler, cfg.Now, d.log)
	d.machine.facts = cfg.Facts
	d.state = newLinkState(identity.ConsoleURL, credential, cfg.Now)
	d.resolver = &localsock.Resolver{Procs: cfg.Procs, Sessions: d.liveRows}

	parent := ctx
	ctx, stop := context.WithCancel(parent)
	defer stop()
	wake := cfg.Wake
	var wg sync.WaitGroup
	if wake == nil {
		detected := make(chan struct{}, 1)
		wake = detected
		wg.Add(1)
		go func() {
			defer wg.Done()
			watchSleep(ctx, cfg.Timing, detected)
		}()
	}
	d.loop = &linkLoop{
		log: d.log, timing: cfg.Timing, now: cfg.Now, paths: cfg.Paths, version: cfg.Version,
		link: client, identity: identity, credential: credential,
		journal: d.journal, queue: d.queue, machine: d.machine, source: cfg.Source, handler: cfg.Handler,
		state: d.state, wake: wake, registry: make(chan struct{}, 1),
	}

	// The default sampler looks at the volumes of the project registry, which the loop keeps.
	if sampler, ok := cfg.Sampler.(*SystemSampler); ok && sampler.Roots == nil {
		sampler.Roots = func() []string { return projectRoots(hostOf{d}.Projects()) }
	}

	if sampler, ok := cfg.Sampler.(*SystemSampler); ok {
		sampler.WorktreeRoot = func() string { return hostOf{d}.WorktreeRoot() }
	}
	// A handler that needs the daemon's host (launches, stops and relays) gets it before the link opens.
	if binder, ok := cfg.Handler.(Binder); ok {
		if err := binder.Bind(ctx, handlerHost{hostOf{d}}); err != nil {
			return &ExitError{Code: ExitFailure, Err: fmt.Errorf("the desired-state handler could not start: %w", err)}
		}
		defer binder.Wait()
	}

	linkDone, socketDone := make(chan error, 1), make(chan error, 1)
	wg.Add(2)
	go func() {
		defer wg.Done()
		linkDone <- d.loop.run(ctx)
	}()
	go func() {
		defer wg.Done()
		socketDone <- server.Serve(ctx, d.localHandler())
	}()
	wg.Add(2)
	go func() {
		defer wg.Done()
		d.runSource(ctx)
	}()
	go func() {
		defer wg.Done()
		d.maintain(ctx)
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		d.watchCheckouts(ctx)
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		d.watchWorktrees(ctx)
	}()
	if cfg.Metrics != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.runMetrics(ctx)
		}()
	}
	if cfg.Delivery != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.runDelivery(ctx)
		}()
	}
	d.startTelemetry(ctx, &wg)

	d.log.Info("atcd is running", "machine", identity.Name, "machine_id", identity.MachineID, "console", identity.ConsoleURL,
		"state_dir", cfg.Paths.Dir, "version", cfg.Version)
	var result error
	select {
	case <-parent.Done():
	case err := <-linkDone:
		switch {
		case errors.Is(err, errRejoined):
		case err != nil:
			result = err
		case parent.Err() == nil:
			result = errors.New("the link to the console ended")
		}
	case err := <-socketDone:
		if parent.Err() == nil {
			if err == nil {
				err = errors.New("it ended")
			}
			result = &ExitError{Code: ExitFailure, Err: fmt.Errorf("the local socket stopped: %w", err)}
		}
	}
	stop()
	wg.Wait()
	return result
}

// openJournal opens the journal and ties it to this machine. A journal of another machine, left by an earlier
// join, is moved aside with its events, and a new one takes its place: those events are not the new machine's.
func (d *daemon) openJournal(ctx context.Context) error {
	open := func() (*journal.Journal, error) { return journal.Open(d.cfg.Paths.Journal, d.cfg.JournalOptions...) }
	j, err := open()
	if err != nil {
		return fmt.Errorf("the journal %s: %w", d.cfg.Paths.Journal, err)
	}
	switch err := j.Bind(ctx, d.identity.MachineID); {
	case err == nil:
	case errors.Is(err, journal.ErrOtherMachine):
		_ = j.Close()
		aside, moveErr := journal.MoveAside(d.cfg.Paths.Journal, fmt.Sprintf("replaced-%d", d.cfg.Now().Unix()))
		if moveErr != nil {
			return moveErr
		}
		d.log.Warn("the journal belonged to another machine; it was moved aside", "to", aside)
		if j, err = open(); err != nil {
			return err
		}
		if err := j.Bind(ctx, d.identity.MachineID); err != nil {
			_ = j.Close()
			return err
		}
	default:
		_ = j.Close()
		return err
	}
	d.journal = j
	return nil
}

// liveRows returns the rows that discovery reports, for the walk of the local socket.
func (d *daemon) liveRows() []protocol.SessionRow {
	rows, _ := d.cfg.Source.Snapshot()
	return rows
}

// runSource runs session discovery and starts it again, after a pause, when it ends with an error: atcd keeps
// running whatever discovery does.
func (d *daemon) runSource(ctx context.Context) {
	for ctx.Err() == nil {
		err := d.cfg.Source.Run(ctx, hostOf{d})
		if ctx.Err() != nil {
			return
		}
		d.log.Error("session discovery ended; starting it again", "error", err)
		if err := link.Sleep(ctx, d.cfg.Timing.D(5*time.Second)); err != nil {
			return
		}
	}
}

// runMetrics runs the metrics part of atcd and starts it again, after a pause, when it ends with an error.
func (d *daemon) runMetrics(ctx context.Context) {
	for ctx.Err() == nil {
		err := d.cfg.Metrics.Run(ctx, hostOf{d}, d.cfg.Source)
		if ctx.Err() != nil {
			return
		}
		d.log.Error("the metrics part ended; starting it again", "error", err)
		if err := link.Sleep(ctx, d.cfg.Timing.D(5*time.Second)); err != nil {
			return
		}
	}
}

// runDelivery runs the delivery part of atcd and starts it again, after a pause, when it ends with an error.
func (d *daemon) runDelivery(ctx context.Context) {
	for ctx.Err() == nil {
		err := d.cfg.Delivery.Run(ctx, hostOf{d}, d.cfg.Source)
		if ctx.Err() != nil {
			return
		}
		d.log.Error("message delivery ended; starting it again", "error", err)
		if err := link.Sleep(ctx, d.cfg.Timing.D(5*time.Second)); err != nil {
			return
		}
	}
}

// Maintenance of the journal: the rollup cap and the deletion of what was confirmed long ago.
const (
	capEvery   = time.Minute
	pruneEvery = 10 * time.Minute
)

// maintain applies the journal's caps while the console is away as much as while it is there.
func (d *daemon) maintain(ctx context.Context) {
	tick := time.NewTicker(d.cfg.Timing.D(capEvery))
	defer tick.Stop()
	var lastPrune time.Time
	for {
		if dropped, err := d.journal.EnforceRollupCap(ctx); err != nil && ctx.Err() == nil {
			d.log.Error("the rollup cap could not be applied", "error", err)
		} else if dropped > 0 {
			d.log.Warn("the console has been away long enough that rollups were dropped from the journal", "rollups", dropped)
		}
		if lastPrune.IsZero() || d.cfg.Now().Sub(lastPrune) >= d.cfg.Timing.D(pruneEvery) {
			lastPrune = d.cfg.Now()
			if _, err := d.journal.Prune(ctx); err != nil && ctx.Err() == nil {
				d.log.Error("confirmed events could not be pruned", "error", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// startTelemetry starts the OTLP receiver on loopback. A receiver that cannot bind does not stop atcd: it raises
// the machine warning otlp_unavailable, as metrics.md says.
func (d *daemon) startTelemetry(ctx context.Context, wg *sync.WaitGroup) {
	addr := d.cfg.OTLPAddr
	if addr == "off" {
		return
	}
	d.otlpMu.Lock()
	d.otlpAddr = addr
	d.otlpMu.Unlock()
	listener, err := otel.Listen(addr)
	if err != nil {
		attrs := []any{"addr", addr, "error", err}
		if holder := portHolder(ctx, addr); holder != "" {
			attrs = append(attrs, "held_by", holder)
		}
		d.log.Error("the telemetry receiver cannot listen; the CLIs' telemetry is lost until atcd restarts", attrs...)
		d.machine.SetWarning(protocol.WarnOTLPUnavailable, true)
		return
	}
	d.otlpMu.Lock()
	d.otlpAddr, d.otlpUp = listener.Addr().String(), true
	d.otlpMu.Unlock()
	receiver := otel.NewReceiver(d.cfg.Telemetry, otel.WithReporter(func(err error) {
		d.log.Warn("the telemetry receiver could not take a request", "error", err)
	}))
	wg.Add(1)
	go func() {
		defer wg.Done()
		err := otel.Serve(ctx, listener, receiver)
		d.otlpMu.Lock()
		d.otlpUp = false
		d.otlpMu.Unlock()
		if err != nil && ctx.Err() == nil {
			d.log.Error("the telemetry receiver stopped", "error", err)
			d.machine.SetWarning(protocol.WarnOTLPUnavailable, true)
		}
	}()
}

// hostOf is the Host that sources and later parts of atcd see.
type hostOf struct{ d *daemon }

var _ Host = hostOf{}

func (h hostOf) Emit(ctx context.Context, event EventSpec) (protocol.Event, error) {
	if event.Type == "message.report" || event.Type == "session.command_typed" {
		if err := h.InvalidateIdleStop(ctx, event.LaneID, event.Generation); err != nil {
			return protocol.Event{}, err
		}
	}
	// A window reading waits for its provider's first subscription detection after atcd starts, so it is journaled
	// with the login's key (metrics.md, "Subscription detection and assignment"). Its caller learns nothing of the
	// wait: no source reads the event Emit returns.
	if holder, ok := h.d.cfg.Metrics.(interface{ HoldUsage(EventSpec) bool }); ok && holder.HoldUsage(event) {
		return protocol.Event{}, nil
	}
	if tagger, ok := h.d.cfg.Metrics.(interface{ TagUsage(EventSpec) EventSpec }); ok {
		event = tagger.TagUsage(event)
	}
	return h.d.queue.Emit(ctx, event)
}

// WorktreeRoot is the machine's worktree root from the last desired state (worker-protocol.md, "Desired state"): ""
// before the first one and while the console names none, and ~/development/.worktrees below the home from a console
// that sends no root.
func (h hostOf) WorktreeRoot() string {
	root := h.d.loop.worktreeRoot.Load()
	switch {
	case root == nil:
		return ""
	case !root.named:
		return protocol.WorktreeRoot(h.d.cfg.Home)
	}
	return root.root
}

func (h hostOf) Projects() []protocol.ProjectRef {
	if projects := h.d.loop.projects.Load(); projects != nil {
		return *projects
	}
	return nil
}

func (h hostOf) SetWarning(code string, active bool) { h.d.machine.SetWarning(code, active) }

func (h hostOf) SetParseRejects(count int) { h.d.machine.SetParseRejects(count) }

func (h hostOf) Logger() *slog.Logger { return h.d.log }
