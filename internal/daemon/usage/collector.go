package usage

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/agentenv"
	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/otel"
	"github.com/bkuberek/codeatc/internal/pricing"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// The timing of metrics.md, "Rollups" and "Joining sessions".
const (
	// MinuteGrace is how long after its end a minute stays open for late points.
	MinuteGrace = 20 * time.Second
	// HoldFor is how long points wait for a discovery record that does not exist yet.
	HoldFor = 30 * time.Second
	// DefaultTick is how often the collector looks at its clock.
	DefaultTick = 2 * time.Second

	minuteMs = int64(60_000)
	// maxHeld bounds the points that wait for a record, so a flood of unknown sessions cannot grow memory.
	maxHeld = 20000
	// futureSkew and pastSkew bound how far a point's own time may be from its arrival before the arrival
	// time replaces it.
	futureSkew = 5 * time.Minute
	pastSkew   = time.Hour
	// keepWorking is how many minutes of "which Codex sessions were working" the collector remembers.
	keepWorking = 10
)

// ErrClosed is the answer of a collector that has flushed its minutes and stopped: the receiver turns it into a
// 503, so the CLI tries again later.
var ErrClosed = errors.New("the usage collector has stopped")

// Host is what the collector needs of atcd: daemon.Host satisfies it.
type Host interface {
	Emit(ctx context.Context, event daemon.EventSpec) (protocol.Event, error)
	Projects() []protocol.ProjectRef
	SetWarning(code string, active bool)
	Logger() *slog.Logger
}

// Options configure a Collector. Machine is the only one that is required.
type Options struct {
	// Machine is the name that labels every point as host.name.
	Machine string
	// Home is the home directory: the Claude settings file and the worktree rule of the project resolver.
	Home string
	// StateDir is atcd's state directory; the Claude limit files are in its claude-limits directory.
	StateDir string
	// Env is the agents' environment (agentenv): subscription detection reads Claude Code's metadata under its
	// CLAUDE_CONFIG_DIR and runs Codex with its CODEX_HOME, as the agents do. The default is the policy of Home.
	Env func(context.Context) ([]string, error)
	// Prices is the price table. The default is pricing.Default().
	Prices *pricing.Table
	// Now is the clock. The default is time.Now.
	Now func() time.Time
	// Logger receives what the collector logs. The default is the host's.
	Logger *slog.Logger

	// Grace, Hold and Tick override MinuteGrace, HoldFor and DefaultTick, for tests.
	Grace, Hold, Tick time.Duration

	// ForwardEndpoint is the optional collector that redacted OTLP is posted to (otlp_forward_endpoint).
	ForwardEndpoint string
	// ForwardLabels adds the labels of metrics.md to every forwarded data point and log record
	// (otlp_forward_labels). Off by default: the forward is the CLI's request, redacted and otherwise unchanged.
	ForwardLabels bool
	// ForwardPassHeaders names headers, besides every x-* header, that a forwarded request carries over from the
	// request atcd received (ATCD_OTLP_FORWARD_PASS_HEADERS).
	ForwardPassHeaders []string
	// ForwardRequireHeader, when set, restricts the forward to requests that carry this header
	// (ATCD_OTLP_FORWARD_REQUIRE_HEADER); the others are skipped silently.
	ForwardRequireHeader string
	// HTTP posts forwarded requests. The default has a 5-second timeout.
	HTTP *http.Client

	// Limits configure the readers of subscription windows.
	Limits LimitsOptions
	// Backfill configures the ccusage backfill. It is off when Backfill.Command is empty.
	Backfill BackfillOptions
}

// Stats counts what the collector did, for tests and for the debug log.
type Stats struct {
	Records      int64 // data points and log records accepted
	Unknown      int64 // records of neither provider
	Held         int64 // records that waited for a discovery record
	Unattributed int64 // records that no session could label
	Rollups      int64 // usage.minute events journaled
	EmitErrors   int64 // rollups the journal refused
	Forwarded    int64 // requests posted to the external collector
	ForwardFails int64 // requests that were not (failed posts and a full queue)
}

// Collector turns what the CLIs send into usage events: it labels each point with the session it belongs to,
// sums the points into one rollup per session, model and minute, and journals the rollup when its minute
// closes. It also reads the subscription windows (limits.go) and runs the backfill (backfill.go). It is the
// telemetry sink of atcd, and the Metrics of its configuration.
type Collector struct {
	subscriptions *subscriptionDetector
	opts          Options
	prices        *pricing.Table
	now           func() time.Time

	host     atomic.Pointer[Host]
	dir      *directory
	projects *ProjectResolver

	mu            sync.Mutex
	closed        bool
	series        *seriesTracker
	open          map[int64]map[bucketKey]*bucket
	held          []heldPoint
	working       map[int64]map[string]bool
	closedThrough int64
	lastPrune     time.Time
	stats         Stats

	forwarder *forwarder
	limits    *limitsReader
	costs     *costBook
	contexts  *contextBook
	watch     *dropWatch
	// dropsRead says the drop directory has been read into costs and contexts at least once.
	dropsRead atomic.Bool
}

type bucketKey struct {
	provider, psid, model, subscriptionKey string
}

// heldPoint is a point that waits for the discovery record of its session.
type heldPoint struct {
	point
	deadline time.Time
}

// point is one accepted record with what the sums need of it.
type point struct {
	rec          otel.Record
	at           int64
	value        float64
	count        int64
	psid         string
	model        string
	received     time.Time
	subscription protocol.UsageSubscription
}

var _ daemon.Metrics = (*Collector)(nil)

// New returns a collector. It does nothing until Run, or Attach and Step in a test; its Sink may take points
// before that, and holds the ones whose session it cannot yet name.
func New(opts Options) *Collector {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Prices == nil {
		opts.Prices = pricing.Default()
	}
	if opts.Grace <= 0 {
		opts.Grace = MinuteGrace
	}
	if opts.Hold <= 0 {
		opts.Hold = HoldFor
	}
	if opts.Tick <= 0 {
		opts.Tick = DefaultTick
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Env == nil {
		opts.Env = agentenv.New(opts.Home).Environment
	}
	c := &Collector{
		opts: opts, prices: opts.Prices, now: opts.Now,
		subscriptions: newSubscriptionDetector(opts.Now()), series: newSeriesTracker(), open: map[int64]map[bucketKey]*bucket{}, working: map[int64]map[string]bool{},
	}
	c.projects = NewProjectResolver(c.registry, opts.Home, opts.Now)
	// The machine's root as the daemon's host keeps it from desired state, "" for none; a host that keeps no root has
	// the default below the home.
	c.projects.WorktreeRoot = func() string {
		h := c.host.Load()
		if h == nil {
			return ""
		}
		if roots, ok := (*h).(interface{ WorktreeRoot() string }); ok {
			return roots.WorktreeRoot()
		}
		return protocol.WorktreeRoot(opts.Home)
	}
	c.dir = newDirectory(nil, c.projects, opts.Now)
	c.limits = newLimitsReader(opts.StateDir, opts.Limits, opts.Now)
	c.costs = newCostBook()
	c.contexts = newContextBook()
	c.watch = newDropWatch()
	c.forwarder = newForwarder(opts, c)
	return c
}

// Projects returns the resolver of working directories, which session discovery's Config.Project takes as
// resolver.ID.
func (c *Collector) Projects() *ProjectResolver { return c.projects }

// SessionCost returns the cost that Claude's status line reported for a session, the figure that
// usage.session carries for Claude when it has one (metrics.md, "Cost semantics").
func (c *Collector) SessionCost(provider, providerSessionID string) (float64, bool) {
	if provider != protocol.ProviderClaude {
		return 0, false
	}
	c.firstDrops()
	return c.costs.get(providerSessionID)
}

// SessionContext returns the context window that Claude's status line reported for a session, nil when it has
// none (metrics.md, "Context use").
func (c *Collector) SessionContext(provider, providerSessionID string) *discovery.ContextReading {
	if provider != protocol.ProviderClaude {
		return nil
	}
	c.watch.follow(providerSessionID, c.now())
	c.firstDrops()
	if r, ok := c.contexts.get(providerSessionID); ok {
		return &r
	}
	return nil
}

// Attach gives the collector the host that journals its events and the source that names the sessions.
func (c *Collector) Attach(host Host, sessions SessionList) {
	c.host.Store(&host)
	c.dir.mu.Lock()
	c.dir.list = sessions
	c.dir.loadedAt = time.Time{}
	c.dir.mu.Unlock()
}

func (c *Collector) registry() []protocol.ProjectRef {
	if h := c.host.Load(); h != nil {
		return (*h).Projects()
	}
	return nil
}

func (c *Collector) log() *slog.Logger {
	if h := c.host.Load(); h != nil {
		return (*h).Logger()
	}
	return c.opts.Logger
}

// Stats returns a copy of the counters.
func (c *Collector) Stats() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

// Sink returns the receiver's sink.
func (c *Collector) Sink() otel.Sink { return otel.SinkFunc(c.Accept) }

// Accept takes one request the receiver parsed and redacted. It labels and sums its records in memory and
// queues the request for forwarding; it never waits for the network or the disk, because the CLI is waiting for
// its answer.
func (c *Collector) Accept(batch otel.Batch) error {
	now := c.now()
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrClosed
	}
	c.noteWorkingLocked(now)
	for _, rec := range batch.Records {
		c.acceptLocked(rec, batch.ReceivedAt, now)
	}
	c.mu.Unlock()
	c.forwarder.offer(batch)
	return nil
}

func (c *Collector) acceptLocked(rec otel.Record, received, now time.Time) {
	c.stats.Records++
	provider := rec.Provider()
	if provider == "" {
		c.stats.Unknown++
		return
	}
	if received.IsZero() {
		received = now
	}
	value, count := 0.0, int64(0)
	if rec.Signal == otel.Metrics {
		if rec.Value == nil {
			return
		}
		value, count = c.series.increase(rec, now)
	}
	at := rec.At
	if at == 0 || time.UnixMilli(at).After(received.Add(futureSkew)) || time.UnixMilli(at).Before(received.Add(-pastSkew)) {
		at = received.UnixMilli()
	}
	p := point{rec: rec, at: at, value: value, count: count, psid: rec.SessionID(), model: stringAttr(rec, otel.AttrModel, unknownLabel), received: received}
	p.subscription = c.subscription(rec.Provider())
	c.placeLocked(p)
}

// placeLocked adds a point to its minute when its session is known, and holds it when the session may soon be.
func (c *Collector) placeLocked(p point) {
	if p.psid == "" {
		c.addLocked(p, nil)
		return
	}
	info, found := c.dir.find(p.rec.Provider(), p.psid)
	switch {
	case found && info.LaneID != "":
		c.addLocked(p, &info)
	case len(c.held) >= maxHeld:
		c.addLocked(p, nil)
	default:
		c.stats.Held++
		c.held = append(c.held, heldPoint{point: p, deadline: p.received.Add(c.opts.Hold)})
	}
}

// releaseLocked retries the points that wait for a record, and adds the ones whose wait is over without it.
func (c *Collector) releaseLocked(now time.Time) {
	kept := c.held[:0]
	for _, h := range c.held {
		info, found := c.dir.find(h.rec.Provider(), h.psid)
		switch {
		case found && info.LaneID != "":
			c.addLocked(h.point, &info)
		case !now.Before(h.deadline):
			// A record with no lane yet still names the project, so the point keeps it.
			if found {
				c.addLocked(h.point, &info)
			} else {
				c.addLocked(h.point, nil)
			}
		default:
			kept = append(kept, h)
		}
	}
	for i := len(kept); i < len(c.held); i++ {
		c.held[i] = heldPoint{}
	}
	c.held = kept
}

// addLocked adds a point to the open minute it belongs to. A point stamped inside a closed minute is added to
// the minute that is open.
func (c *Collector) addLocked(p point, info *SessionInfo) {
	minute := p.at / minuteMs * minuteMs
	if minute <= c.closedThrough {
		minute = c.closedThrough + minuteMs
	}
	minuteBuckets := c.open[minute]
	if minuteBuckets == nil {
		minuteBuckets = map[bucketKey]*bucket{}
		c.open[minute] = minuteBuckets
	}
	provider := p.rec.Provider()
	key := bucketKey{provider: provider, psid: p.psid, model: p.model, subscriptionKey: p.subscription.SubscriptionKey}
	b := minuteBuckets[key]
	if b == nil {
		b = &bucket{subscription: p.subscription, provider: provider, psid: p.psid, model: p.model, minute: minute, detail: map[string]any{}}
		minuteBuckets[key] = b
	}
	if info != nil && b.info == nil {
		b.info = info
	}
	if info == nil {
		c.stats.Unattributed++
	}
	b.add(p.rec, p.value, p.count)
}

// noteWorkingLocked records which Codex sessions are working in the current minute, which attributes the
// Codex metrics that carry no conversation ID (metrics.md, "Joining sessions", step 4).
func (c *Collector) noteWorkingLocked(now time.Time) {
	minute := now.UnixMilli() / minuteMs * minuteMs
	for _, psid := range c.dir.workingCodex() {
		set := c.working[minute]
		if set == nil {
			set = map[string]bool{}
			c.working[minute] = set
		}
		set[psid] = true
	}
}

// emission is a rollup ready to be journaled.
type emission struct {
	spec daemon.EventSpec
}

// Step does what the passing of time does: it retries the held points, closes the minutes whose grace is over,
// and journals their rollups. It returns how many rollups it journaled.
func (c *Collector) Step(ctx context.Context) int {
	now := c.now()
	c.mu.Lock()
	c.noteWorkingLocked(now)
	c.releaseLocked(now)
	emissions := c.closeDueLocked(now, false)
	if now.Sub(c.lastPrune) >= 10*time.Minute {
		c.lastPrune = now
		c.series.prune(now)
		c.pruneWorkingLocked(now)
	}
	c.mu.Unlock()
	return c.emit(ctx, emissions)
}

// Flush closes every open minute at once, which a graceful stop does: the daemon then loses nothing it has
// accepted. The collector refuses points afterwards.
func (c *Collector) Flush(ctx context.Context) int {
	now := c.now()
	c.mu.Lock()
	c.closed = true
	c.noteWorkingLocked(now)
	// Points that still wait for a record are added as they are; there is no later to wait for.
	for _, h := range c.held {
		info, found := c.dir.find(h.rec.Provider(), h.psid)
		if found {
			c.addLocked(h.point, &info)
		} else {
			c.addLocked(h.point, nil)
		}
	}
	c.held = nil
	emissions := c.closeDueLocked(now, true)
	c.mu.Unlock()
	return c.emit(ctx, emissions)
}

func (c *Collector) pruneWorkingLocked(now time.Time) {
	oldest := now.UnixMilli()/minuteMs*minuteMs - keepWorking*minuteMs
	for minute := range c.working {
		if minute < oldest {
			delete(c.working, minute)
		}
	}
}

// closeDueLocked closes the minutes whose grace period is over, or all of them, and builds their rollups.
func (c *Collector) closeDueLocked(now time.Time, all bool) []emission {
	var minutes []int64
	for minute := range c.open {
		if all || now.UnixMilli() >= minute+minuteMs+c.opts.Grace.Milliseconds() {
			minutes = append(minutes, minute)
		}
	}
	sort.Slice(minutes, func(i, j int) bool { return minutes[i] < minutes[j] })
	var out []emission
	for _, minute := range minutes {
		out = append(out, c.closeMinuteLocked(minute)...)
		delete(c.open, minute)
		if minute > c.closedThrough {
			c.closedThrough = minute
		}
	}
	return out
}

// finalKey is what a rollup is keyed by once the Codex metrics have been attributed.
type finalKey = bucketKey

// closeMinuteLocked turns the buckets of one minute into rollups. A Codex bucket that no conversation ID
// labeled goes to the one Codex session that was working during the minute, and stays unattributed when none
// or several were.
func (c *Collector) closeMinuteLocked(minute int64) []emission {
	final := map[finalKey]*bucket{}
	keys := make([]bucketKey, 0, len(c.open[minute]))
	for key := range c.open[minute] {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		return a.provider+"\x00"+a.psid+"\x00"+a.model < b.provider+"\x00"+b.psid+"\x00"+b.model
	})
	for _, key := range keys {
		b := c.open[minute][key]
		if b.provider == protocol.ProviderCodex && b.psid == "" {
			if candidates := c.working[minute]; len(candidates) == 1 {
				for psid := range candidates {
					b.psid = psid
				}
				if info, ok := c.dir.find(protocol.ProviderCodex, b.psid); ok && info.LaneID != "" {
					b.info = &info
				}
			}
		}
		fk := finalKey{provider: b.provider, psid: b.psid, model: b.model, subscriptionKey: b.subscription.SubscriptionKey}
		if into, ok := final[fk]; ok {
			into.merge(b)
			continue
		}
		final[fk] = b
	}
	order := make([]finalKey, 0, len(final))
	for key := range final {
		order = append(order, key)
	}
	sort.Slice(order, func(i, j int) bool {
		a, b := order[i], order[j]
		return a.provider+"\x00"+a.psid+"\x00"+a.model < b.provider+"\x00"+b.psid+"\x00"+b.model
	})
	var out []emission
	for _, key := range order {
		b := final[key]
		b.finishTokens()
		if b.empty() {
			continue
		}
		out = append(out, emission{spec: c.rollup(b)})
	}
	return out
}

// rollup builds the usage.minute event of a bucket.
func (c *Collector) rollup(b *bucket) daemon.EventSpec {
	data := protocol.UsageMinute{
		SubscriptionKey: b.subscription.SubscriptionKey, PlanType: b.subscription.PlanType,
		MinuteAt: b.minute, Provider: b.provider, ProviderSessionID: b.psid, Model: b.model,
		InputTokens: round(b.input), OutputTokens: round(b.output), CacheReadTokens: round(b.cacheRead),
		CacheCreationTokens: round(b.cacheCreation), ReasoningTokens: round(b.reasoning),
		ActiveMs: round(b.activeMs), RequestCount: b.requests, ErrorCount: b.errors,
	}
	if len(b.detail) > 0 {
		data.Detail = b.detail
	}
	data.CostUSD = c.costOf(b, data)
	spec := daemon.EventSpec{Type: protocol.EventUsageMinute, At: time.UnixMilli(b.minute + minuteMs - 1)}
	if b.info != nil {
		spec.LaneID, spec.Generation = b.info.LaneID, b.info.Generation
		data.Generation = b.info.Generation
		if b.info.Project.Label != Unassigned {
			data.ProjectID = b.info.Project.Label
		}
	}
	spec.Data = data
	return spec
}

// costOf is the rollup's API-equivalent estimate: the CLI's own figure when a point carried one, the price
// table otherwise, and nothing for a model the table does not list.
func (c *Collector) costOf(b *bucket, data protocol.UsageMinute) *float64 {
	if b.hasCost {
		cost := b.cost
		return &cost
	}
	tokens := pricing.Tokens{Input: data.InputTokens, Output: data.OutputTokens, CacheRead: data.CacheReadTokens, CacheCreation: data.CacheCreationTokens}
	if tokens == (pricing.Tokens{}) {
		return nil
	}
	if cost, ok := c.prices.Cost(b.provider, b.model, tokens); ok {
		return &cost
	}
	return nil
}

// emit journals rollups. A rollup the journal refuses is counted and logged, never retried: it would fail
// the same way, and the minute is gone from memory.
func (c *Collector) emit(ctx context.Context, emissions []emission) int {
	h := c.host.Load()
	if h == nil {
		return 0
	}
	emitted := 0
	for _, e := range emissions {
		if _, err := (*h).Emit(ctx, e.spec); err != nil {
			c.mu.Lock()
			c.stats.EmitErrors++
			c.mu.Unlock()
			c.log().Error("a usage rollup was not journaled", "error", err)
			continue
		}
		emitted++
	}
	c.mu.Lock()
	c.stats.Rollups += int64(emitted)
	c.mu.Unlock()
	return emitted
}

// merge adds another bucket's sums to this one.
func (b *bucket) merge(o *bucket) {
	b.input += o.input
	b.output += o.output
	b.cacheRead += o.cacheRead
	b.cacheCreation += o.cacheCreation
	b.reasoning += o.reasoning
	b.codexInput += o.codexInput
	b.codexCached += o.codexCached
	b.codexNonCached += o.codexNonCached
	b.sawNonCached = b.sawNonCached || o.sawNonCached
	b.cost += o.cost
	b.hasCost = b.hasCost || o.hasCost
	b.activeMs += o.activeMs
	b.requests += o.requests
	b.errors += o.errors
	b.points += o.points
	if b.info == nil {
		b.info = o.info
	}
	mergeDetail(b.detail, o.detail)
}

func mergeDetail(into, from map[string]any) {
	for key, v := range from {
		switch value := v.(type) {
		case float64:
			current, _ := into[key].(float64)
			into[key] = current + value
		case map[string]any:
			sub, ok := into[key].(map[string]any)
			if !ok {
				sub = map[string]any{}
				into[key] = sub
			}
			mergeDetail(sub, value)
		}
	}
}

// Run runs the collector beside the rest of atcd until the context ends: it closes minutes, reads the
// subscription windows, forwards, runs the backfill, and checks the Claude settings for content logging. A graceful
// stop flushes every open minute, and every window reading still waiting for detection, to the journal first.
func (c *Collector) Run(ctx context.Context, host daemon.Host, sessions daemon.SessionSource) error {
	c.Attach(host, sessions)
	var wg sync.WaitGroup
	start := func(run func(context.Context)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			run(ctx)
		}()
	}
	start(c.forwarder.run)
	start(c.runLimits)
	start(c.runSubscriptions)
	start(c.runBackfill)
	start(c.watchSettings)

	tick := time.NewTicker(c.opts.Tick)
	defer tick.Stop()
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case <-tick.C:
			c.Step(ctx)
		}
	}
	flushCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	c.Flush(flushCtx)
	c.releaseHeld(flushCtx)
	wg.Wait()
	return nil
}

// settingsPath is the Claude Code settings file whose env block the content-logging check reads.
func (c *Collector) settingsPath() string {
	if c.opts.Home == "" {
		return ""
	}
	return c.opts.Home + string(os.PathSeparator) + ".claude" + string(os.PathSeparator) + "settings.json"
}
