package usage

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/otel"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// collectorServer is an external OTLP collector: it keeps what it is sent.
type collectorServer struct {
	*httptest.Server
	mu     sync.Mutex
	bodies map[string][]string
	status int
}

func newCollectorServer(t *testing.T, status int) *collectorServer {
	t.Helper()
	c := &collectorServer{bodies: map[string][]string{}, status: status}
	c.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		c.bodies[r.URL.Path] = append(c.bodies[r.URL.Path], string(raw))
		c.mu.Unlock()
		w.WriteHeader(c.status)
	}))
	t.Cleanup(c.Close)
	return c
}

func (c *collectorServer) got(path string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.bodies[path]...)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// attrOf finds one attribute of an OTLP element in decoded JSON.
func attrOf(t *testing.T, element map[string]any, key string) (map[string]any, bool) {
	t.Helper()
	list, _ := element["attributes"].([]any)
	for _, item := range list {
		pair := item.(map[string]any)
		if pair["key"] == key {
			return pair["value"].(map[string]any), true
		}
	}
	return nil, false
}

func TestForwardedTelemetryCarriesTheLabelsAndNoneOfWhatRedactionDeleted(t *testing.T) {
	external := newCollectorServer(t, http.StatusOK)
	r := newRig(t, func(o *Options) { o.ForwardEndpoint, o.ForwardLabels = external.URL+"/", true })
	r.sessions.set(claudeRow(claudeSID, laneA, 2, protocol.StateWorking))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.c.forwarder.run(ctx)

	attrs := claudeAttrs(map[string]any{
		"type": "input", "ropeshift.project": "forged", "ropeshift.lane.id": "01FORGED", "lab.kind": "forged",
	})
	resource := claudeResource()
	resource["ropeshift.worker"] = "forged-worker"
	r.mustPost(otel.Metrics, metricsBody(resource, metricSpec{Name: otel.MetricClaudeTokenUsage, Value: 7, At: r.at(0), Attrs: attrs}))
	r.mustPost(otel.Logs, logsBody(claudeResource(), logSpec{
		Event: otel.EventClaudeUserPrompt, At: r.at(0), Body: "PROMPT-TEXT",
		Attrs: claudeAttrs(map[string]any{"prompt": "PROMPT-TEXT", "prompt_length": 11, "tool_input": "x", "request_body": "RAW"}),
	}))

	waitFor(t, "both requests to be forwarded", func() bool {
		return len(external.got("/v1/metrics")) == 1 && len(external.got("/v1/logs")) == 1
	})
	for _, path := range []string{"/v1/metrics", "/v1/logs"} {
		body := external.got(path)[0]
		for _, forbidden := range []string{"owner@example.com", "acct-1", "org-1", "user.id", "PROMPT-TEXT", "RAW", "forged-worker", "someone-elses-laptop", "01FORGED", `"forged"`} {
			if strings.Contains(body, forbidden) {
				t.Errorf("%s: the forwarded body contains %q: %s", path, forbidden, body)
			}
		}
	}
	var metrics map[string]any
	if err := json.Unmarshal([]byte(external.got("/v1/metrics")[0]), &metrics); err != nil {
		t.Fatal(err)
	}
	resourceMetrics := metrics["resourceMetrics"].([]any)[0].(map[string]any)
	scope := resourceMetrics["scopeMetrics"].([]any)[0].(map[string]any)
	dp := scope["metrics"].([]any)[0].(map[string]any)["sum"].(map[string]any)["dataPoints"].([]any)[0].(map[string]any)
	want := map[string]string{
		"host.name": machine, "ropeshift.worker": machine, "ropeshift.project": "atc-tower", "ropeshift.lane.id": laneA,
		"session.id": claudeSID, "lab.provider": "claude", "lab.kind": "observed",
	}
	for key, value := range want {
		got, ok := attrOf(t, dp, key)
		if !ok || got["stringValue"] != value {
			t.Errorf("label %s = %v, want %q", key, got, value)
		}
	}
	if gen, ok := attrOf(t, dp, "ropeshift.generation"); !ok || gen["intValue"] != "2" {
		t.Errorf("generation = %v", gen)
	}
	// The CLI's own attributes survive: this is its telemetry with labels added.
	if v, ok := attrOf(t, dp, "model"); !ok || v["stringValue"] != "claude-opus-5-5" {
		t.Errorf("model = %v", v)
	}
	// The forwarding is a copy: the rollups come from the same records and are not delayed by it.
	r.step(2 * time.Minute)
	if len(r.host.rollups(t)) != 1 {
		t.Errorf("rollups = %d", len(r.host.rollups(t)))
	}
	// The collector has a request before the forwarder counts it, so wait for the count.
	waitFor(t, "both forwards to be counted", func() bool { return r.c.Stats().Forwarded == 2 })
	if s := r.c.Stats(); s.Forwarded != 2 || s.ForwardFails != 0 {
		t.Errorf("stats = %+v", s)
	}
}

func TestAForwardedPointOfAnUnknownSessionIsUnassigned(t *testing.T) {
	external := newCollectorServer(t, http.StatusOK)
	r := newRig(t, func(o *Options) { o.ForwardEndpoint, o.ForwardLabels = external.URL, true })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.c.forwarder.run(ctx)
	r.mustPost(otel.Metrics, metricsBody(codexResource(), metricSpec{
		Name: otel.MetricCodexTurnCost, Value: 5, At: r.at(0), Attrs: map[string]any{"model": "gpt-5.3-codex"},
	}))
	waitFor(t, "the forward", func() bool { return len(external.got("/v1/metrics")) == 1 })
	body := external.got("/v1/metrics")[0]
	for _, want := range []string{`"ropeshift.project"`, `"unassigned"`, `"lab.provider"`, `"codex"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the body lacks %s: %s", want, body)
		}
	}
	if strings.Contains(body, "ropeshift.lane.id") {
		t.Errorf("a lane was invented: %s", body)
	}
}

func TestAFailedForwardIsCountedAndNeverDelaysTheRollups(t *testing.T) {
	external := newCollectorServer(t, http.StatusInternalServerError)
	r := newRig(t, func(o *Options) { o.ForwardEndpoint, o.ForwardLabels = external.URL, true })
	r.sessions.set(claudeRow(claudeSID, laneA, 1, protocol.StateWorking))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.c.forwarder.run(ctx)
	r.mustPost(otel.Metrics, metricsBody(claudeResource(), metricSpec{
		Name: otel.MetricClaudeTokenUsage, Value: 7, At: r.at(0), Attrs: claudeAttrs(map[string]any{"type": "input"}),
	}))
	waitFor(t, "the failure to be counted", func() bool { return r.c.Stats().ForwardFails == 1 })
	if len(external.got("/v1/metrics")) != 1 {
		t.Errorf("posts = %d: a failed post must not be retried", len(external.got("/v1/metrics")))
	}
	r.step(2 * time.Minute)
	if len(r.host.rollups(t)) != 1 {
		t.Error("the rollup was lost with the forward")
	}
}

func TestAFullForwardQueueDropsInsteadOfBlocking(t *testing.T) {
	r := newRig(t, func(o *Options) { o.ForwardEndpoint = "http://127.0.0.1:1" })
	// The worker is not running, so the queue fills up; the receiver must still answer at once.
	start := time.Now()
	for i := 0; i < forwardQueue+10; i++ {
		r.mustPost(otel.Metrics, metricsBody(claudeResource(), metricSpec{
			Name: otel.MetricClaudeTokenUsage, Value: 1, At: r.at(0), Attrs: claudeAttrs(map[string]any{"type": "input"}),
		}))
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("accepting %d requests took %v", forwardQueue+10, time.Since(start))
	}
	if got := r.c.Stats().ForwardFails; got != 10 {
		t.Errorf("dropped = %d, want 10", got)
	}
}

func TestNothingIsForwardedWithoutAnEndpoint(t *testing.T) {
	r := newRig(t)
	if r.c.forwarder.queue != nil {
		t.Error("a forwarder without an endpoint has a queue")
	}
	r.mustPost(otel.Metrics, metricsBody(claudeResource(), metricSpec{
		Name: otel.MetricClaudeTokenUsage, Value: 1, At: r.at(0), Attrs: claudeAttrs(map[string]any{"type": "input"}),
	}))
	if s := r.c.Stats(); s.Forwarded != 0 || s.ForwardFails != 0 {
		t.Errorf("stats = %+v", s)
	}
}

// headerServer is a collector that keeps the headers of each post and answers with a settable status.
type headerServer struct {
	*httptest.Server
	mu      sync.Mutex
	headers []http.Header
	status  int
}

func newHeaderServer(t *testing.T, status int) *headerServer {
	t.Helper()
	h := &headerServer{status: status}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		h.mu.Lock()
		h.headers = append(h.headers, r.Header.Clone())
		status := h.status
		h.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(h.Close)
	return h
}

func (h *headerServer) setStatus(s int) { h.mu.Lock(); h.status = s; h.mu.Unlock() }

func (h *headerServer) seen() []http.Header {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]http.Header(nil), h.headers...)
}

// postWith sends one metrics request with extra headers through the receiver.
func (r *rig) postWith(header map[string]string) {
	r.t.Helper()
	body := metricsBody(claudeResource(), metricSpec{
		Name: otel.MetricClaudeTokenUsage, Value: 1, At: r.at(0), Attrs: claudeAttrs(map[string]any{"type": "input"}),
	})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7319/v1/metrics", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	r.receiver.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		r.t.Fatalf("POST = %d", rec.Code)
	}
}

func TestForwardCarriesXHeadersAndNamedOnesButNotCookies(t *testing.T) {
	external := newHeaderServer(t, http.StatusOK)
	r := newRig(t, func(o *Options) {
		o.ForwardEndpoint, o.ForwardPassHeaders = external.URL, []string{"Authorization"}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.c.forwarder.run(ctx)
	r.postWith(map[string]string{
		"x-ropeshift-telemetry": "tok", "Authorization": "Bearer a", "Cookie": "c=1", "X-Other": "o",
	})
	waitFor(t, "the forward", func() bool { return len(external.seen()) == 1 })
	got := external.seen()[0]
	if got.Get("X-Ropeshift-Telemetry") != "tok" || got.Get("X-Other") != "o" || got.Get("Authorization") != "Bearer a" {
		t.Errorf("headers not carried: %v", got)
	}
	if got.Get("Cookie") != "" {
		t.Errorf("a cookie was carried: %v", got)
	}
}

func TestForwardRequireHeaderSkipsTheOthersSilently(t *testing.T) {
	external := newHeaderServer(t, http.StatusOK)
	r := newRig(t, func(o *Options) {
		o.ForwardEndpoint, o.ForwardRequireHeader = external.URL, "x-ropeshift-telemetry"
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.c.forwarder.run(ctx)
	r.postWith(nil)
	r.postWith(map[string]string{"x-ropeshift-telemetry": "tok"})
	waitFor(t, "the forward", func() bool { return len(external.seen()) == 1 })
	time.Sleep(50 * time.Millisecond)
	if len(external.seen()) != 1 || r.c.Stats().ForwardFails != 0 {
		t.Errorf("posts = %d, stats = %+v", len(external.seen()), r.c.Stats())
	}
}

func TestForwardFailureIsLoggedOncePerStreakWithoutSecrets(t *testing.T) {
	external := newHeaderServer(t, http.StatusUnauthorized)
	var logs strings.Builder
	var mu sync.Mutex
	logger := slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return logs.Write(p)
	}), nil))
	r := newRig(t, func(o *Options) { o.ForwardEndpoint = external.URL })
	r.host.logger = logger
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.c.forwarder.run(ctx)
	for i := 0; i < 3; i++ {
		r.postWith(map[string]string{"x-ropeshift-telemetry": "sekrit"})
	}
	waitFor(t, "three failures", func() bool { return r.c.Stats().ForwardFails == 3 })
	external.setStatus(http.StatusOK)
	r.postWith(map[string]string{"x-ropeshift-telemetry": "sekrit"})
	waitFor(t, "the recovery", func() bool { return r.c.Stats().Forwarded == 1 })
	mu.Lock()
	defer mu.Unlock()
	out := logs.String()
	if n := strings.Count(out, "forwarding telemetry failed"); n != 1 {
		t.Errorf("failure logged %d times: %s", n, out)
	}
	if !strings.Contains(out, "refused the request (authentication)") || !strings.Contains(out, "recovered") {
		t.Errorf("log = %s", out)
	}
	if strings.Contains(out, "sekrit") {
		t.Errorf("the token is in the log: %s", out)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
