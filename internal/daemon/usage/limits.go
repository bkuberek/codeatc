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
	return &limitsReader{dir: dir, opts: opts, now: now, state: map[string]*windowState{}}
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
	return c.emitWindows(ctx, scan.Windows)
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
