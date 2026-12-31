package coordinators

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/metrics"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The budget guard (coordinators.md, "Budget guard"; proposal 0011, slice E4): optional and off unless the owner turns
// it on for a project. With it on, its thresholds and pace take the subscription ceiling's place for a coordinator's
// launches, and a launch it holds queues until the window resets instead of being refused.

const (
	// maxQueueWait is the queue's longest TTL: a hold that ends later is refused instead (coordinators.md, "Launch
	// queue").
	maxQueueWait = 24 * time.Hour
	// estimateRange is how far back the guard measures a launch's expected cost, and estimateTTL how long it keeps
	// a measurement before it measures again.
	estimateRange = 7 * 24 * time.Hour
	estimateTTL   = 10 * time.Minute
	// deferrablePriority is the highest priority (the lowest number) a launch's item may have for the guard to hold it
	// past soft: priorities 2 to 4. Priorities 0 and 1, and an item of no known priority, are not held.
	deferrablePriority = 2
)

// The levels of a window under the guard.
const (
	levelUnder = ""
	levelSoft  = "soft"
	levelHard  = "hard"
)

// guardHold is a launch the guard holds: limit_reached, with its block's code and when the hold ends. refuse is set
// when that is beyond the queue's limit, so the launch is refused rather than queued.
type guardHold struct {
	err    *protocol.Error
	block  protocol.LaunchBlock
	refuse bool
}

func (h *guardHold) Error() string { return h.err.Error() }
func (h *guardHold) Unwrap() error { return h.err }

// asGuardHold returns the guard's hold in err's chain, or nil.
func asGuardHold(err error) *guardHold {
	var hold *guardHold
	if errors.As(err, &hold) {
		return hold
	}
	return nil
}

// newGuardHold makes the hold of a launch with a reason at now: the hold ends at until, and the window resets at
// resetsAt (0 when unknown or, for the spend cap, none). Its block, which only a queue entry carries, says the launch
// waits; its error, which a path that queues nothing returns (a relaunch, a schedule), says the launch is refused.
func newGuardHold(slug, code, reason string, until, resetsAt, now int64) *guardHold {
	msg := slug + ": " + reason
	if resetsAt > 0 && resetsAt != until {
		msg += fmt.Sprintf("; the window resets in %s", waitText(resetsAt-now))
	}
	refuse := until > 0 && until-now > maxQueueWait.Milliseconds()
	queued, refused := msg, msg
	switch {
	case refuse:
		queued += fmt.Sprintf("; the hold ends in %s, beyond the queue's 24 hours, so the launch is refused: tell the owner rather than retry", waitText(until-now))
		refused = queued
	case until > 0:
		queued += fmt.Sprintf("; the hold ends in %s, and the launch waits for it", waitText(until-now))
		refused += fmt.Sprintf("; the hold ends in %s, and this launch is refused, not queued", waitText(until-now))
	default:
		refused += "; this launch is refused, not queued"
	}
	block := protocol.LaunchBlock{Code: code, Message: queued, Until: max(until, 0), ResetsAt: max(resetsAt, 0)}
	err := protocol.NewError(protocol.CodeLimitReached, "%s", refused)
	if refuse {
		err.Detail.Blocks = []protocol.LaunchBlock{block}
	}
	return &guardHold{err: err, block: block, refuse: refuse}
}

// waitText writes a wait to the minute, at least one.
func waitText(ms int64) string {
	return max(time.Duration(ms)*time.Millisecond, time.Minute).Round(time.Minute).String()
}

// queueTTLFor is the TTL of a launch the guard holds: up to the hold's end, at least a minute, at most the queue's
// limit; the queue's limit when the end is unknown.
func queueTTLFor(hold *guardHold, now int64) time.Duration {
	if hold.block.Until <= 0 {
		return maxQueueWait
	}
	wait := time.Duration(hold.block.Until-now) * time.Millisecond
	return min(max(wait.Round(time.Minute)+time.Minute, time.Minute), maxQueueWait)
}

// guardLaunch is what the guard reads of a launch besides its machine and provider.
type guardLaunch struct {
	// IssueRef is the work item the launch is for, whose priority decides whether soft holds it.
	IssueRef string
}

// windowLevel is a window's level under the guard at now: hard past hard_pct, soft past soft_pct or, with pace on,
// ahead of pace; expected is the points the launch is expected to take, added to its use for the hard threshold. The
// expected points count at most hard_pct − soft_pct, so a launch's own cost makes a window hard only from soft: a
// rate measured from little spend cannot hold every launch at 0% used.
func windowLevel(g store.BudgetGuard, w store.ProviderWindow, expected float64, now int64) (level, why string, until int64) {
	until = deref(w.ResetsAt)
	used := w.UsedPct
	expected = min(max(expected, 0), float64(max(g.HardPct-g.SoftPct, 0)))
	switch {
	case used+expected > float64(g.HardPct):
		if expected > 0 {
			return levelHard, fmt.Sprintf("at %.0f%%, and this launch is expected to take %.1f points, past the hard threshold of %d%%", used, expected, g.HardPct), until
		}
		return levelHard, fmt.Sprintf("at %.0f%%, past the hard threshold of %d%%", used, g.HardPct), until
	case used > float64(g.SoftPct):
		return levelSoft, fmt.Sprintf("at %.0f%%, past the soft threshold of %d%%", used, g.SoftPct), until
	case g.Pace && w.AheadOfPace(now, g.PaceMarginPct):
		even, _ := w.EvenPct(now)
		// A hold for pace alone ends when even use catches up, not at the reset.
		if at, ok := w.PaceCatchUpAt(g.PaceMarginPct); ok && at > now {
			until = at
		}
		return levelSoft, fmt.Sprintf("at %.0f%%, ahead of pace (even use is %.0f%%, with a margin of %d points)", used, even, g.PaceMarginPct), until
	}
	return levelUnder, "", 0
}

// checkGuard is the budget guard's check of a coordinator's launch of a provider on a machine, in place of the
// subscription ceiling. It holds the launch when a window of the provider on the machine's login is past hard (with
// the launch's expected cost), or past soft or ahead of pace for a deferrable launch, and when the project's spend of
// the day is past its cap. A reading past its reset, or none, holds nothing.
func (m *Module) checkGuard(ctx context.Context, q *store.Queries, p store.Project, g store.BudgetGuard, machine store.Machine, provider string, launch guardLaunch) error {
	windows, err := q.CurrentProviderWindows(ctx)
	if err != nil {
		return err
	}
	now := m.nowMs()
	priority, known := 0, false
	if m.work != nil && launch.IssueRef != "" {
		priority, known = m.work.CachedItemPriority(p.ID, launch.IssueRef)
	}
	deferrable := known && priority >= deferrablePriority
	var hold *guardHold
	keep := func(h *guardHold) {
		// The launch waits for every window that holds it: the latest end wins, and an unknown end is the longest.
		if hold == nil || h.refuse || (!hold.refuse && hold.block.Until > 0 && (h.block.Until <= 0 || h.block.Until > hold.block.Until)) {
			hold = h
		}
	}
	for _, w := range windows {
		if w.MachineID != machine.ID || w.Provider != provider || w.Freshness(now) == store.WindowExpired {
			continue
		}
		expected, err := m.expectedPoints(ctx, q, p, w, now)
		if err != nil {
			return err
		}
		level, why, until := windowLevel(g, w, expected, now)
		if level == levelUnder || (level == levelSoft && !deferrable) {
			continue
		}
		reason := fmt.Sprintf("the budget guard holds this launch: the %s %s window on %s is %s", provider, w.WindowName, machine.Name, why)
		if level == levelSoft {
			reason += fmt.Sprintf(", and its item %s has priority %d", launch.IssueRef, priority)
		}
		keep(newGuardHold(p.Slug, protocol.BlockSubscriptionPace, reason, until, deref(w.ResetsAt), now))
	}
	if g.DailySpendCapUSD != nil {
		h, err := m.checkSpendCap(ctx, q, p, *g.DailySpendCapUSD, now)
		if err != nil {
			return err
		}
		if h != nil {
			keep(h)
		}
	}
	if hold != nil {
		return hold
	}
	return nil
}

// checkSpendCap holds a launch while the project's estimate since midnight, in the console's time zone, is at its
// cap or above, until the next midnight.
func (m *Module) checkSpendCap(ctx context.Context, q *store.Queries, p store.Project, capUSD float64, now int64) (*guardHold, error) {
	settings, err := q.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	t := time.UnixMilli(now).In(settings.Location())
	midnight := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
	spent, err := q.ProjectSpendSince(ctx, p.ID, midnight.UnixMilli())
	if err != nil || spent == nil || *spent < capUSD {
		return nil, err
	}
	next := time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, t.Location())
	reason := fmt.Sprintf("the budget guard holds this launch: the project's API-equivalent estimate today is $%.2f, at its daily cap of $%.2f until midnight", *spent, capUSD)
	return newGuardHold(p.Slug, protocol.BlockDailySpendCap, reason, next.UnixMilli(), 0, now), nil
}

// guardEstimates caches what the guard measures for a launch's expected cost, so a launch check reads the ledger at
// most once per estimateTTL per project and window.
type guardEstimates struct {
	mu      sync.Mutex
	medians map[string]estimate // by project ID
	rates   map[string]estimate // by subscription, provider and window
	// noticedAt is when noticeGuardWindows last ran, and notified the notification sources it already sent.
	noticedAt int64
	notified  map[string]bool
}

type estimate struct {
	value *float64
	at    int64
}

func (e *guardEstimates) noticed(source string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.notified[source]
}

func (e *guardEstimates) remember(source string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.notified == nil {
		e.notified = map[string]bool{}
	}
	e.notified[source] = true
}

// get reads a measurement; cache names one of e's maps, which it reads under the mutex, as put writes it.
func (e *guardEstimates) get(cache *map[string]estimate, key string, now int64) (estimate, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	v, ok := (*cache)[key]
	return v, ok && now-v.at < estimateTTL.Milliseconds()
}

func (e *guardEstimates) put(cache *map[string]estimate, key string, v estimate) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if *cache == nil {
		*cache = map[string]estimate{}
	}
	(*cache)[key] = v
}

// expectedPoints is the points of the window a launch of the project is expected to take: the project's median spend
// per attempt over the last 7 days times the window's points per dollar over the same days (metrics.md, "Spend per
// task"). 0 when either is unknown, so the thresholds alone apply.
func (m *Module) expectedPoints(ctx context.Context, q *store.Queries, p store.Project, w store.ProviderWindow, now int64) (float64, error) {
	if w.SubscriptionID == nil {
		return 0, nil
	}
	from := now - estimateRange.Milliseconds()
	median, ok := m.estimates.get(&m.estimates.medians, p.ID, now)
	if !ok {
		cost, found, err := metrics.MedianAttemptCostUSD(ctx, q, p.ID, from, now)
		if err != nil {
			return 0, err
		}
		median = estimate{at: now}
		if found {
			median.value = &cost
		}
		m.estimates.put(&m.estimates.medians, p.ID, median)
	}
	if median.value == nil {
		return 0, nil
	}
	key := strings.Join([]string{*w.SubscriptionID, w.Provider, w.WindowName}, "\x00")
	rate, ok := m.estimates.get(&m.estimates.rates, key, now)
	if !ok {
		v, err := metrics.PointsPerUSD(ctx, q, *w.SubscriptionID, w.Provider, w.WindowName, from, now)
		if err != nil {
			return 0, err
		}
		rate = estimate{value: v, at: now}
		m.estimates.put(&m.estimates.rates, key, rate)
	}
	if rate.value == nil {
		return 0, nil
	}
	return math.Round(*median.value**rate.value*100) / 100, nil
}

// providerByHeadroom is the provider of a launch that leaves the choice to the console (a role whose provider is
// random) when the project's guard is on with provider_by_headroom: the one whose windows are furthest behind pace on
// the machines the project may use, by the window closest to its pace. Empty when the guard is off, or when either
// provider has no window with a pace to compare: then the choice stays random.
func (m *Module) providerByHeadroom(ctx context.Context, p store.Project) (string, error) {
	g := p.EconomySettings().BudgetGuard
	if !g.Enabled || !g.ProviderByHeadroom {
		return "", nil
	}
	windows, err := m.st.CurrentProviderWindows(ctx)
	if err != nil {
		return "", err
	}
	now := m.nowMs()
	slack := map[string]float64{}
	for _, w := range windows {
		if !slices.Contains(p.AllowedMachineIDs, w.MachineID) || w.Freshness(now) == store.WindowExpired {
			continue
		}
		even, ok := w.EvenPct(now)
		if !ok {
			continue
		}
		behind := even - w.UsedPct
		if prev, seen := slack[w.Provider]; !seen || behind < prev {
			slack[w.Provider] = behind
		}
	}
	claude, okClaude := slack[protocol.ProviderClaude]
	codex, okCodex := slack[protocol.ProviderCodex]
	switch {
	case !okClaude || !okCodex || claude == codex:
		return "", nil
	case claude > codex:
		return protocol.ProviderClaude, nil
	default:
		return protocol.ProviderCodex, nil
	}
}

// guardTTL is the TTL of a queued launch: the one it asked for, raised to the end of the latest budget guard hold
// among its blocks, within the queue's limit (coordinators.md, "Budget guard", Queue, not refuse).
func guardTTL(blocks []protocol.LaunchBlock, ttl time.Duration, now int64) time.Duration {
	for _, b := range blocks {
		if (b.Code == protocol.BlockSubscriptionPace || b.Code == protocol.BlockDailySpendCap) && b.Until > 0 {
			ttl = max(ttl, queueTTLFor(&guardHold{block: b}, now))
		}
	}
	return ttl
}

// extendGuardHold moves a queued entry's expiry to the end of the latest budget guard hold among its blocks and a
// minute, when that is later, within the queue's 24 hours from when the entry was queued: a recheck that finds a later
// end keeps the launch queued until the hold ends (coordinators.md, "Budget guard").
func extendGuardHold(ctx context.Context, q *store.Queries, entry store.QueuedLaunch, blocks []protocol.LaunchBlock) error {
	want := entry.ExpiresAt
	for _, b := range blocks {
		if (b.Code == protocol.BlockSubscriptionPace || b.Code == protocol.BlockDailySpendCap) && b.Until > 0 {
			want = max(want, b.Until+time.Minute.Milliseconds())
		}
	}
	want = min(want, entry.CreatedAt+maxQueueWait.Milliseconds())
	if want <= entry.ExpiresAt {
		return nil
	}
	_, err := q.ExtendQueuedLaunch(ctx, entry.ID, want)
	return err
}

// guardQueued answers a repeated launch ID of an entry the budget guard queued on its own (queueRequest.Guard): its
// entry, when the actor and the launch, without its queue and TTL, are the same; else launch_id_conflict. found is
// false when the ID names no such entry, so with the guard off, which queues nothing on its own, a launch goes on as
// it would without the guard.
func (m *Module) guardQueued(ctx context.Context, c caller, in protocol.LabLaunch) (protocol.LabLaunchReply, bool, error) {
	entry, err := m.st.GetQueuedLaunchByLaunchID(ctx, in.LaunchID)
	if errors.Is(err, store.ErrNotFound) {
		return protocol.LabLaunchReply{}, false, nil
	}
	if err != nil {
		return protocol.LabLaunchReply{}, true, err
	}
	var stored queueRequest
	if err := json.Unmarshal(entry.Request, &stored); err != nil {
		return protocol.LabLaunchReply{}, true, err
	}
	if !stored.Guard {
		return protocol.LabLaunchReply{}, false, nil
	}
	again, _ := json.Marshal(in)
	by := c.actor(m.owner)
	if entry.RequestedByKind != by.Kind || entry.RequestedByID != by.ID || !sameRetry(stored, again) {
		return protocol.LabLaunchReply{}, true, protocol.NewError(protocol.CodeLaunchIDConflict, "launch_id was used for a different request or actor")
	}
	reply, err := m.queuedReply(ctx, entry)
	return reply, true, err
}

// sameRetry says whether input repeats the launch a queue request stored. A launch the budget guard queued on its own
// repeats it whatever its queue and TTL say, since the guard chose both (coordinators.md, "Budget guard").
func sameRetry(stored queueRequest, input json.RawMessage) bool {
	if !stored.Guard {
		return sameQueueInput(stored.Input, input)
	}
	var was, again protocol.LabLaunch
	if json.Unmarshal(stored.Input, &was) != nil || json.Unmarshal(input, &again) != nil {
		return false
	}
	was.Queue, was.TTL, again.Queue, again.TTL = false, "", false, ""
	left, _ := json.Marshal(was)
	right, _ := json.Marshal(again)
	return sameQueueInput(left, right)
}

// guardNoticeEvery is how often the supervisor looks for windows that crossed a guard's threshold.
const guardNoticeEvery = time.Minute

// guardAlert is a window of a machine a project may use that is past one of the project's guard thresholds now.
type guardAlert struct {
	project store.Project
	window  store.ProviderWindow
	level   string
	// ahead says a soft level comes from pace alone, the window being under soft_pct.
	ahead bool
}

// guardAlerts lists, for each live project whose guard is on, the windows of the machines it may use that are past
// soft, ahead of pace (with pace on) or past hard now, from the current readings (no expected cost).
func (m *Module) guardAlerts(ctx context.Context, projects []store.Project) ([]guardAlert, error) {
	now := m.nowMs()
	var windows []store.ProviderWindow
	var out []guardAlert
	for _, p := range projects {
		g := p.EconomySettings().BudgetGuard
		if !g.Enabled || p.ArchivedAt != nil {
			continue
		}
		if windows == nil {
			var err error
			if windows, err = m.st.CurrentProviderWindows(ctx); err != nil {
				return nil, err
			}
		}
		for _, w := range windows {
			if !slices.Contains(p.AllowedMachineIDs, w.MachineID) || w.Freshness(now) == store.WindowExpired {
				continue
			}
			if level, _, _ := windowLevel(g, w, 0, now); level != levelUnder {
				out = append(out, guardAlert{project: p, window: w, level: level, ahead: level == levelSoft && w.UsedPct <= float64(g.SoftPct)})
			}
		}
	}
	return out, nil
}

// noticeGuardWindows sends, for each project whose guard is on, one operational notification when a window of a
// machine the project may use passes soft (or goes ahead of pace, with pace on) and one when it passes hard, per reset
// period (coordinators.md, "Budget guard"). It runs at most once a minute; sources already notified are remembered so
// the store is asked once per source and process.
func (m *Module) noticeGuardWindows(ctx context.Context, projects []store.Project) error {
	now := m.nowMs()
	m.estimates.mu.Lock()
	due := now-m.estimates.noticedAt >= guardNoticeEvery.Milliseconds() || m.estimates.noticedAt == 0
	if due {
		m.estimates.noticedAt = now
	}
	m.estimates.mu.Unlock()
	if !due {
		return nil
	}
	alerts, err := m.guardAlerts(ctx, projects)
	if err != nil {
		return err
	}
	for _, a := range alerts {
		transition := store.NoticeBudgetSoft
		if a.level == levelHard {
			transition = store.NoticeBudgetHard
		}
		w := a.window
		login := w.MachineID
		if w.SubscriptionID != nil {
			login = *w.SubscriptionID
		}
		source := strings.Join([]string{"budget", a.project.ID, login, w.Provider, w.WindowName, fmt.Sprint(deref(w.ResetsAt) / 60000), a.level}, ":")
		if m.estimates.noticed(source) {
			continue
		}
		if _, err := m.st.GuardNotification(ctx, a.project.ID, source, transition); err != nil {
			return err
		}
		m.estimates.remember(source)
	}
	return nil
}

// GuardAlertView is one window the budget guard flags, as GET /v1/budget-guard lists it for the radar's Needs
// attention: one per machine, provider and window, at its highest level among the projects whose guard is on.
type GuardAlertView struct {
	Provider string `json:"provider"`
	Window   string `json:"window"`
	Machine  string `json:"machine"`
	// Level is soft or hard; Ahead says a soft level comes from pace alone.
	Level    string   `json:"level"`
	Ahead    bool     `json:"ahead"`
	UsedPct  float64  `json:"used_pct"`
	EvenPct  *float64 `json:"even_pct"`
	ResetsAt *int64   `json:"resets_at"`
	// Projects are the slugs of the projects whose guard flags it.
	Projects []string `json:"projects"`
}

// getGuardAlerts is GET /v1/budget-guard: the windows the budget guard flags now (coordinators.md, "Budget guard").
func (m *Module) getGuardAlerts(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	ctx := r.Context()
	projects, err := m.st.ListProjects(ctx, false)
	if err != nil {
		return err
	}
	alerts, err := m.guardAlerts(ctx, projects)
	if err != nil {
		return err
	}
	machines, err := m.st.ListMachines(ctx, true)
	if err != nil {
		return err
	}
	names := map[string]string{}
	for _, machine := range machines {
		names[machine.ID] = machine.Name
	}
	now := m.nowMs()
	out := []GuardAlertView{}
	index := map[string]int{}
	for _, a := range alerts {
		key := a.window.MachineID + "\x00" + a.window.Provider + "\x00" + a.window.WindowName
		i, seen := index[key]
		if !seen {
			index[key] = len(out)
			out = append(out, GuardAlertView{Provider: a.window.Provider, Window: a.window.WindowName, Machine: names[a.window.MachineID],
				Level: a.level, Ahead: a.ahead, UsedPct: a.window.UsedPct, EvenPct: a.window.EvenPctOf(now), ResetsAt: a.window.ResetsAt, Projects: []string{}})
			i = len(out) - 1
		}
		v := &out[i]
		if a.level == levelHard && v.Level != levelHard {
			v.Level, v.Ahead = levelHard, false
		} else if a.level == v.Level && !a.ahead {
			v.Ahead = false
		}
		if !slices.Contains(v.Projects, a.project.Slug) {
			v.Projects = append(v.Projects, a.project.Slug)
		}
	}
	slices.SortFunc(out, func(a, b GuardAlertView) int {
		return strings.Compare(a.Machine+"\x00"+a.Provider+"\x00"+a.Window, b.Machine+"\x00"+b.Provider+"\x00"+b.Window)
	})
	// pace_guard: some live project's guard is on, so a page reloads these alerts when a window changes.
	guard := slices.ContainsFunc(projects, func(p store.Project) bool {
		g := p.EconomySettings().BudgetGuard
		return p.ArchivedAt == nil && g.Enabled
	})
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"alerts": out, "pace_guard": guard})
	return nil
}
