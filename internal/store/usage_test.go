package store_test

import (
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

func approx(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestLatestContextUseTakesTheNewestSnapshotAndSkipsUnknown(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "mc")
	s := f.started(t, m.ID, "", 1)
	other := f.started(t, m.ID, "", 2)
	snap := func(lane string, at, used, window int64, pct float64) store.SessionUsage {
		u := store.SessionUsage{LaneID: lane, Generation: 1, TakenAt: at, Provider: store.ProviderClaude, MachineID: m.ID, Source: store.SourceTranscript}
		if window > 0 {
			u.ContextUsedTokens, u.ContextWindowTokens, u.ContextPct = &used, &window, &pct
		}
		return u
	}
	for _, u := range []store.SessionUsage{
		snap(s.LaneID, f.ms(), 10, 200, 5), snap(s.LaneID, f.ms()+1, 100, 200, 50), snap(other.LaneID, f.ms(), 0, 0, 0),
	} {
		if _, err := f.RecordSessionUsage(f.ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.LatestContextUse(f.ctx, []string{s.LaneID, other.LaneID})
	if err != nil {
		t.Fatal(err)
	}
	if use, ok := got[s.LaneID]; !ok || *use.UsedTokens != 100 || *use.WindowTokens != 200 || *use.Pct != 50 {
		t.Errorf("context use = %+v, %v", got[s.LaneID], ok)
	}
	if _, ok := got[other.LaneID]; ok {
		t.Error("a snapshot with no context use produced one")
	}
}

func TestRecordSessionUsageIsIdempotent(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	s := f.started(t, m.ID, "", 1)
	u := store.SessionUsage{
		LaneID: s.LaneID, Generation: 1, TakenAt: f.ms(), Provider: store.ProviderCodex, MachineID: m.ID,
		Model: ptr("gpt"), InputTokens: 100, OutputTokens: 20, CacheReadTokens: 5, ReasoningTokens: 7,
		ContextTokens: ptr(int64(4000)), CostUSD: ptr(0.123456), Source: store.SourceTranscript,
	}
	if ok, err := f.RecordSessionUsage(f.ctx, u); err != nil || !ok {
		t.Fatalf("first = %v, %v", ok, err)
	}
	if ok, err := f.RecordSessionUsage(f.ctx, u); err != nil || ok {
		t.Fatalf("repeat = %v, %v, want it skipped", ok, err)
	}
	later := u
	later.TakenAt += 60_000
	later.InputTokens = 150
	if ok, _ := f.RecordSessionUsage(f.ctx, later); !ok {
		t.Fatal("a later snapshot was not stored")
	}
	got, err := f.LatestSessionUsage(f.ctx, s.LaneID, 1)
	if err != nil || got.InputTokens != 150 || got.TakenAt != later.TakenAt {
		t.Fatalf("latest = %+v, %v", got, err)
	}
	if first := u; !approx(*got.CostUSD, *first.CostUSD) || *got.ContextTokens != 4000 {
		t.Fatalf("cost = %v context = %v", *got.CostUSD, *got.ContextTokens)
	}
	bad := u
	bad.Source = "guess"
	bad.TakenAt++
	if _, err := f.RecordSessionUsage(f.ctx, bad); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("unknown source: %v", err)
	}
}

func TestProviderWindowsKeepAtMostOneReadingPerMinute(t *testing.T) {
	f := newFixture(t)
	w := func(at time.Duration, machine string, pct float64) store.ProviderWindow {
		return store.ProviderWindow{
			Provider: store.ProviderClaude, WindowName: "five_hour", ObservedAt: t0.Add(at).UnixMilli(), MachineID: machine,
			UsedPct: pct, ResetsAt: ptr(t0.Add(3 * time.Hour).UnixMilli()), WindowMinutes: ptr(300), PlanType: ptr("max"),
			Source: store.SourceStatusline,
		}
	}
	store1 := func(r store.ProviderWindow) bool {
		t.Helper()
		ok, err := f.RecordProviderWindow(f.ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !store1(w(0, "gamma", 10)) {
		t.Fatal("first reading dropped")
	}
	// A newer reading within the minute replaces the row; an older one is dropped.
	if !store1(w(30*time.Second, "gamma", 11)) {
		t.Fatal("a reading 30 s later did not replace the row")
	}
	if store1(w(-20*time.Second, "gamma", 9)) {
		t.Fatal("a reading 50 s older than the stored one was stored")
	}
	if store1(w(30*time.Second, "gamma", 13)) {
		t.Fatal("a reading of the stored row's instant was stored")
	}
	if !store1(w(time.Minute, "gamma", 12)) {
		t.Fatal("a reading 30 s after the stored one did not replace it")
	}
	if !store1(w(3*time.Minute, "gamma", 14)) {
		t.Fatal("a reading two minutes later was dropped")
	}
	if store1(w(2*time.Minute+30*time.Second, "gamma", 13)) {
		t.Fatal("a reading 30 s older than the newest was stored")
	}
	if !store1(w(30*time.Second, "beta", 40)) {
		t.Fatal("another machine's reading was dropped")
	}
	other := w(30*time.Second, "gamma", 50)
	other.WindowName = "weekly"
	if !store1(other) {
		t.Fatal("another window's reading was dropped")
	}
	if store1(w(time.Minute, "gamma", 12)) {
		t.Fatal("an identical reading was stored twice")
	}

	latest, err := f.LatestProviderWindows(f.ctx)
	if err != nil || len(latest) != 3 {
		t.Fatalf("latest = %+v, %v, want one per (window, machine)", latest, err)
	}
	seen := map[string]float64{}
	for _, r := range latest {
		seen[r.WindowName+"/"+r.MachineID] = r.UsedPct
	}
	if !approx(seen["five_hour/gamma"], 14) || !approx(seen["five_hour/beta"], 40) || !approx(seen["weekly/gamma"], 50) {
		t.Fatalf("latest readings = %v", seen)
	}
	series, err := f.ListProviderWindows(f.ctx, store.ProviderClaude, "five_hour", 0, 100)
	if err != nil || len(series) != 3 {
		t.Fatalf("series = %d, %v", len(series), err)
	}
	bad := w(0, "x", 101)
	if _, err := f.RecordProviderWindow(f.ctx, bad); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("used_pct 101: %v", err)
	}
}

// X84: atcd holds a changed reading until a minute after its last report but stamps it with its observed time,
// so 85% and then 100% can arrive 50 s apart in observed time; the 100% must become the current reading.
func TestProviderWindowNewerReadingWithinAMinuteIsKept(t *testing.T) {
	f := newFixture(t)
	alpha := f.machine(t, "alpha")
	at := f.ms()
	resets := at + 2*3600*1000
	for _, w := range []struct {
		at  int64
		pct float64
	}{{at, 85}, {at + 50000, 100}} {
		if _, err := f.RecordProviderWindow(f.ctx, store.ProviderWindow{Provider: "claude", WindowName: "five_hour",
			ObservedAt: w.at, MachineID: alpha.ID, UsedPct: w.pct, ResetsAt: &resets, Source: "statusline"}); err != nil {
			t.Fatal(err)
		}
	}
	current, err := f.CurrentProviderWindows(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range current {
		if w.MachineID == alpha.ID && w.WindowName == "five_hour" {
			found = true
			if w.UsedPct != 100 || w.ObservedAt != at+50000 {
				t.Errorf("the current five_hour reading is %.0f%% observed at %+d ms; want the 100%% reading at +50000",
					w.UsedPct, w.ObservedAt-at)
			}
		}
	}
	if !found {
		t.Fatal("no current five_hour reading")
	}
}

func TestProviderWindowFreshness(t *testing.T) {
	now := t0.UnixMilli()
	w := store.ProviderWindow{ObservedAt: now - 60_000, ResetsAt: ptr(now + 3_600_000)}
	if got := w.Freshness(now); got != store.WindowFresh {
		t.Errorf("recent = %s", got)
	}
	w.ObservedAt = now - 16*60_000
	if got := w.Freshness(now); got != store.WindowAged {
		t.Errorf("16 minutes old = %s", got)
	}
	w.ResetsAt = ptr(now - 1)
	if got := w.Freshness(now); got != store.WindowExpired {
		t.Errorf("reset passed = %s", got)
	}
	w.ResetsAt = nil
	w.ObservedAt = now
	if got := w.Freshness(now); got != store.WindowFresh {
		t.Errorf("no reset time = %s", got)
	}
}

func minuteAt(offset time.Duration) int64 { return t0.Add(offset).Truncate(time.Minute).UnixMilli() }

func TestAddUsageMinuteAccumulates(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	s := f.started(t, m.ID, "", 1)
	u := store.UsageMinute{
		MachineID: m.ID, Provider: store.ProviderClaude, ProviderSessionID: "sess", Model: "opus", MinuteAt: minuteAt(0),
		InputTokens: 10, OutputTokens: 5, CacheReadTokens: 3, CacheCreationTokens: 2, ReasoningTokens: 1,
		CostUSD: ptr(0.5), ActiveMs: 1000, RequestCount: 1, ErrorCount: 0,
		Detail: json.RawMessage(`{"lines_added":4,"tool_calls":{"Edit":1},"request_ms_sum":120,"note":"a"}`),
	}
	if err := f.AddUsageMinute(f.ctx, u); err != nil {
		t.Fatal(err)
	}
	second := u
	second.LaneID, second.Generation, second.ProjectID = &s.LaneID, ptr(1), nil
	second.InputTokens, second.OutputTokens, second.RequestCount, second.ErrorCount = 1, 1, 2, 1
	second.CostUSD = ptr(0.25)
	second.Detail = json.RawMessage(`{"lines_added":6,"tool_calls":{"Edit":2,"Bash":1},"request_ms_sum":30,"note":"b"}`)
	if err := f.AddUsageMinute(f.ctx, second); err != nil {
		t.Fatal(err)
	}

	rows, err := f.ListUsageMinutes(f.ctx, store.UsageMinuteFilter{MachineID: m.ID})
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows = %d, %v, want one row for one key", len(rows), err)
	}
	r := rows[0]
	if r.InputTokens != 11 || r.OutputTokens != 6 || r.CacheReadTokens != 6 || r.CacheCreationTokens != 4 || r.ReasoningTokens != 2 ||
		r.ActiveMs != 2000 || r.RequestCount != 3 || r.ErrorCount != 1 || !approx(*r.CostUSD, 0.75) {
		t.Fatalf("row = %+v", r)
	}
	if r.LaneID == nil || *r.LaneID != s.LaneID || *r.Generation != 1 {
		t.Fatalf("attribution = %v %v, want the later event to fill the lane", r.LaneID, r.Generation)
	}
	var detail map[string]any
	if err := json.Unmarshal(r.Detail, &detail); err != nil {
		t.Fatal(err)
	}
	tools := detail["tool_calls"].(map[string]any)
	if detail["lines_added"] != float64(10) || detail["request_ms_sum"] != float64(150) || tools["Edit"] != float64(3) ||
		tools["Bash"] != float64(1) || detail["note"] != "b" {
		t.Fatalf("detail = %s", r.Detail)
	}
}

func TestAddUsageMinuteKeysAndCost(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	base := store.UsageMinute{MachineID: m.ID, Provider: store.ProviderCodex, MinuteAt: minuteAt(0), InputTokens: 1}
	add := func(mutate func(*store.UsageMinute)) {
		t.Helper()
		u := base
		mutate(&u)
		if err := f.AddUsageMinute(f.ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	add(func(*store.UsageMinute) {})                                       // unknown model, unattributed session, no cost
	add(func(*store.UsageMinute) {})                                       // adds to the same row; cost stays null
	add(func(u *store.UsageMinute) { u.Model = "gpt" })                    // another model: another row
	add(func(u *store.UsageMinute) { u.ProviderSessionID = "s1" })         // another session: another row
	add(func(u *store.UsageMinute) { u.MinuteAt = minuteAt(time.Minute) }) // another minute: another row
	add(func(u *store.UsageMinute) { u.Model, u.CostUSD = "gpt", ptr(2.0) })

	rows, err := f.ListUsageMinutes(f.ctx, store.UsageMinuteFilter{MachineID: m.ID})
	if err != nil || len(rows) != 4 {
		t.Fatalf("rows = %d, %v", len(rows), err)
	}
	byKey := map[string]store.UsageMinute{}
	for _, r := range rows {
		byKey[r.Model+"/"+r.ProviderSessionID+"/"+time.UnixMilli(r.MinuteAt).UTC().Format("15:04")] = r
	}
	unknown := byKey["unknown//15:00"]
	if unknown.InputTokens != 2 || unknown.CostUSD != nil {
		t.Fatalf("unknown model row = %+v: cost must stay null when neither side has one", unknown)
	}
	gpt := byKey["gpt//15:00"]
	if gpt.InputTokens != 2 || gpt.CostUSD == nil || !approx(*gpt.CostUSD, 2) {
		t.Fatalf("gpt row = %+v: cost is added when either side has one", gpt)
	}
	if string(unknown.Detail) != "{}" {
		t.Fatalf("detail = %s", unknown.Detail)
	}
	if got, _ := f.ListUsageMinutes(f.ctx, store.UsageMinuteFilter{From: minuteAt(time.Minute)}); len(got) != 1 {
		t.Fatalf("rows from the second minute = %d", len(got))
	}
	if got, _ := f.ListUsageMinutes(f.ctx, store.UsageMinuteFilter{To: minuteAt(time.Minute)}); len(got) != 3 {
		t.Fatalf("rows before the second minute = %d", len(got))
	}
}

func TestAddUsageMinuteValidates(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	off := store.UsageMinute{MachineID: m.ID, Provider: "claude", MinuteAt: minuteAt(0) + 1}
	if err := f.AddUsageMinute(f.ctx, off); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("minute_at off the minute: %v", err)
	}
	badLane := store.UsageMinute{MachineID: m.ID, Provider: "claude", MinuteAt: minuteAt(0), LaneID: ptr("missing")}
	if err := f.AddUsageMinute(f.ctx, badLane); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown lane: %v", err)
	}
	badProvider := store.UsageMinute{MachineID: m.ID, Provider: "gemini", MinuteAt: minuteAt(0)}
	if err := f.AddUsageMinute(f.ctx, badProvider); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("unknown provider: %v", err)
	}
}

// The demo's history: many new rows in a few statements, each stored as AddUsageMinute would store a new row, and a
// key that is already there fails the whole call.
func TestSeedUsageMinutesWritesNewRows(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	project := "example"
	var rows []store.UsageMinute
	for i := range 45 { // more than two statements' worth
		rows = append(rows, store.UsageMinute{
			MachineID: m.ID, Provider: store.ProviderClaude, ProviderSessionID: "hist", Model: "opus",
			MinuteAt: minuteAt(time.Duration(i) * time.Minute), ProjectID: &project, InputTokens: int64(i), CostUSD: ptr(0.5),
			Detail: json.RawMessage(`{"lines_added":2}`),
		})
	}
	rows = append(rows, store.UsageMinute{MachineID: m.ID, Provider: store.ProviderCodex, MinuteAt: minuteAt(0)})
	if err := f.SeedUsageMinutes(f.ctx, rows); err != nil {
		t.Fatal(err)
	}
	got, err := f.ListUsageMinutes(f.ctx, store.UsageMinuteFilter{MachineID: m.ID})
	if err != nil || len(got) != 46 {
		t.Fatalf("rows = %d, %v", len(got), err)
	}
	var input int64
	for _, r := range got {
		input += r.InputTokens
		switch r.Provider {
		case store.ProviderClaude:
			var detail map[string]any
			_ = json.Unmarshal(r.Detail, &detail)
			if deref(r.ProjectID) != project || r.CostUSD == nil || !approx(*r.CostUSD, 0.5) || detail["lines_added"] != float64(2) {
				t.Fatalf("row = %+v detail %s", r, r.Detail)
			}
		case store.ProviderCodex:
			if r.Model != "unknown" || r.CostUSD != nil || string(r.Detail) != "{}" {
				t.Fatalf("a row with no model, cost or detail = %+v detail %s", r, r.Detail)
			}
		}
	}
	if input != 44*45/2 {
		t.Errorf("input tokens = %d", input)
	}
	if err := f.SeedUsageMinutes(f.ctx, rows[44:]); err == nil {
		t.Error("a row that is already there was written again")
	}
	var slotInput int64
	var slotCost *float64
	if err := f.RawQueryRow(f.ctx, "SELECT sum(input_tokens),sum(cost_usd) FROM usage_slot").Scan(&slotInput, &slotCost); err != nil || slotInput != input || slotCost == nil || !approx(*slotCost, 22.5) {
		t.Fatalf("bulk slot counters or rollback changed: input=%d cost=%v, %v", slotInput, slotCost, err)
	}
	if got, _ := f.ListUsageMinutes(f.ctx, store.UsageMinuteFilter{MachineID: m.ID}); len(got) != 46 {
		t.Errorf("rows after the failed call = %d, want it to write none", len(got))
	}
	off := store.UsageMinute{MachineID: m.ID, Provider: store.ProviderClaude, MinuteAt: minuteAt(0) + 1}
	if err := f.SeedUsageMinutes(f.ctx, []store.UsageMinute{off}); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("minute_at off the minute: %v", err)
	}
}

func TestSeedSlotsSumStoredCostsAtBackendPrecision(t *testing.T) {
	f := newFixture(t)
	rows := []store.UsageMinute{
		{MachineID: "alpha", Provider: "claude", Model: "example", MinuteAt: minuteAt(0), CostUSD: new(0.0000004)},
		{MachineID: "alpha", Provider: "claude", Model: "example", MinuteAt: minuteAt(time.Minute), CostUSD: new(0.0000004)},
	}
	if err := f.SeedUsageMinutes(f.ctx, rows); err != nil {
		t.Fatal(err)
	}
	var raw, slot *float64
	if err := f.RawQueryRow(f.ctx, "SELECT sum(cost_usd) FROM usage_minute").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if err := f.RawQueryRow(f.ctx, "SELECT sum(cost_usd) FROM usage_slot").Scan(&slot); err != nil {
		t.Fatal(err)
	}
	if raw == nil || slot == nil || math.Abs(*raw-*slot) > 1e-12 {
		t.Fatalf("stored costs diverged: minute=%v slot=%v", raw, slot)
	}
}

func TestUsageDailyUpsertAndChecks(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	row := store.UsageDaily{
		MachineID: m.ID, Provider: store.ProviderClaude, Day: "2026-12-01", Model: "opus", Source: store.SourceCcusage,
		InputTokens: 100, OutputTokens: 50, CacheReadTokens: 10, CacheCreationTokens: 5, CostEstimateUSD: ptr(1.5),
		CcusageVersion: ptr("20.0.0"),
	}
	if err := f.UpsertUsageDaily(f.ctx, row); err != nil {
		t.Fatal(err)
	}
	row.InputTokens = 200 // a rerun replaces the row
	if err := f.UpsertUsageDaily(f.ctx, row); err != nil {
		t.Fatal(err)
	}
	rows, err := f.ListUsageDaily(f.ctx, store.UsageDailyFilter{MachineID: m.ID, Source: store.SourceCcusage})
	if err != nil || len(rows) != 1 || rows[0].InputTokens != 200 || rows[0].Day != "2026-12-01" || *rows[0].CcusageVersion != "20.0.0" ||
		rows[0].UpdatedAt != f.ms() {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	bad := row
	bad.CcusageVersion = nil
	if err := f.UpsertUsageDaily(f.ctx, bad); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("ccusage without a version: %v", err)
	}
	bad = row
	bad.Source = store.SourceRollup
	if err := f.UpsertUsageDaily(f.ctx, bad); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("rollup with a version: %v", err)
	}
	bad.Source = "guess"
	if err := f.UpsertUsageDaily(f.ctx, bad); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("unknown source: %v", err)
	}
	other := row
	other.Day = "2026-12-05"
	if err := f.UpsertUsageDaily(f.ctx, other); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.ListUsageDaily(f.ctx, store.UsageDailyFilter{FromDay: "2026-12-02", ToDay: "2026-12-31"}); len(got) != 1 || got[0].Day != "2026-12-05" {
		t.Fatalf("range = %+v", got)
	}
}

func TestUsageSessionUpsert(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	u := store.UsageSessionTotal{
		MachineID: m.ID, Provider: store.ProviderClaude, ProviderSessionID: "sess", FirstAt: ptr(int64(1)), LastAt: ptr(int64(2)),
		Models: []string{"opus", "sonnet"}, InputTokens: 10, CostEstimateUSD: ptr(0.1), CcusageVersion: "20.0.0",
	}
	if err := f.UpsertUsageSession(f.ctx, u); err != nil {
		t.Fatal(err)
	}
	u.InputTokens = 99
	u.Models = nil
	if err := f.UpsertUsageSession(f.ctx, u); err != nil {
		t.Fatal(err)
	}
	got, err := f.GetUsageSession(f.ctx, m.ID, store.ProviderClaude, "sess")
	if err != nil || got.InputTokens != 99 || len(got.Models) != 0 || got.CcusageVersion != "20.0.0" {
		t.Fatalf("usage session = %+v, %v", got, err)
	}
	u.CcusageVersion = ""
	if err := f.UpsertUsageSession(f.ctx, u); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("no version: %v", err)
	}
}

// The rollup groups minutes by Europe/Paris day, rewrites each day from all of
// its minutes, and leaves ccusage rows alone.
func TestRollupUsageDaily(t *testing.T) {
	f := newFixture(t)
	f.zone(t, "Europe/Paris")
	m := f.machine(t, "alpha")
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	// 23:30 and 00:30 Paris time are on two different Paris days, though
	// 22:30 and 23:30 UTC (winter) are on the same UTC day.
	lateDec1 := time.Date(2026, 12, 1, 23, 30, 0, 0, paris).UnixMilli()
	earlyDec2 := time.Date(2026, 12, 2, 0, 30, 0, 0, paris).UnixMilli()
	add := func(at int64, session string, in int64, cost *float64) {
		t.Helper()
		if err := f.AddUsageMinute(f.ctx, store.UsageMinute{
			MachineID: m.ID, Provider: store.ProviderClaude, ProviderSessionID: session, Model: "opus", MinuteAt: at,
			InputTokens: in, OutputTokens: in * 2, CacheReadTokens: in * 3, CacheCreationTokens: in * 4, ReasoningTokens: 9, CostUSD: cost,
		}); err != nil {
			t.Fatal(err)
		}
	}
	add(lateDec1, "a", 10, ptr(1.0))
	add(lateDec1+60_000, "b", 5, ptr(0.5))
	add(earlyDec2, "a", 7, nil)
	if err := f.UpsertUsageDaily(f.ctx, store.UsageDaily{MachineID: m.ID, Provider: "claude", Day: "2026-12-01", Model: "opus",
		Source: store.SourceCcusage, InputTokens: 999, CcusageVersion: ptr("20")}); err != nil {
		t.Fatal(err)
	}

	n, err := f.RollupUsageDaily(f.ctx)
	if err != nil || n != 0 {
		t.Fatalf("RollupUsageDaily = %d, %v, want no current slots rebuilt", n, err)
	}
	rows, _ := f.ListUsageDaily(f.ctx, store.UsageDailyFilter{Source: store.SourceRollup})
	if len(rows) != 2 {
		t.Fatalf("rollup rows = %+v", rows)
	}
	d1, d2 := rows[0], rows[1]
	if d1.Day != "2026-12-01" || d1.InputTokens != 15 || d1.OutputTokens != 30 || d1.CacheReadTokens != 45 || d1.CacheCreationTokens != 60 ||
		d1.CostEstimateUSD == nil || !approx(*d1.CostEstimateUSD, 1.5) || d1.CcusageVersion != nil {
		t.Fatalf("Dec 1 = %+v", d1)
	}
	if d2.Day != "2026-12-02" || d2.InputTokens != 7 || d2.CostEstimateUSD != nil {
		t.Fatalf("Dec 2 = %+v", d2)
	}
	if cc, _ := f.ListUsageDaily(f.ctx, store.UsageDailyFilter{Source: store.SourceCcusage}); len(cc) != 1 || cc[0].InputTokens != 999 {
		t.Fatalf("ccusage rows were touched: %+v", cc)
	}

	// A late minute for Dec 1 makes the next rollup rewrite the whole day.
	add(lateDec1+120_000, "c", 100, nil)
	if _, err := f.RollupUsageDaily(f.ctx); err != nil {
		t.Fatal(err)
	}
	rows, _ = f.ListUsageDaily(f.ctx, store.UsageDailyFilter{Source: store.SourceRollup, FromDay: "2026-12-01", ToDay: "2026-12-01"})
	if len(rows) != 1 || rows[0].InputTokens != 115 {
		t.Fatalf("Dec 1 after the late minute = %+v", rows)
	}
}

// X84 review: a reading exactly a minute after a row is a new row, and a reading between two rows a minute apart
// is dropped (it is within a minute of both).
func TestProviderWindowBoundaryAndBetweenRows(t *testing.T) {
	f := newFixture(t)
	alpha := f.machine(t, "alpha")
	at := f.ms()
	resets := at + 2*3600*1000
	record := func(offset int64, pct float64) bool {
		t.Helper()
		ok, err := f.RecordProviderWindow(f.ctx, store.ProviderWindow{Provider: "claude", WindowName: "five_hour",
			ObservedAt: at + offset, MachineID: alpha.ID, UsedPct: pct, ResetsAt: &resets, Source: "statusline"})
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !record(0, 10) || !record(60000, 20) {
		t.Fatal("a reading exactly a minute after a row was not stored as a new row")
	}
	if record(30000, 15) {
		t.Fatal("a reading between two rows a minute apart was stored")
	}
	series, err := f.ListProviderWindows(f.ctx, store.ProviderClaude, "five_hour", 0, 100)
	if err != nil || len(series) != 2 {
		t.Fatalf("series = %+v, %v; want the two rows a minute apart", series, err)
	}
}

// X84 review: after MergeSubscriptions one key can hold two rows less than a minute apart; a newer reading moves
// only the newest of them, and is stored instead of colliding on the primary key.
func TestProviderWindowAfterMergeMovesOnlyTheNewestRow(t *testing.T) {
	f := newFixture(t)
	alpha := f.machine(t, "alpha")
	a, err := f.CreateSubscription(f.ctx, "claude", "Account A")
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.CreateSubscription(f.ctx, "claude", "Account B")
	if err != nil {
		t.Fatal(err)
	}
	at := f.ms()
	resets := at + 2*3600*1000
	record := func(offset int64, pct float64, sub string) {
		t.Helper()
		ok, err := f.RecordProviderWindow(f.ctx, store.ProviderWindow{Provider: "claude", WindowName: "five_hour",
			ObservedAt: at + offset, MachineID: alpha.ID, UsedPct: pct, ResetsAt: &resets, Source: "statusline", SubscriptionID: &sub})
		if err != nil || !ok {
			t.Fatalf("reading of %v percent at offset %d: stored = %v, %v", pct, offset, ok, err)
		}
	}
	record(0, 10, a.ID)
	record(20000, 20, b.ID)
	if err := f.MergeSubscriptions(f.ctx, a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	record(50000, 100, b.ID)
	rows, err := f.ListSubscriptionWindows(f.ctx, "claude", "five_hour", b.ID, 0, at+3600*1000, 100)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]float64{}
	for _, r := range rows {
		if r.WindowName == "five_hour" {
			got[r.ObservedAt-at] = r.UsedPct
		}
	}
	if len(got) != 2 || got[0] != 10 || got[50000] != 100 {
		t.Fatalf("rows by offset = %v; want 10%% at 0 and 100%% at +50000", got)
	}
}
