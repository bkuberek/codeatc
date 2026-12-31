// Package codex parses the files Codex writes: the thread-writer lock per thread, the rollout of each
// thread and the session index (session-discovery.md, "Codex sources"). The formats are undocumented, so
// each parser decodes into typed structs, rejects a record with a missing required field or a wrong
// type, and ignores what it does not know.
package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// RejectReason names why a record was refused, for the counter atcd.parse_rejects.
type RejectReason string

// The reasons a Codex record is rejected.
const (
	RejectNotJSON      RejectReason = "not_json"
	RejectBadType      RejectReason = "bad_type"
	RejectMissingField RejectReason = "missing_field"
)

// ErrRejected wraps the reason a record was refused.
var ErrRejected = errors.New("record rejected")

// Rejection says why a record was refused.
type Rejection struct {
	Reason RejectReason
	Detail string
}

func (r *Rejection) Error() string { return fmt.Sprintf("%v: %s: %s", ErrRejected, r.Reason, r.Detail) }

func (r *Rejection) Unwrap() error { return ErrRejected }

// Source describes how a thread started: a plain source such as `cli` or `vscode`, or a subagent.
type Source struct {
	// Name is the string source, empty for a subagent.
	Name string
	// Subagent says the thread was spawned by another. ParentThreadID names that thread when the source
	// does, and Nickname and Role are what the spawn recorded.
	Subagent       bool
	ParentThreadID string
	Nickname       string
	Role           string
}

// UnmarshalJSON reads a source, which is a string or {subagent: {thread_spawn: {...}}}.
func (s *Source) UnmarshalJSON(data []byte) error {
	data = []byte(strings.TrimSpace(string(data)))
	if string(data) == "null" {
		return nil
	}
	if len(data) > 0 && data[0] == '"' {
		return json.Unmarshal(data, &s.Name)
	}
	var obj struct {
		Subagent json.RawMessage `json:"subagent"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	if obj.Subagent == nil {
		return nil
	}
	s.Subagent = true
	var sub struct {
		ThreadSpawn *struct {
			ParentThreadID string `json:"parent_thread_id"`
			AgentNickname  string `json:"agent_nickname"`
			AgentRole      string `json:"agent_role"`
		} `json:"thread_spawn"`
	}
	// A subagent source that is not a thread spawn (a review, say) still marks the thread as a subagent.
	if json.Unmarshal(obj.Subagent, &sub) == nil && sub.ThreadSpawn != nil {
		s.ParentThreadID = sub.ThreadSpawn.ParentThreadID
		s.Nickname, s.Role = sub.ThreadSpawn.AgentNickname, sub.ThreadSpawn.AgentRole
	}
	return nil
}

// Meta is the session_meta record of a rollout.
type Meta struct {
	ID string `json:"id"`
	// StartedAt is the timestamp of the session_meta record, when the parser saw it.
	StartedAt  time.Time `json:"-"`
	CWD        string    `json:"cwd"`
	CLIVersion string    `json:"cli_version"`
	Originator string    `json:"originator"`
	Source     Source    `json:"source"`
	Git        struct {
		Branch string `json:"branch"`
	} `json:"git"`
}

// Branch returns the Git branch the thread started on.
func (m Meta) Branch() string { return m.Git.Branch }

// TurnContext is the turn_context record: the model and effort of a turn and where it ran.
type TurnContext struct {
	Model  string `json:"model"`
	Effort string `json:"effort"`
	CWD    string `json:"cwd"`
	TurnID string `json:"turn_id"`
}

// TokenUsage is a token counter set of Codex.
type TokenUsage struct {
	InputTokens           int64 `json:"input_tokens"`
	CachedInputTokens     int64 `json:"cached_input_tokens"`
	CacheWriteInputTokens int64 `json:"cache_write_input_tokens"`
	OutputTokens          int64 `json:"output_tokens"`
	ReasoningOutput       int64 `json:"reasoning_output_tokens"`
	TotalTokens           int64 `json:"total_tokens"`
}

// TokenInfo is the info of a token_count record: the thread's cumulative usage and the last request's.
type TokenInfo struct {
	Total              TokenUsage `json:"total_token_usage"`
	Last               TokenUsage `json:"last_token_usage"`
	ModelContextWindow int64      `json:"model_context_window"`
}

// Window is one rate-limit window of a token_count record.
type Window struct {
	UsedPercent   float64 `json:"used_percent"`
	WindowMinutes int     `json:"window_minutes"`
	// ResetsAt is epoch seconds.
	ResetsAt int64 `json:"resets_at"`
}

// RateLimits is the rate_limits of a token_count record. Primary and Secondary are null for a window the
// plan does not have, and a plan may carry only one of them.
type RateLimits struct {
	LimitID   string  `json:"limit_id"`
	PlanType  string  `json:"plan_type"`
	Primary   *Window `json:"primary"`
	Secondary *Window `json:"secondary"`
}

// Windows returns the windows the reading carries, each one that names its duration.
func (r RateLimits) Windows() []Window {
	var out []Window
	for _, w := range []*Window{r.Primary, r.Secondary} {
		if w != nil && w.WindowMinutes > 0 {
			out = append(out, *w)
		}
	}
	return out
}

// Task events of an event_msg payload.
const (
	taskStarted  = "task_started"
	taskComplete = "task_complete"
	tokenCount   = "token_count"
)

// requestEvents are the event_msg types that open a request to a person, with the reason a state change
// gives. Codex 0.177.3 and 0.172.0 write none of them (spike S2): an open approval prompt leaves the rollout
// unchanged. The names are those of earlier Codex releases, kept so a release that writes one is seen.
var requestEvents = map[string]string{
	"exec_approval_request":        "awaiting_permission",
	"apply_patch_approval_request": "awaiting_permission",
	"request_permissions":          "awaiting_permission",
	"request_user_input":           "awaiting_input",
	"elicitation_request":          "awaiting_input",
}

// quietEvents are event_msg types written while a request is open that do not resolve it.
var quietEvents = map[string]bool{tokenCount: true, "thread_settings_applied": true, "agent_reasoning": true}

// Kind is the kind of a rollout line discovery acts on.
type Kind int

// The kinds of a rollout line.
const (
	KindOther Kind = iota
	KindMeta
	KindTurnContext
	KindTaskStarted
	KindTaskComplete
	KindRequest
	KindResolution
	KindTokenCount
	KindWork
	KindReasoning
)

// Line is one decoded rollout line.
type Line struct {
	Kind      Kind
	Timestamp time.Time
	TurnID    string
	Meta      *Meta
	Turn      *TurnContext
	// Request is the state reason of a request event: awaiting_permission or awaiting_input.
	Request string
	Tokens  *TokenInfo
	Limits  *RateLimits
}

type rawLine struct {
	Type      string          `json:"type"`
	Timestamp *string         `json:"timestamp"`
	Payload   json.RawMessage `json:"payload"`
}

// ParseLine decodes one rollout line. It requires type, timestamp and payload, and for session_meta the
// payload's id and cwd. A line of a type discovery does not read is KindOther with no error.
func ParseLine(data []byte) (Line, error) {
	var raw rawLine
	if err := json.Unmarshal(data, &raw); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) {
			return Line{}, &Rejection{RejectBadType, "field " + typeErr.Field}
		}
		return Line{}, &Rejection{RejectNotJSON, "the line is not a JSON object"}
	}
	switch {
	case raw.Type == "":
		return Line{}, &Rejection{RejectMissingField, "type"}
	case raw.Timestamp == nil || *raw.Timestamp == "":
		return Line{}, &Rejection{RejectMissingField, "timestamp"}
	case len(raw.Payload) == 0 || string(raw.Payload) == "null":
		return Line{}, &Rejection{RejectMissingField, "payload"}
	}
	ts, err := time.Parse(time.RFC3339Nano, *raw.Timestamp)
	if err != nil {
		return Line{}, &Rejection{RejectBadType, "timestamp is not RFC 3339"}
	}
	line := Line{Timestamp: ts.UTC()}
	switch raw.Type {
	case "session_meta":
		var meta Meta
		if err := json.Unmarshal(raw.Payload, &meta); err != nil {
			return Line{}, &Rejection{RejectBadType, "session_meta payload"}
		}
		if meta.ID == "" || meta.CWD == "" {
			return Line{}, &Rejection{RejectMissingField, "session_meta payload.id and payload.cwd"}
		}
		meta.StartedAt = line.Timestamp
		line.Kind, line.Meta = KindMeta, &meta
	case "turn_context":
		var turn TurnContext
		if err := json.Unmarshal(raw.Payload, &turn); err != nil {
			return Line{}, &Rejection{RejectBadType, "turn_context payload"}
		}
		line.Kind, line.Turn = KindTurnContext, &turn
	case "event_msg":
		return parseEvent(line, raw.Payload)
	case "response_item":
		return parseResponseItem(line, raw.Payload)
	}
	return line, nil
}

func parseEvent(line Line, payload json.RawMessage) (Line, error) {
	var head struct {
		Type   string `json:"type"`
		TurnID string `json:"turn_id"`
		Item   struct {
			Type  string `json:"type"`
			Phase string `json:"phase"`
		} `json:"item"`
	}
	if err := json.Unmarshal(payload, &head); err != nil {
		return Line{}, &Rejection{RejectBadType, "event_msg payload"}
	}
	line.TurnID = head.TurnID
	switch head.Type {
	case taskStarted:
		line.Kind = KindTaskStarted
	case taskComplete, "turn_aborted":
		line.Kind = KindTaskComplete
	case "agent_reasoning":
		line.Kind = KindReasoning
	case "item_started", "item_completed":
		line.Kind = KindResolution
		// A completion without a turn identity may be a detached tool's
		// late result, so it cannot establish a new running turn.
		if head.Type == "item_completed" && head.TurnID == "" {
			break
		}
		switch head.Item.Type {
		case "CommandExecution", "McpToolCall":
			line.Kind = KindWork
		case "Reasoning":
			line.Kind = KindReasoning
		case "AgentMessage":
			if head.Item.Phase == "commentary" {
				line.Kind = KindWork
			}
		}
	case tokenCount:
		var tc struct {
			Info       *TokenInfo  `json:"info"`
			RateLimits *RateLimits `json:"rate_limits"`
		}
		if err := json.Unmarshal(payload, &tc); err != nil {
			return Line{}, &Rejection{RejectBadType, "token_count payload"}
		}
		line.Kind, line.Tokens, line.Limits = KindTokenCount, tc.Info, tc.RateLimits
	default:
		if reason, ok := requestEvents[head.Type]; ok {
			line.Kind, line.Request = KindRequest, reason
		} else if head.Type != "" && !quietEvents[head.Type] {
			line.Kind = KindResolution
		}
	}
	return line, nil
}

// parseResponseItem reads structural activity only, never content, arguments, or output.
func parseResponseItem(line Line, payload json.RawMessage) (Line, error) {
	var item struct {
		Type  string `json:"type"`
		Role  string `json:"role"`
		Phase string `json:"phase"`
	}
	if err := json.Unmarshal(payload, &item); err != nil {
		return Line{}, &Rejection{RejectBadType, "response_item payload"}
	}
	switch item.Type {
	case "function_call", "custom_tool_call":
		line.Kind = KindWork
	case "reasoning":
		line.Kind = KindReasoning
	case "message":
		if item.Role == "assistant" && item.Phase == "commentary" {
			line.Kind = KindWork
		}
	}
	return line, nil
}

// TailState is what the lines of a rollout show, folded in file order.
type TailState struct {
	Meta *Meta
	// Model, Effort and CWD come from the newest turn_context.
	Model  string
	Effort string
	CWD    string
	// LastTask is the effective turn state: started by task or work evidence,
	// completed by an explicit completion, and zero before either.
	LastTask   Kind
	LastTaskAt time.Time
	// TurnID identifies the current turn when the rollout supplies it.
	TurnID string
	// Request is the reason of an open request, empty when none is open after the last task_started.
	Request string
	// Tokens is the newest non-null token info, TokenAt its time. Limits is the newest non-null reading,
	// LimitsAt its time.
	Tokens   *TokenInfo
	TokenAt  time.Time
	Limits   *RateLimits
	LimitsAt time.Time
	// LastAt is the newest timestamp of any line.
	LastAt time.Time
	// Lines and Rejected count the lines folded in, for the format-drift rule.
	Lines    int
	Rejected int
}

// Apply folds one decoded line into the state.
func (t *TailState) Apply(l Line) {
	t.Lines++
	if l.Timestamp.After(t.LastAt) {
		t.LastAt = l.Timestamp
	}
	switch l.Kind {
	case KindMeta:
		t.Meta = l.Meta
	case KindTurnContext:
		if l.Turn.TurnID != "" && l.Turn.TurnID != t.TurnID {
			t.TurnID = l.Turn.TurnID
			t.LastTask, t.LastTaskAt, t.Request = KindTaskStarted, l.Timestamp, ""
		}
		if l.Turn.Model != "" {
			t.Model = l.Turn.Model
		}
		if l.Turn.Effort != "" {
			t.Effort = l.Turn.Effort
		}
		if l.Turn.CWD != "" {
			t.CWD = l.Turn.CWD
		}
	case KindWork, KindReasoning:
		// Usage and tool output are deliberately not work evidence: detached
		// commands can report after the main turn has finished.
		if t.LastTask == KindTaskComplete && l.TurnID != "" && l.TurnID == t.TurnID {
			return // a completed item from the finished turn can arrive late
		}
		if l.Kind == KindWork && t.Request != "" {
			t.Request, t.LastTaskAt = "", l.Timestamp
		}
		if t.LastTask != KindTaskStarted {
			t.LastTask, t.LastTaskAt, t.Request = KindTaskStarted, l.Timestamp, ""
		}
		if l.TurnID != "" {
			t.TurnID = l.TurnID
		}
		// Reasoning can be written while an approval is open.
	case KindTaskStarted:
		t.TurnID = l.TurnID
		t.LastTask, t.LastTaskAt, t.Request = KindTaskStarted, l.Timestamp, ""
	case KindTaskComplete:
		if l.TurnID != "" && t.TurnID != "" && l.TurnID != t.TurnID {
			return
		}
		if l.TurnID != "" {
			t.TurnID = l.TurnID
		}
		t.LastTask, t.LastTaskAt, t.Request = KindTaskComplete, l.Timestamp, ""
	case KindRequest:
		t.Request = l.Request
		if t.LastTask == KindTaskStarted {
			t.LastTaskAt = l.Timestamp
		}
	case KindResolution:
		if t.Request != "" && t.LastTask == KindTaskStarted {
			t.LastTaskAt = l.Timestamp
		}
		t.Request = ""
	case KindTokenCount:
		if l.Tokens != nil {
			t.Tokens, t.TokenAt = l.Tokens, l.Timestamp
		}
		if l.Limits != nil {
			t.Limits, t.LimitsAt = l.Limits, l.Timestamp
		}
	}
}

// LatestCWD is the working directory of the newest turn, else the one the thread started in.
func (t *TailState) LatestCWD() string {
	if t.CWD != "" {
		return t.CWD
	}
	if t.Meta != nil {
		return t.Meta.CWD
	}
	return ""
}

// Derived states, as the state machine names them.
const (
	StateWorking = "working"
	StateWaiting = "waiting_for_input"
	StateIdle    = "idle"
)

// State derives the thread state from explicit completion and positive work
// evidence. No evidence yields no state, so discovery retains starting.
func (t *TailState) State() (state, reason string) {
	switch {
	case t.LastTask == KindTaskStarted && t.Request != "":
		return StateWaiting, t.Request
	case t.LastTask == KindTaskStarted:
		return StateWorking, "turn_started"
	case t.LastTask == KindTaskComplete:
		return StateIdle, "turn_finished"
	}
	return "", ""
}

// Usage totals of a thread in the token types of metrics.md, "Rollups": input is input_tokens minus the
// cached ones, because input_tokens counts them.
type Usage struct {
	Input         int64
	Output        int64
	CacheRead     int64
	CacheCreation int64
	Reasoning     int64
}

// UsageOf converts a Codex counter set.
func UsageOf(u TokenUsage) Usage {
	input := u.InputTokens - u.CachedInputTokens
	if input < 0 {
		input = 0
	}
	return Usage{Input: input, Output: u.OutputTokens, CacheRead: u.CachedInputTokens, CacheCreation: u.CacheWriteInputTokens, Reasoning: u.ReasoningOutput}
}

// Add returns the sum of two usages.
func (u Usage) Add(o Usage) Usage {
	return Usage{u.Input + o.Input, u.Output + o.Output, u.CacheRead + o.CacheRead, u.CacheCreation + o.CacheCreation, u.Reasoning + o.Reasoning}
}
