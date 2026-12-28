package metrics_test

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/metrics"
	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/journal"
	"github.com/bkuberek/codeatc/internal/daemon/usage"
	"github.com/bkuberek/codeatc/internal/otel"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func (r *rig) series(query string) metrics.SeriesResponse {
	r.t.Helper()
	var resp metrics.SeriesResponse
	r.owner.getJSON("/v1/usage/series?"+query, &resp)
	return resp
}

func sum(s metrics.Series) float64 {
	total := 0.0
	for _, p := range s.Points {
		total += p[1]
	}
	return total
}

func byKey(resp metrics.SeriesResponse) map[string]metrics.Series {
	out := map[string]metrics.Series{}
	for _, s := range resp.Series {
		out[s.Key] = s
	}
	return out
}

func approx(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

// project registers the project that the sessions' working directory belongs to, and returns the registry atcd
// receives with desired state.
func (r *rig) project() ([]protocol.ProjectRef, store.Project) {
	r.t.Helper()
	repoURL := "git@github.com:example/lab-console.git"
	p, err := r.st.CreateProject(r.ctx(), store.NewProject{Slug: "atc-tower", Name: "atc-tower",
		Repositories: []store.NewRepository{{RepoURL: repoURL}}}, ownerLogin)
	if err != nil {
		r.t.Fatal(err)
	}
	return []protocol.ProjectRef{{ID: p.ID, Slug: p.Slug, RepoURL: repoURL, CheckoutPath: checkout, DefaultBranch: "main"}}, p
}

// TestTelemetryFlowsFromOTLPJSONToTheUsageAPI is the whole path of the first layer: realistic OTLP/HTTP JSON from
// both CLIs reaches the receiver of a daemon, is redacted, labeled by joining the provider session IDs against
// discovery's records, rolled up per minute, journaled, uploaded to a real console, applied to usage_minute, and
// answered by the usage API.
func TestTelemetryFlowsFromOTLPJSONToTheUsageAPI(t *testing.T) {
	r := newRig(t)
	r.join("beta")
	registry, _ := r.project()
	claude := r.session("claude", claudeSID, 4100)
	codex := r.session("codex", codexSID, 4200)
	tm := r.newTelemetry(registry...)
	tm.sessions.rows = sessionRowsOf(claude, codex)

	tok := func(kind string, v float64) point {
		return point{"claude_code.token.usage", v, claudeAttrs(map[string]any{"type": kind})}
	}
	tm.post(otel.Metrics, r.metrics(claudeResource,
		tok("input", 1200), tok("output", 340), tok("cacheRead", 50000), tok("cacheCreation", 800),
		point{"claude_code.cost.usage", 0.0421, claudeAttrs(nil)},
		point{"claude_code.active_time.total", 7.5, claudeAttrs(map[string]any{"type": "cli"})},
		point{"claude_code.lines_of_code.count", 40, claudeAttrs(map[string]any{"type": "added"})},
		point{"claude_code.lines_of_code.count", 6, claudeAttrs(map[string]any{"type": "removed"})},
		point{"claude_code.commit.count", 1, claudeAttrs(nil)},
		point{"claude_code.code_edit_tool.decision", 3, claudeAttrs(map[string]any{"decision": "accept", "tool_name": "Edit"})},
		point{"claude_code.code_edit_tool.decision", 1, claudeAttrs(map[string]any{"decision": "reject", "tool_name": "Edit"})},
	))
	tm.post(otel.Logs, r.logs(claudeResource, "claude_code.api_request", claudeAttrs(map[string]any{"duration_ms": 1500, "prompt": "PROMPT-TEXT"})))
	tm.post(otel.Logs, r.logs(claudeResource, "claude_code.api_error", claudeAttrs(map[string]any{"status_code": "529"})))

	cattrs := map[string]any{"model": "gpt-5.3-codex", "auth_mode": "chatgpt"}
	typed := func(kind string, v float64) point {
		a := map[string]any{"token_type": kind}
		for k, x := range cattrs {
			a[k] = x
		}
		return point{"codex.turn.token_usage", v, a}
	}
	tm.post(otel.Metrics, r.metrics(codexResource,
		typed("input", 12000), typed("cached_input", 9000), typed("output", 700), typed("reasoning_output", 300),
		point{"codex.turn.cost_microusd", 25000, cattrs},
		point{"codex.tool.call", 4, map[string]any{"tool": "shell", "success": "true", "model": "gpt-5.3-codex"}},
		point{"codex.tool.call", 1, map[string]any{"tool": "shell", "success": "false", "model": "gpt-5.3-codex"}},
	))
	tm.post(otel.Logs, r.logs(codexResource, "codex.api_request", map[string]any{"conversation.id": codexSID, "model": "gpt-5.3-codex", "duration_ms": 400, "http.response.status_code": 429}))

	if got := tm.step(2 * time.Minute); got != 2 && got != 3 {
		t.Fatalf("rollups journaled = %d", got)
	}
	r.upload()

	// The rows the console stored, by their labels.
	rows, err := r.st.ListUsageMinutes(r.ctx(), store.UsageMinuteFilter{From: t0.UnixMilli() - 60_000, To: t0.UnixMilli() + 600_000})
	if err != nil || len(rows) == 0 {
		t.Fatalf("usage_minute = %+v, %v", rows, err)
	}
	for _, row := range rows {
		if row.MachineID != r.machine.ID || row.LaneID == nil || row.ProjectID == nil || *row.ProjectID != "atc-tower" {
			t.Errorf("a row lacks its labels: %+v", row)
		}
	}
	raw, _ := json.Marshal(rows)
	for _, secret := range []string{"owner@example.com", "org-1", "PROMPT-TEXT", "not-this"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("usage_minute holds %q", secret)
		}
	}

	// Tokens by provider: Codex's input is the input without its cached part.
	byProvider := byKey(r.series("metric=tokens&group=provider&range=1h"))
	if got := sum(byProvider["claude"]); got != 1200+340+50000+800 {
		t.Errorf("claude tokens = %v", got)
	}
	if got := sum(byProvider["codex"]); got != 3000+9000+700 {
		t.Errorf("codex tokens = %v", got)
	}
	if byProvider["claude"].Points[0][0] != float64(store.StepMinute*(t0.UnixMilli()/store.StepMinute)) {
		t.Errorf("the point is at %v: it belongs to the minute of the points, %v", byProvider["claude"].Points[0][0], t0.UnixMilli())
	}
	// By machine, by project, by model, and by type.
	if resp := r.series("metric=tokens&group=machine&range=1h"); len(resp.Series) != 1 || resp.Series[0].Label != "beta" {
		t.Errorf("by machine = %+v", resp.Series)
	}
	if resp := r.series("metric=tokens&group=project&range=1h"); len(resp.Series) != 1 || resp.Series[0].Key != "atc-tower" {
		t.Errorf("by project = %+v", resp.Series)
	}
	if resp := byKey(r.series("metric=tokens&group=model&range=1h")); len(resp) != 2 || sum(resp["gpt-5.3-codex"]) != 12700 {
		t.Errorf("by model = %+v", resp)
	}
	types := byKey(r.series("metric=tokens&group=type&provider=claude&range=1h"))
	if sum(types["input"]) != 1200 || sum(types["cache_read"]) != 50000 || sum(types["cache_creation"]) != 800 || sum(types["output"]) != 340 || len(types) != 4 {
		t.Errorf("by type = %+v", types)
	}
	// Filters: one provider, one machine, one project, one lane.
	if got := byKey(r.series("metric=tokens&provider=codex&range=1h")); sum(got["all"]) != 12700 {
		t.Errorf("provider filter = %+v", got)
	}
	if got := byKey(r.series("metric=tokens&machine=beta&project=atc-tower&range=1h")); sum(got["all"]) != 52340+12700 {
		t.Errorf("machine and project filter = %+v", got)
	}
	if got := byKey(r.series("metric=tokens&lane=" + claude.LaneID + "&range=1h")); sum(got["all"]) != 52340 {
		t.Errorf("lane filter = %+v", got)
	}
	if got := r.series("metric=tokens&machine=nowhere&range=1h"); len(got.Series) != 0 {
		t.Errorf("an unknown machine has series: %+v", got.Series)
	}

	// The estimate says what it is, and whose figure it is.
	cost := r.series("metric=cost&group=provider&range=1h")
	if !cost.Estimate || cost.Label != metrics.EstimateLabel || cost.Estimator == "" || cost.Unit != "usd" {
		t.Errorf("cost answer = %+v", cost)
	}
	if got := byKey(cost); !approx(sum(got["claude"]), 0.0421) || !approx(sum(got["codex"]), 0.025) {
		t.Errorf("cost by provider = %+v", got)
	}

	// The provider detail.
	if got := byKey(r.series("metric=lines_added&provider=claude&range=1h")); sum(got["all"]) != 40 {
		t.Errorf("lines added = %+v", got)
	}
	if got := byKey(r.series("metric=edit_rejected&range=1h")); sum(got["all"]) != 1 {
		t.Errorf("edit rejected = %+v", got)
	}
	if got := byKey(r.series("metric=errors_by_status&range=1h")); sum(got["529"]) != 1 || sum(got["429"]) != 1 {
		t.Errorf("errors by status = %+v", got)
	}
	if got := byKey(r.series("metric=request_ms_avg&provider=claude&range=1h")); sum(got["all"]) != 1500 {
		t.Errorf("average request duration = %+v", got)
	}
	tools := byKey(r.series("metric=tool_calls&provider=codex&group=result&range=1h"))
	if sum(tools["ok"]) != 4 || sum(tools["error"]) != 1 {
		t.Errorf("tool calls by result = %+v", tools)
	}
	if got := byKey(r.series("metric=tool_calls&provider=codex&range=1h")); sum(got["shell"]) != 5 {
		t.Errorf("tool calls by tool = %+v", got)
	}
}

func TestTheSeriesAPIRefusesWhatItCannotAnswer(t *testing.T) {
	r := newRig(t)
	for name, query := range map[string]string{
		"unknown metric":        "metric=bogus",
		"bad range":             "range=forever",
		"bad group":             "group=flavor",
		"type for cost":         "metric=cost&group=type",
		"step too small":        "range=30d&step=1m",
		"bad step":              "step=7m",
		"bad provider":          "provider=gemini",
		"detail beyond 30 days": "metric=lines_added&range=90d",
		"project beyond 30 d":   "project=atc-tower&range=90d",
		"empty":                 "from=100&to=100",
		"too long":              "range=9000d",
	} {
		if got := r.owner.get("/v1/usage/series?" + query); got.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status %d %s", name, got.StatusCode, got.Body)
		}
	}
	if got := r.newBrowser().get("/v1/usage/series"); got.StatusCode != http.StatusUnauthorized {
		t.Errorf("no session = %d", got.StatusCode)
	}
	// An empty store answers with no series, not an error.
	resp := r.series("range=24h")
	if len(resp.Series) != 0 || resp.StepMs != store.StepMinute*5 && resp.StepMs != store.StepMinute {
		t.Errorf("empty = %+v", resp)
	}
}

func (r *rig) emit(spec daemon.EventSpec) {
	r.t.Helper()
	if _, err := r.queue.Emit(r.ctx(), spec); err != nil {
		r.t.Fatal(err)
	}
}

// dropFile writes a status line drop file of the contract (metrics.md, "Claude status line drop file").
func dropFile(t *testing.T, dir string, written time.Time, fivePct, weeklyPct float64, resets time.Time) {
	t.Helper()
	body := map[string]any{
		"schema": 1, "source": "claude-statusline", "written_at": written.Unix(), "ppid": 17869, "session_id": claudeSID,
		"cwd": checkout, "version": "2.1.332", "model": map[string]any{"id": "claude-opus-5-5"},
		"rate_limits": map[string]any{
			"five_hour": map[string]any{"used_percentage": fivePct, "resets_at": resets.Unix()},
			"seven_day": map[string]any{"used_percentage": weeklyPct, "resets_at": resets.Add(48 * time.Hour).Unix()},
		},
		"cost": map[string]any{"total_cost_usd": 3.21},
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, claudeSID+".json"), marshal(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// readDrops is what the daemon does with the drop directory: read it, and journal a window event per reading.
func (r *rig) readDrops(dir string) int {
	r.t.Helper()
	scan, err := usage.ScanDropDir(dir, r.clock.Now())
	if err != nil {
		r.t.Fatal(err)
	}
	for _, reading := range scan.Windows {
		r.emit(daemon.EventSpec{Type: protocol.EventUsageWindow, At: time.UnixMilli(reading.ObservedAt), Data: reading.Window})
	}
	return len(scan.Windows)
}

func TestSubscriptionWindowsFromTheStatusLineAreFreshAgedAndExpired(t *testing.T) {
	r := newRig(t)
	r.join("gamma")
	dir := t.TempDir()
	resets := t0.Add(3 * time.Hour)

	var history []float64
	for i, pct := range []float64{10, 14, 18, 22, 26} {
		r.clock.Advance(10 * time.Minute)
		dropFile(t, dir, r.clock.Now(), pct, pct/4, resets)
		if r.readDrops(dir) != 2 {
			t.Fatalf("reading %d: the two windows were not read", i)
		}
		history = append(history, pct)
	}
	r.upload()

	var cards struct {
		Windows []metrics.WindowCard `json:"windows"`
	}
	r.owner.getJSON("/v1/usage/windows", &cards)
	if len(cards.Windows) != 2 || cards.Windows[0].WindowName != "five_hour" || cards.Windows[1].WindowName != "weekly" {
		t.Fatalf("cards = %+v", cards.Windows)
	}
	five := cards.Windows[0]
	if five.Freshness != store.WindowFresh || five.AtLeast || five.UsedPct == nil || *five.UsedPct != 26 || five.Machine != "gamma" ||
		five.Provider != "claude" || five.Source != protocol.WindowSourceStatusline || five.ResetsInMs == nil || *five.ResetsInMs <= 0 || len(five.Readings) != 1 {
		t.Errorf("five_hour = %+v", five)
	}

	// Twenty minutes with no new reading: aged, and the percentage is "at least".
	r.clock.Advance(20 * time.Minute)
	r.owner.getJSON("/v1/usage/windows", &cards)
	if aged := cards.Windows[0]; aged.Freshness != store.WindowAged || !aged.AtLeast || aged.UsedPct == nil || *aged.UsedPct != 26 || aged.AgeMs < 20*60_000 {
		t.Errorf("aged = %+v", aged)
	}
	// The reset has passed: the percentage is unknown.
	r.clock.Advance(4 * time.Hour)
	r.owner.getJSON("/v1/usage/windows", &cards)
	if expired := cards.Windows[0]; expired.Freshness != store.WindowExpired || expired.UsedPct != nil || expired.Readings[0].UsedPct != nil {
		t.Errorf("expired = %+v", expired)
	}

	// The history: readings per machine, the reset marker, and the projection at the last hour's rate. The
	// clock sits where the last reading was for this part.
	r.clock.Advance(-(4*time.Hour + 20*time.Minute))
	var h struct {
		Readings   []metrics.WindowPoint     `json:"readings"`
		Resets     []int64                   `json:"resets"`
		AgeMs      *int64                    `json:"age_ms"`
		Projection *metrics.WindowProjection `json:"projection"`
	}
	r.owner.getJSON("/v1/usage/windows/history?provider=claude&window=five_hour&range=6h", &h)
	if len(h.Readings) != len(history) || h.Readings[0].Machine != "gamma" || len(h.Resets) != 1 || h.Resets[0] != resets.UnixMilli() || h.AgeMs == nil {
		t.Fatalf("history = %+v", h)
	}
	// 4 points per 10 minutes is 24 per hour; at that rate 74 points more take 3.1 hours, which is after the reset in 2 hours 10 minutes.
	if h.Projection == nil || h.Projection.FullAt == nil || h.Projection.RatePctPerHour < 20 || h.Projection.RatePctPerHour > 30 || h.Projection.BeforeReset {
		t.Errorf("projection = %+v", h.Projection)
	}
	if got := r.owner.get("/v1/usage/windows/history?provider=gemini&window=five_hour"); got.StatusCode != http.StatusBadRequest {
		t.Errorf("a bad provider = %d", got.StatusCode)
	}
}

func TestCounterTotalsTheSessionTableAndTheSessionDetail(t *testing.T) {
	r := newRig(t)
	r.join("alpha")
	registry, project := r.project()
	_ = registry
	claude := r.session("claude", claudeSID, 4100)
	// The session belongs to the project; a cumulative counter before midnight, one after, and a new generation.
	if _, err := r.st.UpdateSession(r.ctx(), claude.LaneID, store.SessionUpdate{ProjectID: &project.ID, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	midnight := store.DayStart(t0, "Europe/Paris")
	usageAt := func(at int64, gen int, in, out int64, cost float64) {
		t.Helper()
		r.emit(daemon.EventSpec{Type: protocol.EventUsageSession, At: time.UnixMilli(at), LaneID: claude.LaneID, Generation: gen, Data: protocol.UsageSession{
			Generation: gen, Model: "claude-opus-5-5", InputTokens: in, OutputTokens: out, CacheReadTokens: in * 10, CostUSD: &cost,
			ContextTokens: ptr(in / 2), Source: protocol.UsageSourceTranscript,
		}})
	}
	usageAt(midnight-3_600_000, 1, 1000, 100, 1.0)
	usageAt(t0.UnixMilli(), 1, 1800, 180, 1.8)
	r.upload()
	if err := r.st.AddUsageMinute(r.ctx(), store.UsageMinute{MachineID: r.machine.ID, Provider: "claude", Model: "claude-opus-5-5", MinuteAt: t0.UnixMilli() / 60000 * 60000, LaneID: new(claude.LaneID), Generation: new(1), ProjectID: new("atc-tower"), InputTokens: 800, OutputTokens: 80, CacheReadTokens: 8000, CostUSD: new(0.8)}); err != nil {
		t.Fatal(err)
	}

	var overview metrics.OverviewResponse
	r.owner.getJSON("/v1/usage/overview", &overview)
	// Today is the latest counters minus the last before midnight: 800 input, 80 output, 8000 cache read.
	today := overview.Today.Total
	if today.InputTokens != 800 || today.OutputTokens != 80 || today.CacheReadTokens != 8000 || today.TotalTokens != 8880 || today.CostUSD == nil || !approx(*today.CostUSD, 0.8) {
		t.Errorf("today = %+v", today)
	}
	if overview.Zone != "Europe/Paris" || overview.DayStart != midnight || overview.Estimate != metrics.EstimateLabel {
		t.Errorf("overview = %+v", overview)
	}
	if len(overview.Today.ByProvider) != 1 || overview.Today.ByProvider[0].Key != "claude" || overview.Today.ByMachine[0].Label != "alpha" || overview.Today.ByProject[0].Key != "atc-tower" {
		t.Errorf("by dimension = %+v", overview.Today)
	}
	if overview.SessionsByState["working"] != 1 || overview.Machines.Total != 1 {
		t.Errorf("states = %+v machines = %+v", overview.SessionsByState, overview.Machines)
	}

	var list struct {
		Sessions []metrics.SessionRowView `json:"sessions"`
	}
	r.owner.getJSON("/v1/usage/sessions", &list)
	if len(list.Sessions) != 1 {
		t.Fatalf("sessions = %+v", list.Sessions)
	}
	s := list.Sessions[0]
	if s.Machine != "alpha" || s.Project != "atc-tower" || s.Provider != "claude" || s.Title != "wire up the usage views" || s.InputTokens != 1800 ||
		s.TotalTokens != 1800+180+18000 || s.ContextTokens == nil || *s.ContextTokens != 900 || s.CostUSD == nil || !approx(*s.CostUSD, 1.8) {
		t.Errorf("session row = %+v", s)
	}
	for query, want := range map[string]int{"provider=codex": 0, "provider=claude": 1, "machine=alpha": 1, "machine=other": 0, "project=atc-tower": 1, "project=unassigned": 0, "live=1": 1, "range=1h": 1} {
		var got struct {
			Sessions []metrics.SessionRowView `json:"sessions"`
		}
		r.owner.getJSON("/v1/usage/sessions?"+query, &got)
		if len(got.Sessions) != want {
			t.Errorf("sessions?%s = %d, want %d", query, len(got.Sessions), want)
		}
	}

	// The detail: generations with their counters, the state timeline, and the events without content.
	if _, _, err := r.st.SetSessionState(r.ctx(), claude.LaneID, store.StateChange{To: store.StateIdle, Source: store.StateSourceTranscript, Reason: "turn_finished", Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	var detail struct {
		Session     metrics.SessionRowView        `json:"session"`
		Generations []metrics.GenerationUsageView `json:"generations"`
		States      []metrics.StateSpan           `json:"states"`
		Events      []metrics.LaneEventView       `json:"events"`
	}
	r.owner.getJSON("/v1/usage/sessions/"+claude.LaneID, &detail)
	if detail.Session.LaneID != claude.LaneID || len(detail.Generations) != 1 || detail.Generations[0].InputTokens != 1800 || detail.Generations[0].CostUSD == nil {
		t.Errorf("detail = %+v", detail)
	}
	if len(detail.States) == 0 || detail.States[len(detail.States)-1].State != store.StateIdle || len(detail.Events) == 0 {
		t.Errorf("states = %+v events = %+v", detail.States, detail.Events)
	}
	rawEvents, _ := json.Marshal(detail.Events)
	if strings.Contains(string(rawEvents), "\"data\"") {
		t.Errorf("the lane's events carry content: %s", rawEvents)
	}
	if got := r.owner.get("/v1/usage/sessions/01KCNOSUCHLANE00000000000"); got.StatusCode != http.StatusNotFound {
		t.Errorf("an unknown lane = %d", got.StatusCode)
	}
}

func ptr[T any](v T) *T { return &v }

func report(warnings ...string) *protocol.ResourceReport {
	return &protocol.ResourceReport{
		IntervalMs: 10000, AgeMs: 100,
		Machine: protocol.MachineReport{Cores: 8, MachineLoad: protocol.MachineLoad{Load1: 1, MemoryTotalBytes: 64 << 30, MemoryAvailableBytes: 40 << 30, MemoryPressure: protocol.PressureNormal},
			Volumes: []protocol.Volume{{Path: "/home/user", Roles: []string{"home", "worktrees"}, FreeBytes: 1 << 40, TotalBytes: 2 << 40}}},
		Providers:       []protocol.ProviderInfo{{Provider: "claude", Present: true, Version: "2.1.332", SignIn: protocol.SignedIn}, {Provider: "codex", Present: true, Version: "0.177.3", SignIn: protocol.SignedIn}},
		SessionsRunning: 1, Capacity: protocol.Capacity{Available: true, Reasons: []string{}}, Warnings: warnings, ParseRejects: 3,
	}
}

func (r *rig) beat(rep *protocol.ResourceReport) {
	r.t.Helper()
	if _, err := r.client.Heartbeat(r.ctx(), protocol.HeartbeatRequest{Epoch: r.epoch, Protocol: protocol.Version, Nonce: protocol.NewULID(), EventsThrough: r.sent, Report: rep}); err != nil {
		r.t.Fatal(err)
	}
}

func TestADroppedRollupAndAnUnreachableMachineBreakTheLine(t *testing.T) {
	r := newRig(t)
	r.join("beta")
	r.openJournal(journal.WithRollupCap(7*24*time.Hour, 900))
	r.session("claude", claudeSID, 4100)
	tm := r.newTelemetry()
	tm.sessions.rows = []protocol.SessionRow{row("claude", claudeSID, r.firstLane(), 1, protocol.StateWorking)}
	// Ten minutes of telemetry while the console is unreachable: the journal keeps what the cap allows.
	for i := 0; i < 10; i++ {
		tm.post(otel.Metrics, r.metrics(claudeResource, point{"claude_code.token.usage", float64(100 + i), claudeAttrs(map[string]any{"type": "input"})}))
		tm.step(usage.MinuteGrace + time.Minute)
	}
	dropped, err := r.journal.EnforceRollupCap(r.ctx())
	if err != nil || dropped == 0 || dropped == 10 {
		t.Fatalf("dropped = %d, %v", dropped, err)
	}
	r.beat(report())
	r.upload()

	resp := r.series("metric=tokens&range=2h&step=1m")
	kept := 0
	for _, s := range resp.Series {
		kept += len(s.Points)
	}
	if kept != 10-dropped {
		t.Errorf("points = %d, want the %d rollups that were kept", kept, 10-dropped)
	}
	droppedBreaks := 0
	for _, b := range resp.Breaks {
		if b.Reason == metrics.BreakDropped && b.Machine == "beta" && b.To == b.From+store.StepMinute {
			droppedBreaks++
		}
	}
	if droppedBreaks != dropped {
		t.Errorf("breaks = %+v: want %d dropped minutes", resp.Breaks, dropped)
	}
	if got := r.series("metric=tokens&range=2h&step=1m&machine=alpha"); len(got.Breaks) != 0 {
		t.Errorf("another machine's breaks = %+v", got.Breaks)
	}

	// The machine goes silent for a while and comes back.
	r.clock.Advance(10 * time.Minute)
	if ids, err := r.st.MarkUnreachable(r.ctx(), time.Minute); err != nil || len(ids) != 1 {
		t.Fatalf("unreachable = %v, %v", ids, err)
	}
	r.clock.Advance(5 * time.Minute)
	r.beat(report(protocol.WarnTelemetryContentEnabled, protocol.WarnOTLPUnavailable))
	resp = r.series("metric=tokens&range=2h&step=1m")
	unreachable := 0
	for _, b := range resp.Breaks {
		if b.Reason == metrics.BreakUnreachable && b.Machine == "beta" && b.To > b.From {
			unreachable++
		}
	}
	if unreachable != 1 {
		t.Errorf("breaks = %+v", resp.Breaks)
	}

	// The fleet panel: the machine, its CLI versions, the warnings as flags, parse rejects, and the spans.
	var fleet struct {
		Machines []metrics.FleetMachine `json:"machines"`
		Breaks   []metrics.Break        `json:"breaks"`
	}
	r.owner.getJSON("/v1/usage/fleet?range=2h", &fleet)
	if len(fleet.Machines) != 1 {
		t.Fatalf("fleet = %+v", fleet)
	}
	m := fleet.Machines[0]
	if m.Name != "beta" || !m.Reachable || m.LabdVersion != "0.1.0" || len(m.CLIVersions) != 2 || m.ParseRejects != 3 || m.Sessions != 1 ||
		!m.Flags[protocol.WarnTelemetryContentEnabled] || !m.Flags[protocol.WarnOTLPUnavailable] || m.Flags[protocol.WarnUntestedVersion] {
		t.Errorf("machine = %+v", m)
	}
	if len(fleet.Breaks) != 1 || fleet.Breaks[0].Reason != metrics.BreakUnreachable {
		t.Errorf("fleet breaks = %+v", fleet.Breaks)
	}
}

// firstLane returns the lane of the one session the rig created.
func (r *rig) firstLane() string {
	r.t.Helper()
	list, err := r.st.ListSessions(r.ctx(), store.SessionFilter{MachineID: r.machine.ID})
	if err != nil || len(list) == 0 {
		r.t.Fatalf("sessions = %v, %v", list, err)
	}
	return list[0].LaneID
}

func TestTheCcusageBackfillIsStoredOnceAndComparedWithTheRollups(t *testing.T) {
	r := newRig(t)
	r.join("gamma")
	raw, err := os.ReadFile("../../daemon/usage/testdata/ccusage-claude-daily.json")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := usage.ParseDaily("claude", raw)
	if err != nil {
		t.Fatal(err)
	}
	rows = append(rows, protocol.UsageDailyRow{Provider: "claude", Day: "2026-12-11", Model: "example", InputTokens: 999})
	post := func() {
		t.Helper()
		reply, err := r.client.UsageBackfill(r.ctx(), protocol.UsageBackfill{CcusageVersion: "20.1.2", Daily: rows})
		if err != nil || reply.Written != len(rows) {
			t.Fatalf("backfill = %+v, %v", reply, err)
		}
	}
	post()
	post() // a rerun is safe
	stored, err := r.st.ListUsageDaily(r.ctx(), store.UsageDailyFilter{Source: store.SourceCcusage})
	if err != nil || len(stored) != len(rows) {
		t.Fatalf("stored = %d, want %d: %v", len(stored), len(rows), err)
	}
	for _, s := range stored {
		if s.MachineID != r.machine.ID || s.CcusageVersion == nil || *s.CcusageVersion != "20.1.2" {
			t.Errorf("row = %+v", s)
		}
	}

	// atcd's rollups for the 12th (16:00 in Paris), 22% under ccusage; and today's, which is no full day.
	twelfth := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC).UnixMilli()
	for _, at := range []int64{twelfth, t0.UnixMilli()} {
		if err := r.st.AddUsageMinute(r.ctx(), store.UsageMinute{MachineID: r.machine.ID, Provider: "claude", Model: "claude-opus-5-5", MinuteAt: at / 60000 * 60000, InputTokens: 2_000_000}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.st.RollupUsageDaily(r.ctx()); err != nil {
		t.Fatal(err)
	}
	var history struct {
		Rows           []metrics.DailyRowView      `json:"rows"`
		Reconciliation []metrics.ReconciliationRow `json:"reconciliation"`
	}
	r.owner.getJSON("/v1/usage/history?range=30d", &history)
	var twelfthRow *metrics.ReconciliationRow
	for i, rec := range history.Reconciliation {
		if rec.Day == "2026-12-12" {
			twelfthRow = &history.Reconciliation[i]
		}
		if rec.Day == "2026-12-13" && rec.FullDay {
			t.Errorf("today is not a full day: %+v", rec)
		}
	}
	if twelfthRow == nil || twelfthRow.RollupTokens != 2_000_000 || twelfthRow.CcusageTokens != 2_566_200 || !twelfthRow.FullDay || !twelfthRow.Flagged || twelfthRow.GapPct < 20 || twelfthRow.GapPct > 23 {
		t.Errorf("reconciliation of the 12th = %+v", twelfthRow)
	}
	if len(history.Rows) < len(rows) {
		t.Errorf("history rows = %d", len(history.Rows))
	}

	// The daily series prefers slots on telemetry days and preserves earlier ccusage history.
	daily := r.series("metric=tokens&range=90d")
	if daily.Source != "daily" || daily.StepMs != 24*60*60*1000 || len(daily.Series) != 1 || sum(daily.Series[0]) != 4_000_999 {
		t.Fatalf("daily = %+v", daily)
	}
	days := map[float64]float64{}
	for _, p := range daily.Series[0].Points {
		days[p[0]] = p[1]
	}
	if got := days[float64(time.Date(2026, 12, 11, 23, 0, 0, 0, time.UTC).UnixMilli())]; got != 2_000_000 {
		t.Errorf("the 12th = %v, want the rollups' 2,000,000 and not ccusage's besides", got)
	}

	// Without the machine's credential, or with a bad body, nothing is stored.
	anon := r.newBrowser()
	if got := anon.send(http.MethodPost, protocol.MachinePath(r.machine.ID, "usage", "daily"), protocol.UsageBackfill{CcusageVersion: "1", Daily: rows}); got.StatusCode != http.StatusUnauthorized && got.StatusCode != http.StatusForbidden {
		t.Errorf("no credential = %d", got.StatusCode)
	}
	if _, err := r.client.UsageBackfill(r.ctx(), protocol.UsageBackfill{CcusageVersion: "1", Daily: []protocol.UsageDailyRow{{Provider: "claude", Day: "not-a-day", Model: "x"}}}); err == nil {
		t.Error("a bad row was accepted")
	}
}

func TestRetentionRollsTheMinutesUpAndTheDailyTableTakesOver(t *testing.T) {
	r := newRig(t)
	r.join("beta")
	r.session("claude", claudeSID, 4100)
	tm := r.newTelemetry()
	tm.sessions.rows = []protocol.SessionRow{row("claude", claudeSID, r.firstLane(), 1, protocol.StateWorking)}
	tm.post(otel.Metrics, r.metrics(claudeResource, point{"claude_code.token.usage", 5000, claudeAttrs(map[string]any{"type": "input"})}))
	tm.step(2 * time.Minute)
	r.upload()
	if got := byKey(r.series("metric=tokens&range=1h")); sum(got["all"]) != 5000 {
		t.Fatalf("before retention: %+v", got)
	}

	// 31 days later the retention job rolls the day up first and then deletes the minutes.
	r.clock.Advance(31 * 24 * time.Hour)
	r.owner = r.newBrowser().signIn() // the session of 12 hours is over
	report, err := r.con.RunRetention(r.ctx())
	if err != nil {
		t.Fatal(err)
	}
	if report.Deleted["usage_minute"] == 0 {
		t.Errorf("retention = %+v: it deleted no minute rows", report)
	}
	left, _ := r.st.ListUsageMinutes(r.ctx(), store.UsageMinuteFilter{From: 1, To: r.clock.Now().UnixMilli()})
	if len(left) != 0 {
		t.Errorf("usage_minute still holds %d rows", len(left))
	}
	daily := r.series("metric=tokens&range=60d")
	if daily.Source != "daily" || len(daily.Series) != 1 || sum(daily.Series[0]) != 5000 {
		t.Errorf("the daily table = %+v", daily)
	}
	if got := r.series("metric=tokens&range=1h"); len(got.Series) != 0 {
		t.Errorf("the minute table = %+v", got.Series)
	}
}

func TestThePageAndItsAssetsAreServedToTheOwnerOnly(t *testing.T) {
	r := newRig(t)
	page := r.owner.get("/usage")
	if page.StatusCode != http.StatusOK || !strings.Contains(page.Header.Get("Content-Type"), "text/html") || !strings.Contains(string(page.Body), "/ui/usage/page.js") {
		t.Fatalf("page = %d %s", page.StatusCode, page.Header.Get("Content-Type"))
	}
	// The page has no inline script or handler, and a policy that allows only the console's own files.
	if csp := page.Header.Get("Content-Security-Policy"); csp != metrics.PageCSP || !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe-inline") {
		t.Errorf("CSP = %q", csp)
	}
	if strings.Contains(string(page.Body), "onerror") || strings.Contains(string(page.Body), "<script>") {
		t.Error("the page has inline script")
	}
	// Nothing comes from a CDN.
	for _, host := range []string{"cdn.", "unpkg", "jsdelivr", "cloudflare"} {
		if strings.Contains(string(page.Body), host) {
			t.Errorf("the page names %q", host)
		}
	}
	for path, want := range map[string]string{
		"/ui/usage/usage.js": "LabUsage", "/ui/usage/charts.js": "LabCharts", "/ui/usage/data.js": "LabUsageData",
		"/ui/usage/usage.css": "--accent", "/ui/usage/page.js": "uPlot.iife.min.js",
	} {
		got := r.owner.get(path)
		if got.StatusCode != http.StatusOK || !strings.Contains(string(got.Body), want) {
			t.Errorf("%s = %d", path, got.StatusCode)
		}
	}
	if got := r.owner.get("/ui/usage/usage.go"); got.StatusCode != http.StatusNotFound {
		t.Errorf("a file that is not a page asset = %d", got.StatusCode)
	}
	if got := r.owner.get("/ui/usage/..%2Fembed.go"); got.StatusCode != http.StatusNotFound {
		t.Errorf("a path = %d", got.StatusCode)
	}
	for _, path := range []string{"/usage", "/ui/usage/usage.js", "/ui/vendor/uplot/uPlot.min.css"} {
		if got := r.newBrowser().get(path); got.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s without a session = %d", path, got.StatusCode)
		}
	}
	// A POST to a read route is refused.
	if got := r.owner.send(http.MethodPost, "/v1/usage/series", nil); got.StatusCode == http.StatusOK {
		t.Errorf("POST /v1/usage/series = %d", got.StatusCode)
	}
}

var _ = context.Background
