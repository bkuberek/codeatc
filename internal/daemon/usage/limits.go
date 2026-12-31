package usage

import (
	"context"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// The timing of the window readers.
const (
	// LimitsPoll is how often the drop directory is read.
	LimitsPoll = 5 * time.Second
	// WindowMinGap is the least time between two readings of one window that atcd reports. The console keeps one
	// reading per minute and drops the others (data-model.md, "Usage snapshots"), so more would be wasted.
	WindowMinGap = time.Minute
	// WindowRefresh is how often an unchanged reading is reported again, so the console keeps it fresh while
	// the status line still writes it (freshness: observed in the last 15 minutes).
	WindowRefresh = 5 * time.Minute
)

// LimitsOptions configure the window readers.
type LimitsOptions struct {
	// Poll, MinGap and Refresh override LimitsPoll, WindowMinGap and WindowRefresh, for tests.
	Poll, MinGap, Refresh time.Duration
	// Dir is the drop directory. The default is <StateDir>/claude-limits.
	Dir string
	// Probe configures the optional `account/rateLimits/read` probe of Codex.
	Probe CodexProbeOptions
}

// limitsReader reads the drop directory and decides which readings are worth an event.
type limitsReader struct {
	dir  string
	opts LimitsOptions
	now  func() time.Time

	mu    sync.Mutex
	state map[string]*windowState

	// logins holds, by session, the Claude login detected when atcd first saw the session's drop file.
	logins map[string]sessionLogin
}

// sessionLogin is the Claude login a session started under, and the console secret its key was derived with.
type sessionLogin struct {
	subscription protocol.UsageSubscription
	secret       string
}

// windowState is what was last reported of one window.
type windowState struct {
	reported   protocol.UsageWindow
	observedAt int64
	reportedAt time.Time
}

func newLimitsReader(stateDir string, opts LimitsOptions, now func() time.Time) *limitsReader {
	if opts.Poll <= 0 {
		opts.Poll = LimitsPoll
	}
	if opts.MinGap <= 0 {
		opts.MinGap = WindowMinGap
	}
	if opts.Refresh <= 0 {
		opts.Refresh = WindowRefresh
	}
	dir := opts.Dir
	if dir == "" && stateDir != "" {
		dir = filepath.Join(stateDir, LimitsDirName)
	}
	return &limitsReader{dir: dir, opts: opts, now: now, state: map[string]*windowState{}, logins: map[string]sessionLogin{}}
}

// due returns the readings that should be reported now, and remembers them as reported. A reading is due when
// it differs from the last one reported and the minimum gap has passed, or when it is unchanged but newer and
// the refresh interval has passed. A window whose reset time has passed is never refreshed: its reading is over.
func (r *limitsReader) due(readings []Reading, now time.Time) []Reading {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Reading
	for _, reading := range readings {
		key := reading.Window.Provider + "/" + reading.Window.WindowName + "/" + reading.Window.SubscriptionKey
		prev := r.state[key]
		switch {
		case prev == nil:
		case prev.reported == reading.Window:
			expired := reading.Window.ResetsAt > 0 && reading.Window.ResetsAt <= now.UnixMilli()
			if expired || reading.ObservedAt <= prev.observedAt || now.Sub(prev.reportedAt) < r.opts.Refresh {
				continue
			}
		case now.Sub(prev.reportedAt) < r.opts.MinGap:
			continue
		}
		r.state[key] = &windowState{reported: reading.Window, observedAt: reading.ObservedAt, reportedAt: now}
		out = append(out, reading)
	}
	return out
}

// pollLimits reads the drop directory once and journals the windows that are due. It returns how many.
func (c *Collector) pollLimits(ctx context.Context) int {
	h := c.host.Load()
	if h == nil || c.limits.dir == "" {
		return 0
	}
	scan, err := c.readDrops()
	if err != nil {
		c.log().Warn("the status line drop directory could not be read", "error", err)
		return 0
	}
	if scan.Ignored > 0 {
		c.log().Debug("status line drop files ignored", "files", scan.Ignored)
	}
	if sessions, due := c.watch.silent(scan.Files, c.now()); due {
		c.log().Warn("live Claude sessions have no status line drop file: the status line writes none for atcd, so Claude's windows, cost and context are not read on this machine",
			"sessions", sessions, "dir", c.limits.dir, "after", SilentStatusLineAfter.String())
	}
	return c.emitWindows(ctx, c.limits.due(c.attributeDrops(scan), c.now()))
}

// readDrops reads the drop directory into the books of costs and context readings.
func (c *Collector) readDrops() (Scan, error) {
	scan, err := ScanDropDir(c.limits.dir, c.now())
	if err != nil {
		return scan, err
	}
	c.costs.replace(scan.Costs)
	c.contexts.replace(scan.Contexts)
	c.dropsRead.Store(true)
	return scan, nil
}

// firstDrops reads the drop directory when discovery asks for a session's cost or context before the first poll,
// so the first usage.session after atcd starts already has the status line's figures.
func (c *Collector) firstDrops() {
	if c.dropsRead.Load() || c.limits.dir == "" {
		return
	}
	if _, err := c.readDrops(); err != nil {
		c.log().Warn("the status line drop directory could not be read", "error", err)
		c.dropsRead.Store(true)
	}
}

// emitWindows journals one usage.window event per reading. The event's time is the reading's observed_at.
func (c *Collector) emitWindows(ctx context.Context, readings []Reading) int {
	h := c.host.Load()
	if h == nil {
		return 0
	}
	emitted := 0
	for _, reading := range readings {
		spec := daemon.EventSpec{Type: protocol.EventUsageWindow, At: time.UnixMilli(reading.ObservedAt), Data: reading.Window}
		if _, err := (*h).Emit(ctx, spec); err != nil {
			c.log().Error("a window reading was not journaled", "window", reading.Window.WindowName, "error", err)
			continue
		}
		emitted++
	}
	return emitted
}

// runLimits reads the status line's drop files every few seconds, and probes Codex when the configuration
// asks for it. It creates the drop directory first.
func (c *Collector) runLimits(ctx context.Context) {
	if c.limits.dir == "" {
		return
	}
	if err := ensureDir(c.limits.dir); err != nil {
		c.log().Warn("the status line drop directory could not be created; Claude's windows will not be read", "error", err)
		return
	}
	tick := time.NewTicker(c.limits.opts.Poll)
	defer tick.Stop()
	probe := newCodexProbe(c.limits.opts.Probe, c)
	for {
		c.pollLimits(ctx)
		probe.maybe(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// attributeDrops gives each status line reading the Claude login of its session, and returns the newest reading of
// each window per login. A Claude session keeps the token of the login it started under, so after a login change
// the sessions started before it go on reporting the earlier account's windows (metrics.md, "Claude status line
// drop file"). A session takes the login detected when atcd first sees its drop file. Readings of a session of the
// current login carry no key here and are tagged like any other reading; a session of an earlier login carries
// that login's key and plan, and one first seen with no detected login is not reported once a login is detected.
// Before the first detection every reading goes out untagged, and waits for it as before.
func (c *Collector) attributeDrops(scan Scan) []Reading {
	d := c.subscriptions
	d.mu.RLock()
	current, known := d.current[protocol.ProviderClaude]
	secret := d.secret
	d.mu.RUnlock()
	known = known && secret != ""

	r := c.limits
	r.mu.Lock()
	defer r.mu.Unlock()
	for session := range r.logins {
		if !scan.Files[session] {
			delete(r.logins, session)
		}
	}
	best := map[string]Reading{}
	var order []string
	for _, reading := range scan.BySession {
		if known {
			login, seen := r.logins[reading.SessionID]
			if !seen || login.secret != secret {
				login = sessionLogin{subscription: current, secret: secret}
				r.logins[reading.SessionID] = login
			}
			if login.subscription.SubscriptionKey != current.SubscriptionKey {
				if login.subscription.SubscriptionKey == "" {
					continue
				}
				reading.Window.SubscriptionKey = login.subscription.SubscriptionKey
				reading.Window.PlanType = login.subscription.PlanType
			}
		}
		key := reading.Window.WindowName + "/" + reading.Window.SubscriptionKey
		old, seen := best[key]
		if !seen {
			order = append(order, key)
		}
		if !seen || reading.ObservedAt > old.ObservedAt {
			best[key] = reading
		}
	}
	sort.Strings(order)
	out := make([]Reading, 0, len(order))
	for _, key := range order {
		out = append(out, best[key])
	}
	return out
}
