package usage

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/otel"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// t0 is where the clock of a test starts: 15:00:10 UTC, ten seconds into a minute.
var t0 = time.Date(2026, time.December, 13, 15, 0, 10, 0, time.UTC)

const (
	machine   = "beta"
	laneA     = "01KC0000000000000000000A01"
	laneB     = "01KC0000000000000000000B02"
	claudeSID = "6f0c2c1e-0000-4000-8000-000000000001"
	codexSID  = "019d0000-0000-7000-8000-000000000002"
	codexSID2 = "019d0000-0000-7000-8000-000000000003"
	projectID = "01KC0000000000000000000P01"
	checkout  = "/home/user/development/owner/lab-console"
)

// clock is a clock the test moves.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// fakeHost is the daemon's side of the collector: it keeps the events journaled through it.
type fakeHost struct {
	mu       sync.Mutex
	events   []daemon.EventSpec
	warnings map[string]bool
	projects []protocol.ProjectRef
	logger   *slog.Logger
	failEmit error
}

func (h *fakeHost) Emit(_ context.Context, e daemon.EventSpec) (protocol.Event, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.failEmit != nil {
		return protocol.Event{}, h.failEmit
	}
	h.events = append(h.events, e)
	return protocol.Event{}, nil
}

func (h *fakeHost) Projects() []protocol.ProjectRef { return h.projects }
func (h *fakeHost) SetParseRejects(int)             {}
func (h *fakeHost) Logger() *slog.Logger {
	if h.logger != nil {
		return h.logger
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func (h *fakeHost) SetWarning(code string, active bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.warnings == nil {
		h.warnings = map[string]bool{}
	}
	h.warnings[code] = active
}

// ofType returns the events of a type, in the order they were journaled.
func (h *fakeHost) ofType(typ string) []daemon.EventSpec {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []daemon.EventSpec
	for _, e := range h.events {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

func (h *fakeHost) rollups(t testing.TB) []protocol.UsageMinute {
	t.Helper()
	var out []protocol.UsageMinute
	for _, e := range h.ofType(protocol.EventUsageMinute) {
		out = append(out, e.Data.(protocol.UsageMinute))
	}
	return out
}

// fakeSessions is session discovery: a list of rows the test edits.
type fakeSessions struct {
	mu   sync.Mutex
	rows []protocol.SessionRow
}

func (s *fakeSessions) Snapshot() ([]protocol.SessionRow, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]protocol.SessionRow(nil), s.rows...), true
}

func (s *fakeSessions) Run(ctx context.Context, _ daemon.Host) error {
	<-ctx.Done()
	return nil
}

func (s *fakeSessions) Summary() []protocol.SummarySession    { return nil }
func (s *fakeSessions) AssignLanes([]protocol.LaneAssignment) {}

func (s *fakeSessions) set(rows ...protocol.SessionRow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows = rows
}

func claudeRow(psid, lane string, generation int, state string) protocol.SessionRow {
	return protocol.SessionRow{
		LaneID: protocol.NullString(lane), Generation: generation, Provider: protocol.ProviderClaude, Kind: protocol.KindObserved,
		PID: 4100, ProcessStartedAt: 1, ProviderSessionID: psid, CWD: checkout + "/internal", State: state,
	}
}

func codexRow(psid, lane string, state string) protocol.SessionRow {
	return protocol.SessionRow{
		LaneID: protocol.NullString(lane), Generation: 1, Provider: protocol.ProviderCodex, Kind: protocol.KindManaged,
		PID: 4200, ProcessStartedAt: 1, ProviderSessionID: psid, CWD: "/home/user/scratch", State: state,
	}
}

// rig is a collector behind a real OTLP receiver, with a host and a discovery that the test controls.
type rig struct {
	t        *testing.T
	c        *Collector
	host     *fakeHost
	sessions *fakeSessions
	clock    *clock
	receiver http.Handler
	stateDir string
	home     string
}

func newRig(t *testing.T, tweak ...func(*Options)) *rig {
	t.Helper()
	clk := &clock{t: t0}
	opts := Options{Machine: machine, Home: t.TempDir(), StateDir: t.TempDir(), Now: clk.Now}
	for _, f := range tweak {
		f(&opts)
	}
	host := &fakeHost{projects: []protocol.ProjectRef{{ID: projectID, Slug: "atc-tower", CheckoutPath: checkout}}}
	sessions := &fakeSessions{}
	c := New(opts)
	c.Attach(host, sessions)
	return &rig{
		t: t, c: c, host: host, sessions: sessions, clock: clk, stateDir: opts.StateDir, home: opts.Home,
		receiver: otel.NewReceiver(c.Sink(), otel.WithClock(clk.Now)),
	}
}

// post sends an OTLP request through the receiver, as a CLI does, and returns the status.
func (r *rig) post(signal otel.Signal, body []byte) int {
	r.t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7319"+signal.Path(), bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.receiver.ServeHTTP(rec, req)
	return rec.Code
}

func (r *rig) mustPost(signal otel.Signal, body []byte) {
	r.t.Helper()
	if code := r.post(signal, body); code != http.StatusOK {
		r.t.Fatalf("POST %s = %d", signal.Path(), code)
	}
}

// step moves the clock and runs one step of the collector.
func (r *rig) step(advance time.Duration) int {
	r.t.Helper()
	r.clock.Advance(advance)
	return r.c.Step(context.Background())
}

// at returns the time of the test's clock plus an offset, for a data point's own timestamp.
func (r *rig) at(offset time.Duration) time.Time { return r.clock.Now().Add(offset) }

// --- OTLP JSON builders ---

// otlpAttrs encodes attributes as an OTLP key-value list.
func otlpAttrs(attrs map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(attrs))
	for key, value := range attrs {
		var v map[string]any
		switch x := value.(type) {
		case string:
			v = map[string]any{"stringValue": x}
		case int:
			v = map[string]any{"intValue": strconv.Itoa(x)}
		case int64:
			v = map[string]any{"intValue": strconv.FormatInt(x, 10)}
		case float64:
			v = map[string]any{"doubleValue": x}
		case bool:
			v = map[string]any{"boolValue": x}
		default:
			panic("unsupported attribute type")
		}
		out = append(out, map[string]any{"key": key, "value": v})
	}
	return out
}

// metricSpec describes one metric with one data point.
type metricSpec struct {
	Name       string
	Value      float64
	Attrs      map[string]any
	At         time.Time
	Cumulative bool
	Histogram  bool
	Count      int64
	StartAt    time.Time
}

func nanos(t time.Time) string { return strconv.FormatInt(t.UnixNano(), 10) }

// metricsBody builds an OTLP/HTTP JSON metrics request in the shape the CLIs send: one resource, one scope.
func metricsBody(resource map[string]any, specs ...metricSpec) []byte {
	var metrics []map[string]any
	for _, s := range specs {
		temporality := 1
		if s.Cumulative {
			temporality = 2
		}
		dp := map[string]any{"attributes": otlpAttrs(s.Attrs), "timeUnixNano": nanos(s.At)}
		if !s.StartAt.IsZero() {
			dp["startTimeUnixNano"] = nanos(s.StartAt)
		}
		metric := map[string]any{"name": s.Name, "unit": "1"}
		if s.Histogram {
			dp["sum"] = s.Value
			dp["count"] = strconv.FormatInt(s.Count, 10)
			metric["histogram"] = map[string]any{"aggregationTemporality": temporality, "dataPoints": []any{dp}}
		} else {
			dp["asDouble"] = s.Value
			metric["sum"] = map[string]any{"aggregationTemporality": temporality, "isMonotonic": true, "dataPoints": []any{dp}}
		}
		metrics = append(metrics, metric)
	}
	return mustJSON(map[string]any{"resourceMetrics": []any{map[string]any{
		"resource":     map[string]any{"attributes": otlpAttrs(resource)},
		"scopeMetrics": []any{map[string]any{"scope": map[string]any{"name": "test"}, "metrics": metrics}},
	}}})
}

// logSpec describes one log record, an event of a CLI.
type logSpec struct {
	Event string
	Attrs map[string]any
	At    time.Time
	Body  string
}

func logsBody(resource map[string]any, specs ...logSpec) []byte {
	var records []map[string]any
	for _, s := range specs {
		attrs := map[string]any{"event.name": s.Event}
		for k, v := range s.Attrs {
			attrs[k] = v
		}
		body := s.Body
		if body == "" {
			body = s.Event
		}
		records = append(records, map[string]any{
			"timeUnixNano": nanos(s.At), "severityText": "INFO", "body": map[string]any{"stringValue": body},
			"attributes": otlpAttrs(attrs),
		})
	}
	return mustJSON(map[string]any{"resourceLogs": []any{map[string]any{
		"resource":  map[string]any{"attributes": otlpAttrs(resource)},
		"scopeLogs": []any{map[string]any{"scope": map[string]any{"name": "test"}, "logRecords": records}},
	}}})
}

func mustJSON(v any) []byte {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return raw
}

// claudeAttrs are the attributes Claude Code puts on its data points, with its identity attributes, which the
// receiver must delete.
func claudeAttrs(extra map[string]any) map[string]any {
	attrs := map[string]any{
		"session.id": claudeSID, "model": "claude-opus-5-5", "user.id": "u-123",
		"user.email": "owner@example.com", "organization.id": "org-1", "user.account_uuid": "acct-1",
		"terminal.type": "tmux",
	}
	for k, v := range extra {
		attrs[k] = v
	}
	return attrs
}

// claudeResource is the resource of Claude Code's telemetry, which carries a host.name that atcd must not trust.
func claudeResource() map[string]any {
	return map[string]any{"service.name": "claude-code", "service.version": "2.1.332", "host.name": "someone-elses-laptop"}
}

func codexResource() map[string]any {
	return map[string]any{"service.name": "codex_cli_rs", "service.version": "0.177.3"}
}
