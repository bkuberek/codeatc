package daemon

import (
	"context"
	"log/slog"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// DesiredHandler applies desired state: the launches, stops, messages, relays, worktree removals and tmux renames that
// the console wants this machine to carry out (worker-protocol.md, "Desired state"). The daemon reads the
// snapshot, drops the items that fail validation, and hands the rest to the handler.
//
// A handler applies every item idempotently, keyed by launch_id, lane_id and generation, message id or
// relay_id, and records each applied key in the journal (Journal.MarkApplied), because a snapshot is read
// again after a restart and on every revision that touches the machine. An error means the snapshot was not
// applied: the daemon keeps its old revision and reads the snapshot again on the next heartbeat.
type DesiredHandler interface {
	Apply(ctx context.Context, desired protocol.DesiredState) error
}

// DesiredFunc is a DesiredHandler in a function.
type DesiredFunc func(ctx context.Context, desired protocol.DesiredState) error

// Apply calls the function.
func (f DesiredFunc) Apply(ctx context.Context, desired protocol.DesiredState) error {
	return f(ctx, desired)
}

// Handlers applies a snapshot with each handler in turn, and stops at the first error. It is how the launch,
// message and relay parts that later tasks add share one daemon.
type Handlers []DesiredHandler

// Apply runs every handler.
func (h Handlers) Apply(ctx context.Context, desired protocol.DesiredState) error {
	for _, handler := range h {
		if err := handler.Apply(ctx, desired); err != nil {
			return err
		}
	}
	return nil
}

// logDesired is the handler of a daemon that has none of the parts that act on desired state: it says what it
// was asked and does nothing, so a console that asks for a launch is not met with silence.
type logDesired struct {
	log *slog.Logger
	// delivers says a Delivery handles the messages, which this handler then leaves alone.
	delivers bool
}

func (l logDesired) Apply(_ context.Context, d protocol.DesiredState) error {
	messages, commands := len(d.Messages), len(d.Commands)
	if l.delivers {
		messages, commands = 0, 0
	}
	if len(d.Launches)+len(d.Stops)+messages+len(d.Relays)+len(d.WorktreeRemovals)+commands+len(d.TmuxRenames) > 0 {
		l.log.Warn("desired state asks for work this atcd does not do yet",
			"rev", d.Rev, "launches", len(d.Launches), "stops", len(d.Stops), "messages", messages,
			"relays", len(d.Relays), "worktree_removals", len(d.WorktreeRemovals), "commands", commands,
			"tmux_renames", len(d.TmuxRenames))
		return nil
	}
	l.log.Debug("desired state read", "rev", d.Rev, "projects", len(d.Projects))
	return nil
}
