package store_test

import (
	"context"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// Phase B wrote the store's DISTINCT ON and LATERAL queries in forms SQLite also takes: window functions and
// correlated subqueries (data-model.md, Storage). On a database shaped like a year of a console's rows, each new form
// runs on Postgres in no more than twice the time of the old one, plus a millisecond, and the queries of a few lanes
// still read their lanes' rows by index. SessionsWithUsage, which reads all of session_usage, keeps
// DISTINCT ON on Postgres, where the window form took half as long again; its check compares the same text.
func TestThePortableQueriesCostWhatTheOldOnesDid(t *testing.T) {
	storetest.RequirePostgres(t, "it reads Postgres's query plans")
	f := newFixture(t)
	seedFleet(t, f)
	url := f.DatabaseURL()
	now := f.ms()
	// 20,000 lanes with two generations of five snapshots each, and a reading a minute of two windows on four
	// machines for a week.
	seedExec(t, url, `INSERT INTO session_usage (lane_id, generation, taken_at, provider, machine_id, project_id, input_tokens,
  output_tokens, context_tokens, context_used_tokens, context_window_tokens, context_pct, source)
SELECT s.lane_id, g, $1::bigint - s.n * 1728000 + g * 60000 + k * 1000, 'claude', s.machine_id, s.project_id, k * 100, k * 10,
  k * 1000, k * 1000, 200000, k, 'transcript'
FROM (SELECT lane_id, machine_id, project_id, substr(lane_id, 2)::bigint AS n FROM sessions WHERE lane_id LIKE 'L%') s,
  generate_series(1, 2) g, generate_series(1, 5) k`, now)
	rawExec(t, url, `INSERT INTO provider_windows (provider, window_name, observed_at, machine_id, used_pct, source)
SELECT 'claude', w, $1::bigint - k * 60000, m.id, (k % 100)::numeric, 'statusline'
FROM machines m, unnest(ARRAY['five_hour', 'weekly']) w, generate_series(1, 10080) k`, now)
	rawExec(t, url, `ANALYZE`)

	var mu sync.Mutex
	var captured []struct {
		sql  string
		args []any
	}
	s, err := store.Open(f.ctx, url, store.WithQueryHook(func(_ context.Context, sql string, args []any) {
		mu.Lock()
		defer mu.Unlock()
		captured = append(captured, struct {
			sql  string
			args []any
		}{sql, args})
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	last := func() (string, []any) {
		mu.Lock()
		defer mu.Unlock()
		c := captured[len(captured)-1]
		captured = nil
		return c.sql, c.args
	}
	lanes := []string{}
	for i := 1; i <= 50; i++ {
		lanes = append(lanes, "L"+strconv.Itoa(i*37))
	}

	checks := []struct {
		name  string
		run   func() error
		old   func(newSQL string) string
		index string // an index the new form must read, if any
	}{
		{"LatestContextUse", func() error { _, err := s.LatestContextUse(f.ctx, lanes); return err },
			func(string) string {
				return `SELECT DISTINCT ON (lane_id) lane_id, context_used_tokens, context_window_tokens, context_pct
FROM session_usage WHERE lane_id = ANY($1::text[]) ORDER BY lane_id, generation DESC, taken_at DESC`
			}, "session_usage_pkey"},
		{"LatestProviderWindows", func() error { _, err := s.LatestProviderWindows(f.ctx); return err },
			func(string) string {
				return `SELECT DISTINCT ON (provider, window_name, machine_id) provider, window_name, observed_at, machine_id,
  used_pct, resets_at, window_minutes, plan_type, source
FROM provider_windows ORDER BY provider, window_name, machine_id, observed_at DESC`
			}, ""},

		{"SessionsWithUsage", func() error {
			_, err := s.SessionsWithUsage(f.ctx, store.SessionUsageFilter{Limit: 50})
			return err
		}, oldLatest, ""},
		{"SessionUsageByGeneration", func() error { _, err := s.SessionUsageByGeneration(f.ctx, "L37"); return err },
			func(newSQL string) string {
				cols := regexp.MustCompile(`(?s)^\s*SELECT (.*?) FROM \(`).FindStringSubmatch(newSQL)[1]
				return `SELECT DISTINCT ON (generation) ` + cols + ` FROM session_usage WHERE lane_id = $1
ORDER BY generation, taken_at DESC`
			}, "session_usage_pkey"},
		{"LaunchFailures", func() error { _, err := s.LaunchFailures(f.ctx, lanes); return err },
			func(string) string {
				return `SELECT s.lane_id, f.code, f.detail, f.occurred_at FROM sessions s
CROSS JOIN LATERAL (
  SELECT coalesce(e.data->>'code', '') AS code, coalesce(e.data->>'detail', '') AS detail,
    coalesce(e.occurred_at, e.recorded_at) AS occurred_at
  FROM events e
  WHERE e.subject_kind = 'session' AND e.subject_id = s.lane_id AND e.type = 'session.launch_failed'
    AND e.data->>'launch_id' = s.launch_id
  ORDER BY e.rev DESC LIMIT 1
) f
WHERE s.lane_id = ANY($1)`
			}, "events_subject"},
		{"InboxResolutions", func() error { _, err := s.InboxResolutions(f.ctx, lanes); return err },
			func(string) string {
				return `SELECT m.id, c.type FROM unnest($1::text[]) AS m(id)
CROSS JOIN LATERAL (
  SELECT e.type FROM events e
  WHERE e.subject_kind = 'message' AND e.subject_id = m.id AND e.type IN ('message.marked_answered', 'message.dismissed')
  ORDER BY e.rev DESC LIMIT 1
) c`
			}, "events_subject"},
	}
	for _, c := range checks {
		if err := c.run(); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		sql, args := last()
		oldSQL := c.old(sql)
		newMs, oldMs, newPlan := pairedExecutionTimes(t, url, sql, oldSQL, args)
		t.Logf("%s: %.2fms, was %.2fms", c.name, newMs, oldMs)
		if newMs > 2*oldMs+1 {
			t.Errorf("%s takes %.2fms, the old form %.2fms:\n%s", c.name, newMs, oldMs, newPlan)
		}
		if c.index != "" && !strings.Contains(newPlan, c.index) {
			t.Errorf("%s does not read %s:\n%s", c.name, c.index, newPlan)
		}
	}
}

// oldLatest turns the latest CTE of the window form back into the DISTINCT ON it replaced.
func oldLatest(newSQL string) string {
	windows := regexp.MustCompile(`(?s)(latest|before) AS \(\n.*?\) [xy] WHERE rn = 1\)`)
	old := windows.ReplaceAllStringFunc(newSQL, func(m string) string {
		name := strings.SplitN(m, " ", 2)[0]
		where := ""
		if name == "before" {
			where = " WHERE taken_at < $1"
		}
		return name + ` AS (
  SELECT DISTINCT ON (lane_id, generation) * FROM session_usage` + where + ` ORDER BY lane_id, generation, taken_at DESC)`
	})
	return strings.Replace(old, "max(CASE WHEN gen_rank = 1 THEN context_tokens END)",
		"(array_agg(context_tokens ORDER BY generation DESC))[1]", 1)
}

var executionTimeLine = regexp.MustCompile(`Execution Time: ([0-9.]+) ms`)

// pairedExecutionTimes alternates query order and compares the median of three paired
// budget ratios. Adjacent samples see comparable load; one preempted run does not
// compare an overloaded query with a later idle baseline. The budget stays twice
// the baseline plus one millisecond.
func pairedExecutionTimes(t *testing.T, url, sql, oldSQL string, args []any) (float64, float64, string) {
	t.Helper()
	type sample struct {
		current, baseline float64
		plan              string
	}
	samples := make([]sample, 3)
	for i := range samples {
		if i%2 == 0 {
			samples[i].current, samples[i].plan = executionTime(t, url, sql, args)
			samples[i].baseline, _ = executionTime(t, url, oldSQL, args)
		} else {
			samples[i].baseline, _ = executionTime(t, url, oldSQL, args)
			samples[i].current, samples[i].plan = executionTime(t, url, sql, args)
		}
	}
	sort.Slice(samples, func(i, j int) bool {
		return samples[i].current/(2*samples[i].baseline+1) < samples[j].current/(2*samples[j].baseline+1)
	})
	median := samples[len(samples)/2]
	return median.current, median.baseline, median.plan
}

// executionTime measures one EXPLAIN ANALYZE run.
func executionTime(t *testing.T, url, sql string, args []any) (float64, string) {
	t.Helper()
	c := connect(t, url)
	rows, err := c.Query(context.Background(), "EXPLAIN ANALYZE "+sql, args...)
	if err != nil {
		t.Fatalf("explain: %v\n%s", err, sql)
	}
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(line + "\n")
	}
	rows.Close()
	m := executionTimeLine.FindStringSubmatch(plan.String())
	if m == nil {
		t.Fatalf("no execution time in:\n%s", plan.String())
	}
	millis, _ := strconv.ParseFloat(m[1], 64)
	return millis, plan.String()
}

// Slot reads must return SQL aggregates, not scan retained history into Go.
// Compare complete call latency with the server work that call performs: the
// generous allowance covers race instrumentation and loaded stress CPUs, but
// still catches the reviewed 0.65–3 second row-scanning regression.
func TestUsageSlotReadsAggregateWithBoundedPlansAndLatency(t *testing.T) {
	storetest.RequirePostgres(t, "it measures Postgres query plans and latency")
	for _, count := range []int{165000, 1000000} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			f := newFixture(t)
			f.zone(t, "UTC")
			now := f.ms() / 60000 * 60000
			seed := connect(t, f.DatabaseURL())
			execSeed := func(sql string, args ...any) {
				t.Helper()
				if _, err := seed.Exec(f.ctx, sql, args...); err != nil {
					t.Fatal(err)
				}
			}
			execSeed(`INSERT INTO usage_minute(machine_id,provider,provider_session_id,model,project_id,minute_at,input_tokens)
SELECT 'alpha-'||(i%4),'claude','example-'||(i%$3::bigint),'example','example-'||((i%4)%3),
 $1::bigint-(i*46080/$2::bigint)*60000,10 FROM generate_series(1::bigint,$2::bigint) i`, now, count, map[bool]int{true: 8, false: 32}[count == 165000])
			execSeed(`INSERT INTO usage_slot(machine_id,provider,provider_session_id,model,project_id,slot_at,from_ms,to_ms,input_tokens,updated_at)
SELECT machine_id,provider,provider_session_id,model,project_id,(minute_at/900000)*900000,
 (minute_at/900000)*900000,(minute_at/900000)*900000+900000,sum(input_tokens),$1
FROM usage_minute GROUP BY 1,2,3,4,5,6,7,8`, now)
			execSeed(`ANALYZE`)
			type statement struct {
				sql  string
				args []any
			}
			var captured []statement
			var globalLocks int
			s, err := store.Open(f.ctx, f.DatabaseURL(), store.WithClock(f.clock.Now), store.WithQueryHook(func(_ context.Context, sql string, args []any) {
				if strings.Contains(sql, "pg_advisory_xact_lock(hashtextextended") {
					globalLocks++
				}
				if strings.Contains(sql, "usage_slot") && strings.HasPrefix(sql, "WITH day_bounds") || strings.Contains(sql, "FROM usage_slot WHERE slot_at") {
					captured = append(captured, statement{sql, append([]any(nil), args...)})
				}
			}))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			from := time.UnixMilli(now).UTC().AddDate(0, 0, -30).Format(time.DateOnly)
			to := time.UnixMilli(now).UTC().AddDate(0, 0, 1).Format(time.DateOnly)
			checks := []struct {
				name  string
				run   func() error
				index string
			}{
				{"ListUsageDaily", func() error {
					_, e := s.ListUsageDaily(f.ctx, store.UsageDailyFilter{FromDay: from, ToDay: to})
					return e
				}, "usage_slot_time"},
				{"ListUsageDaily all", func() error { _, e := s.ListUsageDaily(f.ctx, store.UsageDailyFilter{}); return e }, "usage_slot_time"},
				{"StatsMachineDays", func() error { _, e := s.StatsMachineDays(f.ctx, "alpha-0", from, to); return e }, "usage_slot_machine"},
				{"StatsProjectDays", func() error { _, e := s.StatsProjectDays(f.ctx, "example-0", from, to); return e }, "usage_slot_project"},
				{"SubscriptionUsage", func() error {
					_, e := s.SubscriptionUsage(f.ctx, store.SeriesQuery{From: now - 86400000, To: now + 1, StepMs: store.StepSlot})
					return e
				}, "usage_slot_time"},
				{"UsageToday", func() error { _, e := s.UsageToday(f.ctx, store.DayStart(f.clock.Now(), "UTC")); return e }, "usage_slot_time"},
			}
			for _, c := range checks {
				times := []float64{}
				for range 3 {
					captured = nil
					began := time.Now()
					if err := c.run(); err != nil {
						t.Fatal(err)
					}
					times = append(times, float64(time.Since(began))/float64(time.Millisecond))
				}
				sort.Float64s(times)
				if len(captured) == 0 {
					t.Fatalf("%s captured no slot aggregate", c.name)
				}
				server := 0.0
				for _, query := range captured {
					elapsedMillis, plan := executionTime(t, f.DatabaseURL(), query.sql, query.args)
					server += elapsedMillis
					if !strings.Contains(plan, c.index) {
						t.Errorf("%s missing %s:\n%s", c.name, c.index, plan)
					}
					if strings.Contains(plan, "Seq Scan on usage_slot ") {
						t.Errorf("%s scans retained slots:\n%s", c.name, plan)
					}
					if !strings.Contains(query.sql, "sum(") {
						t.Errorf("%s does not aggregate slots in SQL", c.name)
					}
				}
				budget := 100 + 4*server
				t.Logf("%d minute rows %s: %.2fms (server %.2fms, budget %.2fms)", count, c.name, times[1], server, budget)
				if times[1] > budget {
					t.Errorf("%s scans or processes too much in Go: %.2fms > %.2fms", c.name, times[1], budget)
				}
			}
			// A 32-day fixture includes the complete UTC day crossing retention today.
			cutoff, _ := store.UsageMinuteCutoff(f.clock.Now(), "UTC")
			execSeed(`INSERT INTO usage_slot_cutover(id,time_zone,cutover_at,legacy_days,rolled_at) VALUES(1,'UTC',$1,0,$2)`, cutoff-2*86400000, now-86400000)
			execSeed("UPDATE usage_slot SET updated_at=7 WHERE slot_at >= $1", cutoff)
			repairs := []float64{}
			for range 3 {
				execSeed("UPDATE usage_slot_cutover SET rolled_at=$1", now-86400000)
				globalLocks = 0
				began := time.Now()
				n, err := s.RollupUsageDaily(f.ctx)
				repairs = append(repairs, float64(time.Since(began))/float64(time.Millisecond))
				if err != nil || n == 0 {
					t.Fatalf("retention repair rows=%d: %v", n, err)
				}
				if globalLocks != 0 {
					t.Fatal("retention takes global events lock")
				}
			}
			sort.Float64s(repairs)
			t.Logf("%d minute rows nightly expiring-day repair: %.2fms", count, repairs[1])
			var touched int
			if err := seed.QueryRow(f.ctx, "SELECT count(*) FROM usage_slot WHERE slot_at >= $1 AND updated_at<>7", cutoff).Scan(&touched); err != nil || touched != 0 {
				t.Fatalf("retention rewrote %d current slots: %v", touched, err)
			}

		})
	}
}
