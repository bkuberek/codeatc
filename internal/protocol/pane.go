// Copied from RopeShift internal/api/pane.go at a830cb4.
// Copied from RopeShift internal/api/server/pane.go at a830cb4 (paneInputOf, scrollbackLines).

package protocol

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// The web pane is a session's terminal pane as the owner's browser reaches it, through the machine that
// holds the pane, so a person has one conversation whichever surface they use. A pane is named by its
// lane's ID. The routes live apart from a session's own routes, because typing into a pane writes nothing
// that a session's state is made of (terminal.md, "Pane view").
const (
	// PanePath streams a session's pane: a snapshot of its screen each time the screen changes.
	PanePath = "/v1/panes/{lane_id}"
	// PaneInputPath types into a session's pane.
	PaneInputPath = "/v1/panes/{lane_id}/input"
	// PaneScrollbackPath reads the newest lines of the scrollback of a session's pane.
	PaneScrollbackPath = "/v1/panes/{lane_id}/scrollback"
)

// The events of a pane's stream.
const (
	// PaneEventScreen carries a PaneScreen.
	PaneEventScreen = "screen"
	// PaneEventLane carries a PaneLane, when the session has no screen to show.
	PaneEventLane = "lane"
	// PaneStillHere is the comment the stream writes after PaneKeepalive of silence.
	PaneStillHere = ": still here\n\n"
)

// PaneScreen is one snapshot of a pane: the visible screen, with the escape sequences that set its colours
// and emphasis, from the pane of the generation it names.
type PaneScreen struct {
	LaneID     string `json:"lane_id"`
	Generation int    `json:"generation"`
	Screen     string `json:"screen"`
}

// PaneLane says a session has no screen to show now, and the state that says why.
type PaneLane struct {
	LaneID     string `json:"lane_id"`
	Generation int    `json:"generation"`
	State      string `json:"state"`
}

// PaneInput is what the owner types into a pane: literal text, which Enter may follow, or keys. Key is a
// key sequence in the pane's key grammar, which the console reads into tmux's names for the keys, so no
// text a page sends reaches tmux as a key name it was sent as.
//
// A chord is zero or more of the modifiers Ctrl, Alt, and Shift, each followed by a hyphen, then one of
// PaneKeyNames or one printable character: Enter, Shift-Tab, Ctrl-O, Alt-x, or Ctrl--. Modifiers and
// names are read in any case. Shift goes only with a named key, because a character carries its own
// Shift: send A, not Shift-a. A sequence is one to MaxPaneChords chords, each separated from the next by
// one space: Ctrl-X Ctrl-S.
type PaneInput struct {
	// Command is set only by the coordinator command path, never by browser JSON.
	Command bool   `json:"-"`
	Text    string `json:"text,omitempty"`
	Enter   bool   `json:"enter,omitempty"`
	Key     string `json:"key,omitempty"`
}

// PaneKeyNames are the named keys a chord may end with. They are tmux's names for them
// (https://man.openbsd.org/tmux.1#KEY_BINDINGS): BSpace is Backspace, BTab is Shift-Tab, DC is Delete,
// and IC is Insert.
var PaneKeyNames = []string{
	"Up", "Down", "Left", "Right", "BSpace", "BTab", "DC", "End", "Enter", "Escape",
	"F1", "F2", "F3", "F4", "F5", "F6", "F7", "F8", "F9", "F10", "F11", "F12",
	"Home", "IC", "PageUp", "PageDown", "Space", "Tab",
}

// PaneModifiers are the modifiers a chord may hold.
var PaneModifiers = []string{"Ctrl", "Alt", "Shift"}

// MaxPaneChords bounds the chords of one key sequence.
const MaxPaneChords = 8

// MaxPaneKeys bounds a key sequence, in bytes: eight of the longest chords, with the spaces between them.
const MaxPaneKeys = 256

// MaxPaneText bounds the text of one input, in bytes. A person types a line at a time.
const MaxPaneText = 4096

// PaneEnterDelay is how long atcd waits between typed text and the Enter after it, so a CLI takes the
// text as typing and not a paste, in which Enter would add a line instead of submitting.
const PaneEnterDelay = 700 * time.Millisecond

// PaneScrollback is a read of a pane's scrollback, the lines that scrolled off the top of its screen: the
// newest of them the read asked for, oldest first, each ending in a newline, with the escape sequences that
// set their colours and emphasis, and how many lines the history holds now and keeps at most.
type PaneScrollback struct {
	LaneID     string `json:"lane_id"`
	Generation int    `json:"generation"`
	Lines      string `json:"lines"`
	Size       int    `json:"size"`
	Limit      int    `json:"limit"`
}

// A read of a scrollback asks for DefaultPaneScrollback lines when it names no count, and for at most
// MaxPaneScrollback.
const (
	DefaultPaneScrollback = 200
	MaxPaneScrollback     = 10000
)

// PaneKeepalive is the silence after which the pane stream writes PaneStillHere.
const PaneKeepalive = 15 * time.Second

// ScrollbackLines reads the lines parameter of a scrollback request: none means DefaultPaneScrollback.
func ScrollbackLines(values []string) (int, error) {
	switch len(values) {
	case 0:
		return DefaultPaneScrollback, nil
	case 1:
	default:
		return 0, errors.New("a read of the scrollback names one count of lines")
	}
	lines, err := strconv.Atoi(values[0])
	if err != nil || lines < 1 || lines > MaxPaneScrollback {
		return 0, fmt.Errorf("lines is a whole number from 1 to %d, not %q", MaxPaneScrollback, values[0])
	}
	return lines, nil
}

// PaneAction is what reaches a pane: literal text, then keys by tmux's names for them. Either one may be empty.
type PaneAction struct {
	Command bool
	Text    string
	Keys    []string
}

// Action checks what the owner typed and names its keys as tmux does. Text is typed literally, so a
// control character in it would act as a key the key grammar never let through.
func (in PaneInput) Action() (PaneAction, error) {
	switch {
	case in.Key != "" && (in.Text != "" || in.Enter):
		return PaneAction{}, errors.New("an input types text or presses keys, not both")
	case in.Key != "":
		keys, err := ParsePaneKeys(in.Key)
		if err != nil {
			return PaneAction{}, err
		}
		return PaneAction{Keys: keys}, nil
	case in.Text == "":
		return PaneAction{}, errors.New("an input types text or presses keys")
	case len(in.Text) > MaxPaneText:
		return PaneAction{}, fmt.Errorf("the text is longer than %d bytes", MaxPaneText)
	case strings.ContainsFunc(in.Text, unicode.IsControl):
		return PaneAction{}, errors.New("the text holds a control character, which would act as a key: press the key instead")
	}
	action := PaneAction{Text: in.Text, Command: in.Command}
	if in.Enter {
		action.Keys = []string{"Enter"}
	}
	return action, nil
}

// Frame returns the relay input frame that carries the action.
func (a PaneAction) Frame(reqID string) Input {
	in := NewInput(reqID, a.Text, a.Keys...)
	in.Command = a.Command
	return in
}
