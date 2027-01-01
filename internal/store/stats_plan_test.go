package store_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// seedFleet fills the tables the stats panels read with rows shaped like the specs' assumptions (metrics.md,
// "Queries"): four machines and three projects, 20,000 sessions ended over 400 days, a generation each, 120,000
// events of which few are launch failures and machine events, a month of usage minutes, 400 days of daily rows,
// thousands of approvals and owner requests, and 20 schedules with their runs. Then it analyzes them, so the
// planner sees what a console of a year sees.
func seedFleet(t *testing.T, f *fixture) (machine, project, slug string) {
	t.Helper()
	f.zone(t, "UTC")
	fleet := []store.Machine{f.machine(t, "h1"), f.machine(t, "h2"), f.machine(t, "h3"), f.machine(t, "h4")}
	ps := []store.Project{f.project(t, "p1"), f.project(t, "p2"), f.project(t, "p3")}
	url := f.DatabaseURL()
	now := f.ms()
	for _, table := range []string{"usage_slot", "sessions", "session_generations", "events", "usage_minute", "usage_daily", "usage_daily_project",
		"approvals", "owner_requests", "schedules", "schedule_runs"} {
		seedExec(t, url, `ALTER TABLE `+table+` SET (autovacuum_enabled = false)`)
	}
	machines := "ARRAY['" + fleet[0].ID + "','" + fleet[1].ID + "','" + fleet[2].ID + "','" + fleet[3].ID + "']"
	projects := "ARRAY['" + ps[0].ID + "','" + ps[1].ID + "','" + ps[2].ID + "']"
	slugs := "ARRAY['p1','p2','p3']"
	seedExec(t, url, `INSERT INTO sessions (lane_id, machine_id, project_id, provider, kind, role, state, state_at, handle, handle_set_at,
  started_at, ended_at, end_reason, created_at, updated_at)
SELECT 'L' || i, (`+machines+`)[1 + i % 4], (`+projects+`)[1 + i % 3], 'claude',
  CASE WHEN i % 5 = 0 THEN 'observed' ELSE 'managed' END, 'worker', 'ended', $1::bigint - i * 1728000,
  'h-' || i, 1, $1::bigint - i * 1728000 - 3600000, $1::bigint - i * 1728000, 'exited', $1::bigint - i * 1728000 - 3600000, 1
FROM generate_series(1::bigint, 20000) i`, now)
	seedExec(t, url, `INSERT INTO session_generations (lane_id, generation, start_reason, started_at, ended_at, end_reason)
SELECT 'L' || i, 1, CASE WHEN i % 5 = 0 THEN 'discovered' ELSE 'initial' END, $1::bigint - i * 1728000 - 3600000, $1::bigint - i * 1728000, 'exited'
FROM generate_series(1::bigint, 20000) i`, now)
	seedExec(t, url, `INSERT INTO events (id, type, actor_kind, actor_id, subject_kind, subject_id, data, recorded_at)
SELECT 'E' || lpad(i::text, 25, '0'),
  CASE WHEN i % 1000 = 0 THEN 'session.launch_failed' ELSE 'session.state_changed' END,
  'system', 'console', 'session', 'L' || (1 + i % 20000), '{"code":"cli_missing"}', $1::bigint - (120000 - i) * 129600::bigint
FROM generate_series(1::bigint, 120000) i`, now)
	seedExec(t, url, `INSERT INTO events (id, type, actor_kind, actor_id, subject_kind, subject_id, recorded_at)
SELECT 'M' || lpad(i::text, 25, '0'), (ARRAY['machine.unreachable','machine.reachable','machine.session_opened'])[1 + i % 3],
  'system', 'console', 'machine', (`+machines+`)[1 + i % 4], $1::bigint - (2400 - i) * 6480000
FROM generate_series(1::bigint, 2400) i`, now)
	seedExec(t, url, `INSERT INTO usage_minute (machine_id, provider, provider_session_id, model, minute_at, project_id, input_tokens)
SELECT (`+machines+`)[1 + i % 4], 'claude', 's' || (i % 7), 'opus', ($1::bigint / 60000 - i / 3) * 60000, (`+slugs+`)[1 + i % 3], 10
FROM generate_series(1::bigint, 129600) i ON CONFLICT DO NOTHING`, now)
	seedExec(t, url, `INSERT INTO usage_daily (machine_id, provider, day, model, source, input_tokens, updated_at)
SELECT m, p, current_date - d::int, mo, 'rollup', 10, 1
FROM unnest(`+machines+`) m, unnest(ARRAY['claude','codex']) p, generate_series(1::bigint, 400) d, unnest(ARRAY['opus','sonnet','haiku']) mo`)
	seedExec(t, url, `INSERT INTO usage_daily_project (project, day, machine_id, provider, input_tokens, updated_at)
SELECT s, current_date - d::int, m, p, 10, 1
FROM unnest(`+slugs+`) s, unnest(`+machines+`) m, unnest(ARRAY['claude','codex']) p, generate_series(1::bigint, 400) d`)
	seedExec(t, url, `INSERT INTO approvals (id, project_id, kind, launch_id, request, state, decided_at, created_at, expires_at)
SELECT 'A' || i, (`+projects+`)[1 + i % 3], 'launch', 'A' || i, '{}', 'approved', $1::bigint - i * 5184000, $1::bigint - i * 5184000 - 60000, $1::bigint
FROM generate_series(1::bigint, 3000) i`, now)
	seedExec(t, url, `INSERT INTO owner_requests (id, asker_lane_id, asker_generation, project_id, kind, question, options, state, answered_by,
  created_at, expires_at, closed_at, updated_at)
SELECT 'R' || i, 'L' || i, 1, (`+projects+`)[1 + i % 3], 'decision', 'q', '[]', 'answered', 'owner',
  $1::bigint - i * 5184000 - 60000, $1::bigint, $1::bigint - i * 5184000, 1
FROM generate_series(1::bigint, 3000) i`, now)
	seedExec(t, url, `INSERT INTO schedules (id, name, cron, action, created_at, updated_at)
SELECT 'S' || i, 'schedule-' || i, '0 3 * * *', jsonb_build_object('kind', 'launch', 'project', (`+projects+`)[1 + i % 3]), 1, 1
FROM generate_series(1::bigint, 20) i`)
	seedExec(t, url, `INSERT INTO schedule_runs (id, schedule_id, trigger, due_at, fired_at, outcome)
SELECT 'X' || s || '-' || i, 'S' || s, 'schedule', $1::bigint - i * 3600000, $1::bigint - i * 3600000, 'done'
FROM generate_series(1::bigint, 20) s, generate_series(1::bigint, 1000) i`, now)
	// This fixture bypasses ingestion; mirror its minute rows into retained slots.
	seedExec(t, url, `INSERT INTO usage_slot(machine_id,provider,provider_session_id,model,project_id,slot_at,from_ms,to_ms,input_tokens,updated_at)
 SELECT machine_id,provider,provider_session_id,model,coalesce(project_id,''),(minute_at/900000)*900000,
 (minute_at/900000)*900000,(minute_at/900000)*900000+900000,sum(input_tokens),$1
 FROM usage_minute GROUP BY 1,2,3,4,5,6,7,8`, now)
	// The planner's estimates must be those of the rows, not of a sample. ANALYZE reads 300 rows per point of the
	// statistics target (30,000 by default), and events holds 122,400: a sample could leave the four machines'
	// subject_id (600 events each) out of the most common values and estimate a dozen rows, and R2 then took a
	// bitmap plan. A target whose sample exceeds every seeded table reads them whole, so the statistics are exact
	// and the plans the same on every run; autovacuum is kept off them so it cannot sample them again.
	if _, err := seedStore(t, url).RollupUsageDaily(f.ctx); err != nil {
		t.Fatal(err)
	}
	seedExec(t, url, `SET default_statistics_target = 10000; ANALYZE`)
	return fleet[0].ID, ps[0].ID, "p1"
}

// Each query of the stats panels runs on the index metrics.md names for it, or by the sequential scan it names,
// on a database shaped like a year of a console's rows.
func TestStatsQueriesUseTheirIndexes(t *testing.T) {
	storetest.RequirePostgres(t, "it reads Postgres's query plans")
	f := newFixture(t)
	machine, project, slug := seedFleet(t, f)
	now := f.ms()
	day := 24 * time.Hour.Milliseconds()
	week, month := now-7*day, now-30*day
	minutesFrom := now - 27*time.Hour.Milliseconds()
	today := time.UnixMilli(now).UTC()
	checks := []struct {
		name string
		args []any
		want []string
	}{
		{"U1 machine", []any{machine, minutesFrom, now, int64(900_000)}, []string{"usage_slot_machine"}},
		{"U1 project", []any{slug, minutesFrom, now, int64(900_000)}, []string{"usage_slot_project"}},
		{"U3", []any{slug, today.AddDate(0, 0, -30).Format(time.DateOnly), today.Format(time.DateOnly)}, []string{"usage_daily_project_pkey"}},
		{"S1 machine", []any{machine, week, now}, []string{"sessions_ended"}},
		{"S1 project", []any{project, week, now}, []string{"sessions_ended"}},
		{"S2 machine", []any{machine, month, now}, []string{"Index Scan Backward using sessions_ended"}},
		{"S2 project", []any{project, month, now}, []string{"Index Scan Backward using sessions_ended"}},
		{"L1 machine", []any{machine, week, now, now - time.Hour.Milliseconds()}, []string{"session_generations_started"}},
		{"L1 project", []any{project, week, now, now - time.Hour.Milliseconds()}, []string{"session_generations_started"}},
		{"L2 machine", []any{machine, month, now}, []string{"events_type", "sessions_pkey"}},
		{"L2 project", []any{project, month, now}, []string{"events_type", "sessions_pkey"}},
		{"R2", []any{machine}, []string{"Index Scan Backward using events_subject"}},
		{"A1", []any{project, month, now}, []string{"Seq Scan on approvals"}},
		{"Q1", []any{project, month, now}, []string{"Seq Scan on owner_requests"}},
		{"H1", []any{project}, []string{"Seq Scan on schedules"}},
	}
	for _, c := range checks {
		plan := explain(t, f.DatabaseURL(), store.StatsSQL[c.name], true, c.args...)
		for _, want := range c.want {
			if !strings.Contains(plan, want) {
				t.Errorf("%s does not use %s:\n%s", c.name, want, plan)
			}
		}
	}
	// U2 reads the primary key of usage_daily, or the whole table while a small fleet makes one machine's share of it
	// large: a few thousand rows a year, under a millisecond either way.
	plan := explain(t, f.DatabaseURL(), store.StatsSQL["U2"], true, machine,
		today.AddDate(0, 0, -30).Format(time.DateOnly), today.Format(time.DateOnly))
	if !strings.Contains(plan, "usage_daily_pkey") && !strings.Contains(plan, "Seq Scan on usage_daily ") {
		t.Errorf("U2 reads usage_daily otherwise:\n%s", plan)
	}
	// L1 joins sessions by its primary key or by the machine's or project's index, as the planner prefers.
	for _, name := range []string{"L1 machine", "L1 project"} {
		plan := explain(t, f.DatabaseURL(), store.StatsSQL[name], true, machine, week, now, now)
		if strings.Contains(plan, "Seq Scan on sessions") {
			t.Errorf("%s scans sessions:\n%s", name, plan)
		}
	}
	plan = explain(t, f.DatabaseURL(), store.StatsSQL["H2"], true, []string{"S1", "S4"}, month, now)
	if !strings.Contains(plan, "schedule_runs_fired") && !strings.Contains(plan, "schedule_runs_schedule") {
		t.Errorf("H2 uses neither index of schedule_runs:\n%s", plan)
	}
}

// seedStore opens a store for seeding the plan fixtures, with the statement timeout off. The store sets
// StatementTimeout on every connection so that a stalled disk fails a query instead of holding its connection; a
// fixture's bulk INSERT or ANALYZE over a hundred thousand rows is not such a query, and on a loaded runner one of
// them ran past 15 s and failed the test (ledger #218, SQLSTATE 57014). One connection, so the SET holds for every
// statement run through it.
func seedStore(t *testing.T, url string) *store.Store {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(ctx, url, store.WithMaxConns(1), store.WithoutFileLock())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if err := s.RawExec(ctx, `SET statement_timeout = 0`); err != nil {
		t.Fatal(err)
	}
	return s
}

// seedExec runs one statement of a fixture's seed as rawExec does, without the statement timeout.
func seedExec(t *testing.T, url, sql string, args ...any) {
	t.Helper()
	if err := seedStore(t, url).RawExec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// The seed of the plan tests is not bound by the statement timeout that bounds the console's own queries.
func TestThePlanFixturesSeedWithoutAStatementTimeout(t *testing.T) {
	storetest.RequirePostgres(t, "it reads a Postgres setting")
	f := newFixture(t)
	var seed, console string
	if err := seedStore(t, f.DatabaseURL()).RawQueryRow(f.ctx, `SHOW statement_timeout`).Scan(&seed); err != nil {
		t.Fatal(err)
	}
	if err := f.RawQueryRow(f.ctx, `SHOW statement_timeout`).Scan(&console); err != nil {
		t.Fatal(err)
	}
	if seed != "0" || console == "0" {
		t.Errorf("statement_timeout: seed %q (want 0), console %q (want its own limit)", seed, console)
	}
}
