package claude

import (
	"encoding/json"
	"errors"
	"slices"
	"time"
)

// Kind is the kind of a transcript line discovery acts on. Every other type is KindOther and is skipped.
type Kind int

// The kinds of a transcript line.
const (
	KindOther Kind = iota
	KindAssistant
	KindUser
)

// Usage is the token usage of one assistant line.
type Usage struct {
	Input         int64 `json:"input"`
	Output        int64 `json:"output"`
	CacheRead     int64 `json:"cache_read"`
	CacheCreation int64 `json:"cache_creation"`
}

// Add returns the sum of two usages.
func (u Usage) Add(o Usage) Usage {
	return Usage{u.Input + o.Input, u.Output + o.Output, u.CacheRead + o.CacheRead, u.CacheCreation + o.CacheCreation}
}

// Sub returns the difference of two usages.
func (u Usage) Sub(o Usage) Usage {
	return Usage{u.Input - o.Input, u.Output - o.Output, u.CacheRead - o.CacheRead, u.CacheCreation - o.CacheCreation}
}

// Context is the number of tokens the last request put in the context window.
func (u Usage) Context() int64 { return u.Input + u.CacheRead + u.CacheCreation }

// Line is one decoded transcript line of kind assistant or user.
type Line struct {
	Kind      Kind
	Timestamp time.Time
	SessionID string
	CWD       string
	Branch    string
	// MessageID, Model and StopReason come from an assistant line's message.
	MessageID  string
	Model      string
	StopReason string
	Usage      Usage
	// Blocks holds the type of each content block of the message.
	Blocks []string
	// Local says a user line starts no turn: what a local command such as /compact writes (rowSource local or
	// harness), what a hook writes (rowSource hook, isMeta), and a compaction's summary (isCompactSummary).
	// Claude Code 2.1.353 writes them after the turn has ended, and for an auto-compaction within a running turn.
	Local bool
}

// HasBlock says whether a content block of the type is present.
func (l Line) HasBlock(blockType string) bool { return slices.Contains(l.Blocks, blockType) }

type rawLine struct {
	Type      string  `json:"type"`
	RowSource string  `json:"rowSource"`
	Compact   bool    `json:"isCompactSummary"`
	Timestamp *string `json:"timestamp"`
	SessionID string  `json:"sessionId"`
	CWD       string  `json:"cwd"`
	GitBranch string  `json:"gitBranch"`
	Message   *struct {
		ID         string          `json:"id"`
		Model      string          `json:"model"`
		StopReason *string         `json:"stop_reason"`
		Content    json.RawMessage `json:"content"`
		Usage      *struct {
			InputTokens   *int64 `json:"input_tokens"`
			OutputTokens  *int64 `json:"output_tokens"`
			CacheRead     int64  `json:"cache_read_input_tokens"`
			CacheCreation int64  `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

// ParseLine decodes one transcript line. A line of another type is KindOther with no error. An assistant
// line must carry timestamp, message.id and message.usage.input_tokens and output_tokens, and a user line
// a timestamp; a line that lacks one, or has a field of the wrong type, is rejected.
func ParseLine(data []byte) (Line, error) {
	var raw rawLine
	if err := json.Unmarshal(data, &raw); err != nil {
		var typeErr *json.UnmarshalTypeError
		if !errors.As(err, &typeErr) {
			return Line{}, &Rejection{RejectNotJSON, "the line is not a JSON object"}
		}
		// Unmarshal fills what it can and reports the first wrong type, so raw.Type is known. A wrong
		// type in a record of a kind we skip is not a rejection.
		if raw.Type != "assistant" && raw.Type != "user" {
			return Line{}, nil
		}
		return Line{}, &Rejection{RejectBadType, "field " + typeErr.Field}
	}
	var kind Kind
	switch raw.Type {
	case "assistant":
		kind = KindAssistant
	case "user":
		kind = KindUser
	default:
		return Line{}, nil
	}
	line := Line{Kind: kind, SessionID: raw.SessionID, CWD: raw.CWD, Branch: raw.GitBranch}
	if raw.Timestamp == nil || *raw.Timestamp == "" {
		return Line{}, &Rejection{RejectMissingField, "timestamp"}
	}
	ts, err := time.Parse(time.RFC3339Nano, *raw.Timestamp)
	if err != nil {
		return Line{}, &Rejection{RejectBadType, "timestamp is not RFC 3339"}
	}
	line.Timestamp = ts.UTC()
	if raw.Message != nil {
		line.Blocks = blockTypes(raw.Message.Content)
	}
	if kind == KindUser {
		line.Local = raw.Compact || raw.RowSource == "local" || raw.RowSource == "harness" || raw.RowSource == "hook"
		return line, nil
	}
	m := raw.Message
	switch {
	case m == nil || m.ID == "":
		return Line{}, &Rejection{RejectMissingField, "message.id"}
	case m.Usage == nil || m.Usage.InputTokens == nil:
		return Line{}, &Rejection{RejectMissingField, "message.usage.input_tokens"}
	case m.Usage.OutputTokens == nil:
		return Line{}, &Rejection{RejectMissingField, "message.usage.output_tokens"}
	}
	line.MessageID, line.Model = m.ID, m.Model
	if m.StopReason != nil {
		line.StopReason = *m.StopReason
	}
	line.Usage = Usage{Input: *m.Usage.InputTokens, Output: *m.Usage.OutputTokens, CacheRead: m.Usage.CacheRead, CacheCreation: m.Usage.CacheCreation}
	return line, nil
}

// blockTypes returns the type of each block of a message's content. A string content, as a typed prompt
// is, has no blocks, and a block with no type is skipped.
func blockTypes(content json.RawMessage) []string {
	if len(content) == 0 || content[0] != '[' {
		return nil
	}
	var blocks []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		return nil
	}
	types := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if b.Type != "" {
			types = append(types, b.Type)
		}
	}
	return types
}

// SyntheticModel is the model name Claude Code gives a message it wrote itself, which has no usage.
const SyntheticModel = "<synthetic>"

// TailState is what the newest lines of a transcript show: the state hint, the model, the branch and the
// working directory. Apply it to every line in file order.
type TailState struct {
	// Last is the newest assistant or user line that is not Local; LastAssistant is the newest assistant line.
	Last          Line
	LastAssistant Line
	// Model is the newest real model name; Branch and CWD the newest non-empty values.
	Model  string
	Branch string
	CWD    string
	// LastAt is the newest timestamp of any assistant or user line.
	LastAt time.Time
	// Lines and Rejected count the lines this state has seen, for the format-drift rule.
	Lines    int
	Rejected int
}

// Apply folds one decoded line into the state.
func (t *TailState) Apply(line Line) {
	if line.Kind == KindOther {
		return
	}
	t.Lines++
	if !line.Local {
		t.Last = line
	}
	if line.Kind == KindAssistant {
		t.LastAssistant = line
		if line.Model != "" && line.Model != SyntheticModel {
			t.Model = line.Model
		}
	}
	if line.Branch != "" {
		t.Branch = line.Branch
	}
	if line.CWD != "" {
		t.CWD = line.CWD
	}
	if line.Timestamp.After(t.LastAt) {
		t.LastAt = line.Timestamp
	}
}

// TranscriptState is the state the transcript tail shows, the fallback of the Claude rules.
type TranscriptState int

// The answers of State.
const (
	// StateUnknown means the tail decides nothing.
	StateUnknown TranscriptState = iota
	StateIdle
	StateWorking
)

// State derives the state from the newest user or assistant line (session-discovery.md, "Claude Code
// derivation", rule 3). An assistant line that ends the turn is idle; an assistant line with a tool_use
// block, and a user line, mean a turn is running. The transcript alone cannot show waiting_for_input.
func (t *TailState) State() TranscriptState {
	last := t.Last
	switch last.Kind {
	case KindAssistant:
		switch {
		case last.StopReason == "end_turn" || last.StopReason == "stop_sequence":
			return StateIdle
		case last.HasBlock("tool_use") || last.StopReason == "tool_use":
			return StateWorking
		}
	case KindUser:
		return StateWorking
	}
	return StateUnknown
}

// RecentLimit is how many distinct message IDs a UsageAcc remembers. The lines of one message are written
// one after another, so a message is complete well inside this window.
const RecentLimit = 1024

// UsageAcc totals the usage of a transcript, counting each message.id once with the values of the last line
// seen for it (session-discovery.md, "Claude Code sources").
type UsageAcc struct {
	Totals Usage
	// Context is the context size of the newest assistant line, and Model its model.
	Context int64
	Model   string
	// recent maps a message ID to the usage counted for it, and order lists the IDs oldest first.
	recent map[string]Usage
	order  []string
}

// Add counts one assistant line. A line of any other kind is ignored.
func (a *UsageAcc) Add(line Line) {
	if line.Kind != KindAssistant {
		return
	}
	if a.recent == nil {
		a.recent = map[string]Usage{}
	}
	if old, seen := a.recent[line.MessageID]; seen {
		a.Totals = a.Totals.Sub(old)
	} else {
		a.order = append(a.order, line.MessageID)
		if len(a.order) > RecentLimit {
			delete(a.recent, a.order[0])
			a.order = a.order[1:]
		}
	}
	a.recent[line.MessageID] = line.Usage
	a.Totals = a.Totals.Add(line.Usage)
	if line.Model != SyntheticModel {
		a.Context = line.Usage.Context()
		if line.Model != "" {
			a.Model = line.Model
		}
	}
}

// Messages returns the remembered messages, oldest first, for the offset cache.
func (a *UsageAcc) Messages() []MessageUsage {
	out := make([]MessageUsage, len(a.order))
	for i, id := range a.order {
		out[i] = MessageUsage{ID: id, Usage: a.recent[id]}
	}
	return out
}

// MessageUsage is one remembered message and the usage counted for it.
type MessageUsage struct {
	ID    string `json:"id"`
	Usage Usage  `json:"usage"`
}

// Restore rebuilds an accumulator from what the offset cache kept.
func Restore(totals Usage, context int64, model string, recent []MessageUsage) *UsageAcc {
	a := &UsageAcc{Totals: totals, Context: context, Model: model, recent: make(map[string]Usage, len(recent))}
	for _, m := range recent {
		a.recent[m.ID] = m.Usage
		a.order = append(a.order, m.ID)
	}
	return a
}
