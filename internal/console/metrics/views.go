package metrics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// WindowReadingView is one machine's reading of a subscription window.
type WindowReadingView struct {
	Machine    string   `json:"machine"`
	UsedPct    *float64 `json:"used_pct"`
	Freshness  string   `json:"freshness"`
	ObservedAt int64    `json:"observed_at"`
	ResetsAt   *int64   `json:"resets_at"`
}

// WindowCard is a limit card: the newest reading of one provider's window, with its freshness and the machine it
// came from (metrics.md, "Subscription windows"). A reading is a lower bound on current use, because claude.ai,
// ChatGPT and other machines spend from the same windows, so an aged reading says "at least". The percentage of
// an expired reading is unknown, and is null; a consumer such as the coordinator ceiling must treat it so.
type WindowCard struct {
	SubscriptionID   string   `json:"subscription_id"`
	SubscriptionName string   `json:"subscription_name"`
	Provider         string   `json:"provider"`
	WindowName       string   `json:"window_name"`
	UsedPct          *float64 `json:"used_pct"`
	Freshness        string   `json:"freshness"`
	AtLeast          bool     `json:"at_least"`
	ObservedAt       int64    `json:"observed_at"`
	AgeMs            int64    `json:"age_ms"`
	ResetsAt         *int64   `json:"resets_at"`
	ResetsInMs       *int64   `json:"resets_in_ms"`
	WindowMinutes    *int     `json:"window_minutes"`
	PlanType         *string  `json:"plan_type"`
	Machine          string   `json:"machine"`
	Source           string   `json:"source"`
	// EvenPct is the window's pace: where use would be now on an even pace through it (coordinators.md, "Budget
	// guard"). Null without a reset time or length, or past the reset.
	EvenPct *float64 `json:"even_pct"`
	// Readings holds the newest reading of every machine for the window, the card's own included.
	Readings []WindowReadingView `json:"readings"`
}

// windowCards builds the limit cards from the newest reading per provider, window and machine.
func windowCards(ctx context.Context, st *store.Store, names map[string]string, now int64) ([]WindowCard, error) {
	readings, err := st.LatestProviderWindows(ctx)
	if err != nil {
		return nil, err
	}
	subscriptions, err := st.ListSubscriptions(ctx)
	if err != nil {
		return nil, err
	}
	subNames := map[string]string{}
	for _, sub := range subscriptions {
		subNames[sub.ID] = sub.Name
	}
	type key struct{ provider, window, subscription string }
	best := map[key]*WindowCard{}
	var order []key
	for _, w := range readings {
		subID := ""
		if w.SubscriptionID != nil {
			subID = *w.SubscriptionID
		}
		subName := subNames[subID]
		if subName == "" {
			subName = "Unattributed"
		}
		k := key{w.Provider, w.WindowName, subID}
		freshness := w.Freshness(now)
		view := WindowReadingView{Machine: nameOr(names, w.MachineID), Freshness: freshness, ObservedAt: w.ObservedAt, ResetsAt: w.ResetsAt}
		if freshness != store.WindowExpired {
			pct := w.UsedPct
			view.UsedPct = &pct
		}
		card := best[k]
		if card == nil {
			card = &WindowCard{SubscriptionID: subID, SubscriptionName: subName, Provider: w.Provider, WindowName: w.WindowName, Readings: []WindowReadingView{}}
			best[k] = card
			order = append(order, k)
		}
		card.Readings = append(card.Readings, view)
		if w.ObservedAt <= card.ObservedAt {
			continue
		}
		card.ObservedAt, card.Freshness, card.UsedPct = w.ObservedAt, freshness, view.UsedPct
		card.AtLeast = freshness == store.WindowAged
		card.AgeMs = max(now-w.ObservedAt, 0)
		card.ResetsAt, card.WindowMinutes, card.PlanType = w.ResetsAt, w.WindowMinutes, w.PlanType
		card.Machine, card.Source = view.Machine, w.Source
		card.EvenPct = nil
		if freshness != store.WindowExpired {
			card.EvenPct = w.EvenPctOf(now)
		}
		card.ResetsInMs = nil
		if w.ResetsAt != nil {
			left := max(*w.ResetsAt-now, 0)
			card.ResetsInMs = &left
		}
	}
	sort.Slice(order, func(i, j int) bool {
		if order[i].provider != order[j].provider {
			return order[i].provider < order[j].provider
		}
		if order[i].subscription != order[j].subscription {
			return order[i].subscription < order[j].subscription
		}
		return windowOrder(order[i].window) < windowOrder(order[j].window)
	})
	out := make([]WindowCard, 0, len(order))
	for _, k := range order {
		out = append(out, *best[k])
	}
	return out, nil
}

// windowOrder puts the five-hour window before the weekly one, and the rest after by name.
func windowOrder(name string) string {
	switch name {
	case "five_hour":
		return "0"
	case "weekly":
		return "1"
	}
	return "2" + name
}

func (m *Module) getWindows(st *store.Store) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		machines, err := st.ListMachines(ctx, true)
		if err != nil {
			return err
		}
		cards, err := windowCards(ctx, st, machineNames(machines), m.now().UnixMilli())
		if err != nil {
			return err
		}
		guard, err := st.BudgetGuardOn(ctx)
		if err != nil {
			return err
		}
		// pace_guard: a project's budget guard is on, so the page draws each window's pace mark.
		protocol.WriteJSON(w, http.StatusOK, map[string]any{"as_of": m.now().UnixMilli(), "windows": cards, "pace_guard": guard})
		return nil
	}
}

// WindowPoint is one reading of a window's history.
type WindowPoint struct {
	T        int64   `json:"t"`
	UsedPct  float64 `json:"used_pct"`
	Machine  string  `json:"machine"`
	ResetsAt *int64  `json:"resets_at"`
}

// WindowProjection is the time at which a window would reach 100% at the trailing one-hour rate. It is a
// projection from readings, which are lower bounds, so it says "no sooner than".
type WindowProjection struct {
	RatePctPerHour float64 `json:"rate_pct_per_hour"`
	// FullAt is when the window reaches 100% at that rate, or null when it does not rise.
	FullAt *int64 `json:"full_at"`
	// BeforeReset says that point comes before the window resets.
	BeforeReset bool `json:"before_reset"`
}

// projectionWindow is how far back the projection looks.
const projectionWindow = time.Hour

// project computes the trailing one-hour rate over the readings of the current reset period of one machine's
// newest readings, and when that rate reaches 100%. It has no answer with fewer than two readings or a rate that
// is not positive.
func project(points []WindowPoint, now int64) *WindowProjection {
	if len(points) < 2 {
		return nil
	}
	last := points[len(points)-1]
	var first *WindowPoint
	for i := len(points) - 2; i >= 0; i-- {
		p := points[i]
		if p.Machine != last.Machine || last.T-p.T > projectionWindow.Milliseconds() || p.UsedPct > last.UsedPct {
			break
		}
		if resetsDiffer(p.ResetsAt, last.ResetsAt) {
			break
		}
		first = &points[i]
	}
	if first == nil || last.T <= first.T {
		return nil
	}
	rate := (last.UsedPct - first.UsedPct) / (float64(last.T-first.T) / float64(time.Hour.Milliseconds()))
	out := &WindowProjection{RatePctPerHour: rate}
	if rate <= 0 || last.UsedPct >= 100 {
		return out
	}
	fullAt := now + int64((100-last.UsedPct)/rate*float64(time.Hour.Milliseconds()))
	out.FullAt = &fullAt
	out.BeforeReset = last.ResetsAt != nil && fullAt < *last.ResetsAt
	return out
}

func resetsDiffer(a, b *int64) bool {
	if a == nil || b == nil {
		return a != b
	}
	// The reset time of a window moves a little between readings; a jump of more than a minute is a new period.
	d := *a - *b
	return d > 60_000 || d < -60_000
}

// getWindowHistory answers GET /v1/usage/windows/history: the readings of one window over time, its reset
// markers, the age of the newest reading, and the projection.
func (m *Module) getWindowHistory(st *store.Store) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		q := r.URL.Query()
		provider, name := q.Get("provider"), q.Get("window")
		if !protocol.ValidProvider(provider) || !protocol.ValidWindowName(name) {
			return protocol.Invalid("provider is claude or codex, and window names a window such as five_hour")
		}
		win, err := parseRange(q, m.now())
		if err != nil {
			return err
		}
		ctx := r.Context()
		machines, err := st.ListMachines(ctx, true)
		if err != nil {
			return err
		}
		names := machineNames(machines)
		readings, err := st.ListSubscriptionWindows(ctx, provider, name, q.Get("subscription"), win.from, win.to, 10000)
		if err != nil {
			return err
		}
		points := make([]WindowPoint, 0, len(readings))
		resets := map[int64]bool{}
		for _, rd := range readings {
			if rd.ObservedAt > win.to {
				continue
			}
			points = append(points, WindowPoint{T: rd.ObservedAt, UsedPct: rd.UsedPct, Machine: nameOr(names, rd.MachineID), ResetsAt: rd.ResetsAt})
			if rd.ResetsAt != nil {
				resets[*rd.ResetsAt] = true
			}
		}
		marks := make([]int64, 0, len(resets))
		for t := range resets {
			marks = append(marks, t)
		}
		sort.Slice(marks, func(i, j int) bool { return marks[i] < marks[j] })
		now := m.now().UnixMilli()
		resp := map[string]any{
			"provider": provider, "window_name": name, "from": win.from, "to": win.to, "readings": points,
			"resets": marks, "age_ms": nil, "projection": nil, "label": "Used percentage; a reading is a lower bound",
		}
		if len(points) > 0 {
			resp["age_ms"] = max(now-points[len(points)-1].T, 0)
			resp["projection"] = project(points, now)
		}
		protocol.WriteJSON(w, http.StatusOK, resp)
		return nil
	}
}

// TotalsView is a set of counters, for the Today panel.
type TotalsView struct {
	Key                 string   `json:"key"`
	Label               string   `json:"label"`
	InputTokens         int64    `json:"input_tokens"`
	OutputTokens        int64    `json:"output_tokens"`
	CacheReadTokens     int64    `json:"cache_read_tokens"`
	CacheCreationTokens int64    `json:"cache_creation_tokens"`
	ReasoningTokens     int64    `json:"reasoning_tokens"`
	TotalTokens         int64    `json:"total_tokens"`
	CostUSD             *float64 `json:"cost_usd"`
}

func (t *TotalsView) add(r store.TodayRow) {
	t.InputTokens += r.InputTokens
	t.OutputTokens += r.OutputTokens
	t.CacheReadTokens += r.CacheReadTokens
	t.CacheCreationTokens += r.CacheCreationTokens
	t.ReasoningTokens += r.ReasoningTokens
	t.TotalTokens += r.InputTokens + r.OutputTokens + r.CacheReadTokens + r.CacheCreationTokens
	if r.CostUSD != nil {
		sum := *r.CostUSD
		if t.CostUSD != nil {
			sum += *t.CostUSD
		}
		t.CostUSD = &sum
	}
}

// groupToday sums the rows by a key. Rows come back biggest first, and a limit above 0 keeps that many.
func groupToday(rows []store.TodayRow, key func(store.TodayRow) (string, string), limit int) []TotalsView {
	by := map[string]*TotalsView{}
	for _, r := range rows {
		k, label := key(r)
		if by[k] == nil {
			by[k] = &TotalsView{Key: k, Label: label}
		}
		by[k].add(r)
	}
	out := make([]TotalsView, 0, len(by))
	for _, v := range by {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TotalTokens != out[j].TotalTokens {
			return out[i].TotalTokens > out[j].TotalTokens
		}
		return out[i].Key < out[j].Key
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// OverviewResponse is the answer of GET /v1/usage/overview: what the top of the usage page shows.
type OverviewResponse struct {
	AsOf     int64  `json:"as_of"`
	DayStart int64  `json:"day_start"`
	Zone     string `json:"zone"`
	// Today holds the counters since the start of the day in the console's time zone: per provider, machine and project.
	Today struct {
		Total      TotalsView   `json:"total"`
		ByProvider []TotalsView `json:"by_provider"`
		ByMachine  []TotalsView `json:"by_machine"`
		ByProject  []TotalsView `json:"by_project"`
	} `json:"today"`
	Windows []WindowCard `json:"windows"`
	// PaceGuard says a project's budget guard is on, so the page draws each window's pace mark.
	PaceGuard       bool           `json:"pace_guard"`
	SessionsByState map[string]int `json:"sessions_by_state"`
	Machines        struct {
		Online int `json:"online"`
		Total  int `json:"total"`
	} `json:"machines"`
	Estimate string `json:"estimate"`
}

func (m *Module) getOverview(st *store.Store) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		now := m.now()
		machines, err := st.ListMachines(ctx, false)
		if err != nil {
			return err
		}
		names := machineNames(machines)
		settings, err := st.GetSettings(ctx)
		if err != nil {
			return err
		}
		resp := OverviewResponse{AsOf: now.UnixMilli(), DayStart: store.DayStart(now, settings.TimeZone), Zone: settings.TimeZone, Estimate: EstimateLabel}
		rows, err := st.UsageToday(ctx, resp.DayStart)
		if err != nil {
			return err
		}
		resp.Today.Total.Key, resp.Today.Total.Label = "all", "All"
		for _, row := range rows {
			resp.Today.Total.add(row)
		}
		resp.Today.ByProvider = groupToday(rows, func(r store.TodayRow) (string, string) { return r.Provider, r.Provider }, 0)
		resp.Today.ByMachine = groupToday(rows, func(r store.TodayRow) (string, string) { return r.MachineID, nameOr(names, r.MachineID) }, 0)
		resp.Today.ByProject = groupToday(rows, func(r store.TodayRow) (string, string) { return r.Project, r.Project }, 10)
		if resp.Windows, err = windowCards(ctx, st, names, now.UnixMilli()); err != nil {
			return err
		}
		if resp.PaceGuard, err = st.BudgetGuardOn(ctx); err != nil {
			return err
		}
		resp.SessionsByState = map[string]int{}
		for _, state := range []string{store.StateStarting, store.StateWorking, store.StateWaitingForInput, store.StateIdle} {
			n, err := st.CountSessions(ctx, store.SessionFilter{States: []string{state}})
			if err != nil {
				return err
			}
			resp.SessionsByState[state] = n
		}
		resp.Machines.Total = len(machines)
		for _, machine := range machines {
			if machine.Reachable {
				resp.Machines.Online++
			}
		}
		protocol.WriteJSON(w, http.StatusOK, resp)
		return nil
	}
}

// SessionRowView is a lane of the session table.
type SessionRowView struct {
	LaneID              string   `json:"lane_id"`
	Machine             string   `json:"machine"`
	Project             string   `json:"project"`
	Provider            string   `json:"provider"`
	Kind                string   `json:"kind"`
	Role                string   `json:"role"`
	State               string   `json:"state"`
	Title               string   `json:"title,omitempty"`
	Model               string   `json:"model,omitempty"`
	Generation          int      `json:"generation"`
	IssueRef            string   `json:"issue_ref,omitempty"`
	Warnings            []string `json:"warnings"`
	StartedAt           *int64   `json:"started_at"`
	LastActivityAt      *int64   `json:"last_activity_at"`
	EndedAt             *int64   `json:"ended_at"`
	InputTokens         int64    `json:"input_tokens"`
	OutputTokens        int64    `json:"output_tokens"`
	CacheReadTokens     int64    `json:"cache_read_tokens"`
	CacheCreationTokens int64    `json:"cache_creation_tokens"`
	ReasoningTokens     int64    `json:"reasoning_tokens"`
	TotalTokens         int64    `json:"total_tokens"`
	ContextTokens       *int64   `json:"context_tokens"`
	CostUSD             *float64 `json:"cost_usd"`
}

func sessionRowView(r store.SessionUsageRow) SessionRowView {
	v := SessionRowView{
		LaneID: r.LaneID, Machine: r.MachineName, Project: store.UnassignedProject, Provider: r.Provider, Kind: r.Kind, Role: r.Role,
		State: r.State, Title: deref0(r.Title), Model: deref0(r.Model), Generation: r.Generation, IssueRef: deref0(r.IssueRef),
		Warnings: r.Warnings, StartedAt: r.StartedAt, LastActivityAt: r.LastActivityAt, EndedAt: r.EndedAt,
		InputTokens: r.InputTokens, OutputTokens: r.OutputTokens, CacheReadTokens: r.CacheReadTokens,
		CacheCreationTokens: r.CacheCreationTokens, ReasoningTokens: r.ReasoningTokens, ContextTokens: r.ContextTokens, CostUSD: r.CostUSD,
		TotalTokens: r.InputTokens + r.OutputTokens + r.CacheReadTokens + r.CacheCreationTokens,
	}
	if r.Project != nil {
		v.Project = *r.Project
	}
	if v.Warnings == nil {
		v.Warnings = []string{}
	}
	return v
}

func deref0(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// getSessions answers GET /v1/usage/sessions: the lanes with their counters.
func (m *Module) getSessions(st *store.Store) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		q := r.URL.Query()
		ctx := r.Context()
		filter := store.SessionUsageFilter{Provider: q.Get("provider"), LiveOnly: q.Get("live") == "1" || q.Get("live") == "true"}
		if filter.Provider != "" && !protocol.ValidProvider(filter.Provider) {
			return protocol.Invalid("provider is claude or codex")
		}
		var err error
		if filter.Limit, err = intParam(q, "limit", 200, 1000); err != nil {
			return err
		}
		if q.Get("range") != "" || q.Get("from") != "" {
			win, err := parseRange(q, m.now())
			if err != nil {
				return err
			}
			filter.Since = win.from
		}
		machines, err := st.ListMachines(ctx, true)
		if err != nil {
			return err
		}
		if name := q.Get("machine"); name != "" {
			filter.MachineID = resolveMachine(machines, name)
		}
		if slug := q.Get("project"); slug != "" && slug != store.UnassignedProject {
			project, err := st.GetProjectBySlug(ctx, slug)
			if err != nil {
				return err
			}
			filter.ProjectID = project.ID
		}
		rows, err := st.SessionsWithUsage(ctx, filter)
		if err != nil {
			return err
		}
		views := make([]SessionRowView, 0, len(rows))
		for _, row := range rows {
			if q.Get("project") == store.UnassignedProject && row.Project != nil {
				continue
			}
			views = append(views, sessionRowView(row))
		}
		protocol.WriteJSON(w, http.StatusOK, map[string]any{"sessions": views, "estimate": EstimateLabel})
		return nil
	}
}

// GenerationUsageView is a generation of a lane with its latest counters.
type GenerationUsageView struct {
	Generation        int      `json:"generation"`
	ProviderSessionID string   `json:"provider_session_id,omitempty"`
	StartReason       string   `json:"start_reason"`
	StartedAt         int64    `json:"started_at"`
	EndedAt           *int64   `json:"ended_at"`
	EndReason         *string  `json:"end_reason"`
	Model             string   `json:"model,omitempty"`
	InputTokens       int64    `json:"input_tokens"`
	OutputTokens      int64    `json:"output_tokens"`
	CacheReadTokens   int64    `json:"cache_read_tokens"`
	CacheCreation     int64    `json:"cache_creation_tokens"`
	ReasoningTokens   int64    `json:"reasoning_tokens"`
	ContextTokens     *int64   `json:"context_tokens"`
	CostUSD           *float64 `json:"cost_usd"`
	TakenAt           *int64   `json:"taken_at"`
}

// StateSpan is a time at which a lane entered a state.
type StateSpan struct {
	At     int64  `json:"at"`
	State  string `json:"state"`
	From   string `json:"from,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// LaneEventView is an event of a lane's log, without its content.
type LaneEventView struct {
	Rev  int64  `json:"rev"`
	Type string `json:"type"`
	At   int64  `json:"at"`
	// Actor is the kind of actor, never its identity.
	Actor string `json:"actor"`
}

// getSessionDetail answers GET /v1/usage/sessions/{lane_id}: the lane, its generations with their counters, its
// state timeline and its events (type and time only).
func (m *Module) getSessionDetail(st *store.Store) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		laneID := r.PathValue("lane_id")
		session, err := st.GetSession(ctx, laneID)
		if err != nil {
			return err
		}
		rows, err := st.SessionsWithUsage(ctx, store.SessionUsageFilter{LaneID: laneID, Limit: 1})
		if err != nil || len(rows) == 0 {
			if err == nil {
				err = store.ErrNotFound
			}
			return err
		}
		lane := &rows[0]
		machine, err := st.GetMachine(ctx, session.MachineID)
		if err != nil {
			return err
		}
		lane.MachineName = machine.Name
		generations, err := st.ListGenerations(ctx, laneID)
		if err != nil {
			return err
		}
		usage, err := st.SessionUsageByGeneration(ctx, laneID)
		if err != nil {
			return err
		}
		byGeneration := map[int]store.SessionUsage{}
		for _, u := range usage {
			byGeneration[u.Generation] = u
		}
		gens := make([]GenerationUsageView, 0, len(generations))
		for _, g := range generations {
			v := GenerationUsageView{Generation: g.Generation, ProviderSessionID: deref0(g.ProviderSessionID), StartReason: g.StartReason,
				StartedAt: g.StartedAt, EndedAt: g.EndedAt, EndReason: g.EndReason}
			if u, ok := byGeneration[g.Generation]; ok {
				taken := u.TakenAt
				v.Model, v.TakenAt = deref0(u.Model), &taken
				v.InputTokens, v.OutputTokens, v.CacheReadTokens, v.CacheCreation = u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheCreationTokens
				v.ReasoningTokens, v.ContextTokens, v.CostUSD = u.ReasoningTokens, u.ContextTokens, u.CostUSD
			}
			gens = append(gens, v)
		}
		events, err := st.EventsForSubject(ctx, store.Subject{Kind: store.SubjectSession, ID: laneID}, 0, 1000)
		if err != nil {
			return err
		}
		states := []StateSpan{}
		laneEvents := make([]LaneEventView, 0, len(events))
		for _, e := range events {
			at := e.RecordedAt
			if e.OccurredAt != nil {
				at = *e.OccurredAt
			}
			laneEvents = append(laneEvents, LaneEventView{Rev: e.Rev, Type: e.Type, At: at, Actor: e.ActorKind})
			if e.Type == protocol.EventSessionStateChanged {
				var change protocol.StateChanged
				if json.Unmarshal(e.Data, &change) == nil {
					states = append(states, StateSpan{At: at, State: change.To, From: change.From, Reason: change.Reason})
				}
			}
		}
		protocol.WriteJSON(w, http.StatusOK, map[string]any{
			"session": sessionRowView(*lane), "cwd": deref0(session.CWD), "branch": deref0(session.Branch), "subagents": session.Subagents,
			"generations": gens, "states": states, "events": laneEvents, "estimate": EstimateLabel,
		})
		return nil
	}
}

// ReconciliationRow compares the rollup rows with ccusage's for one day and provider.
type ReconciliationRow struct {
	Day           string  `json:"day"`
	Provider      string  `json:"provider"`
	RollupTokens  int64   `json:"rollup_tokens"`
	CcusageTokens int64   `json:"ccusage_tokens"`
	GapPct        float64 `json:"gap_pct"`
	// FullDay says the day is over, so its rollups are all in; Flagged says a full day's gap is above 5%.
	FullDay bool `json:"full_day"`
	Flagged bool `json:"flagged"`
}

// GapThresholdPct is the gap above which a full day is a receiver or tailing defect, or a machine whose telemetry
// was off (metrics.md, "Backfill with ccusage").
const GapThresholdPct = 5.0

// DailyRowView is a row of the history table.
type DailyRowView struct {
	TimeZone            string   `json:"time_zone,omitempty"`
	FromMs              int64    `json:"from_ms,omitempty"`
	ToMs                int64    `json:"to_ms,omitempty"`
	Legacy              bool     `json:"legacy"`
	Day                 string   `json:"day"`
	Machine             string   `json:"machine"`
	Provider            string   `json:"provider"`
	Model               string   `json:"model"`
	Source              string   `json:"source"`
	InputTokens         int64    `json:"input_tokens"`
	OutputTokens        int64    `json:"output_tokens"`
	CacheReadTokens     int64    `json:"cache_read_tokens"`
	CacheCreationTokens int64    `json:"cache_creation_tokens"`
	CostEstimateUSD     *float64 `json:"cost_estimate_usd"`
	CcusageVersion      *string  `json:"ccusage_version"`
}

func totalOf(r store.UsageDaily) int64 {
	return r.InputTokens + r.OutputTokens + r.CacheReadTokens + r.CacheCreationTokens
}

// reconcile compares the rows of the two sources by day and provider, over every machine and model. A pair with
// only one side has no gap to speak of. Today is not a full day.
func reconcile(rows []store.UsageDaily, today string) []ReconciliationRow {
	type key struct{ day, provider string }
	rollup, ccusage := map[key]int64{}, map[key]int64{}
	seen := map[key]bool{}
	for _, r := range rows {
		if r.Legacy {
			continue
		}
		k := key{r.Day, r.Provider}
		seen[k] = true
		switch r.Source {
		case store.SourceRollup:
			rollup[k] += totalOf(r)
		case store.SourceCcusage:
			ccusage[k] += totalOf(r)
		}
	}
	out := []ReconciliationRow{}
	for k := range seen {
		row := ReconciliationRow{Day: k.day, Provider: k.provider, RollupTokens: rollup[k], CcusageTokens: ccusage[k], FullDay: k.day < today}
		if ccusage[k] > 0 && rollup[k] > 0 {
			diff := float64(ccusage[k] - rollup[k])
			if diff < 0 {
				diff = -diff
			}
			row.GapPct = diff / float64(ccusage[k]) * 100
			row.Flagged = row.FullDay && row.GapPct > GapThresholdPct
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Day != out[j].Day {
			return out[i].Day < out[j].Day
		}
		return out[i].Provider < out[j].Provider
	})
	return out
}

// getHistory answers GET /v1/usage/history: usage_daily rows, and the daily gap between the rollups and ccusage.
func (m *Module) getHistory(st *store.Store) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		q := r.URL.Query()
		ctx := r.Context()
		now := m.now()
		win, err := parseRange(withDefaultRange(q, "90d"), now)
		if err != nil {
			return err
		}
		machines, err := st.ListMachines(ctx, true)
		if err != nil {
			return err
		}
		settings, err := st.GetSettings(ctx)
		if err != nil {
			return err
		}
		filter := store.UsageDailyFilter{
			MachineID: resolveMachine(machines, q.Get("machine")), Provider: q.Get("provider"),
			FromDay: time.UnixMilli(win.from).In(settings.Location()).Format(time.DateOnly), ToDay: time.UnixMilli(win.to).In(settings.Location()).Format(time.DateOnly),
		}
		if filter.Provider != "" && !protocol.ValidProvider(filter.Provider) {
			return protocol.Invalid("provider is claude or codex")
		}
		rows, err := st.ListUsageDaily(ctx, filter)
		if err != nil {
			return err
		}
		names := machineNames(machines)
		views := make([]DailyRowView, 0, len(rows))
		for _, row := range rows {
			views = append(views, DailyRowView{
				TimeZone: row.TimeZone, FromMs: row.FromMs, ToMs: row.ToMs, Legacy: row.Legacy,
				Day: row.Day, Machine: nameOr(names, row.MachineID), Provider: row.Provider, Model: row.Model, Source: row.Source,
				InputTokens: row.InputTokens, OutputTokens: row.OutputTokens, CacheReadTokens: row.CacheReadTokens,
				CacheCreationTokens: row.CacheCreationTokens, CostEstimateUSD: row.CostEstimateUSD, CcusageVersion: row.CcusageVersion,
			})
		}
		today := time.UnixMilli(store.DayStart(now, settings.TimeZone)).In(settings.Location()).Format(time.DateOnly)
		protocol.WriteJSON(w, http.StatusOK, map[string]any{
			"from": filter.FromDay, "to": filter.ToDay, "rows": views, "reconciliation": reconcile(rows, today),
			"gap_threshold_pct": GapThresholdPct, "estimate": EstimateLabel,
			"note": "UTC slots are displayed in " + settings.TimeZone + "; legacy days keep their original zone and coverage; ccusage days are the machine's own days",
		})
		return nil
	}
}

// withDefaultRange gives a query a range when it names none.
func withDefaultRange(q url.Values, def string) url.Values {
	if q.Get("range") != "" || q.Get("from") != "" {
		return q
	}
	out := url.Values{}
	for k, v := range q {
		out[k] = v
	}
	out.Set("range", def)
	return out
}

// FleetMachine is a machine of the Fleet panel.
type FleetMachine struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Reachable    bool            `json:"reachable"`
	LastBeatAt   *int64          `json:"last_beat_at"`
	LabdVersion  string          `json:"labd_version,omitempty"`
	CLIVersions  []CLIVersion    `json:"cli_versions"`
	Warnings     []string        `json:"warnings"`
	ParseRejects int             `json:"parse_rejects_1h"`
	Sessions     int             `json:"live_sessions"`
	Flags        map[string]bool `json:"flags"`
}

// CLIVersion is a provider CLI as the machine's last report named it.
type CLIVersion struct {
	Provider string `json:"provider"`
	Present  bool   `json:"present"`
	Version  string `json:"version,omitempty"`
	SignIn   string `json:"sign_in,omitempty"`
}

// getFleet answers GET /v1/usage/fleet: machines online, atcd and CLI versions with the flags of the warnings
// (untested_version, watch_degraded, telemetry_content_enabled, otlp_unavailable, env_refused), parse rejects in the last
// hour, sessions with warnings, and the reachability spans of the range.
func (m *Module) getFleet(st *store.Store) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		win, err := parseRange(withDefaultRange(r.URL.Query(), "7d"), m.now())
		if err != nil {
			return err
		}
		machines, err := st.ListMachines(ctx, false)
		if err != nil {
			return err
		}
		views := make([]FleetMachine, 0, len(machines))
		for _, machine := range machines {
			view := FleetMachine{ID: machine.ID, Name: machine.Name, Reachable: machine.Reachable, LastBeatAt: machine.LastBeatAt,
				LabdVersion: deref0(machine.LabdVersion), CLIVersions: []CLIVersion{}, Warnings: []string{}, Flags: map[string]bool{}}
			var report protocol.ResourceReport
			if len(machine.LastReport) > 0 && json.Unmarshal(machine.LastReport, &report) == nil {
				for _, p := range report.Providers {
					view.CLIVersions = append(view.CLIVersions, CLIVersion{Provider: p.Provider, Present: p.Present, Version: protocol.CLIVersion(p.Version), SignIn: p.SignIn})
				}
				if report.Warnings != nil {
					view.Warnings = report.Warnings
				}
				view.ParseRejects = report.ParseRejects
			}
			for _, warning := range []string{protocol.WarnUntestedVersion, protocol.WarnWatchDegraded, protocol.WarnTelemetryContentEnabled, protocol.WarnOTLPUnavailable, protocol.WarnEnvRefused} {
				view.Flags[warning] = false
			}
			for _, warning := range view.Warnings {
				view.Flags[warning] = true
			}
			if view.Sessions, err = st.CountSessions(ctx, store.SessionFilter{MachineID: machine.ID, Live: true}); err != nil {
				return err
			}
			views = append(views, view)
		}
		names := machineNames(machines)
		spans, err := st.MachineBreaks(ctx, win.from, win.to, "")
		if err != nil {
			return err
		}
		breaks := make([]Break, 0, len(spans))
		for _, s := range spans {
			breaks = append(breaks, Break{From: s.From, To: s.To, Machine: nameOr(names, s.MachineID), Reason: BreakUnreachable})
		}
		warned, err := st.SessionsWithUsage(ctx, store.SessionUsageFilter{LiveOnly: true, Limit: 1000})
		if err != nil {
			return err
		}
		withWarnings := []SessionRowView{}
		for _, row := range warned {
			if len(row.Warnings) > 0 {
				withWarnings = append(withWarnings, sessionRowView(row))
			}
		}
		protocol.WriteJSON(w, http.StatusOK, map[string]any{
			"as_of": m.now().UnixMilli(), "from": win.from, "to": win.to, "machines": views, "breaks": breaks, "sessions_with_warnings": withWarnings,
		})
		return nil
	}
}
