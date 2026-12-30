package terminal

import (
	"context"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// CommandScreen is what a session's screen says of a slash command whose submission was not confirmed
// (terminal.md, "Commands"), once it stopped changing.
type CommandScreen int

const (
	// CommandScreenUnknown is a screen that says nothing certain: other or cut-short text in the input, an
	// unrecognized layout, a screen that never came, or an Enter that was not followed by a submitted screen.
	CommandScreenUnknown CommandScreen = iota
	// CommandScreenRunning is a running turn, compaction included.
	CommandScreenRunning
	// CommandScreenEmpty is an empty recognized prompt.
	CommandScreenEmpty
	// CommandScreenEntered is the command, exactly and unsent, in the input: CheckCommand pressed Enter once, and
	// the screen after it shows a running turn or an empty prompt.
	CommandScreenEntered
)

// commandCheckQuiet is how long a screen must stay unchanged before CheckCommand reads it, and commandCheckLimit
// the longest it waits for that; atcd sends a screen each time it changes, read every 200 milliseconds.
const (
	commandCheckQuiet = time.Second
	commandCheckLimit = 5 * time.Second
)

// CheckCommand reads a session's screen after a command attempt that was not confirmed. A screen with exactly the
// command unsent in its input gets one Enter, and is read again; no other key is ever sent, and nothing at all when
// the input holds anything but exactly the command. It reads styled screens, as atcd does, so a dim placeholder is
// not taken for text.
func (m *Module) CheckCommand(ctx context.Context, laneID, text string) (CommandScreen, error) {
	s, machine, err := m.viewable(ctx, laneID, "")
	if err != nil {
		return CommandScreenUnknown, err
	}
	if s.Kind == store.KindObserved {
		// Only a session CodeATC launched is checked, and given an Enter.
		return CommandScreenUnknown, nil
	}
	hub, err := m.acquirePane(ctx, s, machine)
	if err != nil {
		return CommandScreenUnknown, err
	}
	defer hub.release()
	sub, unsubscribe := hub.subscribe()
	defer unsubscribe()

	screen, ok := m.settledScreen(ctx, hub, sub, "")
	switch {
	case !ok:
		return CommandScreenUnknown, nil
	case tmux.CommandScreenSubmitted(screen):
		if tmux.EmptyCommandPrompt(screen) {
			return CommandScreenEmpty, nil
		}
		return CommandScreenRunning, nil
	case !tmux.CommandAwaitsEnter(screen, text):
		return CommandScreenUnknown, nil
	}
	enter, err := protocol.PaneInput{Key: "Enter"}.Action()
	if err != nil {
		return CommandScreenUnknown, err
	}
	answer, err := hub.request(ctx, func(reqID string) protocol.Frame { return enter.Frame(reqID) })
	if err != nil {
		return CommandScreenUnknown, err
	}
	if _, acked := answer.(protocol.Ack); !acked {
		return CommandScreenUnknown, nil
	}
	after, ok := m.settledScreen(ctx, hub, sub, screen)
	if ok && tmux.CommandScreenSubmitted(after) {
		return CommandScreenEntered, nil
	}
	return CommandScreenUnknown, nil
}

// settledScreen is the newest screen of a pane once it stayed the same for the quiet time, waiting at most the
// limit. With before set, it waits for a screen other than that one first. It reports false when the pane showed
// no screen (the session has none, or the relay ended).
func (m *Module) settledScreen(ctx context.Context, hub *paneHub, sub *subscriber, before string) (string, bool) {
	quiet, limit := m.opts.commandQuiet, m.opts.commandLimit
	screen, have := before, before != ""
	changed := before == ""
	settle := time.NewTimer(quiet)
	defer settle.Stop()
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	for {
		select {
		case frame := <-sub.frames:
			switch f := frame.(type) {
			case protocol.Screen:
				if f.Screen != screen {
					changed = true
				}
				screen, have = f.Screen, true
				resetTimer(settle, quiet)
			case protocol.Lane:
				return "", false
			}
		case <-settle.C:
			if changed {
				return screen, have
			}
			settle.Reset(quiet)
		case <-deadline.C:
			return screen, have && changed
		case <-hub.over:
			return "", false
		case <-ctx.Done():
			return "", false
		}
	}
}
