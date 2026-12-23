package usage

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/otel"
)

// forwardQueue bounds the requests that wait to be posted; a request that finds it full is dropped and counted.
const (
	forwardQueue   = 256
	forwardTimeout = 5 * time.Second
)

// forwarder posts the redacted OTLP to an external collector when otlp_forward_endpoint is set (metrics.md,
// "Optional forwarding"). It sends the request as the CLI wrote it, every record included, minus what redaction
// deletes; with Options.ForwardLabels it also adds the labels. It is best effort: a failed post is logged and
// counted, never retried or buffered, and it never delays the rollups, because it works from a queue of its own.
type forwarder struct {
	endpoint string
	http     *http.Client
	c        *Collector
	queue    chan otel.Batch
	// failing is true from the first failed post of a streak to the next success; only run's goroutine uses it.
	failing bool
}

// neverForwarded are headers that describe the hop to atcd, not the telemetry, or carry a browser's identity.
var neverForwarded = map[string]bool{
	"Host": true, "Content-Length": true, "Content-Type": true, "Content-Encoding": true, "Connection": true,
	"Origin": true, "Cookie": true, "Set-Cookie": true, "Transfer-Encoding": true, "Accept-Encoding": true,
}

// forwardable reports whether a header of the received request goes on to the forward target: every x-* header
// and the ones ATCD_OTLP_FORWARD_PASS_HEADERS names, never one of neverForwarded.
func (f *forwarder) forwardable(name string) bool {
	name = http.CanonicalHeaderKey(name)
	if neverForwarded[name] {
		return false
	}
	if strings.HasPrefix(name, "X-") {
		return true
	}
	for _, pass := range f.c.opts.ForwardPassHeaders {
		if http.CanonicalHeaderKey(strings.TrimSpace(pass)) == name {
			return true
		}
	}
	return false
}

// wanted reports whether a batch is forwarded: always, unless a header is required and the batch lacks it.
func (f *forwarder) wanted(batch otel.Batch) bool {
	required := f.c.opts.ForwardRequireHeader
	return required == "" || batch.Header.Get(required) != ""
}

func newForwarder(opts Options, c *Collector) *forwarder {
	f := &forwarder{endpoint: strings.TrimRight(opts.ForwardEndpoint, "/"), c: c, http: opts.HTTP}
	if f.endpoint == "" {
		return f
	}
	if f.http == nil {
		f.http = &http.Client{Timeout: forwardTimeout}
	}
	f.queue = make(chan otel.Batch, forwardQueue)
	return f
}

// offer queues a request for forwarding, or counts it as lost when the queue is full.
func (f *forwarder) offer(batch otel.Batch) {
	if f.queue == nil || !f.wanted(batch) {
		return
	}
	select {
	case f.queue <- batch:
	default:
		f.c.mu.Lock()
		f.c.stats.ForwardFails++
		f.c.mu.Unlock()
	}
}

func (f *forwarder) run(ctx context.Context) {
	if f.queue == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case batch := <-f.queue:
			f.post(ctx, batch)
		}
	}
}

func (f *forwarder) post(ctx context.Context, batch otel.Batch) {
	var body []byte
	var err error
	if f.c.opts.ForwardLabels {
		body, err = f.labeled(batch)
	} else {
		body, err = batch.Request.Encode()
	}
	if err == nil {
		err = f.send(ctx, batch, body)
	}
	f.c.mu.Lock()
	if err != nil {
		f.c.stats.ForwardFails++
	} else {
		f.c.stats.Forwarded++
	}
	f.c.mu.Unlock()
	f.report(batch.Signal, err)
}

// report logs a failure once per streak and the recovery that ends it. The error names a status, never a body
// or a header value: the request holds telemetry and a token.
func (f *forwarder) report(signal otel.Signal, err error) {
	switch {
	case err != nil && !f.failing:
		f.failing = true
		f.c.log().Warn("forwarding telemetry failed", "signal", signal, "error", err)
	case err == nil && f.failing:
		f.failing = false
		f.c.log().Info("forwarding telemetry recovered", "signal", signal)
	}
}

func (f *forwarder) send(ctx context.Context, batch otel.Batch, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, forwardTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.endpoint+batch.Signal.Path(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	for name, values := range batch.Header {
		if f.forwardable(name) {
			req.Header[http.CanonicalHeaderKey(name)] = slices.Clone(values)
		}
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &statusError{code: resp.StatusCode}
	}
	return nil
}

type statusError struct{ code int }

func (e *statusError) Error() string {
	if e.code == http.StatusUnauthorized || e.code == http.StatusForbidden {
		return "the forward target refused the request (authentication)"
	}
	return "the collector answered " + strconv.Itoa(e.code)
}

// labeled returns the request as JSON with the labels of metrics.md added to each data point and log record.
// The request is the redacted one, so what it never held cannot be added back.
func (f *forwarder) labeled(batch otel.Batch) ([]byte, error) {
	raw, err := batch.Request.Encode()
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var body map[string]any
	if err := decoder.Decode(&body); err != nil {
		return nil, err
	}
	resourceKey, scopeKey, itemKey := "resourceMetrics", "scopeMetrics", "metrics"
	if batch.Signal == otel.Logs {
		resourceKey, scopeKey, itemKey = "resourceLogs", "scopeLogs", "logRecords"
	}
	for _, resource := range objects(body[resourceKey]) {
		resourceObject := object(resource["resource"])
		resourceAttrs := attributeValues(resourceObject["attributes"])
		if resourceObject != nil {
			resourceObject["attributes"] = withoutLabelKeys(resourceObject["attributes"])
		}
		for _, scope := range objects(resource[scopeKey]) {
			for _, item := range objects(scope[itemKey]) {
				if batch.Signal == otel.Logs {
					f.labelElement(item, resourceAttrs, providerOfLog(item))
					continue
				}
				name, _ := item["name"].(string)
				provider := providerOfName(name)
				for _, shape := range []string{"sum", "gauge", "histogram", "exponentialHistogram", "summary"} {
					for _, point := range objects(object(item[shape])["dataPoints"]) {
						f.labelElement(point, resourceAttrs, provider)
					}
				}
			}
		}
	}
	return json.Marshal(body)
}

// labelElement sets the labels on one data point or log record.
func (f *forwarder) labelElement(element map[string]any, resourceAttrs map[string]string, provider string) {
	own := attributeValues(element["attributes"])
	psid := own[otel.AttrSessionID]
	if psid == "" {
		psid = own[otel.AttrConversationID]
	}
	if psid == "" {
		psid = resourceAttrs[otel.AttrSessionID]
	}
	if psid == "" {
		psid = resourceAttrs[otel.AttrConversationID]
	}
	var info *SessionInfo
	if psid != "" && provider != "" {
		if found, ok := f.c.dir.find(provider, psid); ok {
			info = &found
		}
	}
	existing, _ := element["attributes"].([]any)
	for key, value := range labels(f.c.opts.Machine, provider, psid, info) {
		existing = setAttribute(existing, key, value)
	}
	element["attributes"] = existing
}

// withoutLabelKeys drops the labels from a resource's attribute list: atcd sets every label itself, and a
// resource value for one must not stand beside it.
func withoutLabelKeys(node any) any {
	list, ok := node.([]any)
	if !ok {
		return node
	}
	kept := make([]any, 0, len(list))
	for _, item := range list {
		if pair, ok := item.(map[string]any); ok {
			if key, _ := pair["key"].(string); slices.Contains(otel.LabelKeys(), key) {
				continue
			}
		}
		kept = append(kept, item)
	}
	return kept
}

// setAttribute sets a key in an OTLP key-value list, replacing a value the CLI sent.
func setAttribute(list []any, key string, value any) []any {
	var encoded map[string]any
	switch v := value.(type) {
	case int64:
		encoded = map[string]any{"intValue": strconv.FormatInt(v, 10)}
	default:
		encoded = map[string]any{"stringValue": v}
	}
	for _, item := range list {
		if pair, ok := item.(map[string]any); ok && pair["key"] == key {
			pair["value"] = encoded
			return list
		}
	}
	return append(list, map[string]any{"key": key, "value": encoded})
}

func objects(node any) []map[string]any {
	items, _ := node.([]any)
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func object(node any) map[string]any {
	m, _ := node.(map[string]any)
	return m
}

// attributeValues reads the string values of an OTLP key-value list.
func attributeValues(node any) map[string]string {
	out := map[string]string{}
	for _, pair := range objects(node) {
		key, _ := pair["key"].(string)
		if s, ok := object(pair["value"])["stringValue"].(string); ok && key != "" {
			out[key] = s
		}
	}
	return out
}

func providerOfName(name string) string {
	switch {
	case strings.HasPrefix(name, otel.PrefixClaude):
		return "claude"
	case strings.HasPrefix(name, otel.PrefixCodex):
		return "codex"
	}
	return ""
}

// providerOfLog finds the provider of a log record from its event name.
func providerOfLog(record map[string]any) string {
	if name, ok := record["eventName"].(string); ok {
		return providerOfName(name)
	}
	if name := attributeValues(record["attributes"])[otel.AttrEventName]; name != "" {
		return providerOfName(name)
	}
	if body, ok := object(record["body"])["stringValue"].(string); ok {
		return providerOfName(body)
	}
	return ""
}
