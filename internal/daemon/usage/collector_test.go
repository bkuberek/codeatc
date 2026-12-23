package usage

import (
	"context"
	"math"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/otel"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func approx(t *testing.T, name string, got *float64, want float64) {
	t.Helper()
	if got == nil || math.Abs(*got-want) > 1e-9 {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

func num(t *testing.T, detail map[string]any, path ...string) float64 {
	t.Helper()
	var node any = detail
	for _, key := range path {
		m, ok := node.(map[string]any)
		if !ok {
			t.Fatalf("detail %v has no %v", detail, path)
		}
		node = m[key]
	}
	v, _ := node.(float64)
	return v
}

func TestClaudeTelemetryBecomesOneRollupPerSessionModelAndMinute(t *testing.T) {
	r := newRig(t)
	r.sessions.set(claudeRow(claudeSID, laneA, 2, protocol.StateWorking))
	at := r.at(0)
	tok := func(kind string, v float64) metricSpec {
		return metricSpec{Name: otel.MetricClaudeTokenUsage, Value: v, At: at, Attrs: claudeAttrs(map[string]any{"type": kind})}
	}
	// Two exports of the same minute: Claude sends deltas every 10 seconds.
	r.mustPost(otel.Metrics, metricsBody(claudeResource(),
		tok("input", 1200), tok("output", 340), tok("cacheRead", 50000), tok("cacheCreation", 800),
		metricSpec{Name: otel.MetricClaudeCostUsage, Value: 0.0421, At: at, Attrs: claudeAttrs(nil)},
		metricSpec{Name: otel.MetricClaudeActiveTime, Value: 7.5, At: at, Attrs: claudeAttrs(map[string]any{"type": "cli"})},
		metricSpec{Name: otel.MetricClaudeLinesOfCode, Value: 40, At: at, Attrs: claudeAttrs(map[string]any{"type": "added"})},
		metricSpec{Name: otel.MetricClaudeLinesOfCode, Value: 6, At: at, Attrs: claudeAttrs(map[string]any{"type": "removed"})},
		metricSpec{Name: otel.MetricClaudeCommitCount, Value: 1, At: at, Attrs: claudeAttrs(nil)},
		metricSpec{Name: otel.MetricClaudePullRequests, Value: 1, At: at, Attrs: claudeAttrs(nil)},
		metricSpec{Name: otel.MetricClaudeEditToolDecision, Value: 3, At: at, Attrs: claudeAttrs(map[string]any{"decision": "accept", "tool_name": "Edit"})},
		metricSpec{Name: otel.MetricClaudeEditToolDecision, Value: 1, At: at, Attrs: claudeAttrs(map[string]any{"decision": "reject", "tool_name": "Edit"})},
	))
	r.mustPost(otel.Metrics, metricsBody(claudeResource(), tok("input", 300), tok("output", 60)))
	r.mustPost(otel.Logs, logsBody(claudeResource(),
		logSpec{Event: otel.EventClaudeAPIRequest, At: at, Attrs: claudeAttrs(map[string]any{"duration_ms": 1830, "input_tokens": 1200})},
		logSpec{Event: otel.EventClaudeAPIRequest, At: at, Attrs: claudeAttrs(map[string]any{"duration_ms": "970"})},
		logSpec{Event: otel.EventClaudeAPIError, At: at, Attrs: claudeAttrs(map[string]any{"status_code": "529"})},
		logSpec{Event: otel.EventClaudeAPIError, At: at, Attrs: claudeAttrs(map[string]any{"status_code": 529})},
		logSpec{Event: otel.EventClaudeUserPrompt, At: at, Attrs: claudeAttrs(map[string]any{"prompt_length": 42})},
	))

	if got := r.step(0); got != 0 {
		t.Fatalf("a minute closed while still open: %d rollups", got)
	}
	if got := r.step(MinuteGrace + 50*time.Second); got != 1 {
		t.Fatalf("rollups = %d, want 1", got)
	}
	rollups := r.host.rollups(t)
	u := rollups[0]
	wantMinute := time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC).UnixMilli()
	if u.MinuteAt != wantMinute || u.Provider != "claude" || u.ProviderSessionID != claudeSID || u.Model != "claude-opus-5-5" {
		t.Errorf("key = %+v", u)
	}
	if u.InputTokens != 1500 || u.OutputTokens != 400 || u.CacheReadTokens != 50000 || u.CacheCreationTokens != 800 {
		t.Errorf("tokens = %d/%d/%d/%d", u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheCreationTokens)
	}
	approx(t, "cost (the CLI's own figure)", u.CostUSD, 0.0421)
	if u.ActiveMs != 7500 || u.RequestCount != 2 || u.ErrorCount != 2 {
		t.Errorf("active %d, requests %d, errors %d", u.ActiveMs, u.RequestCount, u.ErrorCount)
	}
	if got := num(t, u.Detail, protocol.DetailLinesAdded); got != 40 {
		t.Errorf("lines added = %v", got)
	}
	for key, want := range map[string]float64{
		protocol.DetailLinesRemoved: 6, protocol.DetailCommits: 1, protocol.DetailPullRequests: 1,
		protocol.DetailEditAccepted: 3, protocol.DetailEditRejected: 1, protocol.DetailRequestMsSum: 2800,
	} {
		if got := num(t, u.Detail, key); got != want {
			t.Errorf("detail %s = %v, want %v", key, got, want)
		}
	}
	if got := num(t, u.Detail, protocol.DetailErrorsByStatus, "529"); got != 2 {
		t.Errorf("errors by status 529 = %v", got)
	}
	// The labels: the lane of the record, its generation, and the project of the registry. The envelope carries
	// the lane, and an unlabeled rollup would carry none.
	ev := r.host.ofType(protocol.EventUsageMinute)[0]
	if ev.LaneID != laneA || ev.Generation != 2 || u.Generation != 2 || u.ProjectID != "atc-tower" {
		t.Errorf("labels: lane %q generation %d/%d project %q", ev.LaneID, ev.Generation, u.Generation, u.ProjectID)
	}
	if err := (protocol.Event{Seq: 1, ID: protocol.NewULID(), Type: ev.Type, OccurredAt: ev.At.UnixMilli(), LaneID: protocol.NullString(ev.LaneID), Generation: ev.Generation, Data: mustJSON(ev.Data)}).ValidateUpload(); err != nil {
		t.Errorf("the console would refuse the rollup: %v", err)
	}
	if err := u.Validate(); err != nil {
		t.Errorf("rollup invalid: %v", err)
	}
}

func TestACostIsEstimatedFromThePriceTableWhenTheCLISendsNone(t *testing.T) {
	r := newRig(t)
	r.sessions.set(claudeRow(claudeSID, laneA, 1, protocol.StateWorking))
	at := r.at(0)
	r.mustPost(otel.Metrics, metricsBody(claudeResource(),
		metricSpec{Name: otel.MetricClaudeTokenUsage, Value: 1e6, At: at, Attrs: claudeAttrs(map[string]any{"type": "input"})},
		metricSpec{Name: otel.MetricClaudeTokenUsage, Value: 1e5, At: at, Attrs: claudeAttrs(map[string]any{"type": "output"})},
		metricSpec{Name: otel.MetricClaudeTokenUsage, Value: 1e6, At: at, Attrs: claudeAttrs(map[string]any{"type": "input", "model": "claude-never-heard-of"})},
	))
	r.step(2 * time.Minute)
	byModel := map[string]protocol.UsageMinute{}
	for _, u := range r.host.rollups(t) {
		byModel[u.Model] = u
	}
	// 1M input at $4 and 100k output at $20 per million on Opus 5.5.
	approx(t, "estimate", byModel["claude-opus-5-5"].CostUSD, 4+2)
	if got := byModel["claude-never-heard-of"]; got.CostUSD != nil || got.InputTokens != 1_000_000 {
		t.Errorf("an unknown model must have no estimate, never 0: %+v", got)
	}
}

func TestCumulativeSeriesAddOnlyTheIncrease(t *testing.T) {
	r := newRig(t)
	r.sessions.set(claudeRow(claudeSID, laneA, 1, protocol.StateWorking))
	start := r.at(-time.Hour)
	send := func(total float64) {
		r.mustPost(otel.Metrics, metricsBody(claudeResource(), metricSpec{
			Name: otel.MetricClaudeTokenUsage, Value: total, At: r.at(0), StartAt: start, Cumulative: true,
			Attrs: claudeAttrs(map[string]any{"type": "output"}),
		}))
	}
	send(100) // the first value of a series counts whole
	send(160) // +60
	send(160) // +0
	send(40)  // the CLI restarted: the new value counts whole
	send(70)  // +30
	r.step(2 * time.Minute)
	got := r.host.rollups(t)
	if len(got) != 1 || got[0].OutputTokens != 100+60+40+30 {
		t.Errorf("rollups = %+v, want one with 230 output tokens", got)
	}
}

func TestACodexMetricGoesToTheOneSessionThatWasWorking(t *testing.T) {
	cases := map[string]struct {
		rows      []protocol.SessionRow
		wantPSID  string
		wantLane  string
		attribute bool
	}{
		"one working":  {rows: []protocol.SessionRow{codexRow(codexSID, laneB, protocol.StateWorking), codexRow(codexSID2, laneA, protocol.StateIdle)}, wantPSID: codexSID, wantLane: laneB},
		"two working":  {rows: []protocol.SessionRow{codexRow(codexSID, laneB, protocol.StateWorking), codexRow(codexSID2, laneA, protocol.StateWorking)}},
		"none working": {rows: []protocol.SessionRow{codexRow(codexSID, laneB, protocol.StateIdle)}},
		"no codex":     {rows: nil},
		"claude only":  {rows: []protocol.SessionRow{claudeRow(claudeSID, laneA, 1, protocol.StateWorking)}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.sessions.set(tc.rows...)
			at := r.at(0)
			attrs := map[string]any{"model": "gpt-5.3-codex", "auth_mode": "chatgpt", "originator": "codex_cli_rs"}
			typed := func(kind string, v float64) metricSpec {
				a := map[string]any{"token_type": kind}
				for k, x := range attrs {
					a[k] = x
				}
				return metricSpec{Name: otel.MetricCodexTurnTokenUsage, Value: v, At: at, Histogram: true, Count: 1, Attrs: a}
			}
			r.mustPost(otel.Metrics, metricsBody(codexResource(),
				typed("input", 12000), typed("cached_input", 9000), typed("output", 700), typed("reasoning_output", 300), typed("total", 12700),
				metricSpec{Name: otel.MetricCodexTurnCost, Value: 25000, At: at, Attrs: attrs},
				metricSpec{Name: otel.MetricCodexTurnDuration, Value: 8200, At: at, Histogram: true, Count: 2, Attrs: attrs},
				metricSpec{Name: otel.MetricCodexTurnTTFT, Value: 900, At: at, Histogram: true, Count: 2, Attrs: attrs},
				metricSpec{Name: otel.MetricCodexToolCall, Value: 4, At: at, Attrs: map[string]any{"tool": "shell", "success": "true", "model": "gpt-5.3-codex"}},
				metricSpec{Name: otel.MetricCodexToolCall, Value: 1, At: at, Attrs: map[string]any{"tool": "shell", "success": "false", "model": "gpt-5.3-codex"}},
			))
			r.step(2 * time.Minute)
			got := r.host.rollups(t)
			if len(got) != 1 {
				t.Fatalf("rollups = %+v", got)
			}
			u := got[0]
			if u.ProviderSessionID != tc.wantPSID {
				t.Errorf("session = %q, want %q", u.ProviderSessionID, tc.wantPSID)
			}
			if ev := r.host.ofType(protocol.EventUsageMinute)[0]; ev.LaneID != tc.wantLane {
				t.Errorf("lane = %q, want %q", ev.LaneID, tc.wantLane)
			}
			// Input is the input without its cached part; the cost is the CLI's figure in micro-dollars.
			if u.InputTokens != 3000 || u.CacheReadTokens != 9000 || u.OutputTokens != 700 || u.ReasoningTokens != 300 {
				t.Errorf("tokens = %+v", u)
			}
			approx(t, "cost", u.CostUSD, 0.025)
			if u.ActiveMs != 8200 || num(t, u.Detail, protocol.DetailTurnCount) != 2 || num(t, u.Detail, protocol.DetailTTFTMsSum) != 900 {
				t.Errorf("durations: active %d detail %v", u.ActiveMs, u.Detail)
			}
			if num(t, u.Detail, protocol.DetailToolCalls, "shell", "ok") != 4 || num(t, u.Detail, protocol.DetailToolCalls, "shell", "error") != 1 {
				t.Errorf("tool calls = %v", u.Detail)
			}
		})
	}
}

func TestCodexRequestEventsCountRequestsAndFailures(t *testing.T) {
	r := newRig(t)
	r.sessions.set(codexRow(codexSID, laneB, protocol.StateWorking))
	at := r.at(0)
	attrs := func(extra map[string]any) map[string]any {
		a := map[string]any{"conversation.id": codexSID, "model": "gpt-5.3-codex"}
		for k, v := range extra {
			a[k] = v
		}
		return a
	}
	r.mustPost(otel.Logs, logsBody(codexResource(),
		logSpec{Event: otel.EventCodexAPIRequest, At: at, Attrs: attrs(map[string]any{"duration_ms": 640, "http.response.status_code": 200})},
		logSpec{Event: otel.EventCodexAPIRequest, At: at, Attrs: attrs(map[string]any{"duration_ms": 120, "http.response.status_code": 429})},
		logSpec{Event: otel.EventCodexAPIRequest, At: at, Attrs: attrs(map[string]any{"duration_ms": 60, "success": false})},
		logSpec{Event: otel.EventCodexToolResult, At: at, Attrs: attrs(map[string]any{"arguments": "rm -rf /secret", "output": "secret text"})},
	))
	r.step(2 * time.Minute)
	u := r.host.rollups(t)[0]
	if u.ProviderSessionID != codexSID || u.RequestCount != 3 || u.ErrorCount != 2 || num(t, u.Detail, protocol.DetailRequestMsSum) != 820 {
		t.Errorf("rollup = %+v", u)
	}
	if num(t, u.Detail, protocol.DetailErrorsByStatus, "429") != 1 || num(t, u.Detail, protocol.DetailErrorsByStatus, "unknown") != 1 {
		t.Errorf("errors by status = %v", u.Detail)
	}
}

func TestAPointWaitsForItsSessionAndThenKeepsItUnattributed(t *testing.T) {
	post := func(r *rig) {
		r.mustPost(otel.Metrics, metricsBody(claudeResource(), metricSpec{
			Name: otel.MetricClaudeTokenUsage, Value: 10, At: r.at(0), Attrs: claudeAttrs(map[string]any{"type": "input"}),
		}))
	}
	t.Run("the record appears within 30 seconds", func(t *testing.T) {
		r := newRig(t)
		post(r)
		r.step(10 * time.Second)
		if r.c.Stats().Held != 1 {
			t.Fatalf("stats = %+v", r.c.Stats())
		}
		r.sessions.set(claudeRow(claudeSID, laneA, 3, protocol.StateWorking))
		r.step(5 * time.Second)
		r.step(2 * time.Minute)
		ev := r.host.ofType(protocol.EventUsageMinute)
		if len(ev) != 1 || ev[0].LaneID != laneA || ev[0].Generation != 3 {
			t.Errorf("events = %+v", ev)
		}
	})
	t.Run("the record never appears", func(t *testing.T) {
		r := newRig(t)
		post(r)
		r.step(HoldFor + time.Second)
		r.sessions.set(claudeRow(claudeSID, laneA, 3, protocol.StateWorking))
		r.step(2 * time.Minute)
		ev := r.host.ofType(protocol.EventUsageMinute)
		u := r.host.rollups(t)[0]
		if len(ev) != 1 || ev[0].LaneID != "" || u.ProviderSessionID != claudeSID || u.ProjectID != "" {
			t.Errorf("unattributed rollup: lane %q session %q project %q", ev[0].LaneID, u.ProviderSessionID, u.ProjectID)
		}
	})
	t.Run("the record has no lane yet", func(t *testing.T) {
		r := newRig(t)
		r.sessions.set(claudeRow(claudeSID, "", 1, protocol.StateWorking))
		post(r)
		r.step(HoldFor + time.Second)
		r.step(2 * time.Minute)
		ev := r.host.ofType(protocol.EventUsageMinute)
		u := r.host.rollups(t)[0]
		if ev[0].LaneID != "" || u.ProjectID != "atc-tower" {
			t.Errorf("lane %q project %q: the project of the record still labels the point", ev[0].LaneID, u.ProjectID)
		}
	})
}

func TestAPointInAClosedMinuteGoesToTheOpenOne(t *testing.T) {
	r := newRig(t)
	r.sessions.set(claudeRow(claudeSID, laneA, 1, protocol.StateWorking))
	first := r.at(0) // 15:00:10
	send := func(at time.Time, v float64) {
		r.mustPost(otel.Metrics, metricsBody(claudeResource(), metricSpec{
			Name: otel.MetricClaudeTokenUsage, Value: v, At: at, Attrs: claudeAttrs(map[string]any{"type": "output"}),
		}))
	}
	send(first, 5)
	r.step(MinuteGrace + 51*time.Second) // 15:01:21: the 15:00 minute closes
	if got := len(r.host.rollups(t)); got != 1 {
		t.Fatalf("rollups = %d", got)
	}
	send(first, 7) // late: stamped 15:00:10
	r.step(2 * time.Minute)
	got := r.host.rollups(t)
	if len(got) != 2 || got[0].OutputTokens != 5 || got[1].OutputTokens != 7 {
		t.Fatalf("rollups = %+v", got)
	}
	if got[1].MinuteAt != got[0].MinuteAt+60_000 {
		t.Errorf("the late point went to minute %d, want the one after %d", got[1].MinuteAt, got[0].MinuteAt)
	}
}

func TestAGracefulStopJournalsEveryOpenMinute(t *testing.T) {
	r := newRig(t)
	r.sessions.set(claudeRow(claudeSID, laneA, 1, protocol.StateWorking))
	r.mustPost(otel.Metrics, metricsBody(claudeResource(), metricSpec{
		Name: otel.MetricClaudeTokenUsage, Value: 9, At: r.at(0), Attrs: claudeAttrs(map[string]any{"type": "input"}),
	}))
	if got := r.c.Flush(context.Background()); got != 1 {
		t.Fatalf("flushed %d rollups", got)
	}
	if code := r.post(otel.Metrics, metricsBody(claudeResource())); code != http.StatusServiceUnavailable {
		t.Errorf("after the flush the receiver answers %d, want 503 so the CLI tries later", code)
	}
}

func TestRunClosesMinutesAndFlushesWhenTheContextEnds(t *testing.T) {
	r := newRig(t, func(o *Options) { o.Tick = 5 * time.Millisecond })
	r.sessions.set(claudeRow(claudeSID, laneA, 1, protocol.StateWorking))
	r.mustPost(otel.Metrics, metricsBody(claudeResource(), metricSpec{
		Name: otel.MetricClaudeTokenUsage, Value: 9, At: r.at(0), Attrs: claudeAttrs(map[string]any{"type": "input"}),
	}))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.c.Run(ctx, r.host, r.sessions) }()
	time.Sleep(30 * time.Millisecond)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := r.host.rollups(t); len(got) != 1 || got[0].InputTokens != 9 {
		t.Errorf("rollups after a graceful stop = %+v", got)
	}
}

func TestARollupTheJournalRefusesIsCountedNotRetried(t *testing.T) {
	r := newRig(t)
	r.host.failEmit = context.DeadlineExceeded
	r.sessions.set(claudeRow(claudeSID, laneA, 1, protocol.StateWorking))
	r.mustPost(otel.Metrics, metricsBody(claudeResource(), metricSpec{
		Name: otel.MetricClaudeTokenUsage, Value: 9, At: r.at(0), Attrs: claudeAttrs(map[string]any{"type": "input"}),
	}))
	r.step(2 * time.Minute)
	if s := r.c.Stats(); s.EmitErrors != 1 || s.Rollups != 0 {
		t.Errorf("stats = %+v", s)
	}
}

func TestRecordsOfNeitherProviderAreIgnored(t *testing.T) {
	r := newRig(t)
	r.mustPost(otel.Metrics, metricsBody(map[string]any{"service.name": "other"},
		metricSpec{Name: "http.server.duration", Value: 5, At: r.at(0), Attrs: map[string]any{"session.id": "x"}}))
	r.step(2 * time.Minute)
	if len(r.host.rollups(t)) != 0 || r.c.Stats().Unknown != 1 {
		t.Errorf("stats = %+v", r.c.Stats())
	}
}

func TestTheCLIsOwnLabelsAreNeverTrusted(t *testing.T) {
	r := newRig(t)
	r.sessions.set(claudeRow(claudeSID, laneA, 1, protocol.StateWorking))
	attrs := claudeAttrs(map[string]any{
		"type": "input", "ropeshift.lane.id": "01FORGED", "ropeshift.project": "forged", "lab.kind": "managed", "host.name": "forged",
	})
	r.mustPost(otel.Metrics, metricsBody(claudeResource(), metricSpec{Name: otel.MetricClaudeTokenUsage, Value: 1, At: r.at(0), Attrs: attrs}))
	r.step(2 * time.Minute)
	ev := r.host.ofType(protocol.EventUsageMinute)[0]
	if ev.LaneID != laneA || r.host.rollups(t)[0].ProjectID != "atc-tower" {
		t.Errorf("lane %q, project %q: a label the CLI sent leaked into the rollup", ev.LaneID, r.host.rollups(t)[0].ProjectID)
	}
}

func TestAnEmptyMinuteWritesNoRollup(t *testing.T) {
	r := newRig(t)
	r.sessions.set(claudeRow(claudeSID, laneA, 1, protocol.StateWorking))
	r.mustPost(otel.Metrics, metricsBody(claudeResource(), metricSpec{Name: otel.MetricClaudeSessionCount, Value: 1, At: r.at(0), Attrs: claudeAttrs(nil)}))
	r.step(2 * time.Minute)
	if got := r.host.rollups(t); len(got) != 0 {
		t.Errorf("a session.count point alone made rollups %+v", got)
	}
}

func TestNoPromptOrToolTextReachesARollup(t *testing.T) {
	r := newRig(t)
	r.sessions.set(claudeRow(claudeSID, laneA, 1, protocol.StateWorking))
	secrets := []string{"owner@example.com", "acct-1", "org-1", "PROMPT-TEXT", "TOOL-OUTPUT-TEXT", "TOOL-ARGS", "RAW-BODY"}
	r.mustPost(otel.Logs, logsBody(claudeResource(), logSpec{
		Event: otel.EventClaudeAPIRequest, At: r.at(0), Body: "PROMPT-TEXT",
		Attrs: claudeAttrs(map[string]any{"prompt": "PROMPT-TEXT", "output": "TOOL-OUTPUT-TEXT", "arguments": "TOOL-ARGS", "request_body": "RAW-BODY", "duration_ms": 10}),
	}))
	r.step(2 * time.Minute)
	raw := string(mustJSON(r.host.events))
	for _, secret := range secrets {
		if strings.Contains(raw, secret) {
			t.Errorf("the journaled events contain %q: %s", secret, raw)
		}
	}
}

func TestCheckSettingsRaisesAndClearsTheContentWarning(t *testing.T) {
	r := newRig(t)
	write := func(env string) {
		r.t.Helper()
		dir := r.home + "/.claude"
		if err := os.MkdirAll(dir, 0o700); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(dir+"/settings.json", []byte(`{"model":"opus","env":{`+env+`},"apiKeyHelper":"never-read"}`), 0o600); err != nil {
			r.t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		env  string
		warn bool
	}{
		"unset":          {`"CLAUDE_CODE_ENABLE_TELEMETRY":"1"`, false},
		"empty":          {`"OTEL_LOG_USER_PROMPTS":""`, false},
		"zero":           {`"OTEL_LOG_USER_PROMPTS":"0"`, false},
		"false":          {`"OTEL_LOG_TOOL_DETAILS":"false"`, false},
		"one":            {`"OTEL_LOG_USER_PROMPTS":"1"`, true},
		"true":           {`"OTEL_LOG_TOOL_CONTENT":"true"`, true},
		"json true":      {`"OTEL_LOG_RAW_API_BODIES":true`, true},
		"json number":    {`"OTEL_LOG_ASSISTANT_RESPONSES":1`, true},
		"json false":     {`"OTEL_LOG_ASSISTANT_RESPONSES":false`, false},
		"other variable": {`"OTEL_LOG_SOMETHING":"1"`, false},
	} {
		write(tc.env)
		r.c.checkSettings()
		if got := r.host.warnings[protocol.WarnTelemetryContentEnabled]; got != tc.warn {
			t.Errorf("%s: warning = %v, want %v", name, got, tc.warn)
		}
	}
	// No settings file at all is no warning.
	if err := os.Remove(r.home + "/.claude/settings.json"); err != nil {
		t.Fatal(err)
	}
	r.c.checkSettings()
	if r.host.warnings[protocol.WarnTelemetryContentEnabled] {
		t.Error("a missing settings file raised the warning")
	}
}
