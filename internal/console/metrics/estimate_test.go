package metrics_test

import (
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/metrics"
)

// The budget guard's estimate of a launch: the median spend of the project's attempts (reviews and unpriced sessions
// left out) and a window's points per dollar, both as the ledger measures them (metrics.md, "Spend per task").
func TestTheLaunchEstimateReadsTheLedger(t *testing.T) {
	r := newRig(t)
	r.join("alpha")
	p := r.newProject("example")
	day := 24 * time.Hour
	from, to := t0.Add(-7*day).UnixMilli(), t0.UnixMilli()
	if _, found, err := metrics.MedianAttemptCostUSD(r.ctx(), r.st.Queries, p.ID, from, to); err != nil || found {
		t.Fatalf("no attempt: found %v, %v", found, err)
	}
	r.exec(`INSERT INTO subscriptions (id, provider, name, created_at) VALUES ('sub-a', 'claude', 'Claude subscription 1', $1)`, t0.UnixMilli())
	for _, s := range []ledgerSession{
		{lane: "W1", handle: "example-worker-1", role: "worker", state: "ended", issue: "bd-1", started: t0.Add(-2 * day), ended: t0.Add(-2*day + time.Hour)},
		{lane: "W2", handle: "example-worker-2", role: "worker", state: "ended", issue: "bd-2", started: t0.Add(-day), ended: t0.Add(-day + time.Hour)},
		{lane: "W3", handle: "example-worker-3", role: "worker", state: "ended", issue: "bd-3", started: t0.Add(-day), ended: t0.Add(-day + time.Hour)},
		{lane: "W4", handle: "example-worker-4", role: "worker", state: "working", issue: "bd-4", started: t0.Add(-time.Hour)},
		{lane: "REV", handle: "example-reviewer-1", role: "reviewer", state: "ended", forLane: "W2", started: t0.Add(-day), ended: t0.Add(-day + time.Hour)},
		{lane: "R2", handle: "example-worker-review", role: "worker", state: "ended", issue: "bd-1", started: t0.Add(-day), ended: t0.Add(-day + time.Hour)},
	} {
		r.seedLedgerSession(p.ID, s)
	}
	r.seedUsage("W1", p.ID, t0.Add(-2*day+time.Hour), 1000, cost(1), "sub-a")
	r.seedUsage("W2", p.ID, t0.Add(-day+time.Hour), 1000, cost(4), "sub-a")
	r.seedUsage("W3", p.ID, t0.Add(-day+time.Hour), 1000, cost(2), "")
	r.seedUsage("W4", p.ID, t0.Add(-time.Hour), 1000, nil, "") // unpriced: left out
	r.seedUsage("REV", p.ID, t0.Add(-day+time.Hour), 1000, cost(50), "")
	r.seedUsage("R2", p.ID, t0.Add(-day+time.Hour), 1000, cost(50), "")
	median, found, err := metrics.MedianAttemptCostUSD(r.ctx(), r.st.Queries, p.ID, from, to)
	if err != nil || !found || median != 2 {
		t.Fatalf("median = %v, %v, %v; want 2 of $1, $2 and $4", median, found, err)
	}

	if rate, err := metrics.PointsPerUSD(r.ctx(), r.st.Queries, "sub-a", "claude", "weekly", from, to); err != nil || rate != nil {
		t.Fatalf("no readings: %v, %v", rate, err)
	}
	// The weekly window rose 10 points in one reset period while the subscription's slots took $5: 2 points a dollar.
	resets := t0.Add(3 * day).UnixMilli()
	for i, used := range []float64{10, 15, 20} {
		r.exec(`INSERT INTO provider_windows (subscription_id, provider, window_name, observed_at, machine_id, used_pct,
  resets_at, window_minutes, source) VALUES ('sub-a', 'claude', 'weekly', $1, $2, $3, $4, 10080, 'statusline')`,
			t0.Add(time.Duration(i-3)*day).UnixMilli(), r.machine.ID, used, resets)
	}
	at := t0.Add(-2*day).UnixMilli() / 900000 * 900000
	r.exec(`INSERT INTO usage_slot (machine_id, provider, provider_session_id, model, subscription_id, lane_id,
  project_id, slot_at, from_ms, to_ms, input_tokens, cost_usd, updated_at)
VALUES ($1, 'claude', 'psid-a', 'claude-opus-5-5', 'sub-a', 'W1', 'example', $2, $2, $3, 100, 5, $2)`, r.machine.ID, at, at+900000)
	rate, err := metrics.PointsPerUSD(r.ctx(), r.st.Queries, "sub-a", "claude", "weekly", from, to)
	if err != nil || rate == nil || *rate != 2 {
		t.Fatalf("rate = %v, %v; want 2", rate, err)
	}
	if other, err := metrics.PointsPerUSD(r.ctx(), r.st.Queries, "sub-b", "claude", "weekly", from, to); err != nil || other != nil {
		t.Fatalf("another subscription = %v, %v", other, err)
	}
}
