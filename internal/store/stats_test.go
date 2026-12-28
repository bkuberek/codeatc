package store_test

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func counts(rows []store.CountBy) map[string]int {
	out := map[string]int{}
	for _, r := range rows {
		key := "<nil>"
		if r.Key != nil {
			key = *r.Key
		}
		out[key] += r.Count
	}
	return out
}

type launchKey struct{ role, reason string }

func launchCounts(rows []store.LaunchCount) (map[launchKey][2]int, int) {
	out := map[launchKey][2]int{}
	hour := 0
	for _, r := range rows {
		out[launchKey{r.Role, r.StartReason}] = [2]int{r.Count, r.Failed}
		hour += r.LastHourWorkers
	}
	return out, hour
}

func (f *fixture) launchFailed(t *testing.T, laneID, code string) {
	t.Helper()
	if _, err := f.AppendEvent(f.ctx, store.NewEvent{
		Type: "session.launch_failed", Actor: store.SystemActor, Subject: store.Subject{Kind: store.SubjectSession, ID: laneID},
		Data: map[string]any{"code": code},
	}); err != nil {
		t.Fatal(err)
	}
}

// The sessions and launches queries of a panel (S1, S2, L1, L2) answer what their filter says and nothing of another
// machine or project, nor of before the range. A relaunch and a Resume here count as launches and a /clear does not;
// launch_failed and launch_expired count as failed; and the last-hour count is the limit's.
func TestStatsSessionAndLaunchQueriesKeepToTheirScope(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	other := f.machine(t, "beta")
	p := f.project(t, "demo")
	q := f.project(t, "else")
	step := func() { f.clock.Advance(time.Minute) }

	before := f.launch(t, m.ID, p.ID)
	f.end(t, before.LaneID, store.EndLaunchFailed)
	step()
	from := f.ms()

	a := f.started(t, m.ID, p.ID, 101)
	step()
	if _, err := f.StartGeneration(f.ctx, a.LaneID, store.GenerationStart{Reason: store.StartClear, ProviderSessionID: "p2"}); err != nil {
		t.Fatal(err)
	}
	f.end(t, a.LaneID, store.EndExited)
	step()
	f.relaunch(t, a.LaneID, store.StartRelaunch)
	f.end(t, a.LaneID, store.EndStopped)
	step()
	f.relaunch(t, a.LaneID, store.StartResume)
	step()
	b := f.launch(t, m.ID, p.ID)
	f.end(t, b.LaneID, store.EndLaunchFailed)
	f.launchFailed(t, b.LaneID, "cli_missing")
	step()
	c := f.launch(t, m.ID, q.ID)
	f.end(t, c.LaneID, store.EndLaunchExpired)
	f.launchFailed(t, c.LaneID, "launch_expired")
	step()
	d := f.launch(t, other.ID, p.ID)
	f.launchFailed(t, d.LaneID, "cli_missing")
	o := f.observed(t, m.ID, 300)
	step()
	f.end(t, o.LaneID, store.EndExited)
	step()
	to := f.ms()

	machine := store.StatsScope{MachineID: m.ID}
	project := store.StatsScope{ProjectID: p.ID, ProjectSlug: p.Slug}

	ended, err := f.StatsEndedByReason(f.ctx, machine, from, to)
	if err != nil {
		t.Fatal(err)
	}
	// a's lane ended and was relaunched twice, so it is live again; before ended before the range.
	if got, want := counts(ended), map[string]int{"launch_failed": 1, "launch_expired": 1, "exited": 1}; !maps.Equal(got, want) {
		t.Errorf("machine ended = %v, want %v", got, want)
	}
	ended, _ = f.StatsEndedByReason(f.ctx, project, from, to)
	if got, want := counts(ended), map[string]int{"launch_failed": 1}; !maps.Equal(got, want) {
		t.Errorf("project ended = %v, want %v", got, want)
	}

	recent, err := f.StatsRecentSessions(f.ctx, machine, from, to)
	if err != nil {
		t.Fatal(err)
	}
	var lanes []string
	for _, r := range recent {
		lanes = append(lanes, r.LaneID)
	}
	if want := []string{o.LaneID, c.LaneID, b.LaneID}; !slices.Equal(lanes, want) {
		t.Errorf("recent = %v, want newest first %v", lanes, want)
	}
	if r := recent[1]; r.Handle == "" || r.ProjectID == nil || *r.ProjectID != q.ID || r.EndReason == nil || *r.EndReason != store.EndLaunchExpired {
		t.Errorf("recent row = %+v", r)
	}

	launches, err := f.StatsLaunches(f.ctx, machine, from, to, to-time.Hour.Milliseconds())
	if err != nil {
		t.Fatal(err)
	}
	got, _ := launchCounts(launches)
	want := map[launchKey][2]int{
		{"worker", "initial"}: {3, 2}, {"worker", "relaunch"}: {1, 0}, {"worker", "resume"}: {1, 0},
	}
	if !maps.Equal(got, want) {
		t.Errorf("machine launches = %v, want %v", got, want)
	}
	// The limit counts the hour before the end of the range; a panel's range is never shorter than a day, and
	// here the hour starts at the range's start.
	launches, _ = f.StatsLaunches(f.ctx, project, from, to, from)
	got, lastHour := launchCounts(launches)
	want = map[launchKey][2]int{
		{"worker", "initial"}: {3, 1}, {"worker", "relaunch"}: {1, 0}, {"worker", "resume"}: {1, 0},
	}
	if !maps.Equal(got, want) {
		t.Errorf("project launches = %v, want %v", got, want)
	}
	limit, err := f.CountWorkerLaunchesSince(f.ctx, p.ID, from)
	if err != nil || lastHour != limit || lastHour != 5 {
		t.Errorf("last hour = %d, the limit counts %d (%v), want 5", lastHour, limit, err)
	}

	failures, err := f.StatsLaunchFailures(f.ctx, machine, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := counts(failures), map[string]int{"cli_missing": 1, "launch_expired": 1}; !maps.Equal(got, want) {
		t.Errorf("machine failures = %v, want %v", got, want)
	}
	failures, _ = f.StatsLaunchFailures(f.ctx, project, from, to)
	if got, want := counts(failures), map[string]int{"cli_missing": 2}; !maps.Equal(got, want) {
		t.Errorf("project failures = %v, want %v", got, want)
	}
	failures, _ = f.StatsLaunchFailures(f.ctx, store.StatsScope{MachineID: other.ID}, from, to)
	if got, want := counts(failures), map[string]int{"cli_missing": 1}; !maps.Equal(got, want) {
		t.Errorf("other machine failures = %v, want %v", got, want)
	}
}

// R2 answers when atcd opened its current epoch, and nil for a machine that never did.
func TestMachineConnectedSince(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	if at, err := f.MachineConnectedSince(f.ctx, m.ID); err != nil || at != nil {
		t.Fatalf("before a session = %v, %v", at, err)
	}
	for range 2 {
		f.clock.Advance(time.Hour)
		if _, err := f.OpenMachineSession(f.ctx, m.ID, store.SessionOpen{Protocol: 1, LabdVersion: "0.1.0"}); err != nil {
			t.Fatal(err)
		}
	}
	if at, err := f.MachineConnectedSince(f.ctx, m.ID); err != nil || at == nil || *at != f.ms() {
		t.Fatalf("connected since = %v, %v, want %d", at, err, f.ms())
	}
}

// statMinute stores one usage_minute row.
func (f *fixture) statMinute(t *testing.T, machineID, provider, project string, at, tokens int64, cost *float64) {
	t.Helper()
	u := store.UsageMinute{
		MachineID: machineID, Provider: provider, ProviderSessionID: "s-" + project, Model: "m", MinuteAt: at,
		InputTokens: tokens, OutputTokens: 2 * tokens, CacheReadTokens: 3 * tokens, CacheCreationTokens: 4 * tokens, CostUSD: cost,
	}
	if project != "" {
		u.ProjectID = &project
	}
	if err := f.AddUsageMinute(f.ctx, u); err != nil {
		t.Fatal(err)
	}
}

func sumTokens(rows []store.StatsUsage) int64 {
	var n int64
	for _, r := range rows {
		n += r.TotalTokens()
	}
	return n
}

// The nightly rollup writes usage_daily_project beside usage_daily: a row per project label, day, machine and
// provider, without the minutes of no project, rewriting a day on the next run. U1, U2 and U3 read what their scope
// holds and nothing else.
func TestStatsUsageQueriesAndTheProjectRollup(t *testing.T) {
	f := newFixture(t)
	f.zone(t, "Europe/Paris")
	paris, _ := time.LoadLocation("Europe/Paris")
	m := f.machine(t, "alpha")
	n := f.machine(t, "beta")
	day1 := time.Date(2026, 12, 10, 10, 0, 0, 0, paris).UnixMilli()
	day2 := time.Date(2026, 12, 11, 23, 30, 0, 0, paris).UnixMilli() // 22:30 UTC, still the 11th in Paris
	f.statMinute(t, m.ID, store.ProviderClaude, "demo", day1, 10, new(1.0))
	f.statMinute(t, m.ID, store.ProviderClaude, "demo", day2, 20, nil)
	f.statMinute(t, n.ID, store.ProviderCodex, "demo", day2, 30, new(2.0))
	f.statMinute(t, m.ID, store.ProviderClaude, "", day2+60_000, 40, nil)
	f.statMinute(t, m.ID, store.ProviderCodex, "else", day2, 50, nil)
	if err := f.UpsertUsageDaily(f.ctx, store.UsageDaily{MachineID: m.ID, Provider: "claude", Day: "2026-12-10", Model: "opus",
		Source: store.SourceCcusage, InputTokens: 999, CcusageVersion: new("20")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.RollupUsageDaily(f.ctx); err != nil {
		t.Fatal(err)
	}

	days, err := f.StatsProjectDays(f.ctx, "demo", "2026-12-10", "2026-12-12")
	if err != nil {
		t.Fatal(err)
	}
	type dayKey struct{ day, machine, provider string }
	got := map[dayKey]int64{}
	for _, d := range days {
		got[dayKey{d.Day, d.MachineID, d.Provider}] = d.TotalTokens()
	}
	want := map[dayKey]int64{
		{"2026-12-10", m.ID, "claude"}: 100, {"2026-12-11", m.ID, "claude"}: 200, {"2026-12-11", n.ID, "codex"}: 300,
	}
	if !maps.Equal(got, want) {
		t.Fatalf("project days = %v, want %v", got, want)
	}
	for _, d := range days {
		wantCost := map[string]*float64{"2026-12-10 claude": new(1.0), "2026-12-11 codex": new(2.0)}[d.Day+" "+d.Provider]
		if (wantCost == nil) != (d.CostUSD == nil) || wantCost != nil && *wantCost != *d.CostUSD {
			t.Errorf("the estimate of %s %s = %v, want %v", d.Day, d.Provider, d.CostUSD, wantCost)
		}
	}
	if days, _ := f.StatsProjectDays(f.ctx, "demo", "2026-12-11", "2026-12-12"); sumTokens(days) != 500 {
		t.Errorf("one day = %d tokens, want 500", sumTokens(days))
	}

	machineDays, err := f.StatsMachineDays(f.ctx, m.ID, "2026-12-10", "2026-12-12")
	if err != nil {
		t.Fatal(err)
	}
	bySource := map[string]int64{}
	for _, d := range machineDays {
		bySource[d.Day+" "+d.Provider+" "+d.Source] += d.TotalTokens()
	}
	if want := map[string]int64{
		"2026-12-10 claude rollup":  100,
		"2026-12-10 claude ccusage": 999,
		"2026-12-11 claude rollup":  600, "2026-12-11 codex rollup": 500,
	}; !maps.Equal(bySource, want) {
		t.Errorf("machine days = %v, want %v", bySource, want)
	}

	minutes, err := f.StatsMinutes(f.ctx, store.StatsScope{MachineID: m.ID}, day1, day2+time.Hour.Milliseconds(), store.StepHour)
	if err != nil {
		t.Fatal(err)
	}
	if sumTokens(minutes) != 100+200+400+500 || minutes[0].T != day1 {
		t.Errorf("machine minutes = %+v", minutes)
	}
	minutes, _ = f.StatsMinutes(f.ctx, store.StatsScope{ProjectID: "ignored", ProjectSlug: "demo"}, day1, day2+time.Hour.Milliseconds(), 15*store.StepMinute)
	if sumTokens(minutes) != 600 {
		t.Errorf("project minutes = %d tokens, want 600", sumTokens(minutes))
	}

	// The next run rewrites the day from all of its minutes.
	f.statMinute(t, m.ID, store.ProviderClaude, "demo", day2+120_000, 1, nil)
	f.clock.Advance(time.Hour)
	if _, err := f.RollupUsageDaily(f.ctx); err != nil {
		t.Fatal(err)
	}
	days, _ = f.StatsProjectDays(f.ctx, "demo", "2026-12-11", "2026-12-12")
	if sumTokens(days) != 510 {
		t.Errorf("after the second run = %d tokens, want 510", sumTokens(days))
	}
}

// A failed expiring-day upsert leaves its slots and retention cursor unchanged.
func TestExpiringSlotRepairRollsBackRefusedUpsert(t *testing.T) {
	f := beforeUsageSlots(t)
	f.zone(t, "Europe/Paris")
	at := store.DayStart(t0.AddDate(0, 0, -29), "UTC")
	if err := f.RawExec(f.ctx, `INSERT INTO usage_minute(machine_id,provider,model,minute_at,input_tokens) VALUES('alpha','claude','example',$1,10)`, at); err != nil {
		t.Fatal(err)
	}
	if err := f.Migrate(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.clock.Set(t0.AddDate(0, 0, 2))
	url := f.DatabaseURL()
	if storetest.Backend() == "sqlite" {
		rawExec(t, url, `CREATE TRIGGER refuse BEFORE INSERT ON usage_slot BEGIN SELECT RAISE(ABORT,'refused'); END`)
	} else {
		rawExec(t, url, `CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$`)
		rawExec(t, url, `CREATE TRIGGER refuse BEFORE INSERT ON usage_slot FOR EACH ROW EXECUTE FUNCTION refuse()`)
	}
	if _, err := f.RollupUsageDaily(f.ctx); err == nil {
		t.Fatal("expiring-day repair accepted a refused slot")
	}
	rows, err := f.ListUsageDaily(f.ctx, store.UsageDailyFilter{Source: store.SourceRollup})
	if err != nil || len(rows) != 1 || rows[0].InputTokens != 10 {
		t.Fatalf("failed repair changed slots: %v,%v", rows, err)
	}
	var rolled int64
	if err := f.RawQueryRow(f.ctx, "SELECT rolled_at FROM usage_slot_cutover WHERE id=1").Scan(&rolled); err != nil || rolled != t0.UnixMilli() {
		t.Fatalf("failed repair advanced cursor: %d,%v", rolled, err)
	}
}

// Days of 23 and 25 hours: the rollup groups a minute into its day of the zone.
func TestTheProjectRollupKeepsDaylightSavingDays(t *testing.T) {
	f := newFixture(t)
	f.zone(t, "Europe/Paris")
	paris, _ := time.LoadLocation("Europe/Paris")
	m := f.machine(t, "alpha")
	for _, at := range []time.Time{
		time.Date(2026, 3, 29, 0, 30, 0, 0, paris), time.Date(2026, 3, 29, 23, 30, 0, 0, paris), // 23 hours
		time.Date(2026, 10, 25, 0, 30, 0, 0, paris), time.Date(2026, 10, 25, 23, 30, 0, 0, paris), // 25 hours
	} {
		f.statMinute(t, m.ID, store.ProviderClaude, "demo", at.UnixMilli(), 1, nil)
	}
	if _, err := f.RollupUsageDaily(f.ctx); err != nil {
		t.Fatal(err)
	}
	days, err := f.StatsProjectDays(f.ctx, "demo", "2026-01-01", "2027-01-01")
	if err != nil {
		t.Fatal(err)
	}
	if len(days) != 2 || days[0].Day != "2026-03-29" || days[0].TotalTokens() != 20 || days[1].Day != "2026-10-25" || days[1].TotalTokens() != 20 {
		t.Fatalf("days = %+v", days)
	}
}

// RolledThrough is 0 with no rollup row, the run's midnight after a run, and after a restart the midnight of the
// newest stored run, read once: the next calls answer from memory.
func TestRolledThrough(t *testing.T) {
	f := newFixture(t)
	f.zone(t, "Europe/Paris")
	m := f.machine(t, "alpha")
	if at, err := f.RolledThrough(f.ctx); err != nil || at != 0 {
		t.Fatalf("with no rollup = %d, %v", at, err)
	}
	f.statMinute(t, m.ID, store.ProviderClaude, "demo", f.ms(), 10, nil)
	if _, err := f.RollupUsageDaily(f.ctx); err != nil {
		t.Fatal(err)
	}
	midnight := store.DayStart(f.clock.Now(), "Europe/Paris")
	if at, _ := f.RolledThrough(f.ctx); at != midnight {
		t.Fatalf("after a run = %d, want %d", at, midnight)
	}

	// A restart: another store on the same database reads it from the stored rows once.
	restarted, err := store.Open(context.Background(), f.DatabaseURL(), store.WithClock(f.clock.Now), store.WithMaxConns(2),
		store.WithoutFileLock()) // the fixture's store stays open in this process
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if at, err := restarted.RolledThrough(f.ctx); err != nil || at != midnight {
		t.Fatalf("after a restart = %d, %v, want %d", at, err, midnight)
	}
	rawExec(t, f.DatabaseURL(), "DELETE FROM usage_daily")
	if at, _ := restarted.RolledThrough(f.ctx); at != midnight {
		t.Fatalf("the second call read the database again: %d", at)
	}
	// A run that writes nothing leaves it.
	if _, err := f.RollupUsageDaily(f.ctx); err != nil {
		t.Fatal(err)
	}
}

// A1 and Q1 read a project's approvals and owner requests of the range; H1 lists the schedules the archive of the
// project would pause, and H2 counts their runs of the range.
func TestStatsApprovalsRequestsAndSchedules(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p := f.project(t, "demo")
	other := f.project(t, "else")
	lane := f.started(t, m.ID, p.ID, 101)
	otherLane := f.started(t, m.ID, other.ID, 102)
	url := f.DatabaseURL()
	now := f.ms()
	from, to := now-time.Hour.Milliseconds(), now+time.Hour.Milliseconds()

	approval := func(id, project, state string, created int64, decided *int64) {
		rawExec(t, url, `INSERT INTO approvals (id, project_id, kind, launch_id, request, state, decided_at, created_at, expires_at)
			VALUES ($1, $2, 'launch', $1, '{}', $3, $4, $5::bigint, $5::bigint + 7200000)`, id, project, state, decided, created)
	}
	approval("a1", p.ID, "approved", now, new(now+60_000))
	approval("a2", p.ID, "denied", now, new(now+180_000))
	approval("a3", p.ID, "pending", now, nil)
	approval("a4", p.ID, "approved", from-1, new(now)) // before the range
	approval("a5", other.ID, "approved", now, new(now))
	approvals, err := f.StatsApprovals(f.ctx, p.ID, from, to)
	if err != nil || len(approvals) != 3 {
		t.Fatalf("approvals = %+v, %v", approvals, err)
	}

	request := func(id, project, state string, answeredBy *string, escalated bool, closed *int64) {
		var esc *int64
		if escalated {
			esc = new(now)
		}
		rawExec(t, url, `INSERT INTO owner_requests (id, asker_lane_id, asker_generation, project_id, kind, question, options, state,
			answered_by, escalated_at, created_at, expires_at, closed_at, updated_at)
			VALUES ($1, $2, 1, $3, 'decision', 'q', '[]', $4, $5, $6, $7::bigint, $7::bigint + 3600000, $8, $7::bigint)`,
			id, lane.LaneID, project, state, answeredBy, esc, now, closed)
	}
	request("r1", p.ID, "answered", new("owner"), true, new(now+600_000))
	request("r2", p.ID, "answered", new(lane.LaneID), false, new(now+60_000))
	request("r3", other.ID, "answered", new("owner"), false, new(now))
	requests, err := f.StatsRequests(f.ctx, p.ID, from, to)
	if err != nil || len(requests) != 2 || !requests[0].Escalated && !requests[1].Escalated {
		t.Fatalf("requests = %+v, %v", requests, err)
	}

	schedule := func(id, name string, action map[string]any) {
		raw, _ := json.Marshal(action)
		rawExec(t, url, `INSERT INTO schedules (id, name, cron, action, created_at, updated_at) VALUES ($1, $2, '0 3 * * *', $3, 1, 1)`,
			id, name, string(raw))
	}
	schedule("s1", "nightly", map[string]any{"kind": "launch", "project": p.ID, "machine": m.ID})
	schedule("s2", "again", map[string]any{"kind": "resume", "lane_id": lane.LaneID})
	schedule("s3", "ping", map[string]any{"kind": "send", "to": lane.LaneID})
	schedule("s4", "theirs", map[string]any{"kind": "launch", "project": other.ID})
	schedule("s5", "theirs-resume", map[string]any{"kind": "resume", "lane_id": otherLane.LaneID})
	schedules, err := f.StatsSchedules(f.ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range schedules {
		names = append(names, s.Name+":"+s.Kind)
	}
	if want := []string{"again:resume", "nightly:launch"}; !slices.Equal(names, want) {
		t.Fatalf("schedules = %v, want %v", names, want)
	}

	run := func(id, schedule, outcome, reason string, fired int64) {
		rawExec(t, url, `INSERT INTO schedule_runs (id, schedule_id, trigger, due_at, fired_at, outcome, reason)
			VALUES ($1, $2, 'schedule', $3, $3, $4, nullif($5, ''))`, id, schedule, fired, outcome, reason)
	}
	run("x1", "s1", "done", "", now)
	run("x2", "s1", "skipped", "limit_reached", now+1)
	run("x3", "s1", "done", "", from-1) // before the range
	run("x4", "s4", "done", "", now)
	runs, err := f.StatsScheduleRuns(f.ctx, []string{"s1", "s2"}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, r := range runs {
		got[r.ScheduleID+" "+r.Outcome+" "+r.Reason] = r.Count
	}
	if want := map[string]int{"s1 done ": 1, "s1 skipped limit_reached": 1}; !maps.Equal(got, want) {
		t.Fatalf("runs = %v, want %v", got, want)
	}
	if runs, err := f.StatsScheduleRuns(f.ctx, nil, from, to); err != nil || runs != nil {
		t.Fatalf("no schedule = %v, %v", runs, err)
	}
}

// Migration 0017 applies to a database at 0016, creates usage_daily_project empty, and the first rollup after it
// fills the days the minute table holds.
func TestMigrate0017CreatesTheProjectDays(t *testing.T) {
	storetest.RequirePostgres(t, "it checks Postgres migration 0017")
	s := storetest.OpenUnmigrated(t, store.WithClock(func() time.Time { return time.UnixMilli(120000) }))
	ctx := context.Background()
	migrateTo(t, s, 16, "schedules")
	url := s.DatabaseURL()
	rawExec(t, url, `INSERT INTO usage_minute (machine_id, provider, minute_at, project_id, input_tokens) VALUES ('m', 'claude', 60000, 'demo', 5)`)
	migrateTo(t, s, 17, "usage_daily_project")
	var n int
	if err := connect(t, url).QueryRow(ctx, "SELECT count(*) FROM usage_daily_project").Scan(&n); err != nil || n != 0 {
		t.Fatalf("rows after the migration = %d, %v", n, err)
	}
	if err := s.SetSetting(ctx, store.SettingTimeZone, "UTC", owner); err != nil {
		t.Fatal(err)
	}
	// The current store API requires the complete schema after checking the historical migration.
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RollupUsageDaily(ctx); err != nil {
		t.Fatal(err)
	}
	if days, err := s.StatsProjectDays(ctx, "demo", "1970-01-01", "1970-01-02"); err != nil || sumTokens(days) != 5 {
		t.Fatalf("days after the first rollup = %+v, %v", days, err)
	}
}

// explain returns the plan of a query.
func explain(t *testing.T, url, sql string, seqscan bool, args ...any) string {
	t.Helper()
	c := connect(t, url)
	if !seqscan {
		if _, err := c.Exec(context.Background(), "SET enable_seqscan = off"); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := c.Query(context.Background(), "EXPLAIN "+sql, args...)
	if err != nil {
		t.Fatalf("explain: %v\n%s", err, sql)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(line + "\n")
	}
	return plan.String()
}
