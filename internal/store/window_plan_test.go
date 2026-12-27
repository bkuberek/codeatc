package store_test

import (
	"context"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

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
	rawExec(t, url, `INSERT INTO session_usage (lane_id, generation, taken_at, provider, machine_id, project_id, input_tokens,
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
