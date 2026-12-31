package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// The text frames of a relay socket and of the browser's attach socket. Binary frames carry terminal
// bytes (attach only); text frames carry one JSON object with a "type" (worker-protocol.md, "On-demand relay WebSocket").
const (
	FrameResize           = "resize"
	FrameSize             = "size"
	FrameExit             = "exit"
	FrameScreen           = "screen"
	FrameLane             = "lane"
	FrameInput            = "input"
	FrameScrollback       = "scrollback"
	FrameCommandEnter     = "command_enter"
	FrameScrollbackResult = "scrollback_result"
	FrameAck              = "ack"
	FrameError            = "error"
	FrameSummary          = "summary"
)

// Why an attach ends, in an exit frame.
const (
	ExitDetached     = "detached"
	ExitSessionEnded = "session_ended"
	ExitNotFound     = "not_found"
	ExitError        = "error"
)

// Frame is one text frame. Every frame type has a constructor that sets its Type, and Validate checks it.
type Frame interface {
	// FrameType returns the frame's "type".
	FrameType() string
	// Validate checks the frame as its receiver must.
	Validate() error
}

// Resize asks the PTY of an attach relay to change size. It is the frame the browser sends on every
// xterm.js resize, and the console forwards it unchanged.
type Resize struct {
	Type string `json:"type"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

// NewResize returns a resize frame.
func NewResize(cols, rows int) Resize { return Resize{Type: FrameResize, Cols: cols, Rows: rows} }

// FrameType implements Frame.
func (Resize) FrameType() string { return FrameResize }

// Validate requires cols and rows from 2 to 1000.
func (r Resize) Validate() error { return ValidateTerminalSize(r.Cols, r.Rows) }

// Size tells the viewer of a read-only attach how big the session's tmux window is. A read-only client does not
// size the window (tmux's -r implies ignore-size), so the browser sizes its terminal to this instead of to its own
// screen. atcd sends it when the attach starts and again whenever the window changes, and the console forwards it.
type Size struct {
	Type string `json:"type"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

// NewSize returns a size frame.
func NewSize(cols, rows int) Size { return Size{Type: FrameSize, Cols: cols, Rows: rows} }

// FrameType implements Frame.
func (Size) FrameType() string { return FrameSize }

// Validate requires cols and rows from 2 to 1000.
func (s Size) Validate() error { return ValidateTerminalSize(s.Cols, s.Rows) }

// Exit tells the console that an attach relay's client ended.
type Exit struct {
	Type   string `json:"type"`
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

// NewExit returns an exit frame.
func NewExit(reason, detail string) Exit {
	return Exit{Type: FrameExit, Reason: reason, Detail: detail}
}

// FrameType implements Frame.
func (Exit) FrameType() string { return FrameExit }

// Validate requires a known reason.
func (e Exit) Validate() error {
	if !oneOf(e.Reason, ExitDetached, ExitSessionEnded, ExitNotFound, ExitError) {
		return errors.New("reason is detached, session_ended, not_found or error")
	}
	return nil
}

// Screen carries the visible screen of a pane, as `capture-pane -p -e` prints it.
type Screen struct {
	TerminalID string `json:"terminal_id,omitempty"`
	Type       string `json:"type"`
	LaneID     string `json:"lane_id,omitempty"`
	Generation int    `json:"generation,omitempty"`
	Screen     string `json:"screen"`
}

// NewScreen returns a screen frame.
func NewScreen(laneID string, generation int, screen string) Screen {
	return Screen{Type: FrameScreen, LaneID: laneID, Generation: generation, Screen: screen}
}

// FrameType implements Frame.
func (Screen) FrameType() string { return FrameScreen }

// Validate requires a lane and generation or a terminal, and a screen that fits one WebSocket message.
func (s Screen) Validate() error {
	if !validRelayTarget(s.LaneID, s.Generation, s.TerminalID) {
		return errors.New("a screen names a terminal or a lane and generation")
	}
	if len(s.Screen) > MaxRelayMessageBytes-1024 {
		return errors.New("screen does not fit one message")
	}
	return nil
}

// Lane says a session has no screen to show, and in which state.
type Lane struct {
	Type       string `json:"type"`
	LaneID     string `json:"lane_id"`
	Generation int    `json:"generation"`
	State      string `json:"state"`
}

// NewLane returns a lane frame.
func NewLane(laneID string, generation int, state string) Lane {
	return Lane{Type: FrameLane, LaneID: laneID, Generation: generation, State: state}
}

// FrameType implements Frame.
func (Lane) FrameType() string { return FrameLane }

// Validate requires the lane, the generation and a state.
func (l Lane) Validate() error {
	if !ValidULID(l.LaneID) || l.Generation < 1 || l.State == "" {
		return errors.New("a lane frame names a lane ULID, a generation and a state")
	}
	return nil
}

// Input types text and then presses keys in a pane. When both are present atcd types the text, waits
// 700 milliseconds so the CLI reads it as typing and not a paste, and then sends the keys; this is
// how the pane API's `enter: true` reaches the machine, as Keys ["Enter"].
type Input struct {
	Clear   bool     `json:"clear,omitempty"`
	Command bool     `json:"command,omitempty"`
	Type    string   `json:"type"`
	ReqID   string   `json:"req_id"`
	Text    string   `json:"text,omitempty"`
	Keys    []string `json:"keys,omitempty"`
}

// NewInput returns an input frame.
func NewInput(reqID, text string, keys ...string) Input {
	return Input{Type: FrameInput, ReqID: reqID, Text: text, Keys: keys}
}

// FrameType implements Frame.
func (Input) FrameType() string { return FrameInput }

// Validate requires a request ID, and text or keys within the pane API's limits. Text carries no control character,
// because it is typed literally and a control character would act as a key.
func (i Input) Validate() error {
	switch {
	case i.Clear && (i.Command || i.Text != "" || len(i.Keys) != 0):
		return errors.New("clear takes no command, text or keys")
	case i.Command && (!strings.HasPrefix(i.Text, "/") || len(i.Keys) != 1 || i.Keys[0] != "Enter"):
		return errors.New("a command frame types a slash command followed by Enter")
	case i.ReqID == "":
		return errors.New("an input names its req_id")
	case !i.Clear && i.Text == "" && len(i.Keys) == 0:
		return errors.New("an input types text or presses keys")
	case len(i.Text) > MaxPaneText:
		return fmt.Errorf("text is longer than %d bytes", MaxPaneText)
	case strings.ContainsFunc(i.Text, unicode.IsControl):
		return errors.New("text holds a control character: press the key instead")
	case len(i.Keys) > MaxPaneChords:
		return fmt.Errorf("keys holds at most %d chords", MaxPaneChords)
	}
	for _, key := range i.Keys {
		if key == "" || len(key) > 32 || strings.ContainsFunc(key, unicode.IsControl) {
			return errors.New("keys holds a malformed key name")
		}
	}
	return nil
}

// Scrollback asks for the newest lines of a pane's history.
type Scrollback struct {
	Type  string `json:"type"`
	ReqID string `json:"req_id"`
	Lines int    `json:"lines"`
}

// NewScrollback returns a scrollback frame.
func NewScrollback(reqID string, lines int) Scrollback {
	return Scrollback{Type: FrameScrollback, ReqID: reqID, Lines: lines}
}

// FrameType implements Frame.
func (Scrollback) FrameType() string { return FrameScrollback }

// Validate requires a request ID and lines from 1 to 10,000.
func (s Scrollback) Validate() error {
	if s.ReqID == "" {
		return errors.New("a scrollback read names its req_id")
	}
	if s.Lines < 1 || s.Lines > MaxPaneScrollback {
		return fmt.Errorf("lines is from 1 to %d", MaxPaneScrollback)
	}
	return nil
}

// CommandEnter asks atcd for one guarded Enter on a command left unsent in a pane (terminal.md, "Slash command
// input"): atcd presses it only if the relay's session is in Generation and its screen still shows exactly Text, unsent,
// above an idle prompt, and then confirms the submission as after a command's own Enter. Only an atcd that names
// FeatureCommandEnter is sent one.
type CommandEnter struct {
	Type       string `json:"type"`
	ReqID      string `json:"req_id"`
	Generation int    `json:"generation"`
	Text       string `json:"text"`
}

// NewCommandEnter returns a command_enter frame.
func NewCommandEnter(reqID string, generation int, text string) CommandEnter {
	return CommandEnter{Type: FrameCommandEnter, ReqID: reqID, Generation: generation, Text: text}
}

// FrameType implements Frame.
func (CommandEnter) FrameType() string { return FrameCommandEnter }

// Validate requires a request ID, a generation and one slash-command line within the pane API's limit.
func (c CommandEnter) Validate() error {
	switch {
	case c.ReqID == "":
		return errors.New("a command_enter names its req_id")
	case c.Generation < 1:
		return errors.New("a command_enter names the session's generation")
	case !strings.HasPrefix(c.Text, "/") || len(c.Text) > MaxPaneText || strings.ContainsFunc(c.Text, unicode.IsControl):
		return errors.New("a command_enter names one slash-command line")
	}
	return nil
}

// ScrollbackResult answers a scrollback request.
type ScrollbackResult struct {
	Type  string `json:"type"`
	ReqID string `json:"req_id"`
	Lines string `json:"lines"`
	Size  int    `json:"size"`
	Limit int    `json:"limit"`
}

// NewScrollbackResult returns a scrollback_result frame.
func NewScrollbackResult(reqID, lines string, size, limit int) ScrollbackResult {
	return ScrollbackResult{Type: FrameScrollbackResult, ReqID: reqID, Lines: lines, Size: size, Limit: limit}
}

// FrameType implements Frame.
func (ScrollbackResult) FrameType() string { return FrameScrollbackResult }

// Validate requires the request ID and non-negative sizes.
func (s ScrollbackResult) Validate() error {
	if s.ReqID == "" || s.Size < 0 || s.Limit < 0 {
		return errors.New("a scrollback result names its req_id and non-negative sizes")
	}
	return nil
}

// Ack says atcd carried out an input request.
type Ack struct {
	Cleared string `json:"cleared,omitempty"`
	Type    string `json:"type"`
	ReqID   string `json:"req_id"`
}

// NewAck returns an ack frame.
func NewAck(reqID string) Ack { return Ack{Type: FrameAck, ReqID: reqID} }

// FrameType implements Frame.
func (Ack) FrameType() string { return FrameAck }

// Validate requires the request ID.
func (a Ack) Validate() error {
	if a.ReqID == "" {
		return errors.New("an ack names its req_id")
	}
	return nil
}

// ErrorFrame says atcd could not carry out a request, or that the relay itself failed (no ReqID).
type ErrorFrame struct {
	Cleared string `json:"cleared,omitempty"`
	Type    string `json:"type"`
	ReqID   string `json:"req_id,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// PaneCodeCommandNotTyped is the pane error frame of a command refused before its first keystroke: nothing of it
// reached the pane, so it may be tried again. An older atcd sends command_input for it.
const PaneCodeCommandNotTyped = "command_not_typed"

// PaneCodeCommandNoEnter refuses a command_enter: the session moved to another generation, or its screen did not show
// exactly the command, unsent, above an idle prompt. No key was sent.
const PaneCodeCommandNoEnter = "command_no_enter"

// NewErrorFrame returns an error frame.
func NewErrorFrame(reqID, code, message string) ErrorFrame {
	return ErrorFrame{Type: FrameError, ReqID: reqID, Code: code, Message: message}
}

// FrameType implements Frame.
func (ErrorFrame) FrameType() string { return FrameError }

// Validate requires a code and a message.
func (e ErrorFrame) Validate() error {
	if e.Code == "" || e.Message == "" {
		return errors.New("an error frame has a code and a message")
	}
	return nil
}

// SummarySession is one session in a live summary: its state and counters.
type SummarySession struct {
	LaneID              string   `json:"lane_id"`
	Generation          int      `json:"generation"`
	State               string   `json:"state"`
	LastActivityAt      int64    `json:"last_activity_at,omitempty"`
	ContextTokens       *int64   `json:"context_tokens,omitempty"`
	InputTokens         int64    `json:"input_tokens"`
	OutputTokens        int64    `json:"output_tokens"`
	CacheReadTokens     int64    `json:"cache_read_tokens"`
	CacheCreationTokens int64    `json:"cache_creation_tokens"`
	CostUSD             *float64 `json:"cost_usd,omitempty"`
}

// Summary is the dashboard frame of a live relay: a summary of every session on the machine, every
// summary_interval_ms while a browser watches. Machine holds the load and memory fields of the report.
type Summary struct {
	Type     string           `json:"type"`
	AtMs     int64            `json:"at_ms"`
	Machine  MachineLoad      `json:"machine"`
	Sessions []SummarySession `json:"sessions"`
}

// NewSummary returns a summary frame.
func NewSummary(atMs int64, machine MachineLoad, sessions []SummarySession) Summary {
	return Summary{Type: FrameSummary, AtMs: atMs, Machine: machine, Sessions: sessions}
}

// FrameType implements Frame.
func (Summary) FrameType() string { return FrameSummary }

// Validate checks the time, the machine part and every session.
func (s Summary) Validate() error {
	if s.AtMs < 1 {
		return errors.New("at_ms is epoch milliseconds")
	}
	if err := s.Machine.Validate(); err != nil {
		return fmt.Errorf("machine: %w", err)
	}
	for _, session := range s.Sessions {
		if !ValidULID(session.LaneID) || session.Generation < 1 || session.State == "" {
			return errors.New("a summary session names its lane ULID, generation and state")
		}
	}
	return nil
}

// MarshalJSON writes the sessions list as [] when it is empty.
func (s Summary) MarshalJSON() ([]byte, error) {
	type plain Summary
	s.Sessions = nonNil(s.Sessions)
	return json.Marshal(plain(s))
}

// frameOf peeks at the "type" of a frame.
func frameOf(data []byte) (string, error) {
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &head); err != nil || head.Type == "" {
		return "", errors.New("a frame is a JSON object with a type")
	}
	return head.Type, nil
}

func decodeInto[T Frame](data []byte) (Frame, error) {
	var frame T
	if err := json.Unmarshal(data, &frame); err != nil {
		return nil, errors.New("the frame is malformed")
	}
	if err := frame.Validate(); err != nil {
		return nil, err
	}
	return frame, nil
}

// DecodeConsoleFrame reads a text frame that the console sends to atcd: resize, input or scrollback.
func DecodeConsoleFrame(data []byte) (Frame, error) {
	kind, err := frameOf(data)
	if err != nil {
		return nil, err
	}
	switch kind {
	case FrameResize:
		return decodeInto[Resize](data)
	case FrameInput:
		return decodeInto[Input](data)
	case FrameScrollback:
		return decodeInto[Scrollback](data)
	case FrameCommandEnter:
		return decodeInto[CommandEnter](data)
	case FrameRefresh:
		return decodeInto[Refresh](data)
	case FrameItem:
		return decodeInto[ItemRequest](data)
	case FrameRoots:
		return decodeInto[Roots](data)
	case FrameList:
		return decodeInto[List](data)
	case FrameRead:
		return decodeInto[Read](data)
	case FrameLoginCode:
		return decodeInto[LoginCode](data)
	case FrameLoginCancel:
		return decodeInto[LoginCancel](data)
	}
	return nil, fmt.Errorf("the console sends no frame of type %q", kind)
}

// DecodeDaemonFrame reads a text frame that atcd sends to the console: exit, size, screen, lane,
// scrollback_result, ack, error or summary.
func DecodeDaemonFrame(data []byte) (Frame, error) {
	kind, err := frameOf(data)
	if err != nil {
		return nil, err
	}
	switch kind {
	case FrameExit:
		return decodeInto[Exit](data)
	case FrameSize:
		return decodeInto[Size](data)
	case FrameScreen:
		return decodeInto[Screen](data)
	case FrameLane:
		return decodeInto[Lane](data)
	case FrameScrollbackResult:
		return decodeInto[ScrollbackResult](data)
	case FrameAck:
		return decodeInto[Ack](data)
	case FrameError:
		return decodeInto[ErrorFrame](data)
	case FrameSummary:
		return decodeInto[Summary](data)
	case FrameWorkSnapshot:
		return decodeInto[WorkSnapshot](data)
	case FrameItemResult:
		return decodeInto[ItemResult](data)
	case FrameFolderCheck:
		return decodeInto[FolderCheck](data)
	case FrameRootsResult:
		return decodeInto[RootsResult](data)
	case FrameListResult:
		return decodeInto[ListResult](data)
	case FrameFileHead:
		return decodeInto[FileHead](data)
	case FrameFileChunk:
		return decodeInto[FileChunk](data)
	case FrameProvidersResult:
		return decodeInto[ProvidersResult](data)
	case FrameLoginPrompt:
		return decodeInto[LoginPrompt](data)
	case FrameLoginResult:
		return decodeInto[LoginResult](data)
	case FrameCloneProgress:
		return decodeInto[CloneProgress](data)
	case FrameCloneResult:
		return decodeInto[CloneResult](data)
	}
	return nil, fmt.Errorf("atcd sends no frame of type %q", kind)
}

// EncodeFrame validates a frame and writes it as one JSON object. A frame whose Type does not match
// its kind is a programming error and is refused.
func EncodeFrame(f Frame) ([]byte, error) {
	if err := f.Validate(); err != nil {
		return nil, err
	}
	data, err := json.Marshal(f)
	if err != nil {
		return nil, err
	}
	kind, err := frameOf(data)
	if err != nil || kind != f.FrameType() {
		return nil, errors.New("the frame's type does not match its kind")
	}
	return bytes.TrimSpace(data), nil
}
