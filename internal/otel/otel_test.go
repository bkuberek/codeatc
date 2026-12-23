package otel_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/otel"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// sink keeps what the receiver hands it.
type sink struct {
	mu      sync.Mutex
	batches []otel.Batch
	err     error
}

func (s *sink) Accept(b otel.Batch) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	s.batches = append(s.batches, b)
	return nil
}

func (s *sink) all() []otel.Batch {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.batches)
}

// post sends a request to a receiver as an exporter would, from a loopback host.
func post(t *testing.T, r http.Handler, path, contentType string, body []byte, mutate ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7319"+path, bytes.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for _, m := range mutate {
		m(req)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestTheReceiverTakesJSONOnItsTwoRoutesAndAnswersEmptyObject(t *testing.T) {
	s := &sink{}
	receiver := otel.NewReceiver(s, otel.WithClock(func() time.Time { return time.UnixMilli(1765690000000) }))
	for _, route := range [][2]string{{"/v1/metrics", "claude_metrics.json"}, {"/v1/logs", "claude_logs.json"}} {
		path, name := route[0], route[1]
		rec := post(t, receiver, path, "application/json; charset=utf-8", fixture(t, name))
		if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "{}" || rec.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s answered %d %q", path, rec.Code, rec.Body)
		}
	}
	batches := s.all()
	if len(batches) != 2 || batches[0].Signal != otel.Metrics || batches[1].Signal != otel.Logs {
		t.Fatalf("batches %+v", batches)
	}
	if !batches[0].ReceivedAt.Equal(time.UnixMilli(1765690000000)) || len(batches[0].Records) != 4 || len(batches[1].Records) != 3 {
		t.Errorf("first batch: %s, %d records; second %d records", batches[0].ReceivedAt, len(batches[0].Records), len(batches[1].Records))
	}
}

func TestTheReceiverRefusesWhatItCannotTake(t *testing.T) {
	s := &sink{}
	receiver := otel.NewReceiver(s)
	good := fixture(t, "claude_metrics.json")
	huge := []byte(`{"resourceMetrics":[],"pad":"` + strings.Repeat("a", otel.MaxBodyBytes) + `"}`)
	tests := []struct {
		name   string
		path   string
		method string
		ctype  string
		body   []byte
		mutate func(*http.Request)
		want   int
	}{
		{"traces are not served", "/v1/traces", http.MethodPost, "application/json", good, nil, 404},
		{"another route", "/v1/other", http.MethodPost, "application/json", good, nil, 404},
		{"the root", "/", http.MethodPost, "application/json", good, nil, 404},
		{"a path under a route", "/v1/metrics/x", http.MethodPost, "application/json", good, nil, 404},
		{"protobuf", "/v1/metrics", http.MethodPost, "application/x-protobuf", []byte{0x0a, 0x00}, nil, 415},
		{"no content type", "/v1/metrics", http.MethodPost, "", good, nil, 415},
		{"text", "/v1/metrics", http.MethodPost, "text/plain", good, nil, 415},
		{"malformed JSON", "/v1/metrics", http.MethodPost, "application/json", []byte(`{"resourceMetrics": [`), nil, 400},
		{"not an object", "/v1/metrics", http.MethodPost, "application/json", []byte(`[]`), nil, 400},
		{"null", "/v1/logs", http.MethodPost, "application/json", []byte(`null`), nil, 400},
		{"the other signal's body", "/v1/logs", http.MethodPost, "application/json", good, nil, 400},
		{"two values", "/v1/metrics", http.MethodPost, "application/json", []byte(`{} {}`), nil, 400},
		{"over 4 MiB", "/v1/metrics", http.MethodPost, "application/json", huge, nil, 413},
		{"a GET", "/v1/metrics", http.MethodGet, "application/json", nil, nil, 405},
		{"an unknown encoding", "/v1/metrics", http.MethodPost, "application/json", good, func(r *http.Request) { r.Header.Set("Content-Encoding", "br") }, 415},
		{"damaged gzip", "/v1/metrics", http.MethodPost, "application/json", good, func(r *http.Request) { r.Header.Set("Content-Encoding", "gzip") }, 400},
		{"a browser's request", "/v1/metrics", http.MethodPost, "application/json", good, func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }, 403},
		{"another host name", "/v1/metrics", http.MethodPost, "application/json", good, func(r *http.Request) { r.Host = "rebind.example:7319" }, 403},
		{"a LAN address", "/v1/metrics", http.MethodPost, "application/json", good, func(r *http.Request) { r.Host = "192.168.1.5:7319" }, 403},
	}
	for _, tt := range tests {
		req := httptest.NewRequest(tt.method, "http://127.0.0.1:7319"+tt.path, bytes.NewReader(tt.body))
		if tt.ctype != "" {
			req.Header.Set("Content-Type", tt.ctype)
		}
		if tt.mutate != nil {
			tt.mutate(req)
		}
		rec := httptest.NewRecorder()
		receiver.ServeHTTP(rec, req)
		if rec.Code != tt.want {
			t.Errorf("%s: status %d, want %d (%s)", tt.name, rec.Code, tt.want, strings.TrimSpace(rec.Body.String()))
		}
	}
	if rec := post(t, receiver, "/v1/metrics", "application/json", good, func(r *http.Request) { r.Method = http.MethodGet }); rec.Header().Get("Allow") != "POST" {
		t.Errorf("a refused method does not name POST: %q", rec.Header().Get("Allow"))
	}
	if n := len(s.all()); n != 0 {
		t.Errorf("%d refused requests reached the sink", n)
	}
	// An empty export is valid OTLP and is accepted.
	if rec := post(t, receiver, "/v1/metrics", "application/json", []byte(`{}`)); rec.Code != http.StatusOK {
		t.Errorf("an empty export answered %d", rec.Code)
	}
	// Hosts that are loopback in every spelling are accepted.
	for _, host := range []string{"127.0.0.1:7319", "localhost:7319", "[::1]:7319", "127.0.0.1", "localhost"} {
		if rec := post(t, receiver, "/v1/metrics", "application/json", good, func(r *http.Request) { r.Host = host }); rec.Code != http.StatusOK {
			t.Errorf("host %q answered %d", host, rec.Code)
		}
	}
}

func gz(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A gzip body is decoded, within the same limit, so a small body cannot expand without bound.
func TestGzipBodiesAreDecodedWithinTheLimit(t *testing.T) {
	s := &sink{}
	receiver := otel.NewReceiver(s)
	withGzip := func(r *http.Request) { r.Header.Set("Content-Encoding", "gzip") }
	if rec := post(t, receiver, "/v1/metrics", "application/json", gz(t, fixture(t, "claude_metrics.json")), withGzip); rec.Code != http.StatusOK {
		t.Errorf("a gzip body answered %d: %s", rec.Code, rec.Body)
	}
	bomb := gz(t, []byte(`{"resourceMetrics":[],"pad":"`+strings.Repeat("a", otel.MaxBodyBytes)+`"}`))
	if len(bomb) > otel.MaxBodyBytes/10 {
		t.Fatalf("the test's bomb is %d bytes: it must be small", len(bomb))
	}
	if rec := post(t, receiver, "/v1/metrics", "application/json", bomb, withGzip); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("a gzip bomb answered %d", rec.Code)
	}
	if n := len(s.all()); n != 1 {
		t.Errorf("%d requests reached the sink, want only the good one", n)
	}
}

func TestASinkThatCannotTakeTheRequestMakesTheCLITryAgain(t *testing.T) {
	var reported error
	s := &sink{err: errors.New("queue full")}
	receiver := otel.NewReceiver(s, otel.WithReporter(func(err error) { reported = err }))
	rec := post(t, receiver, "/v1/metrics", "application/json", fixture(t, "claude_metrics.json"))
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
		t.Errorf("answered %d with Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
	if reported == nil || !strings.Contains(reported.Error(), "queue full") {
		t.Errorf("reported %v", reported)
	}
	if strings.Contains(rec.Body.String(), "queue full") {
		t.Error("the answer repeats the sink's error")
	}
}

// The test of metrics.md, "Redaction": a record that carries every deleted attribute reaches neither the sink's
// records nor the request that would be forwarded.
func TestNoSensitiveAttributeSurvivesRedaction(t *testing.T) {
	s := &sink{}
	receiver := otel.NewReceiver(s)
	if rec := post(t, receiver, "/v1/logs", "application/json", fixture(t, "every_sensitive_attribute.json")); rec.Code != http.StatusOK {
		t.Fatalf("answered %d: %s", rec.Code, rec.Body)
	}
	batch := s.all()[0]
	forwarded, err := batch.Request.Encode()
	if err != nil {
		t.Fatal(err)
	}
	stored, err := json.Marshal(batch.Records)
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"the forwarded request": string(forwarded), "the stored records": string(stored)} {
		if strings.Contains(text, "TOPSECRET") {
			t.Errorf("%s still holds a secret: %s", name, text)
		}
		for _, deleted := range []string{`"user.email"`, `"user.account_uuid"`, `"user.account_id"`, `"user.id"`, `"organization.id"`, `"prompt"`, `"arguments"`, `"output"`, `"last_agent_message"`, `"request_body"`, `"response_body"`} {
			if strings.Contains(text, deleted) {
				t.Errorf("%s still names %s", name, deleted)
			}
		}
	}
	// What redaction keeps, it keeps.
	for _, kept := range []string{`"prompt_length"`, `"success"`, `"session.id"`, `"unrelated"`} {
		if !strings.Contains(string(forwarded), kept) {
			t.Errorf("the forwarded request lost %s", kept)
		}
	}
	record := batch.Records[0]
	if record.Int("prompt_length") != 42 || record.Attributes["success"] != true || record.String("session.id") != "keep-me" {
		t.Errorf("kept attributes %+v", record.Attributes)
	}
	// The body was text, not an event name, so it is an empty string.
	if record.Body != "" {
		t.Errorf("the record kept its body %q", record.Body)
	}
}

func TestRedactDoesNotChangeItsInput(t *testing.T) {
	request, err := otel.Decode(otel.Logs, fixture(t, "every_sensitive_attribute.json"))
	if err != nil {
		t.Fatal(err)
	}
	before, _ := request.Encode()
	redacted := request.Redact()
	after, _ := request.Encode()
	if !bytes.Equal(before, after) {
		t.Error("Redact modified the request it was given")
	}
	if text, _ := redacted.Encode(); bytes.Equal(text, before) {
		t.Error("Redact changed nothing")
	}
}

func TestLogBodiesKeepOnlyEventNames(t *testing.T) {
	logs := fixture(t, "claude_logs.json")
	request, err := otel.Decode(otel.Logs, logs)
	if err != nil {
		t.Fatal(err)
	}
	var names, bodies []string
	for _, record := range otel.Flatten(request.Redact()) {
		names = append(names, record.Name)
		bodies = append(bodies, record.Body)
	}
	wantBodies := []string{"claude_code.api_request", "claude_code.user_prompt", ""}
	if !slices.Equal(bodies, wantBodies) {
		t.Errorf("bodies %q, want %q", bodies, wantBodies)
	}
	if names[0] != "claude_code.api_request" || names[1] != "claude_code.user_prompt" {
		t.Errorf("names %q", names)
	}
	// A body that starts with an event name and goes on is text.
	smuggled := []byte(`{"resourceLogs":[{"scopeLogs":[{"logRecords":[{"body":{"stringValue":"claude_code.api_request and then a secret"}},{"body":{"intValue":5}},{"body":{"kvlistValue":{"values":[]}}}]}]}]}`)
	request, err = otel.Decode(otel.Logs, smuggled)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range otel.Flatten(request.Redact()) {
		if record.Body != "" {
			t.Errorf("a body %q got through", record.Body)
		}
	}
}

func TestClaudeMetricsFlattenToLabeledReadyRecords(t *testing.T) {
	request, err := otel.Decode(otel.Metrics, fixture(t, "claude_metrics.json"))
	if err != nil {
		t.Fatal(err)
	}
	records := otel.Flatten(request.Redact())
	if len(records) != 4 {
		t.Fatalf("%d records", len(records))
	}
	input := records[0]
	if input.Name != otel.MetricClaudeTokenUsage || input.Provider() != "claude" || input.SessionID() != "6f1c0000-0000-4000-8000-000000000000" {
		t.Errorf("first record %+v", input)
	}
	if input.Kind != "sum" || input.Temporality != otel.Delta || !input.Monotonic || input.Unit != "tokens" || input.Value == nil || *input.Value != 1200 {
		t.Errorf("first record's data %+v", input)
	}
	if input.At != 1765689960123 || input.StartAt != 1765689950000 {
		t.Errorf("times %d, %d (epoch milliseconds)", input.At, input.StartAt)
	}
	if input.String(otel.AttrTokenType) != otel.TokenInput || input.String(otel.AttrModel) != "claude-opus-5-5" || input.Scope != "com.anthropic.claude_code" {
		t.Errorf("attributes %+v scope %q", input.Attributes, input.Scope)
	}
	// 64-bit integers arrive as strings and as numbers, and both read whole.
	if cacheRead := records[1]; cacheRead.Value == nil || *cacheRead.Value != 48000 || cacheRead.String(otel.AttrTokenType) != otel.TokenCacheRead {
		t.Errorf("second record %+v", cacheRead)
	}
	if cost := records[2]; cost.Temporality != otel.Cumulative || cost.Value == nil || *cost.Value != 0.0421 {
		t.Errorf("cost record %+v", cost)
	}
	// Identity is gone, and a CLI cannot name its own labels on the resource.
	for _, record := range records {
		for _, key := range append(otel.LabelKeys(), "user.email", "user.account_uuid") {
			if key == otel.LabelSessionID {
				continue
			}
			if _, ok := record.Attributes[key]; ok {
				t.Errorf("%s keeps the attribute %s", record.Name, key)
			}
		}
	}
	first, again := records[0].SeriesKey(), records[0].SeriesKey()
	if first == records[1].SeriesKey() || first != again {
		t.Error("series keys do not tell two series apart, or are not stable")
	}
}

func TestCodexMetricsAndLogs(t *testing.T) {
	metrics, err := otel.Decode(otel.Metrics, fixture(t, "codex_metrics.json"))
	if err != nil {
		t.Fatal(err)
	}
	records := otel.Flatten(metrics.Redact())
	if len(records) != 3 {
		t.Fatalf("%d metric records", len(records))
	}
	tokens, duration, tools := records[0], records[1], records[2]
	if tokens.Kind != "histogram" || tokens.Value == nil || *tokens.Value != 5300 || tokens.Count != 2 || tokens.Provider() != "codex" {
		t.Errorf("token record %+v", tokens)
	}
	// A Codex metric carries no thread ID, so atcd must attribute it itself.
	if tokens.SessionID() != "" || duration.SessionID() != "" {
		t.Error("a Codex metric reads as carrying a session ID")
	}
	if duration.Name != otel.MetricCodexTurnDuration || *duration.Value != 18250.5 {
		t.Errorf("duration record %+v", duration)
	}
	if tools.Attributes["success"] != true || tools.String("tool") != "shell" {
		t.Errorf("tool record %+v", tools.Attributes)
	}

	logs, err := otel.Decode(otel.Logs, fixture(t, "codex_logs.json"))
	if err != nil {
		t.Fatal(err)
	}
	logRecords := otel.Flatten(logs.Redact())
	if len(logRecords) != 2 || logRecords[0].Name != otel.EventCodexToolResult || logRecords[0].SessionID() != "0199-thread-id" {
		t.Fatalf("log records %+v", logRecords)
	}
	for _, record := range logRecords {
		if _, ok := record.Attributes["arguments"]; ok {
			t.Error("codex tool arguments survived")
		}
		if _, ok := record.Attributes["output"]; ok {
			t.Error("codex tool output survived")
		}
		if _, ok := record.Attributes["prompt"]; ok {
			t.Error("a prompt survived")
		}
	}
	if logRecords[1].Int("prompt_length") != 77 || logRecords[1].Name != otel.EventCodexUserPrompt {
		t.Errorf("the prompt event %+v", logRecords[1])
	}
}

func TestAttributeNamesFollowTheSpec(t *testing.T) {
	want := map[string]string{
		otel.LabelHostName: "host.name", otel.LabelWorker: "ropeshift.worker", otel.LabelProject: "ropeshift.project",
		otel.LabelLaneID: "ropeshift.lane.id", otel.LabelGeneration: "ropeshift.generation", otel.LabelSessionID: "session.id",
		otel.LabelProvider: "lab.provider", otel.LabelKind: "lab.kind", otel.LabelRole: "lab.role",
	}
	keys := otel.LabelKeys()
	if len(keys) != len(want) {
		t.Fatalf("%d label keys, want %d", len(keys), len(want))
	}
	for got, name := range want {
		if got != name || !slices.Contains(keys, name) {
			t.Errorf("label %q is not %q or is missing from LabelKeys", got, name)
		}
	}
	if otel.DefaultAddr != "127.0.0.1:7319" {
		t.Errorf("default address %q", otel.DefaultAddr)
	}
}

func TestListenIsLoopbackOnly(t *testing.T) {
	for _, bad := range []string{"0.0.0.0:0", ":0", "[::]:0", "192.168.1.201:0", "alpha.example.ts.net:0", "127.0.0.1", "", "100.64.0.1:0"} {
		if l, err := otel.Listen(bad); err == nil {
			_ = l.Close()
			t.Errorf("%q listened on %s", bad, l.Addr())
		} else if bad != "127.0.0.1" && bad != "" && !errors.Is(err, otel.ErrNotLoopback) {
			t.Errorf("%q: %v, want ErrNotLoopback", bad, err)
		}
	}
	for _, good := range []string{"127.0.0.1:0", "localhost:0", "[::1]:0"} {
		l, err := otel.Listen(good)
		if err != nil {
			if good == "[::1]:0" {
				t.Logf("no IPv6 loopback here: %v", err)
				continue
			}
			t.Errorf("%q: %v", good, err)
			continue
		}
		_ = l.Close()
	}
}

// The receiver on a real socket, as a CLI reaches it, and shut down by its context.
func TestServeAnswersOnALoopbackSocketAndStops(t *testing.T) {
	s := &sink{}
	listener, err := otel.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- otel.Serve(ctx, listener, otel.NewReceiver(s)) }()

	response, err := http.Post("http://"+listener.Addr().String()+"/v1/metrics", "application/json", bytes.NewReader(fixture(t, "codex_metrics.json")))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != "{}" {
		t.Errorf("answered %d %q", response.StatusCode, body)
	}
	if len(s.all()) != 1 {
		t.Errorf("%d batches", len(s.all()))
	}
	cancel()
	select {
	case err := <-served:
		if err != nil {
			t.Errorf("Serve ended with %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not stop")
	}
	if again, err := http.Post("http://"+listener.Addr().String()+"/v1/metrics", "application/json", strings.NewReader("{}")); err == nil {
		_ = again.Body.Close()
		t.Error("the receiver still answers after it stopped")
	}
}
