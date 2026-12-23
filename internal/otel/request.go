// Copied from RopeShift internal/adapters/otel/otlp.go at a830cb4 (Decode, the JSON helpers).

// Package otel is atcd's OpenTelemetry receiver: OTLP over HTTP with JSON, which is what Claude Code and Codex
// are set to send to `127.0.0.1:7319` (metrics.md, "Local OTLP receiver"). It parses a request, redacts it, and
// hands it to a Sink; labeling, rollups and buffering are the Sink's. It keeps only the JSON encoding, so it
// needs no protobuf or gRPC code, and it never serves traces.
//
// The package also holds the attribute and metric names of the telemetry (names.go).
package otel

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
)

// Signal is one of the OTLP signals the receiver serves, as its URL path names it.
type Signal string

// The signals. Traces are not served: Codex's trace_exporter stays none and Claude Code sends none.
const (
	Metrics Signal = "metrics"
	Logs    Signal = "logs"
)

// Signals lists them in a fixed order.
func Signals() []Signal { return []Signal{Metrics, Logs} }

// Path is the URL path of the signal's export route.
func (s Signal) Path() string { return "/v1/" + string(s) }

// resourceKey is the top-level field of each signal's request.
func (s Signal) resourceKey() string {
	if s == Metrics {
		return "resourceMetrics"
	}
	return "resourceLogs"
}

func (s Signal) scopeKey() string {
	if s == Metrics {
		return "scopeMetrics"
	}
	return "scopeLogs"
}

func (s Signal) itemKey() string {
	if s == Metrics {
		return "metrics"
	}
	return "logRecords"
}

// Request is one export request, held as decoded JSON. What is forwarded differs from what arrived only by
// what redaction deletes, so vendor telemetry stays uninterpreted.
type Request struct {
	Signal Signal
	Body   map[string]any
}

// Decode reads one OTLP/HTTP JSON request body. Numbers stay as they were written, because a 64-bit
// integer travels as a string or a number and neither may lose a digit.
func Decode(signal Signal, raw []byte) (Request, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var body map[string]any
	if err := decoder.Decode(&body); err != nil {
		return Request{}, fmt.Errorf("an OTLP %s request: %w", signal, err)
	}
	if body == nil {
		return Request{}, fmt.Errorf("an OTLP %s request holds nothing", signal)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return Request{}, fmt.Errorf("an OTLP %s request holds more than one JSON value", signal)
	}
	if _, ok := body[signal.resourceKey()]; !ok && len(body) > 0 {
		return Request{}, fmt.Errorf("an OTLP %s request has no %s", signal, signal.resourceKey())
	}
	return Request{Signal: signal, Body: body}, nil
}

// Encode writes a request back as JSON.
func (r Request) Encode() ([]byte, error) { return json.Marshal(r.Body) }

// list reads a JSON array of objects, skipping anything that is not an object.
func list(node any) []map[string]any {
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

func merge(layers ...map[string]any) map[string]any {
	out := map[string]any{}
	for _, layer := range layers {
		for key, value := range layer {
			out[key] = value
		}
	}
	return out
}

// attributes reads an OTLP key-value list.
func attributes(node any) map[string]any {
	out := map[string]any{}
	for _, pair := range list(node) {
		key, _ := pair["key"].(string)
		if key == "" {
			continue
		}
		out[key] = anyValue(pair["value"])
	}
	return out
}

// anyValue reads an OTLP AnyValue into a plain value: a string, an int64, a float64, a bool, a list,
// or a map. A 64-bit integer arrives as a string or a number, and both read as int64.
func anyValue(node any) any {
	value := object(node)
	switch {
	case value == nil:
		return nil
	case value["stringValue"] != nil:
		text, _ := value["stringValue"].(string)
		return text
	case value["intValue"] != nil:
		return integer(value["intValue"])
	case value["doubleValue"] != nil:
		v, _ := number(value["doubleValue"])
		return v
	case value["boolValue"] != nil:
		b, _ := value["boolValue"].(bool)
		return b
	case value["bytesValue"] != nil:
		text, _ := value["bytesValue"].(string)
		return text
	case value["arrayValue"] != nil:
		var out []any
		for _, item := range list(object(value["arrayValue"])["values"]) {
			out = append(out, anyValue(item))
		}
		return out
	case value["kvlistValue"] != nil:
		return attributes(object(value["kvlistValue"])["values"])
	}
	return nil
}

func integer(node any) int64 {
	switch value := node.(type) {
	case json.Number:
		if n, err := value.Int64(); err == nil {
			return n
		}
		f, _ := value.Float64()
		return int64(f)
	case string:
		n, _ := strconv.ParseInt(value, 10, 64)
		return n
	case float64:
		return int64(value)
	case int64:
		return value
	}
	return 0
}

func number(node any) (float64, bool) {
	switch value := node.(type) {
	case json.Number:
		f, err := value.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(value, 64)
		return f, err == nil
	case float64:
		return value, true
	case int64:
		return float64(value), true
	}
	return 0, false
}

// nanos reads a time in nanoseconds since the epoch.
func nanos(node any) int64 {
	if n := integer(node); n != 0 {
		return n
	}
	f, _ := number(node)
	if f > math.MaxInt64 || f < 0 {
		return 0
	}
	return int64(f)
}
