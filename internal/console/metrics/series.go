package metrics

import (
	"context"
	"net/http"
	"net/url"
	"sort"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// EstimateLabel is what every cost axis, legend and tooltip says (metrics.md, "Cost semantics"): a dollar figure
// is what the same tokens would cost at API list prices, never billing.
const EstimateLabel = "API-equivalent (estimate)"

// EstimatorNote says whose figure a rollup's estimate is.
const EstimatorNote = "atcd rollups: the CLI's own figure where it reported one, atcd's price table otherwise"

// The metrics a series can chart, and what each is.
type metric struct {
	label string
	unit  string
	// estimate marks a dollar figure.
	estimate bool
	// value reads the metric from a step's sums, and says whether the step has one.
	value func(store.SeriesRow) (float64, bool)
	// nested is the nested detail counter a metric is, which has its own series per key.
	nested string
	// minuteOnly marks a metric that only the minute table has.
	minuteOnly bool
}

func sum(f func(r store.SeriesRow) int64) func(store.SeriesRow) (float64, bool) {
	return func(r store.SeriesRow) (float64, bool) { return float64(f(r)), true }
}

func detail(key string) func(store.SeriesRow) (float64, bool) {
	return func(r store.SeriesRow) (float64, bool) { return r.Detail[key], true }
}

// average divides a duration sum by its count, and has no value for a step with no count.
func average(sumKey, countKey string) func(store.SeriesRow) (float64, bool) {
	return func(r store.SeriesRow) (float64, bool) {
		count := r.Detail[countKey]
		if countKey == "" {
			count = float64(r.Requests)
		}
		if count <= 0 {
			return 0, false
		}
		return r.Detail[sumKey] / count, true
	}
}

func totalTokens(r store.SeriesRow) int64 {
	return r.InputTokens + r.OutputTokens + r.CacheReadTokens + r.CacheCreationTokens
}

var metrics = map[string]metric{
	"tokens":           {label: "Tokens", unit: "tokens", value: sum(totalTokens)},
	"input":            {label: "Input tokens", unit: "tokens", value: sum(func(r store.SeriesRow) int64 { return r.InputTokens })},
	"output":           {label: "Output tokens", unit: "tokens", value: sum(func(r store.SeriesRow) int64 { return r.OutputTokens })},
	"cache_read":       {label: "Cache read tokens", unit: "tokens", value: sum(func(r store.SeriesRow) int64 { return r.CacheReadTokens })},
	"cache_creation":   {label: "Cache creation tokens", unit: "tokens", value: sum(func(r store.SeriesRow) int64 { return r.CacheCreationTokens })},
	"reasoning":        {label: "Reasoning tokens", unit: "tokens", minuteOnly: true, value: sum(func(r store.SeriesRow) int64 { return r.ReasoningTokens })},
	"cost":             {label: EstimateLabel, unit: "usd", estimate: true, value: func(r store.SeriesRow) (float64, bool) { return deref(r.CostUSD) }},
	"active_ms":        {label: "Active time", unit: "ms", minuteOnly: true, value: sum(func(r store.SeriesRow) int64 { return r.ActiveMs })},
	"requests":         {label: "Requests", unit: "count", minuteOnly: true, value: sum(func(r store.SeriesRow) int64 { return r.Requests })},
	"errors":           {label: "Errors", unit: "count", minuteOnly: true, value: sum(func(r store.SeriesRow) int64 { return r.Errors })},
	"lines_added":      {label: "Lines added", unit: "lines", minuteOnly: true, value: detail(protocol.DetailLinesAdded)},
	"lines_removed":    {label: "Lines removed", unit: "lines", minuteOnly: true, value: detail(protocol.DetailLinesRemoved)},
	"commits":          {label: "Commits", unit: "count", minuteOnly: true, value: detail(protocol.DetailCommits)},
	"pull_requests":    {label: "Pull requests", unit: "count", minuteOnly: true, value: detail(protocol.DetailPullRequests)},
	"edit_accepted":    {label: "Edits accepted", unit: "count", minuteOnly: true, value: detail(protocol.DetailEditAccepted)},
	"edit_rejected":    {label: "Edits rejected", unit: "count", minuteOnly: true, value: detail(protocol.DetailEditRejected)},
	"request_ms_avg":   {label: "Average request duration", unit: "ms", minuteOnly: true, value: average(protocol.DetailRequestMsSum, "")},
	"turn_ms_avg":      {label: "Average turn duration", unit: "ms", minuteOnly: true, value: average(protocol.DetailTurnMsSum, protocol.DetailTurnCount)},
	"ttft_ms_avg":      {label: "Average time to first token", unit: "ms", minuteOnly: true, value: average(protocol.DetailTTFTMsSum, protocol.DetailTTFTCount)},
	"errors_by_status": {label: "Errors by status", unit: "count", minuteOnly: true, nested: store.NestedErrorsByStatus},
	"tool_calls":       {label: "Tool calls", unit: "count", minuteOnly: true, nested: store.NestedToolCalls},
}

func deref(p *float64) (float64, bool) {
	if p == nil {
		return 0, false
	}
	return *p, true
}

// tokenTypes are the series of a tokens chart grouped by type.
var tokenTypes = []struct {
	key   string
	value func(store.SeriesRow) int64
}{
	{"input", func(r store.SeriesRow) int64 { return r.InputTokens }},
	{"output", func(r store.SeriesRow) int64 { return r.OutputTokens }},
	{"cache_read", func(r store.SeriesRow) int64 { return r.CacheReadTokens }},
	{"cache_creation", func(r store.SeriesRow) int64 { return r.CacheCreationTokens }},
	{"reasoning", func(r store.SeriesRow) int64 { return r.ReasoningTokens }},
}

// GroupType groups a tokens chart by token type.
const GroupType = "type"

// Series is one line of a chart: the points of the steps that have a value, as [time, value] pairs. A step with no
// point is a gap, and the chart draws it as one.
type Series struct {
	Key    string       `json:"key"`
	Label  string       `json:"label"`
	Points [][2]float64 `json:"points"`
}

// Break is a span of a chart in which a gap is known to have a cause: a machine that was unreachable, or a rollup
// that its atcd dropped from its buffer. To is 0 for a span that is not over.
type Break struct {
	From    int64  `json:"from"`
	To      int64  `json:"to"`
	Machine string `json:"machine"`
	Reason  string `json:"reason"`
}

// Break reasons.
const (
	BreakDropped     = "dropped"
	BreakUnreachable = "unreachable"
)

// SeriesResponse is the answer of GET /v1/usage/series.
type SeriesResponse struct {
	Metric string `json:"metric"`
	Label  string `json:"label"`
	Unit   string `json:"unit"`
	// Estimate is true for a dollar figure; Estimator says whose.
	Estimate  bool     `json:"estimate"`
	Estimator string   `json:"estimator,omitempty"`
	Group     string   `json:"group"`
	From      int64    `json:"from"`
	To        int64    `json:"to"`
	StepMs    int64    `json:"step_ms"`
	Source    string   `json:"source"`
	Series    []Series `json:"series"`
	Breaks    []Break  `json:"breaks"`
}

// seriesRequest is the parsed query of a series.
type seriesRequest struct {
	metric string
	def    metric
	group  string
	win    window
	step   int64
	daily  bool
	filter store.SeriesQuery
}

func (m *Module) parseSeries(ctx context.Context, st *store.Store, q url.Values) (seriesRequest, error) {
	var req seriesRequest
	req.metric = q.Get("metric")
	if req.metric == "" {
		req.metric = "tokens"
	}
	def, ok := metrics[req.metric]
	if !ok {
		return req, protocol.Invalid("unknown metric %q", req.metric)
	}
	req.def = def
	win, err := parseRange(q, m.now())
	if err != nil {
		return req, err
	}
	req.daily = win.to-win.from > minuteTableDays*dayMs
	if req.daily && def.minuteOnly {
		return req, protocol.Invalid("%s is kept for %d days: ask for a range of at most that", req.metric, minuteTableDays)
	}
	if req.step, err = chooseStep(win, q.Get("step"), req.daily); err != nil {
		return req, err
	}
	req.win = alignWindow(win, req.step)

	req.group = q.Get("group")
	switch {
	case req.group == GroupType && req.metric != "tokens":
		return req, protocol.Invalid("group=type is for the tokens metric")
	case req.group == GroupType:
	case def.nested == store.NestedToolCalls && (req.group == "" || req.group == "tool" || req.group == "result"):
	case def.nested != "" && req.group == "":
	case !store.ValidGroup(req.group):
		return req, protocol.Invalid("group is one of provider, machine, project, model, lane, type")
	}
	if req.daily && (req.group == store.GroupProject || req.group == store.GroupLane || q.Get("project") != "" || q.Get("lane") != "") {
		return req, protocol.Invalid("projects and lanes are kept for %d days; the daily table has machine, provider and model", minuteTableDays)
	}

	machines, err := st.ListMachines(ctx, true)
	if err != nil {
		return req, err
	}
	req.filter = store.SeriesQuery{
		From: req.win.from, To: req.win.to, StepMs: req.step, GroupBy: req.group,
		Provider: q.Get("provider"), LaneID: q.Get("lane"), Project: q.Get("project"), Model: q.Get("model"),
	}
	if req.group == GroupType || (def.nested != "") {
		req.filter.GroupBy = store.GroupNone
	}
	if p := req.filter.Provider; p != "" && !protocol.ValidProvider(p) {
		return req, protocol.Invalid("provider is claude or codex")
	}
	req.filter.MachineID = resolveMachine(machines, q.Get("machine"))
	return req, nil
}

// resolveMachine turns a machine name into its ID, and leaves anything else as it is (an ID, or nothing).
func resolveMachine(machines []store.Machine, nameOrID string) string {
	for _, m := range machines {
		if m.Name == nameOrID {
			return m.ID
		}
	}
	return nameOrID
}

func machineNames(machines []store.Machine) map[string]string {
	names := make(map[string]string, len(machines))
	for _, m := range machines {
		names[m.ID] = m.Name
	}
	return names
}

// getSeries answers GET /v1/usage/series.
func (m *Module) getSeries(st *store.Store) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		req, err := m.parseSeries(ctx, st, r.URL.Query())
		if err != nil {
			return err
		}
		machines, err := st.ListMachines(ctx, true)
		if err != nil {
			return err
		}
		names := machineNames(machines)
		resp := SeriesResponse{
			Metric: req.metric, Label: req.def.label, Unit: req.def.unit, Estimate: req.def.estimate, Group: req.group,
			From: req.win.from, To: req.win.to, StepMs: req.step, Source: "minute", Series: []Series{}, Breaks: []Break{},
		}
		if req.def.estimate {
			resp.Estimator = EstimatorNote
		}
		if req.daily {
			resp.Source = "daily"
			if resp.Series, err = m.dailySeries(ctx, st, req, names); err != nil {
				return err
			}
			protocol.WriteJSON(w, http.StatusOK, resp)
			return nil
		}
		if resp.Series, err = m.minuteSeries(ctx, st, req, names); err != nil {
			return err
		}
		if resp.Breaks, err = m.breaks(ctx, st, req, names); err != nil {
			return err
		}
		protocol.WriteJSON(w, http.StatusOK, resp)
		return nil
	}
}

// minuteSeries builds the series of the minute table.
func (m *Module) minuteSeries(ctx context.Context, st *store.Store, req seriesRequest, names map[string]string) ([]Series, error) {
	if req.def.nested != "" {
		return m.nestedSeries(ctx, st, req)
	}
	rows, err := st.UsageSeries(ctx, req.filter)
	if err != nil {
		return nil, err
	}
	if req.group == GroupType {
		return typeSeries(rows), nil
	}
	label := func(key string) string {
		if req.group == store.GroupMachine {
			if name, ok := names[key]; ok {
				return name
			}
		}
		if req.group == store.GroupNone {
			return req.def.label
		}
		return key
	}
	builders := map[string]*Series{}
	for _, row := range rows {
		v, ok := req.def.value(row)
		if !ok {
			continue
		}
		key := row.Group
		s := builders[key]
		if s == nil {
			s = &Series{Key: key, Label: label(key), Points: [][2]float64{}}
			builders[key] = s
		}
		s.Points = append(s.Points, [2]float64{float64(row.T), v})
	}
	return orderedSeries(builders), nil
}

// typeSeries splits the token sums of each step by type. A type with no tokens at all is left out.
func typeSeries(rows []store.SeriesRow) []Series {
	var out []Series
	for _, t := range tokenTypes {
		s := Series{Key: t.key, Label: t.key, Points: [][2]float64{}}
		hasValue := false
		for _, row := range rows {
			v := t.value(row)
			hasValue = hasValue || v != 0
			s.Points = append(s.Points, [2]float64{float64(row.T), float64(v)})
		}
		if hasValue {
			out = append(out, s)
		}
	}
	if out == nil {
		out = []Series{}
	}
	return out
}

// nestedSeries builds the series of a nested counter: one per status, or one per tool (or per result).
func (m *Module) nestedSeries(ctx context.Context, st *store.Store, req seriesRequest) ([]Series, error) {
	rows, err := st.UsageNested(ctx, req.filter, req.def.nested)
	if err != nil {
		return nil, err
	}
	byKey := map[string]map[int64]float64{}
	for _, row := range rows {
		key := row.Key
		if req.def.nested == store.NestedToolCalls && req.group == "result" {
			key = row.Sub
		}
		if byKey[key] == nil {
			byKey[key] = map[int64]float64{}
		}
		byKey[key][row.T] += row.Value
	}
	builders := map[string]*Series{}
	for key, cells := range byKey {
		ts := make([]int64, 0, len(cells))
		for t := range cells {
			ts = append(ts, t)
		}
		sort.Slice(ts, func(i, j int) bool { return ts[i] < ts[j] })
		s := &Series{Key: key, Label: key, Points: make([][2]float64, 0, len(ts))}
		for _, t := range ts {
			s.Points = append(s.Points, [2]float64{float64(t), cells[t]})
		}
		builders[key] = s
	}
	return orderedSeries(builders), nil
}

func orderedSeries(builders map[string]*Series) []Series {
	keys := make([]string, 0, len(builders))
	for key := range builders {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]Series, 0, len(keys))
	for _, key := range keys {
		out = append(out, *builders[key])
	}
	return out
}

// breaks lists the dropped rollups and the unreachable spans of the window, for the machine the query names or
// for every machine.
func (m *Module) breaks(ctx context.Context, st *store.Store, req seriesRequest, names map[string]string) ([]Break, error) {
	out := []Break{}
	dropped, err := st.DroppedMinutes(ctx, req.win.from, req.win.to, req.filter.MachineID)
	if err != nil {
		return nil, err
	}
	for _, d := range dropped {
		out = append(out, Break{From: d.MinuteAt, To: d.MinuteAt + store.StepMinute, Machine: nameOr(names, d.MachineID), Reason: BreakDropped})
	}
	spans, err := st.MachineBreaks(ctx, req.win.from, req.win.to, req.filter.MachineID)
	if err != nil {
		return nil, err
	}
	for _, s := range spans {
		out = append(out, Break{From: s.From, To: s.To, Machine: nameOr(names, s.MachineID), Reason: BreakUnreachable})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].From < out[j].From })
	return out, nil
}

func nameOr(names map[string]string, id string) string {
	if name, ok := names[id]; ok {
		return name
	}
	return id
}

// dailySeries reads the daily table, for a range longer than the minute table keeps. For each day, machine and
// provider it takes the rows that atcd's rollups made (source rollup) when there are any, and ccusage's
// otherwise, so a day is never counted from both.
func (m *Module) dailySeries(ctx context.Context, st *store.Store, req seriesRequest, names map[string]string) ([]Series, error) {
	settings, err := st.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	loc := settings.Location()
	rows, err := st.ListUsageDaily(ctx, store.UsageDailyFilter{
		MachineID: req.filter.MachineID, Provider: req.filter.Provider,
		FromDay: time.UnixMilli(req.win.from).In(loc).Format(time.DateOnly), ToDay: time.UnixMilli(req.win.to - 1).In(loc).Format(time.DateOnly),
	})
	if err != nil {
		return nil, err
	}
	builders := map[string]*Series{}
	cells := map[string]map[int64]float64{}
	covered := map[string]bool{}
	firstTelemetry := map[string]*int64{}
	for _, row := range rows {
		if row.Source == store.SourceRollup {
			covered[row.Day+"\x00"+row.MachineID+"\x00"+row.Provider] = true
		}
	}
	for _, row := range rows {
		if row.Source == store.SourceCcusage && covered[row.Day+"\x00"+row.MachineID+"\x00"+row.Provider] {
			continue
		}
		if row.Source == store.SourceCcusage {
			key := row.MachineID + "\x00" + row.Provider
			first, loaded := firstTelemetry[key]
			if !loaded {
				var err error
				first, err = st.UsageTelemetryStart(ctx, row.MachineID, row.Provider)
				if err != nil {
					return nil, err
				}
				firstTelemetry[key] = first
			}
			if first != nil && row.Day >= time.UnixMilli(*first).In(loc).Format(time.DateOnly) {
				continue
			}
		}
		if req.filter.Model != "" && row.Model != req.filter.Model {
			continue
		}
		day, err := time.ParseInLocation(time.DateOnly, row.Day, loc)
		if row.Legacy {
			day = time.UnixMilli(row.FromMs)
		}
		if err != nil {
			continue
		}
		var v float64
		switch req.metric {
		case "tokens":
			v = float64(row.InputTokens + row.OutputTokens + row.CacheReadTokens + row.CacheCreationTokens)
		case "input":
			v = float64(row.InputTokens)
		case "output":
			v = float64(row.OutputTokens)
		case "cache_read":
			v = float64(row.CacheReadTokens)
		case "cache_creation":
			v = float64(row.CacheCreationTokens)
		case "cost":
			if row.CostEstimateUSD == nil {
				continue
			}
			v = *row.CostEstimateUSD
		default:
			return nil, protocol.Invalid("%s is not kept in the daily table", req.metric)
		}
		key, label := "all", req.def.label
		switch req.group {
		case store.GroupProvider:
			key, label = row.Provider, row.Provider
		case store.GroupMachine:
			key, label = row.MachineID, nameOr(names, row.MachineID)
		case store.GroupModel:
			key, label = row.Model, row.Model
		case GroupType:
			return nil, protocol.Invalid("group=type is for ranges of at most %d days", minuteTableDays)
		}
		if row.Legacy {
			key += "\x00legacy:" + row.TimeZone
			label += " (legacy " + row.TimeZone + ")"
		}
		if builders[key] == nil {
			builders[key] = &Series{Key: key, Label: label, Points: [][2]float64{}}
			cells[key] = map[int64]float64{}
		}
		cells[key][day.UnixMilli()] += v
	}
	for key, byDay := range cells {
		days := make([]int64, 0, len(byDay))
		for d := range byDay {
			days = append(days, d)
		}
		sort.Slice(days, func(i, j int) bool { return days[i] < days[j] })
		for _, d := range days {
			builders[key].Points = append(builders[key].Points, [2]float64{float64(d), byDay[d]})
		}
	}
	return orderedSeries(builders), nil
}
