package terminal

import (
	"context"
	"errors"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// CommandScreen is what a session's screen says of a slash command whose submission was not confirmed
// (terminal.md, "Slash command input"), once what it says stopped changing.
type CommandScreen int

const (
	// CommandScreenUnknown is a screen that says nothing certain: other or cut-short text in the input, a running
	// turn with anything in its input, an unrecognized layout, or a screen that did not settle in time.
	CommandScreenUnknown CommandScreen = iota
	// CommandScreenEmpty is an empty recognized prompt.
	CommandScreenEmpty
	// CommandScreenRunning is a running turn, compaction included, above an empty input.
	CommandScreenRunning
	// CommandScreenAwaits is exactly the command, unsent, in a recognized composer above an idle footer: one Enter
	// would submit it (EnterCommand).
	CommandScreenAwaits
	// CommandScreenGone is a session that ended or moved to another generation than the one asked about.
	CommandScreenGone
)

// commandCheckQuiet is how long what a screen says must stay the same before ReadCommandScreen decides on it, and
// commandCheckLimit the longest it waits for that; atcd sends a screen each time it changes, read every 200
// milliseconds.
const (
	commandCheckQuiet = time.Second
	commandCheckLimit = 5 * time.Second
)

// ErrCommandEnterUnsupported refuses a guarded Enter to a machine whose atcd does not name
// protocol.FeatureCommandEnter: no key is sent, since an unguarded Enter could submit the owner's text.
var ErrCommandEnterUnsupported = errors.New("the machine's atcd cannot check the screen before an Enter: no key was sent")

// ErrCommandNotEntered is a guarded Enter atcd refused: the session moved on, or its screen no longer showed exactly
// the command, unsent, above an idle prompt. No key was sent.
var ErrCommandNotEntered = errors.New("the screen no longer showed exactly the command: no key was sent")

// ReadCommandScreen reads a session's screen after a command attempt that was not confirmed, for the generation the
// command was meant for, and says what it shows once that has stayed the same for a second, at most five: a screen
// that never settles is CommandScreenUnknown. It reads styled screens, as atcd does, so a dim placeholder is not
// taken for text. It sends nothing. A session CodeATC did not launch is never read for this.
func (m *Module) ReadCommandScreen(ctx context.Context, laneID string, generation int, text string) (CommandScreen, error) {
	s, machine, err := m.viewable(ctx, laneID, "")
	switch {
	case protocol.IsCode(err, protocol.CodeLaneEnded):
		return CommandScreenGone, nil
	case err != nil:
		return CommandScreenUnknown, err
	case s.Generation != generation:
		return CommandScreenGone, nil
	case s.Kind == store.KindObserved:
		return CommandScreenUnknown, nil
	}
	hub, err := m.acquirePane(ctx, s, machine)
	if err != nil {
		return CommandScreenUnknown, err
	}
	defer hub.release()
	sub, unsubscribe := hub.subscribe()
	defer unsubscribe()
	return m.settledCommandScreen(ctx, hub, sub, text), nil
}

// EnterCommand asks atcd for one guarded Enter on a command left unsent in a session's input (protocol.CommandEnter):
// atcd presses it only if the session is still in generation and its screen, read again just before the key, shows
// exactly the command above an idle prompt, and then confirms the submission. nil is a confirmed submission.
// ErrCommandEnterUnsupported and ErrCommandNotEntered say no key was sent; any other error, that the Enter may
// have been sent without a confirmed submission.
func (m *Module) EnterCommand(ctx context.Context, laneID string, generation int, text string) error {
	s, machine, err := m.viewable(ctx, laneID, "")
	switch {
	case err != nil:
		return errors.Join(ErrCommandNotEntered, err)
	case s.Generation != generation || s.Kind == store.KindObserved:
		return ErrCommandNotEntered
	case !protocol.HasFeature(protocol.ManifestFeatures(machine.Manifest), protocol.FeatureCommandEnter):
		return ErrCommandEnterUnsupported
	}
	hub, err := m.acquirePane(ctx, s, machine)
	if err != nil {
		return errors.Join(ErrCommandNotEntered, err)
	}
	defer hub.release()
	answer, err := hub.request(ctx, func(reqID string) protocol.Frame { return protocol.NewCommandEnter(reqID, generation, text) })
	switch {
	case errors.Is(err, ErrCommandDispatched):
		return err
	case err != nil:
		// The request never reached atcd.
		return errors.Join(ErrCommandNotEntered, err)
	}
	switch f := answer.(type) {
	case protocol.Ack:
		return nil
	case protocol.ErrorFrame:
		switch f.Code {
		case protocol.PaneCodeCommandNoEnter, "not_found", "busy":
			return ErrCommandNotEntered
		}
		return paneError(f)
	}
	return protocol.NewError(protocol.CodeInternal, "atcd answered the Enter in a way the console does not know")
}

// commandScreenOf reads one screen for ReadCommandScreen.
func commandScreenOf(screen, text string) CommandScreen {
	switch {
	case tmux.EmptyCommandPrompt(screen):
		return CommandScreenEmpty
	case tmux.CommandRunningEmpty(screen):
		return CommandScreenRunning
	case tmux.CommandAwaitsEnter(screen, text):
		return CommandScreenAwaits
	}
	return CommandScreenUnknown
}

// settledCommandScreen is what the pane's screens say once that stayed the same for the quiet time, waiting at most
// the limit. A screen that keeps changing what it says, or none at all, is CommandScreenUnknown; a pane whose
// session ended is CommandScreenGone. A running turn's spinner redraws its screen without changing what it says.
func (m *Module) settledCommandScreen(ctx context.Context, hub *paneHub, sub *subscriber, text string) CommandScreen {
	quiet, limit := m.opts.commandQuiet, m.opts.commandLimit
	says, have := CommandScreenUnknown, false
	settle := time.NewTimer(quiet)
	defer settle.Stop()
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	for {
		select {
		case frame := <-sub.frames:
			switch f := frame.(type) {
			case protocol.Screen:
				if now := commandScreenOf(f.Screen, text); !have || now != says {
					says, have = now, true
					resetTimer(settle, quiet)
				}
			case protocol.Lane:
				return CommandScreenGone
			}
		case <-settle.C:
			if have {
				return says
			}
			settle.Reset(quiet)
		case <-deadline.C:
			return CommandScreenUnknown
		case <-hub.over:
			return CommandScreenUnknown
		case <-ctx.Done():
			return CommandScreenUnknown
		}
	}
}
