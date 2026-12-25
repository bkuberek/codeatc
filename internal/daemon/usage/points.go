package usage

import (
	"math"
	"strconv"
	"strings"

	"github.com/bkuberek/codeatc/internal/otel"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// The token types of codex.turn.token_usage, the values of its `token_type` attribute. They are the strings of
// the 0.177.3 binary; the order of the others is the one the table of metrics.md gives.
const (
	attrCodexTokenType   = "token_type"
	codexInput           = "input"
	codexCachedInput     = "cached_input"
	codexCacheWriteInput = "cache_write_input"
	codexNonCachedInput  = "non_cached_input"
	codexOutput          = "output"
	codexReasoningOutput = "reasoning_output"
)

// Attributes of the events that the rollups read.
const (
	attrDurationMs  = "duration_ms"
	attrStatusCode  = "status_code"
	attrHTTPStatus  = "http.response.status_code"
	attrDecision    = "decision"
	attrToolName    = "tool_name"
	attrCodexTool   = "tool"
	attrSuccess     = "success"
	attrErrorText   = "error.message"
	attrCodexStatus = "status"
	attrResult      = "result"
	unknownLabel    = "unknown"
)

// The Detail keys of the codex tool calls and errors by status (data-model.md, "Usage snapshots").
const (
	resultOK    = "ok"
	resultError = "error"
)

// bucket is the sum of the points of one session, model and minute, before it becomes a usage.minute event.
// The counters are floats because a metric's value may be fractional; they are rounded when the minute closes.
type bucket struct {
	subscription protocol.UsageSubscription
	provider     string
	psid         string
	model        string
	minute       int64
	// info labels the bucket: the discovery record of its session when one was found for a point.
	info *SessionInfo

	input, output, cacheRead, cacheCreation, reasoning float64
	// The Codex token types, resolved when the minute closes: input is the non-cached input when Codex reports
	// it, and the input without the cached part otherwise.
	codexInput, codexCached, codexNonCached float64
	sawNonCached                            bool

	cost     float64
	hasCost  bool
	activeMs float64
	requests int
	errors   int
	detail   map[string]any
	points   int
}

func (b *bucket) addDetail(v float64, path ...string) {
	if v == 0 {
		return
	}
	node := b.detail
	for _, key := range path[:len(path)-1] {
		next, ok := node[key].(map[string]any)
		if !ok {
			next = map[string]any{}
			node[key] = next
		}
		node = next
	}
	last := path[len(path)-1]
	current, _ := node[last].(float64)
	node[last] = current + v
}

// add adds one point to the bucket. value and count are what the point increases by (see seriesTracker).
func (b *bucket) add(rec otel.Record, value float64, count int64) {
	b.points++
	switch b.provider {
	case protocol.ProviderClaude:
		b.addClaude(rec, value)
	case protocol.ProviderCodex:
		b.addCodex(rec, value, count)
	}
}

func (b *bucket) addClaude(rec otel.Record, value float64) {
	if rec.Signal == otel.Logs {
		switch rec.Name {
		case otel.EventClaudeAPIRequest:
			b.requests++
			b.addDetail(attrNumber(rec, attrDurationMs), protocol.DetailRequestMsSum)
		case otel.EventClaudeAPIError:
			b.errors++
			status := rec.String(attrStatusCode)
			if status == "" {
				status = stringAttr(rec, attrStatusCode, unknownLabel)
			}
			b.addDetail(1, protocol.DetailErrorsByStatus, status)
		}
		return
	}
	switch rec.Name {
	case otel.MetricClaudeTokenUsage:
		switch rec.String(otel.AttrTokenType) {
		case otel.TokenInput:
			b.input += value
		case otel.TokenOutput:
			b.output += value
		case otel.TokenCacheRead:
			b.cacheRead += value
		case otel.TokenCacheCreation:
			b.cacheCreation += value
		}
	case otel.MetricClaudeCostUsage:
		b.cost += value
		b.hasCost = true
	case otel.MetricClaudeActiveTime:
		b.activeMs += value * 1000
	case otel.MetricClaudeLinesOfCode:
		switch rec.String(otel.AttrTokenType) {
		case "added":
			b.addDetail(value, protocol.DetailLinesAdded)
		case "removed":
			b.addDetail(value, protocol.DetailLinesRemoved)
		}
	case otel.MetricClaudeCommitCount:
		b.addDetail(value, protocol.DetailCommits)
	case otel.MetricClaudePullRequests:
		b.addDetail(value, protocol.DetailPullRequests)
	case otel.MetricClaudeEditToolDecision:
		switch strings.ToLower(rec.String(attrDecision)) {
		case "accept":
			b.addDetail(value, protocol.DetailEditAccepted)
		case "reject":
			b.addDetail(value, protocol.DetailEditRejected)
		}
	}
}

func (b *bucket) addCodex(rec otel.Record, value float64, count int64) {
	if rec.Signal == otel.Logs {
		if rec.Name == otel.EventCodexAPIRequest {
			b.requests++
			b.addDetail(attrNumber(rec, attrDurationMs), protocol.DetailRequestMsSum)
			if codexRequestFailed(rec) {
				b.errors++
				b.addDetail(1, protocol.DetailErrorsByStatus, codexStatus(rec))
			}
		}
		return
	}
	switch rec.Name {
	case otel.MetricCodexTurnTokenUsage:
		switch rec.String(attrCodexTokenType) {
		case codexInput:
			b.codexInput += value
		case codexCachedInput:
			b.codexCached += value
			b.cacheRead += value
		case codexCacheWriteInput:
			b.cacheCreation += value
		case codexNonCachedInput:
			b.codexNonCached += value
			b.sawNonCached = true
		case codexOutput:
			b.output += value
		case codexReasoningOutput:
			b.reasoning += value
		}
	case otel.MetricCodexTurnCost:
		b.cost += value / 1e6
		b.hasCost = true
	case otel.MetricCodexTurnDuration:
		b.activeMs += value
		b.addDetail(value, protocol.DetailTurnMsSum)
		b.addDetail(float64(count), protocol.DetailTurnCount)
	case otel.MetricCodexTurnTTFT:
		b.addDetail(value, protocol.DetailTTFTMsSum)
		b.addDetail(float64(count), protocol.DetailTTFTCount)
	case otel.MetricCodexToolCall:
		tool := stringAttr(rec, attrCodexTool, stringAttr(rec, attrToolName, unknownLabel))
		b.addDetail(math.Max(value, 1), protocol.DetailToolCalls, tool, codexToolResult(rec))
	}
}

// finishTokens resolves the Codex input once the minute is complete.
func (b *bucket) finishTokens() {
	if b.provider != protocol.ProviderCodex {
		return
	}
	if b.sawNonCached {
		b.input = b.codexNonCached
		return
	}
	b.input = math.Max(b.codexInput-b.codexCached, 0)
}

// empty says the bucket holds nothing worth a rollup: a session.count point, say.
func (b *bucket) empty() bool {
	return b.input+b.output+b.cacheRead+b.cacheCreation+b.reasoning == 0 && !b.hasCost && b.activeMs == 0 &&
		b.requests == 0 && b.errors == 0 && len(b.detail) == 0
}

// codexRequestFailed says a codex.api_request event reports a failure: an explicit success of false, an HTTP
// status of 400 or more, or an error message. Unverified against a failing request: the fields are those of
// the Codex events that the documentation lists (metrics.md, "Rollups").
func codexRequestFailed(rec otel.Record) bool {
	if v, ok := rec.Attributes[attrSuccess]; ok {
		switch s := v.(type) {
		case bool:
			return !s
		case string:
			return strings.EqualFold(s, "false")
		}
	}
	if status := codexStatusNumber(rec); status >= 400 {
		return true
	}
	return stringAttr(rec, attrErrorText, "") != ""
}

func codexStatusNumber(rec otel.Record) int64 {
	for _, key := range []string{attrHTTPStatus, attrStatusCode, attrCodexStatus} {
		switch v := rec.Attributes[key].(type) {
		case int64:
			return v
		case float64:
			return int64(v)
		case string:
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				return n
			}
		}
	}
	return 0
}

func codexStatus(rec otel.Record) string {
	if n := codexStatusNumber(rec); n > 0 {
		return strconv.FormatInt(n, 10)
	}
	return unknownLabel
}

// codexToolResult is ok or error: the success attribute of a tool call, or its result text.
func codexToolResult(rec otel.Record) string {
	switch v := rec.Attributes[attrSuccess].(type) {
	case bool:
		if v {
			return resultOK
		}
		return resultError
	case string:
		if strings.EqualFold(v, "false") {
			return resultError
		}
		return resultOK
	}
	if r := strings.ToLower(stringAttr(rec, attrResult, stringAttr(rec, attrCodexStatus, ""))); r != "" {
		if r == "error" || r == "failed" || r == "failure" {
			return resultError
		}
	}
	return resultOK
}

// attrNumber reads a number attribute, which a sender may write as an integer, a float or a string.
func attrNumber(rec otel.Record, key string) float64 {
	switch v := rec.Attributes[key].(type) {
	case int64:
		return float64(v)
	case float64:
		return v
	case string:
		f, _ := strconv.ParseFloat(v, 64)
		return f
	}
	return 0
}

// stringAttr reads an attribute as text whatever its type, or def when it is absent or empty.
func stringAttr(rec otel.Record, key, def string) string {
	switch v := rec.Attributes[key].(type) {
	case string:
		if v != "" {
			return v
		}
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	}
	return def
}

// round converts a counter that accumulated as a float to the whole number it reports.
func round(v float64) int64 {
	if v < 0 {
		return 0
	}
	return int64(math.Round(v))
}
