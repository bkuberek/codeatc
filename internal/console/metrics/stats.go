package metrics

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"sort"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The stats panels' routes (metrics.md, "Stats panels"; console-api.md, "Stats"). Each answer is computed from at
// most ten queries of the store, and kept 60 seconds per scope and range (cache.go), so any number of open pages
// costs at most one run a minute.
const (
	PathStatsMachines = "/v1/stats/machines/"
	PathStatsProjects = "/v1/stats/projects/"
)

// The ranges of a panel.
const (
	range24h         = "24h"
	range7d          = "7d"
	range30d         = "30d"
	defaultStats     = range7d
	recentEndedLimit = 20
	unreachableSpans = 10
)

// providerLabels name the providers as the UI does.
var providerLabels = map[string]string{store.ProviderClaude: "Claude Code", store.ProviderCodex: "Codex"}

func providerLabel(p string) string {
	if l, ok := providerLabels[p]; ok {
		return l
	}
	return p
}

// The estimator notes of the two panels.
const (
	machineEstimator = "UTC slots (the CLI's figure, else atcd's price table); original-zone legacy days before cutover"
	projectEstimator = "atcd's rollups (the CLI's figure, else atcd's price table)"
)

// statsWindow is a panel's range: [From, To), its step, and the zone its days are of.
type statsWindow struct {
	Range  string
	From   int64
	To     int64
	Step   string
	StepMs int64
	Zone   string
	loc    *time.Location
}

// parseStatsRange reads range (24h, 7d or 30d) and computes its window at now in the zone (metrics.md, "Ranges").
func parseStatsRange(text string, now time.Time, zone string) (statsWindow, error) {
	if text == "" {
		text = defaultStats
	}
	loc := store.LoadZone(zone)
	w := statsWindow{Range: text, To: now.UnixMilli(), Zone: zone, loc: loc}
	switch text {
	case range24h:
		hour := now.UTC().Truncate(time.Hour)
		w.From, w.Step, w.StepMs = hour.Add(-23*time.Hour).UnixMilli(), "1h", store.StepHour
	case range7d, range30d:
		days := 7
		if text == range30d {
			days = 30
		}
		local := now.In(loc)
		w.From = time.Date(local.Year(), local.Month(), local.Day()-(days-1), 0, 0, 0, 0, loc).UnixMilli()
		w.Step, w.StepMs = "1d", dayMs
	default:
		return statsWindow{}, protocol.Invalid("range is 24h, 7d or 30d")
	}
	return w, nil
}

// daily says whether the window counts days.
func (w statsWindow) daily() bool { return w.StepMs == dayMs }

// dayOf is the midnight of the zone's day that holds t.
func (w statsWindow) dayOf(t int64) int64 { return store.DayStart(time.UnixMilli(t), w.Zone) }

// date is the zone's date of t, YYYY-MM-DD.
func (w statsWindow) date(t int64) string { return time.UnixMilli(t).In(w.loc).Format(time.DateOnly) }

// dayStart is the midnight of a YYYY-MM-DD date of the zone.
func (w statsWindow) dayStart(date string) (int64, bool) {
	d, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return 0, false
	}
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, w.loc).UnixMilli(), true
}

// StatPoint is a chart point, [t, value], with a null value for an estimate no row of the step has.
type StatPoint struct {
	T int64
	V *float64
}

// MarshalJSON writes the point as [t, value].
func (p StatPoint) MarshalJSON() ([]byte, error) { return json.Marshal([2]any{p.T, p.V}) }

// UnmarshalJSON reads [t, value].
func (p *StatPoint) UnmarshalJSON(raw []byte) error {
	var pair [2]*float64
	if err := json.Unmarshal(raw, &pair); err != nil {
		return err
	}
	if pair[0] == nil {
		return errors.New("a point has no time")
	}
	p.T, p.V = int64(*pair[0]), pair[1]
	return nil
}

// StatSeries is a series as GET /v1/usage/series draws it.
type StatSeries struct {
	Key    string      `json:"key"`
	Label  string      `json:"label"`
	Points []StatPoint `json:"points"`
}

// UsageTotals are the sums of a panel's usage. CostUSD is null when no row has an estimate.
type UsageTotals struct {
	TotalTokens         int64    `json:"total_tokens"`
	InputTokens         int64    `json:"input_tokens"`
	OutputTokens        int64    `json:"output_tokens"`
	CacheReadTokens     int64    `json:"cache_read_tokens"`
	CacheCreationTokens int64    `json:"cache_creation_tokens"`
	CostUSD             *float64 `json:"cost_usd"`
}

func (u *UsageTotals) add(r store.StatsUsage) {
	u.InputTokens += r.InputTokens
	u.OutputTokens += r.OutputTokens
	u.CacheReadTokens += r.CacheReadTokens
	u.CacheCreationTokens += r.CacheCreationTokens
	u.TotalTokens += r.TotalTokens()
	u.CostUSD = addCost(u.CostUSD, r.CostUSD)
}

func addCost(sum, v *float64) *float64 {
	if v == nil {
		return sum
	}
	if sum == nil {
		return new(*v)
	}
	return new(*sum + *v)
}

// ProviderUsage is a provider's totals.
type ProviderUsage struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	UsageTotals
}

// MachineUsage is a machine and provider's totals, a row of the project panel's Usage by machine.
type MachineUsage struct {
	MachineID string `json:"machine_id"`
	Machine   string `json:"machine"`
	Provider  string `json:"provider"`
	UsageTotals
}

// StatsBreak is an unreachable span of a 24-hour chart. To is 0 while it lasts, as the chart's alignment reads it.
type StatsBreak struct {
	From   int64  `json:"from"`
	To     int64  `json:"to"`
	Reason string `json:"reason"`
}

// StatsUsage is the usage part of a panel's answer.
type StatsUsage struct {
	LegacyDays    []store.StatsUsage `json:"legacy_days,omitempty"`
	Label         string             `json:"label"`
	Estimator     string             `json:"estimator"`
	RolledThrough int64              `json:"rolled_through"`
	Totals        UsageTotals        `json:"totals"`
	ByProvider    []ProviderUsage    `json:"by_provider,omitempty"`
	ByMachine     []MachineUsage     `json:"by_machine,omitempty"`
	Tokens        []StatSeries       `json:"tokens"`
	Cost          []StatSeries       `json:"cost"`
	Breaks        []StatsBreak       `json:"breaks,omitempty"`
}

// RecentSession is a row of a panel's recent sessions. StartedAt is when the session started, or when it was
// created for one that never started.
type RecentSession struct {
	LaneID    string  `json:"lane_id"`
	Handle    string  `json:"handle"`
	ProjectID *string `json:"project_id"`
	MachineID string  `json:"machine_id"`
	Provider  string  `json:"provider"`
	Kind      string  `json:"kind"`
	Role      string  `json:"role"`
	Title     *string `json:"title"`
	StartedAt int64   `json:"started_at"`
	EndedAt   *int64  `json:"ended_at"`
	EndReason *string `json:"end_reason"`
}

// StatsSessions is the ended sessions of a range.
type StatsSessions struct {
	Ended       int             `json:"ended"`
	ByEndReason map[string]int  `json:"by_end_reason"`
	Recent      []RecentSession `json:"recent"`
}

// CodeCount is a launch failure code's count.
type CodeCount struct {
	Code  string `json:"code"`
	Count int    `json:"count"`
}

// StatsLaunches is the launches of a range.
type StatsLaunches struct {
	Total          int            `json:"total"`
	Failed         int            `json:"failed"`
	ByRole         map[string]int `json:"by_role"`
	ByStartReason  map[string]int `json:"by_start_reason"`
	FailuresByCode []CodeCount    `json:"failures_by_code"`
	// The project panel's launches_per_hour limit.
	LastHourWorkerLaunches *int `json:"last_hour_worker_launches,omitempty"`
	LaunchesPerHour        *int `json:"launches_per_hour,omitempty"`
}

// UnreachableSpan is a span in which the machine was unreachable; To is null while it lasts.
type UnreachableSpan struct {
	From int64  `json:"from"`
	To   *int64 `json:"to"`
}

// StatsReachability is the machine's reachability over the range, as the console saw it.
type StatsReachability struct {
	SpanMs         int64             `json:"span_ms"`
	UnreachableMs  int64             `json:"unreachable_ms"`
	ReachablePct   float64           `json:"reachable_pct"`
	Spans          []UnreachableSpan `json:"spans"`
	ConnectedSince *int64            `json:"connected_since"`
	Reachable      bool              `json:"reachable"`
}

// StatsScope names the scope of an answer.
type StatsScope struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	Slug string `json:"slug,omitempty"`
}

// StatsAnswer is the answer of GET /v1/stats/machines/{id} and GET /v1/stats/projects/{project}.
type StatsAnswer struct {
	Scope        StatsScope         `json:"scope"`
	Range        string             `json:"range"`
	From         int64              `json:"from"`
	To           int64              `json:"to"`
	Step         string             `json:"step"`
	StepMs       int64              `json:"step_ms"`
	Zone         string             `json:"zone"`
	ComputedAt   int64              `json:"computed_at"`
	Usage        StatsUsage         `json:"usage"`
	Sessions     StatsSessions      `json:"sessions"`
	Launches     StatsLaunches      `json:"launches"`
	Reachability *StatsReachability `json:"reachability,omitempty"`
	Approvals    *StatsApprovals    `json:"approvals,omitempty"`
	Requests     *StatsRequests     `json:"requests,omitempty"`
	Schedules    *StatsSchedules    `json:"schedules,omitempty"`
}

// StatsApprovals is the project's approvals of the range.
type StatsApprovals struct {
	Total          int            `json:"total"`
	ByState        map[string]int `json:"by_state"`
	ByKind         map[string]int `json:"by_kind"`
	DecideMsMedian *int64         `json:"decide_ms_median"`
}

// StatsRequests is the project's owner requests of the range.
type StatsRequests struct {
	Total                 int            `json:"total"`
	ByState               map[string]int `json:"by_state"`
	ByKind                map[string]int `json:"by_kind"`
	Escalated             int            `json:"escalated"`
	AnsweredByOwner       int            `json:"answered_by_owner"`
	AnsweredByCoordinator int            `json:"answered_by_coordinator"`
	AnswerMsMedian        *int64         `json:"answer_ms_median"`
}

// RunCounts are runs by outcome.
type RunCounts struct {
	Done    int `json:"done"`
	Skipped int `json:"skipped"`
	Failed  int `json:"failed"`
}

func (c *RunCounts) add(outcome string, n int) {
	switch outcome {
	case "done":
		c.Done += n
	case "skipped":
		c.Skipped += n
	case "failed":
		c.Failed += n
	}
}

// ScheduleStats is a schedule of the project with its runs of the range.
type ScheduleStats struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Kind            string         `json:"kind"`
	Paused          bool           `json:"paused"`
	NextRunAt       *int64         `json:"next_run_at"`
	LastRunAt       *int64         `json:"last_run_at"`
	LastOutcome     *string        `json:"last_outcome"`
	Runs            RunCounts      `json:"runs"`
	SkippedByReason map[string]int `json:"skipped_by_reason"`
}

// StatsSchedules is the schedules that act on the project.
type StatsSchedules struct {
	Runs      RunCounts       `json:"runs"`
	Schedules []ScheduleStats `json:"schedules"`
}

// getMachineStats answers GET /v1/stats/machines/{id}.
func (m *Module) getMachineStats(st *store.Store) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		ref, rng := r.PathValue("id"), r.URL.Query().Get("range")
		ctx := context.WithoutCancel(r.Context())
		settings, err := st.GetSettings(ctx)
		if err != nil {
			return err
		}
		rngKey := rng + "\x00" + settings.TimeZone
		return m.cache.serve(w, "machine\x00"+ref+"\x00"+rngKey, func() (any, error) {
			return m.machineStats(ctx, st, ref, rng)
		})
	}
}

// getProjectStats answers GET /v1/stats/projects/{project}.
func (m *Module) getProjectStats(st *store.Store) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		ref, rng := r.PathValue("project"), r.URL.Query().Get("range")
		ctx := context.WithoutCancel(r.Context())
		settings, err := st.GetSettings(ctx)
		if err != nil {
			return err
		}
		rngKey := rng + "\x00" + settings.TimeZone
		return m.cache.serve(w, "project\x00"+ref+"\x00"+rngKey, func() (any, error) {
			return m.projectStats(ctx, st, ref, rng)
		})
	}
}

// findMachine resolves a machine's ID or name from the machine rows, revoked ones included.
func findMachine(machines []store.Machine, ref string) (store.Machine, error) {
	for _, mc := range machines {
		if mc.ID == ref {
			return mc, nil
		}
	}
	for _, mc := range machines {
		if mc.Name == ref && !mc.Revoked() {
			return mc, nil
		}
	}
	for _, mc := range machines {
		if mc.Name == ref {
			return mc, nil
		}
	}
	return store.Machine{}, store.ErrNotFound
}

// window reads the range and the zone, which the store keeps in memory.
func (m *Module) window(ctx context.Context, st *store.Store, rng string) (statsWindow, error) {
	settings, err := st.GetSettings(ctx)
	if err != nil {
		return statsWindow{}, err
	}
	return parseStatsRange(rng, m.now(), settings.TimeZone)
}

func (m *Module) machineStats(ctx context.Context, st *store.Store, ref, rng string) (*StatsAnswer, error) {
	win, err := m.window(ctx, st, rng)
	if err != nil {
		return nil, err
	}
	machines, err := st.ListMachines(ctx, true)
	if err != nil {
		return nil, err
	}
	mc, err := findMachine(machines, ref)
	if err != nil {
		return nil, err
	}
	// A machine's range starts no earlier than its creation and ends at its revocation.
	win.From = max(win.From, mc.CreatedAt)
	if mc.RevokedAt != nil {
		win.To = min(win.To, *mc.RevokedAt)
	}
	win.To = max(win.To, win.From)
	scope := store.StatsScope{MachineID: mc.ID}
	ans := newAnswer(win, m.now())
	ans.Scope = StatsScope{Kind: "machine", ID: mc.ID, Name: mc.Name}

	rows, rolled, err := m.usageRows(ctx, st, scope, win)
	if err != nil {
		return nil, err
	}
	ans.Usage = StatsUsage{Label: EstimateLabel, Estimator: machineEstimator, RolledThrough: rolled}
	tokens, cost := newSeriesSet(), newSeriesSet()
	byProvider := map[string]*ProviderUsage{}
	for _, row := range rows {
		ans.Usage.Totals.add(row.usage)
		if row.usage.Legacy {
			ans.Usage.LegacyDays = append(ans.Usage.LegacyDays, row.usage)
		} else {
			tokens.add(row.usage.Provider, providerLabel(row.usage.Provider), row.t, float64(row.usage.TotalTokens()))
			cost.addCost(row.usage.Provider, providerLabel(row.usage.Provider), row.t, row.usage.CostUSD)
		}
		pu := byProvider[row.usage.Provider]
		if pu == nil {
			pu = &ProviderUsage{Key: row.usage.Provider, Label: providerLabel(row.usage.Provider)}
			byProvider[row.usage.Provider] = pu
		}
		pu.add(row.usage)
	}
	ans.Usage.Tokens, ans.Usage.Cost = tokens.list(), cost.list()
	ans.Usage.ByProvider = []ProviderUsage{}
	for _, pu := range byProvider {
		ans.Usage.ByProvider = append(ans.Usage.ByProvider, *pu)
	}
	sort.Slice(ans.Usage.ByProvider, func(i, j int) bool {
		return ans.Usage.ByProvider[i].TotalTokens > ans.Usage.ByProvider[j].TotalTokens
	})

	if err := m.sessionsAndLaunches(ctx, st, scope, win, ans); err != nil {
		return nil, err
	}

	breaks, err := st.MachineBreaks(ctx, win.From, win.To, mc.ID)
	if err != nil {
		return nil, err
	}
	since, err := st.MachineConnectedSince(ctx, mc.ID)
	if err != nil {
		return nil, err
	}
	ans.Reachability = reachability(breaks, win, since, mc.Reachable)
	if win.Range == range24h {
		ans.Usage.Breaks = []StatsBreak{}
		for _, b := range breaks {
			ans.Usage.Breaks = append(ans.Usage.Breaks, StatsBreak{From: b.From, To: b.To, Reason: BreakUnreachable})
		}
	}
	return ans, nil
}

// reachability turns the unreachable spans of the range into the reachable share, the newest 10 spans and the sum.
func reachability(breaks []store.MachineBreak, win statsWindow, since *int64, reachable bool) *StatsReachability {
	out := &StatsReachability{SpanMs: win.To - win.From, Spans: []UnreachableSpan{}, ConnectedSince: since, Reachable: reachable}
	for i := len(breaks) - 1; i >= 0; i-- {
		b := breaks[i]
		end := win.To
		span := UnreachableSpan{From: b.From}
		if b.To > 0 {
			end = min(b.To, win.To)
			span.To = new(b.To)
		}
		out.UnreachableMs += max(end-b.From, 0)
		if len(out.Spans) < unreachableSpans {
			out.Spans = append(out.Spans, span)
		}
	}
	out.ReachablePct = 100
	if out.SpanMs > 0 {
		out.ReachablePct = math.Round(1000*(1-float64(out.UnreachableMs)/float64(out.SpanMs))) / 10
	}
	return out
}

func newAnswer(win statsWindow, now time.Time) *StatsAnswer {
	return &StatsAnswer{
		Range: win.Range, From: win.From, To: win.To, Step: win.Step, StepMs: win.StepMs, Zone: win.Zone,
		ComputedAt: now.UnixMilli(),
	}
}

// usageRow is a usage sum placed on the chart's step.
type usageRow struct {
	t     int64
	usage store.StatsUsage
}

// usageRows reads a panel's usage (metrics.md, "Daily and minute parts"): for 24 hours the minute table in hours;
// for days the daily table of the scope up to RolledThrough, and the minute table after it in 15-minute buckets,
// each added to its day of the zone.
func (m *Module) usageRows(ctx context.Context, st *store.Store, scope store.StatsScope, win statsWindow) ([]usageRow, int64, error) {
	rolled, err := st.RolledThrough(ctx)
	if err != nil {
		return nil, 0, err
	}
	var out []usageRow
	if !win.daily() {
		rows, err := st.StatsMinutes(ctx, scope, win.From, win.To, store.StepHour)
		if err != nil {
			return nil, 0, err
		}
		for _, r := range rows {
			out = append(out, usageRow{t: r.T, usage: r})
		}
		return out, rolled, nil
	}
	fromDay, toDay := win.date(win.From), time.UnixMilli(win.To).In(win.loc).AddDate(0, 0, 1).Format(time.DateOnly)
	var days []store.StatsUsage
	if scope.MachineID != "" {
		days, err = st.StatsMachineDays(ctx, scope.MachineID, fromDay, toDay)
		days = preferRollupDays(days)
	} else {
		days, err = st.StatsProjectDays(ctx, scope.ProjectSlug, fromDay, toDay)
	}
	if err != nil {
		return nil, 0, err
	}
	for _, d := range days {
		if d.Legacy {
			out = append(out, usageRow{t: d.FromMs, usage: d})
			continue
		}
		if t, ok := win.dayStart(d.Day); ok {
			out = append(out, usageRow{t: t, usage: d})
		}
	}
	return out, rolled, nil
}

// preferRollupDays drops the ccusage rows of a day and provider that atcd's rollups cover (the History page's rule).
func preferRollupDays(rows []store.StatsUsage) []store.StatsUsage {
	type key struct{ day, provider string }
	covered := map[key]bool{}
	for _, r := range rows {
		if r.Source == store.SourceRollup {
			covered[key{r.Day, r.Provider}] = true
		}
	}
	out := rows[:0:0]
	for _, r := range rows {
		if r.Source == store.SourceCcusage && covered[key{r.Day, r.Provider}] {
			continue
		}
		out = append(out, r)
	}
	return out
}

// seriesSet builds series from values on steps. A step with no row has no point; an estimate is null when no row
// of its step has one.
type seriesSet struct {
	order  []string
	labels map[string]string
	cells  map[string]map[int64]*float64
	seen   map[string]map[int64]bool
}

func newSeriesSet() *seriesSet {
	return &seriesSet{labels: map[string]string{}, cells: map[string]map[int64]*float64{}, seen: map[string]map[int64]bool{}}
}

func (s *seriesSet) cell(key, label string, t int64) {
	if _, ok := s.cells[key]; !ok {
		s.order = append(s.order, key)
		s.labels[key] = label
		s.cells[key] = map[int64]*float64{}
		s.seen[key] = map[int64]bool{}
	}
	s.seen[key][t] = true
}

func (s *seriesSet) add(key, label string, t int64, v float64) {
	s.cell(key, label, t)
	s.cells[key][t] = addCost(s.cells[key][t], &v)
}

func (s *seriesSet) addCost(key, label string, t int64, v *float64) {
	s.cell(key, label, t)
	s.cells[key][t] = addCost(s.cells[key][t], v)
}

// list answers the series by key, their points oldest first.
func (s *seriesSet) list() []StatSeries {
	keys := append([]string(nil), s.order...)
	sort.Strings(keys)
	out := make([]StatSeries, 0, len(keys))
	for _, key := range keys {
		ts := make([]int64, 0, len(s.seen[key]))
		for t := range s.seen[key] {
			ts = append(ts, t)
		}
		sort.Slice(ts, func(i, j int) bool { return ts[i] < ts[j] })
		series := StatSeries{Key: key, Label: s.labels[key], Points: make([]StatPoint, 0, len(ts))}
		for _, t := range ts {
			series.Points = append(series.Points, StatPoint{T: t, V: s.cells[key][t]})
		}
		out = append(out, series)
	}
	return out
}

// sessionsAndLaunches fills the ended sessions (S1, S2) and the launches (L1, L2) of the scope.
func (m *Module) sessionsAndLaunches(ctx context.Context, st *store.Store, scope store.StatsScope, win statsWindow, ans *StatsAnswer) error {
	ended, err := st.StatsEndedByReason(ctx, scope, win.From, win.To)
	if err != nil {
		return err
	}
	ans.Sessions = StatsSessions{ByEndReason: map[string]int{}, Recent: []RecentSession{}}
	for _, c := range ended {
		ans.Sessions.Ended += c.Count
		ans.Sessions.ByEndReason[keyOr(c.Key, "unknown")] += c.Count
	}
	recent, err := st.StatsRecentSessions(ctx, scope, win.From, win.To)
	if err != nil {
		return err
	}
	for _, s := range recent {
		started := s.CreatedAt
		if s.StartedAt != nil {
			started = *s.StartedAt
		}
		ans.Sessions.Recent = append(ans.Sessions.Recent, RecentSession{
			LaneID: s.LaneID, Handle: s.Handle, ProjectID: s.ProjectID, MachineID: s.MachineID, Provider: s.Provider,
			Kind: s.Kind, Role: s.Role, Title: s.Title, StartedAt: started, EndedAt: s.EndedAt, EndReason: s.EndReason,
		})
	}

	launches, err := st.StatsLaunches(ctx, scope, win.From, win.To, win.To-time.Hour.Milliseconds())
	if err != nil {
		return err
	}
	l := StatsLaunches{ByRole: map[string]int{}, ByStartReason: map[string]int{}, FailuresByCode: []CodeCount{}}
	lastHour := 0
	for _, c := range launches {
		l.Total += c.Count
		l.Failed += c.Failed
		l.ByRole[c.Role] += c.Count
		l.ByStartReason[c.StartReason] += c.Count
		lastHour += c.LastHourWorkers
	}
	failures, err := st.StatsLaunchFailures(ctx, scope, win.From, win.To)
	if err != nil {
		return err
	}
	for _, c := range failures {
		l.FailuresByCode = append(l.FailuresByCode, CodeCount{Code: keyOr(c.Key, "unknown"), Count: c.Count})
	}
	sort.Slice(l.FailuresByCode, func(i, j int) bool {
		a, b := l.FailuresByCode[i], l.FailuresByCode[j]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		return a.Code < b.Code
	})
	if scope.MachineID == "" {
		l.LastHourWorkerLaunches = &lastHour
	}
	ans.Launches = l
	return nil
}

func keyOr(k *string, def string) string {
	if k == nil || *k == "" {
		return def
	}
	return *k
}

// findProject resolves a project's ID or slug: an ID is a ULID, a slug is lowercase.
func findProject(ctx context.Context, st *store.Store, ref string) (store.Project, error) {
	if protocol.ValidULID(ref) {
		p, err := st.GetProject(ctx, ref)
		if !errors.Is(err, store.ErrNotFound) {
			return p, err
		}
	}
	return st.GetProjectBySlug(ctx, ref)
}

func (m *Module) projectStats(ctx context.Context, st *store.Store, ref, rng string) (*StatsAnswer, error) {
	win, err := m.window(ctx, st, rng)
	if err != nil {
		return nil, err
	}
	p, err := findProject(ctx, st, ref)
	if err != nil {
		return nil, err
	}
	machines, err := st.ListMachines(ctx, true)
	if err != nil {
		return nil, err
	}
	names := machineNames(machines)
	scope := store.StatsScope{ProjectID: p.ID, ProjectSlug: p.Slug}
	ans := newAnswer(win, m.now())
	ans.Scope = StatsScope{Kind: "project", ID: p.ID, Slug: p.Slug}

	rows, rolled, err := m.usageRows(ctx, st, scope, win)
	if err != nil {
		return nil, err
	}
	ans.Usage = StatsUsage{Label: EstimateLabel, Estimator: projectEstimator, RolledThrough: rolled}
	tokens, cost := newSeriesSet(), newSeriesSet()
	type mpKey struct{ machine, provider string }
	byMachine := map[mpKey]*MachineUsage{}
	for _, row := range rows {
		u := row.usage
		ans.Usage.Totals.add(u)
		if u.Legacy {
			ans.Usage.LegacyDays = append(ans.Usage.LegacyDays, u)
		} else {
			tokens.add(u.MachineID, nameOr(names, u.MachineID), row.t, float64(u.TotalTokens()))
			cost.addCost(u.Provider, providerLabel(u.Provider), row.t, u.CostUSD)
		}
		k := mpKey{u.MachineID, u.Provider}
		mu := byMachine[k]
		if mu == nil {
			mu = &MachineUsage{MachineID: u.MachineID, Machine: nameOr(names, u.MachineID), Provider: u.Provider}
			byMachine[k] = mu
		}
		mu.add(u)
	}
	ans.Usage.Tokens, ans.Usage.Cost = tokens.list(), cost.list()
	ans.Usage.ByMachine = []MachineUsage{}
	for _, mu := range byMachine {
		ans.Usage.ByMachine = append(ans.Usage.ByMachine, *mu)
	}
	sort.Slice(ans.Usage.ByMachine, func(i, j int) bool {
		a, b := ans.Usage.ByMachine[i], ans.Usage.ByMachine[j]
		if a.TotalTokens != b.TotalTokens {
			return a.TotalTokens > b.TotalTokens
		}
		return a.Machine+a.Provider < b.Machine+b.Provider
	})

	if err := m.sessionsAndLaunches(ctx, st, scope, win, ans); err != nil {
		return nil, err
	}
	ans.Launches.LaunchesPerHour = new(p.LaunchesPerHour)

	approvals, err := st.StatsApprovals(ctx, p.ID, win.From, win.To)
	if err != nil {
		return nil, err
	}
	ans.Approvals = approvalStats(approvals)
	requests, err := st.StatsRequests(ctx, p.ID, win.From, win.To)
	if err != nil {
		return nil, err
	}
	ans.Requests = requestStats(requests)
	if ans.Schedules, err = scheduleStats(ctx, st, p.ID, win); err != nil {
		return nil, err
	}
	return ans, nil
}

func approvalStats(rows []store.ApprovalStat) *StatsApprovals {
	out := &StatsApprovals{ByState: map[string]int{}, ByKind: map[string]int{}}
	var waits []int64
	for _, a := range rows {
		out.Total++
		out.ByState[a.State]++
		out.ByKind[a.Kind]++
		if (a.State == "approved" || a.State == "denied") && a.DecidedAt != nil {
			waits = append(waits, *a.DecidedAt-a.CreatedAt)
		}
	}
	out.DecideMsMedian = median(waits)
	return out
}

func requestStats(rows []store.RequestStat) *StatsRequests {
	out := &StatsRequests{ByState: map[string]int{}, ByKind: map[string]int{}}
	var waits []int64
	for _, r := range rows {
		out.Total++
		out.ByState[r.State]++
		out.ByKind[r.Kind]++
		if r.Escalated {
			out.Escalated++
		}
		if r.AnsweredBy != nil {
			if *r.AnsweredBy == "owner" {
				out.AnsweredByOwner++
			} else {
				out.AnsweredByCoordinator++
			}
		}
		if r.State == "answered" && r.ClosedAt != nil {
			waits = append(waits, *r.ClosedAt-r.CreatedAt)
		}
	}
	out.AnswerMsMedian = median(waits)
	return out
}

// median is the middle value, the mean of the two middle ones for an even count, nil with none.
func median(vs []int64) *int64 {
	if len(vs) == 0 {
		return nil
	}
	sort.Slice(vs, func(i, j int) bool { return vs[i] < vs[j] })
	n := len(vs)
	if n%2 == 1 {
		return new(vs[n/2])
	}
	return new((vs[n/2-1] + vs[n/2]) / 2)
}

func scheduleStats(ctx context.Context, st *store.Store, projectID string, win statsWindow) (*StatsSchedules, error) {
	schedules, err := st.StatsSchedules(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := &StatsSchedules{Schedules: make([]ScheduleStats, 0, len(schedules))}
	ids := make([]string, 0, len(schedules))
	at := map[string]int{}
	for i, s := range schedules {
		ids = append(ids, s.ID)
		at[s.ID] = i
		out.Schedules = append(out.Schedules, ScheduleStats{
			ID: s.ID, Name: s.Name, Kind: s.Kind, Paused: s.Paused, NextRunAt: s.NextRunAt, LastRunAt: s.LastRunAt,
			LastOutcome: s.LastOutcome, SkippedByReason: map[string]int{},
		})
	}
	runs, err := st.StatsScheduleRuns(ctx, ids, win.From, win.To)
	if err != nil {
		return nil, err
	}
	for _, r := range runs {
		i, ok := at[r.ScheduleID]
		if !ok {
			continue
		}
		s := &out.Schedules[i]
		s.Runs.add(r.Outcome, r.Count)
		out.Runs.add(r.Outcome, r.Count)
		if r.Outcome == "skipped" && r.Reason != "" {
			s.SkippedByReason[r.Reason] += r.Count
		}
	}
	return out, nil
}
