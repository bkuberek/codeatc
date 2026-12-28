package store_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

// minN returns the start of the UTC minute n minutes after t0.
func minN(n int) int64 { return t0.Add(time.Duration(n) * time.Minute).UnixMilli() }

func (f *fixture) addMinute(t *testing.T, u store.UsageMinute) {
	t.Helper()
	if u.Model == "" {
		u.Model = "claude-opus-5-5"
	}
	if err := f.AddUsageMinute(f.ctx, u); err != nil {
		t.Fatal(err)
	}
}

func seriesByGroup(rows []store.SeriesRow) map[string][]store.SeriesRow {
	out := map[string][]store.SeriesRow{}
	for _, r := range rows {
		out[r.Group] = append(out[r.Group], r)
	}
	return out
}

func TestUsageSeriesSumsStepsAndLeavesGapsAsGaps(t *testing.T) {
	f := newFixture(t)
	slug := "atc-tower"
	for _, u := range []store.UsageMinute{
		{MachineID: "gamma", Provider: "claude", ProviderSessionID: "a", MinuteAt: minN(0), ProjectID: &slug, InputTokens: 100, OutputTokens: 10, CacheReadTokens: 1000, CostUSD: ptr(0.5), RequestCount: 2, ActiveMs: 3000,
			Detail: json.RawMessage(`{"lines_added": 10, "commits": 1, "request_ms_sum": 900, "errors_by_status": {"529": 1}}`)},
		{MachineID: "gamma", Provider: "claude", ProviderSessionID: "a", MinuteAt: minN(1), ProjectID: &slug, InputTokens: 50, CostUSD: ptr(0.25), Detail: json.RawMessage(`{"lines_added": 5, "weird": "text"}`)},
		// A gap at minutes 2 and 3.
		{MachineID: "gamma", Provider: "claude", ProviderSessionID: "a", MinuteAt: minN(4), ProjectID: &slug, InputTokens: 7},
		{MachineID: "beta", Provider: "codex", ProviderSessionID: "b", Model: "gpt-5.3-codex", MinuteAt: minN(0), InputTokens: 300, ReasoningTokens: 30, ErrorCount: 1,
			Detail: json.RawMessage(`{"turn_ms_sum": 4000, "turn_count": 2}`)},
	} {
		f.addMinute(t, u)
	}
	from, to := minN(0), minN(10)

	// One minute steps, one series.
	rows, err := f.UsageSeries(f.ctx, store.SeriesQuery{From: from, To: to, StepMs: store.StepMinute})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %d: the minutes with no row (2 and 3, 5 to 9) must be absent, not zero: %+v", len(rows), rows)
	}
	if rows[0].T != minN(0) || rows[0].InputTokens != 400 || rows[0].CacheReadTokens != 1000 || rows[0].ReasoningTokens != 30 ||
		rows[0].Requests != 2 || rows[0].Errors != 1 || rows[0].ActiveMs != 3000 || rows[0].Detail["lines_added"] != 10 || rows[0].Detail["turn_count"] != 2 {
		t.Errorf("minute 0 = %+v", rows[0])
	}
	if rows[0].CostUSD == nil || *rows[0].CostUSD != 0.5 {
		t.Errorf("cost = %v: only a row with a cost adds to the sum", rows[0].CostUSD)
	}
	if rows[2].CostUSD != nil {
		t.Errorf("a minute whose rows have no estimate must have none: %v", *rows[2].CostUSD)
	}

	// Five minute steps merge minutes 0 to 4; the odd detail value is skipped, not summed.
	rows, err = f.UsageSeries(f.ctx, store.SeriesQuery{From: from, To: to, StepMs: store.Step5Min})
	if err != nil || len(rows) != 1 || rows[0].InputTokens != 457 || rows[0].Detail["lines_added"] != 15 {
		t.Fatalf("5 minute steps = %+v, %v", rows, err)
	}
	rows, _ = f.UsageSeries(f.ctx, store.SeriesQuery{From: from, To: to, StepMs: store.StepHour})
	if len(rows) != 1 || rows[0].T != t0.Truncate(time.Hour).UnixMilli() {
		t.Errorf("hourly = %+v", rows)
	}

	// Groups.
	for group, want := range map[string][]string{
		store.GroupProvider: {"claude", "codex"}, store.GroupMachine: {"gamma", "beta"}, store.GroupProject: {"atc-tower", "unassigned"},
		store.GroupModel: {"claude-opus-5-5", "gpt-5.3-codex"},
	} {
		got, err := f.UsageSeries(f.ctx, store.SeriesQuery{From: from, To: to, StepMs: store.StepHour, GroupBy: group})
		if err != nil {
			t.Fatalf("%s: %v", group, err)
		}
		by := seriesByGroup(got)
		if len(by) != 2 || len(by[want[0]]) != 1 || len(by[want[1]]) != 1 {
			t.Errorf("group %s = %+v", group, by)
		}
	}

	// Filters.
	for name, tc := range map[string]struct {
		q    store.SeriesQuery
		want int64
	}{
		"provider":   {store.SeriesQuery{Provider: "codex"}, 300},
		"machine":    {store.SeriesQuery{MachineID: "gamma"}, 157},
		"project":    {store.SeriesQuery{Project: "atc-tower"}, 157},
		"unassigned": {store.SeriesQuery{Project: store.UnassignedProject}, 300},
		"model":      {store.SeriesQuery{Model: "gpt-5.3-codex"}, 300},
		"none":       {store.SeriesQuery{Provider: "claude", MachineID: "beta"}, 0},
	} {
		q := tc.q
		q.From, q.To, q.StepMs = from, to, store.StepHour
		got, err := f.UsageSeries(f.ctx, q)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var sum int64
		for _, r := range got {
			sum += r.InputTokens
		}
		if sum != tc.want {
			t.Errorf("filter %s: input tokens = %d, want %d", name, sum, tc.want)
		}
	}
}

func TestUsageSeriesRefusesWhatItCannotAnswer(t *testing.T) {
	f := newFixture(t)
	for name, q := range map[string]store.SeriesQuery{
		"empty range": {From: 10, To: 10, StepMs: store.StepMinute},
		"odd step":    {From: 0, To: 1000, StepMs: 1234},
		"zero step":   {From: 0, To: 1000},
		"bad group":   {From: 0, To: 1000, StepMs: store.StepMinute, GroupBy: "a; DROP TABLE usage_minute"},
	} {
		if _, err := f.UsageSeries(f.ctx, q); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if store.ValidGroup("lane") != true || store.ValidGroup("x") {
		t.Error("ValidGroup")
	}
}

func TestUsageNestedBreaksDownErrorsAndToolCalls(t *testing.T) {
	f := newFixture(t)
	f.addMinute(t, store.UsageMinute{MachineID: "gamma", Provider: "claude", MinuteAt: minN(0),
		Detail: json.RawMessage(`{"errors_by_status": {"529": 2, "500": 1}, "tool_calls": {"shell": {"ok": 4, "error": 1}, "apply_patch": {"ok": 2}}}`)})
	f.addMinute(t, store.UsageMinute{MachineID: "gamma", Provider: "claude", MinuteAt: minN(1),
		Detail: json.RawMessage(`{"errors_by_status": {"529": 3}, "tool_calls": {"shell": {"ok": 1}}}`)})
	// Malformed shapes in a row never break the query.
	f.addMinute(t, store.UsageMinute{MachineID: "beta", Provider: "codex", Model: "gpt", MinuteAt: minN(1),
		Detail: json.RawMessage(`{"errors_by_status": "text", "tool_calls": {"shell": 5, "x": {"ok": "many"}}}`)})
	q := store.SeriesQuery{From: minN(0), To: minN(5), StepMs: store.StepHour}

	errs, err := f.UsageNested(f.ctx, q, store.NestedErrorsByStatus)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, r := range errs {
		got[r.Key] += r.Value
	}
	if len(got) != 2 || got["529"] != 5 || got["500"] != 1 {
		t.Errorf("errors by status = %+v", errs)
	}

	tools, err := f.UsageNested(f.ctx, q, store.NestedToolCalls)
	if err != nil {
		t.Fatal(err)
	}
	calls := map[string]float64{}
	for _, r := range tools {
		calls[r.Key+"/"+r.Sub] += r.Value
	}
	if len(calls) != 3 || calls["shell/ok"] != 5 || calls["shell/error"] != 1 || calls["apply_patch/ok"] != 2 {
		t.Errorf("tool calls = %+v", tools)
	}

	// A filter applies to the nested counters as it does to the series.
	q.MachineID, q.Provider = "beta", "codex"
	if tools, _ = f.UsageNested(f.ctx, q, store.NestedToolCalls); len(tools) != 0 {
		t.Errorf("filtered tool calls = %+v", tools)
	}
	q.MachineID, q.Provider = "gamma", "claude"
	q.Project = store.UnassignedProject
	if errs, err = f.UsageNested(f.ctx, q, store.NestedErrorsByStatus); err != nil || len(errs) == 0 {
		t.Errorf("unassigned errors = %+v, %v", errs, err)
	}
	if _, err := f.UsageNested(f.ctx, q, "nope"); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("unknown counter: %v", err)
	}
}

func TestDroppedMinutesAndMachineBreaks(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "beta")
	other := f.machine(t, "alpha")
	mark := func(machine string, minute int64) {
		t.Helper()
		at := minute + 59_999
		if _, err := f.AppendEvent(f.ctx, store.NewEvent{
			Type: "usage.minute", Actor: store.MachineActor(machine), Subject: store.Subject{Kind: store.SubjectMachine, ID: machine},
			Data: map[string]any{"dropped": true, "minute_at": minute}, OccurredAt: &at,
		}); err != nil {
			t.Fatal(err)
		}
	}
	mark(m.ID, minN(2))
	mark(m.ID, minN(3))
	mark(other.ID, minN(3))
	mark(m.ID, minN(50))
	got, err := f.DroppedMinutes(f.ctx, minN(0), minN(10), m.ID)
	if err != nil || len(got) != 2 || got[0].MinuteAt != minN(2) || got[1].MinuteAt != minN(3) {
		t.Errorf("dropped = %+v, %v", got, err)
	}
	all, _ := f.DroppedMinutes(f.ctx, minN(0), minN(10), "")
	if len(all) != 3 {
		t.Errorf("all machines = %+v", all)
	}

	// Reachability: beta goes away at +5 and returns at +20; alpha goes away at +30 and has not returned.
	event := func(typ, id string, at int64) {
		t.Helper()
		if _, err := f.AppendEvent(f.ctx, store.NewEvent{Type: typ, Actor: store.SystemActor, Subject: store.Subject{Kind: store.SubjectMachine, ID: id}, OccurredAt: &at}); err != nil {
			t.Fatal(err)
		}
	}
	event("machine.unreachable", m.ID, minN(5))
	event("machine.reachable", m.ID, minN(20))
	event("machine.unreachable", other.ID, minN(30))
	breaks, err := f.MachineBreaks(f.ctx, minN(0), minN(60), "")
	if err != nil || len(breaks) != 2 {
		t.Fatalf("breaks = %+v, %v", breaks, err)
	}
	if breaks[0] != (store.MachineBreak{MachineID: m.ID, From: minN(5), To: minN(20)}) || breaks[1] != (store.MachineBreak{MachineID: other.ID, From: minN(30)}) {
		t.Errorf("breaks = %+v", breaks)
	}
	// A range that starts inside a break starts it at the beginning of the range, and one after it has none.
	inside, _ := f.MachineBreaks(f.ctx, minN(10), minN(15), m.ID)
	if len(inside) != 0 && inside[0].From != minN(10) {
		t.Errorf("inside = %+v", inside)
	}
	after, _ := f.MachineBreaks(f.ctx, minN(25), minN(28), m.ID)
	if len(after) != 0 {
		t.Errorf("after = %+v", after)
	}
}

func TestUsageTodaySumsUTCSlotsWithoutDoubleCountingSnapshots(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "beta")
	p := f.project(t, "atc-tower")
	one := f.started(t, m.ID, p.ID, 100)
	two := f.started(t, m.ID, "", 101)
	midnight := store.DayStart(t0, "Europe/Paris")
	if midnight != time.Date(2026, 12, 12, 23, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("the Paris day of %v starts at %v", t0, time.UnixMilli(midnight).UTC())
	}
	snap := func(s store.Session, gen int, at int64, in, out int64, cost *float64) {
		t.Helper()
		if _, err := f.RecordSessionUsage(f.ctx, store.SessionUsage{
			LaneID: s.LaneID, Generation: gen, TakenAt: at, Provider: s.Provider, MachineID: m.ID, ProjectID: s.ProjectID,
			InputTokens: in, OutputTokens: out, CostUSD: cost, Source: store.SourceTranscript,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Lane one: 1000 before midnight, 1800 at the end, a generation 2 that began today.
	snap(one, 1, midnight-3_600_000, 1000, 100, ptr(1.0))
	snap(one, 1, midnight+60_000, 1500, 150, ptr(1.5))
	snap(one, 1, midnight+3_600_000, 1800, 180, ptr(1.8))
	snap(one, 2, midnight+7_200_000, 400, 40, ptr(0.4))
	// Lane two reported only before midnight: nothing today.
	snap(two, 1, midnight-60_000, 9999, 999, nil)
	// A lane whose generation began today and has no estimate.
	third := f.started(t, m.ID, "", 102)
	snap(third, 1, midnight+60_000, 77, 7, nil)

	for _, u := range []store.UsageMinute{
		{MachineID: m.ID, Provider: one.Provider, ProviderSessionID: one.LaneID, Model: "example", MinuteAt: midnight + 60000, ProjectID: new(p.Slug), LaneID: new(one.LaneID), Generation: new(1), InputTokens: 800, OutputTokens: 80, CostUSD: new(0.8)},
		{MachineID: m.ID, Provider: one.Provider, ProviderSessionID: one.LaneID, Model: "example", MinuteAt: midnight + 7200000, ProjectID: new(p.Slug), LaneID: new(one.LaneID), Generation: new(2), InputTokens: 400, OutputTokens: 40, CostUSD: new(0.4)},
		{MachineID: m.ID, Provider: third.Provider, ProviderSessionID: third.LaneID, Model: "example", MinuteAt: midnight + 60000, LaneID: new(third.LaneID), InputTokens: 77, OutputTokens: 7},
		{MachineID: m.ID, Provider: two.Provider, ProviderSessionID: two.LaneID, Model: "example", MinuteAt: midnight - 60000, LaneID: new(two.LaneID), InputTokens: 9999},
	} {
		if err := f.AddUsageMinute(f.ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := f.UsageToday(f.ctx, midnight)
	if err != nil {
		t.Fatal(err)
	}
	byProject := map[string]store.TodayRow{}
	for _, r := range rows {
		byProject[r.Project] = r
	}
	got := byProject["atc-tower"]
	// Generation 1: 1800 - 1000 = 800 input; generation 2: 400. Output 80 + 40.
	if got.InputTokens != 1200 || got.OutputTokens != 120 || got.CostUSD == nil || !approx(*got.CostUSD, 0.8+0.4) {
		t.Errorf("atc-tower = %+v", got)
	}
	un := byProject["unassigned"]
	if un.InputTokens != 77 || un.CostUSD != nil || un.MachineID != m.ID {
		t.Errorf("unassigned = %+v: the lane that reported nothing today must add nothing", un)
	}
}

func TestSessionsWithUsageSumsTheGenerations(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "beta")
	p := f.project(t, "atc-tower")
	s := f.started(t, m.ID, p.ID, 100)
	other := f.started(t, m.ID, "", 101)
	for _, u := range []store.SessionUsage{
		{LaneID: s.LaneID, Generation: 1, TakenAt: f.ms() - 120_000, InputTokens: 10, OutputTokens: 1},
		{LaneID: s.LaneID, Generation: 1, TakenAt: f.ms() - 60_000, InputTokens: 30, OutputTokens: 3, ContextTokens: ptr(int64(1000)), CostUSD: ptr(0.3)},
		{LaneID: s.LaneID, Generation: 2, TakenAt: f.ms(), InputTokens: 5, OutputTokens: 1, ContextTokens: ptr(int64(2000)), CostUSD: ptr(0.1)},
	} {
		u.Provider, u.MachineID, u.Source = s.Provider, m.ID, store.SourceTranscript
		if _, err := f.RecordSessionUsage(f.ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := f.SessionsWithUsage(f.ctx, store.SessionUsageFilter{})
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	by := map[string]store.SessionUsageRow{}
	for _, r := range rows {
		by[r.LaneID] = r
	}
	got := by[s.LaneID]
	if got.InputTokens != 35 || got.OutputTokens != 4 || got.CostUSD == nil || !approx(*got.CostUSD, 0.4) ||
		got.ContextTokens == nil || *got.ContextTokens != 2000 || got.MachineName != "beta" || got.Project == nil || *got.Project != "atc-tower" {
		t.Errorf("lane = %+v", got)
	}
	if bare := by[other.LaneID]; bare.InputTokens != 0 || bare.CostUSD != nil || bare.Project != nil {
		t.Errorf("a lane without usage = %+v", bare)
	}
	if rows, _ = f.SessionsWithUsage(f.ctx, store.SessionUsageFilter{ProjectID: p.ID}); len(rows) != 1 {
		t.Errorf("by project = %d", len(rows))
	}
	if rows, _ = f.SessionsWithUsage(f.ctx, store.SessionUsageFilter{Provider: "claude"}); len(rows) != 0 {
		t.Errorf("by provider = %d", len(rows))
	}
	per, err := f.SessionUsageByGeneration(f.ctx, s.LaneID)
	if err != nil || len(per) != 2 || per[0].InputTokens != 30 || per[1].InputTokens != 5 {
		t.Errorf("per generation = %+v, %v", per, err)
	}
}
