package usage

import (
	"context"
	"path/filepath"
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

	// logins holds, by session, the Claude login detected when atcd first saw the session's drop file. It is
	// loaded from loginsPath on the first pass and saved there when it changes.
	logins       sessionLogins
	loginsPath   string
	loginsLoaded bool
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
	r := &limitsReader{dir: dir, opts: opts, now: now, state: map[string]*windowState{}, logins: sessionLogins{Sessions: map[string]sessionLogin{}}}
	if stateDir != "" {
		r.loginsPath = filepath.Join(stateDir, SessionLoginsFile)
	}
	return r
}

// due returns the readings that should be reported now. The caller holds mu through journaling and acknowledgement.
// A reading is due when
// it differs from the last one reported and the minimum gap has passed, or when it is unchanged but newer and
// the refresh interval has passed. A window whose reset time has passed is never refreshed: its reading is over.
func (r *limitsReader) due(readings []Reading, now time.Time) []Reading {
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
	return c.emitWindows(ctx, c.attributeDrops(scan))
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

// emitWindows journals each due reading, remembering only successful writes.
// The event's time is the reading's observed_at.
func (c *Collector) emitWindows(ctx context.Context, readings []Reading) int {
	h := c.host.Load()
	if h == nil {
		return 0
	}
	c.limits.mu.Lock()
	defer c.limits.mu.Unlock()
	now := c.now()
	emitted := 0
	for _, reading := range c.limits.due(readings, now) {
		spec := daemon.EventSpec{Type: protocol.EventUsageWindow, At: time.UnixMilli(reading.ObservedAt), Data: reading.Window}
		if _, err := (*h).Emit(ctx, spec); err != nil {
			c.log().Error("a window reading was not journaled", "window", reading.Window.WindowName, "error", err)
			continue
		}
		key := reading.Window.Provider + "/" + reading.Window.WindowName + "/" + reading.Window.SubscriptionKey
		c.limits.state[key] = &windowState{reported: reading.Window, observedAt: reading.ObservedAt, reportedAt: now}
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
// drop file"). A session takes the login detected when atcd first sees its drop file, with or without windows in
// it. Readings of a session of the current login carry no key here and are tagged like any other reading; a
// session of an earlier login carries that login's key and plan, and one first seen with no detected login is not
// reported once a login is detected. The logins are kept in atcd's state directory, so a restart keeps them; until
// the first detection after a start, a session with a stored login reports nothing, and every other reading goes
// out untagged and waits for detection as before. After the console secret changes, the stored keys mean nothing:
// those sessions report nothing, rather than move onto the current login.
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
	if !r.loginsLoaded {
		r.loginsLoaded = true
		stored, err := loadSessionLogins(r.loginsPath)
		if err != nil {
			c.log().Warn("the stored logins of Claude sessions could not be read; the running sessions take the login detected now",
				"path", r.loginsPath, "error", err)
		}
		r.logins = stored
	}
	changed := false
	for session := range r.logins.Sessions {
		if !scan.Files[session] {
			delete(r.logins.Sessions, session)
			changed = true
		}
	}
	if known {
		if mark := secretMark(secret); r.logins.Secret != mark {
			// Another console secret (re-enrollment, another console): a key derived with the earlier one can't
			// be compared with the current key, so its session's account is unknown.
			for session := range r.logins.Sessions {
				r.logins.Sessions[session] = sessionLogin{}
			}
			r.logins.Secret = mark
			changed = true
		}
		for session := range scan.Files {
			if _, seen := r.logins.Sessions[session]; !seen {
				r.logins.Sessions[session] = sessionLogin{Key: current.SubscriptionKey, Plan: current.PlanType}
				changed = true
			}
		}
	}
	if changed && r.loginsPath != "" {
		if err := saveSessionLogins(r.loginsPath, r.logins); err != nil {
			c.log().Warn("the logins of Claude sessions could not be saved; after a restart, the running sessions take the login detected then",
				"path", r.loginsPath, "error", err)
		}
	}

	best := map[string]Reading{}
	for _, reading := range scan.Windows {
		login, seen := r.logins.Sessions[reading.SessionID]
		switch {
		case !known:
			if seen {
				// A stored login, from before a restart: its key is checked once detection has run.
				continue
			}
		case login.Key == current.SubscriptionKey:
		case login.Key == "":
			continue
		default:
			reading.Window.SubscriptionKey = login.Key
			reading.Window.PlanType = login.Plan
		}
		key := reading.Window.WindowName + "/" + reading.Window.SubscriptionKey
		if old, seen := best[key]; !seen || reading.ObservedAt > old.ObservedAt {
			best[key] = reading
		}
	}
	out := make([]Reading, 0, len(best))
	for _, key := range sortedKeys(best) {
		out = append(out, best[key])
	}
	return out
}
