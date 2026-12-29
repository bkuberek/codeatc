package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/metrics"
	"github.com/bkuberek/codeatc/internal/daemon/usage"
	"github.com/bkuberek/codeatc/internal/otel"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// otlpValue is an OTLP attribute value of a string or an integer.
func otlpValue(v any) map[string]any {
	if n, ok := v.(int); ok {
		return map[string]any{"intValue": strconv.Itoa(n)}
	}
	return map[string]any{"stringValue": v}
}

func otlpAttributes(attrs map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(attrs))
	for key, value := range attrs {
		out = append(out, map[string]any{"key": key, "value": otlpValue(value)})
	}
	return out
}

// otlpMetric is a request of the shape a CLI sends: one draco sum with one data point, at a time of its own.
func otlpMetric(t *testing.T, resource map[string]any, name string, value float64, attrs map[string]any, at time.Time) []byte {
	t.Helper()
	point := map[string]any{"attributes": otlpAttributes(attrs), "timeUnixNano": strconv.FormatInt(at.UnixNano(), 10), "asDouble": value}
	return mustMarshal(t, map[string]any{"resourceMetrics": []any{map[string]any{
		"resource": map[string]any{"attributes": otlpAttributes(resource)},
		"scopeMetrics": []any{map[string]any{"scope": map[string]any{"name": "test"}, "metrics": []any{map[string]any{
			"name": name, "unit": "1", "sum": map[string]any{"aggregationTemporality": 1, "isMonotonic": true, "dataPoints": []any{point}},
		}}}},
	}}})
}

// otlpLog is a request with one log record, an event of a CLI.
func otlpLog(t *testing.T, resource map[string]any, event string, attrs map[string]any, at time.Time) []byte {
	t.Helper()
	all := map[string]any{"event.name": event}
	for k, v := range attrs {
		all[k] = v
	}
	return mustMarshal(t, map[string]any{"resourceLogs": []any{map[string]any{
		"resource": map[string]any{"attributes": otlpAttributes(resource)},
		"scopeLogs": []any{map[string]any{"scope": map[string]any{"name": "test"}, "logRecords": []any{map[string]any{
			"timeUnixNano": strconv.FormatInt(at.UnixNano(), 10), "body": map[string]any{"stringValue": event}, "attributes": otlpAttributes(all),
		}}}},
	}}})
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// postOTLP posts a request to the receiver of the daemon, as a CLI does.
func postOTLP(t *testing.T, addr string, signal otel.Signal, body []byte) {
	t.Helper()
	resp, err := http.Post("http://"+addr+signal.Path(), "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST %s: %v", signal.Path(), err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s = %d", signal.Path(), resp.StatusCode)
	}
}

// TestTelemetryOfDiscoveredSessionsIsLabeledWithTheirLaneAndProject runs the join of metrics.md ("Joining
// sessions", "Project resolution") over the discovery of this machine: OTLP points that name the provider
// session IDs of two discovered fixture sessions, a Claude Code session in a checkout of a registered project
// and a Codex TUI, are labeled with the console's lane of each and with the project of the working directory,
// rolled up by the collector, uploaded, and answered by the console's usage API. The session's row and its
// rollups name the same project, because discovery and the collector share one resolver.
func TestTelemetryOfDiscoveredSessionsIsLabeledWithTheirLaneAndProject(t *testing.T) {
	telemetryOfDiscoveredSessions(t, false)
}

// TestAProjectRegisteredAfterLabdStartedReachesTheRowsAndTheRollups is what every start of atcd is: discovery
// runs before the first desired state brings the registry, so the rows it reports first name no project. When the
// registry gains the project, discovery reports the rows again with it, and the rollups that follow carry it.
func TestAProjectRegisteredAfterLabdStartedReachesTheRowsAndTheRollups(t *testing.T) {
	telemetryOfDiscoveredSessions(t, true)
}

func telemetryOfDiscoveredSessions(t *testing.T, projectLate bool) {
	t.Helper()
	s := newScene(t)
	ctx := context.Background()

	// The working directory of a session is the one its transcript records, which the fixture has chosen.
	cwd, _ := goldenRow(t, s.cases[nameWorking])["cwd"].(string)
	if cwd == "" {
		t.Fatal("the golden of the working session names no directory")
	}
	var project store.Project
	register := func() {
		var err error
		project, err = s.console.st.CreateProject(ctx, store.NewProject{
			Slug: "orion", Name: "orion", Repositories: []store.NewRepository{{RepoURL: "git@github.com:example/orion.git"}},
		}, ownerLogin)
		if err != nil {
			t.Fatal(err)
		}
		// The registry is desired state: the store moves every machine to a new revision when a project or a
		// checkout path changes, and the running atcd reads it again, with no restart and no bump by the test.
		// Machine checkout paths are clean; the store does not normalize a trailing slash.
		if err := s.console.st.SetRepositoryCheckout(ctx, *project.HomeRepositoryID, s.id, cwd, ownerLogin); err != nil {
			t.Fatal(err)
		}
	}
	if !projectLate {
		register()
	}

	// The tick is short so that a closed minute is journaled at once. The points are dated minutes ago, so that
	// their minute is closed when they arrive.
	collector := usage.New(usage.Options{Machine: "omega", Home: s.home.root, StateDir: s.paths.Dir, Tick: 50 * time.Millisecond})
	s.metrics = collector
	s.startLabd()
	lanes := s.lanes()
	s.bound(lanes)
	claudeLane, codexLane := lanes[s.working.agent.proc.PID], lanes[s.codex.proc.PID]

	if projectLate {
		// Discovery has reported the rows, and they name no project, because the registry had none.
		for pid, lane := range lanes {
			if view := byPID(s.owner.sessions())[pid]; view.ProjectID != nil {
				t.Fatalf("lane %s names the project %s before there is one", lane, *view.ProjectID)
			}
		}
		register()
	}

	// atcd has read desired state, and the one resolver names the project for discovery and for the collector.
	eventually(t, "the registry of the console to reach the collector", func() bool {
		return collector.Projects().ID(cwd+"/internal") == project.ID
	})
	eventually(t, "the row of the session to name the project of its directory", func() bool {
		return byPID(s.owner.sessions())[s.working.agent.proc.PID].ProjectID != nil &&
			*byPID(s.owner.sessions())[s.working.agent.proc.PID].ProjectID == project.ID
	})

	var addr string
	eventually(t, "the telemetry receiver of atcd to listen", func() bool {
		st, err := s.status()
		addr = st.OTLP.Addr
		return err == nil && st.OTLP.Listening
	})

	// Claude Code: the session ID of the transcript, a host name that is not the machine's, and identity
	// attributes that must not reach the console.
	at := time.Now().Add(-3 * time.Minute)
	claudeResource := map[string]any{"service.name": "claude-code", "host.name": "not-this-machine"}
	claudeAttrs := func(extra map[string]any) map[string]any {
		attrs := map[string]any{"session.id": s.working.sessionID, "model": "claude-opus-5-5", "user.email": "owner@example.com"}
		for k, v := range extra {
			attrs[k] = v
		}
		return attrs
	}
	postOTLP(t, addr, otel.Metrics, otlpMetric(t, claudeResource, "claude_code.token.usage", 1200, claudeAttrs(map[string]any{"type": "input"}), at))
	postOTLP(t, addr, otel.Metrics, otlpMetric(t, claudeResource, "claude_code.token.usage", 340, claudeAttrs(map[string]any{"type": "output"}), at))
	// Codex: its log events name the conversation, which is the thread of the rollout that discovery read.
	postOTLP(t, addr, otel.Logs, otlpLog(t, map[string]any{"service.name": "codex_cli_rs"}, "codex.api_request",
		map[string]any{"conversation.id": s.thread.threadID, "model": "gpt-5.3-codex", "duration_ms": 400, "http.response.status_code": 200}, at))

	// The rollups reach the console, labeled with the lane the console assigned and the project label.
	var claudeRows, codexRows []store.UsageMinute
	until(t, "the rollups of both sessions to reach the console", func() string {
		rows, err := s.console.st.ListUsageMinutes(ctx, store.UsageMinuteFilter{MachineID: s.id, From: at.Add(-10 * time.Minute).UnixMilli()})
		if err != nil {
			return err.Error()
		}
		claudeRows, codexRows = nil, nil
		for _, row := range rows {
			if row.LaneID == nil {
				return "a rollup has no lane: provider " + row.Provider + ", session " + row.ProviderSessionID
			}
			switch *row.LaneID {
			case claudeLane:
				claudeRows = append(claudeRows, row)
			case codexLane:
				codexRows = append(codexRows, row)
			}
		}
		if len(claudeRows) == 0 || len(codexRows) == 0 {
			return "rollups of the Claude lane: " + strconv.Itoa(len(claudeRows)) + ", of the Codex lane: " + strconv.Itoa(len(codexRows))
		}
		var input, output int64
		var requests int
		for _, row := range claudeRows {
			input += row.InputTokens
			output += row.OutputTokens
		}
		for _, row := range codexRows {
			requests += row.RequestCount
		}
		if input != 1200 || output != 340 || requests != 1 {
			return fmt.Sprintf("waiting for complete rollups: input=%d output=%d requests=%d", input, output, requests)
		}
		return ""
	})
	var input, output int64
	for _, row := range claudeRows {
		input, output = input+row.InputTokens, output+row.OutputTokens
		if row.Provider != protocol.ProviderClaude || row.ProviderSessionID != s.working.sessionID || row.MachineID != s.id {
			t.Errorf("a Claude rollup is labeled %s / %s on machine %s", row.Provider, row.ProviderSessionID, row.MachineID)
		}
		if row.ProjectID == nil || *row.ProjectID != "orion" {
			t.Errorf("a Claude rollup names the project %v, want the slug of the checkout's project", deref(row.ProjectID))
		}
	}
	if input != 1200 || output != 340 {
		t.Errorf("the Claude rollups hold %d input and %d output tokens, want 1200 and 340", input, output)
	}
	for _, row := range codexRows {
		if row.Provider != protocol.ProviderCodex || row.ProviderSessionID != s.thread.threadID || row.RequestCount != 1 {
			t.Errorf("the Codex rollup is %s / %s with %d requests", row.Provider, row.ProviderSessionID, row.RequestCount)
		}
	}

	// The usage API answers by lane and by project, and the machine is the daemon's, not the CLI's.
	var byLane, byProject, byMachine metrics.SeriesResponse
	s.owner.do(http.MethodGet, "/v1/usage/series?metric=tokens&range=1h&lane="+claudeLane, nil, &byLane)
	s.owner.do(http.MethodGet, "/v1/usage/series?metric=tokens&range=1h&group=project", nil, &byProject)
	s.owner.do(http.MethodGet, "/v1/usage/series?metric=tokens&range=1h&group=machine", nil, &byMachine)
	if got := seriesSum(byLane); got != 1540 {
		t.Errorf("tokens of the Claude lane = %v, want 1540", got)
	}
	if len(byProject.Series) != 1 || byProject.Series[0].Key != "orion" || seriesSum(byProject) != 1540 {
		t.Errorf("tokens by project = %+v", byProject.Series)
	}
	if len(byMachine.Series) != 1 || byMachine.Series[0].Label != "omega" {
		t.Errorf("tokens by machine = %+v, want the one machine, named omega", byMachine.Series)
	}
}

func seriesSum(resp metrics.SeriesResponse) float64 {
	total := 0.0
	for _, series := range resp.Series {
		for _, point := range series.Points {
			total += point[1]
		}
	}
	return total
}
