// Copied from RopeShift internal/adapters/otel/otlp.go at a830cb4 (Flatten, metricRecords, logRecord).

package otel

import (
	"sort"
	"strconv"
	"strings"
)

// Temporality of a metric's data points.
const (
	Delta      = "delta"
	Cumulative = "cumulative"
)

// Record is one data point or log record of a request, flattened: the resource's and the scope's attributes
// under the record's own. It is what atcd labels and aggregates.
type Record struct {
	Signal Signal
	// Name is the metric's name, or the log record's event name.
	Name string
	// Scope is the instrumentation scope's name.
	Scope string
	// At is the record's time in epoch milliseconds: the data point's time, or the log record's. It is 0 when the
	// sender gave none, and the caller then uses the arrival time ([Batch.ReceivedAt]).
	At int64
	// StartAt is the start of a data point's series in epoch milliseconds, 0 when absent.
	StartAt int64
	// Metric data point fields. Kind is the shape of the metric: sum, gauge, histogram, exponentialHistogram or
	// summary. Value is the point's number, or a histogram's sum, and is nil when the point has none. Temporality
	// is Delta, Cumulative or empty. Monotonic is the metric's isMonotonic. Count is a histogram's count.
	Kind        string
	Unit        string
	Value       *float64
	Temporality string
	Monotonic   bool
	Count       int64
	// Log record fields, after redaction: Body is the event name, or empty.
	Severity string
	Body     string
	// Attributes are the merged resource, scope and point attributes, the point's winning on a clash. Values are
	// strings, int64, float64, bool, lists or maps. Label keys of the resource are not in it.
	Attributes map[string]any
}

// String returns an attribute that is a string, or "".
func (r Record) String(key string) string {
	s, _ := r.Attributes[key].(string)
	return s
}

// Int returns an attribute that is a whole number, or 0.
func (r Record) Int(key string) int64 {
	n, _ := r.Attributes[key].(int64)
	return n
}

// SessionID returns the provider session ID the record carries: Claude Code's session.id, or Codex's
// conversation.id. It is "" for a Codex metric, which carries none.
func (r Record) SessionID() string {
	if id := r.String(AttrSessionID); id != "" {
		return id
	}
	return r.String(AttrConversationID)
}

// Provider returns claude or codex from the name's prefix, and "" for a name of neither.
func (r Record) Provider() string {
	switch {
	case strings.HasPrefix(r.Name, PrefixClaude):
		return "claude"
	case strings.HasPrefix(r.Name, PrefixCodex):
		return "codex"
	}
	return ""
}

// SeriesKey identifies the series a metric point belongs to: its name and its attributes, in a fixed order. A
// cumulative series is remembered by this key, so that only its increase is added.
func (r Record) SeriesKey() string {
	keys := make([]string, 0, len(r.Attributes))
	for key := range r.Attributes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(r.Name)
	for _, key := range keys {
		b.WriteByte(0)
		b.WriteString(key)
		b.WriteByte('=')
		b.WriteString(stringOf(r.Attributes[key]))
	}
	return b.String()
}

func stringOf(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	case nil:
		return ""
	}
	return "?"
}

// Flatten turns a request into one record per data point or log record. The resource's attributes that are labels
// (host.name, ropeshift.*, lab.*, session.id) are ignored, because atcd sets every label itself and a CLI's
// resource value for one must never stand in for it (metrics.md, "Claude Code").
func Flatten(r Request) []Record {
	var out []Record
	for _, resource := range list(r.Body[r.Signal.resourceKey()]) {
		resourceAttributes := withoutLabels(attributes(object(resource["resource"])["attributes"]))
		for _, scope := range list(resource[r.Signal.scopeKey()]) {
			scopeObject := object(scope["scope"])
			merged := merge(resourceAttributes, attributes(scopeObject["attributes"]))
			scopeName, _ := scopeObject["name"].(string)
			for _, item := range list(scope[r.Signal.itemKey()]) {
				switch r.Signal {
				case Metrics:
					out = append(out, metricRecords(item, merged, scopeName)...)
				case Logs:
					out = append(out, logRecord(item, merged, scopeName))
				}
			}
		}
	}
	return out
}

func withoutLabels(attrs map[string]any) map[string]any {
	for _, key := range LabelKeys() {
		delete(attrs, key)
	}
	return attrs
}

// metricKinds are the data shapes a metric can hold.
var metricKinds = []string{"sum", "gauge", "histogram", "exponentialHistogram", "summary"}

func metricRecords(metric map[string]any, base map[string]any, scope string) []Record {
	name, _ := metric["name"].(string)
	unit, _ := metric["unit"].(string)
	var out []Record
	for _, kind := range metricKinds {
		data, ok := metric[kind].(map[string]any)
		if !ok {
			continue
		}
		temporality := ""
		switch integer(data["aggregationTemporality"]) {
		case 1:
			temporality = Delta
		case 2:
			temporality = Cumulative
		}
		monotonic, _ := data["isMonotonic"].(bool)
		for _, point := range list(data["dataPoints"]) {
			record := Record{
				Signal: Metrics, Name: name, Scope: scope, Kind: kind, Unit: unit, Temporality: temporality, Monotonic: monotonic,
				At: nanos(point["timeUnixNano"]) / 1e6, StartAt: nanos(point["startTimeUnixNano"]) / 1e6,
				Attributes: merge(base, attributes(point["attributes"])),
			}
			if count, ok := point["count"]; ok {
				record.Count = integer(count)
			}
			if v, has := pointValue(kind, point); has {
				record.Value = &v
			}
			out = append(out, record)
		}
	}
	return out
}

func pointValue(kind string, point map[string]any) (float64, bool) {
	if kind == "sum" || kind == "gauge" {
		if v, ok := number(point["asDouble"]); ok {
			return v, true
		}
		return number(point["asInt"])
	}
	return number(point["sum"])
}

func logRecord(record map[string]any, base map[string]any, scope string) Record {
	merged := merge(base, attributes(record["attributes"]))
	name, _ := record["eventName"].(string)
	body, _ := anyValue(record["body"]).(string)
	if name == "" && body != "" && !strings.ContainsAny(body, " \n\t") {
		name = body
	}
	if name == "" {
		name, _ = merged[AttrEventName].(string)
	}
	at := nanos(record["timeUnixNano"])
	if at == 0 {
		at = nanos(record["observedTimeUnixNano"])
	}
	severity, _ := record["severityText"].(string)
	return Record{Signal: Logs, Name: name, Scope: scope, At: at / 1e6, Severity: severity, Body: body, Attributes: merged}
}
