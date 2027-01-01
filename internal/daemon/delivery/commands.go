package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// commandPrefix starts the key of a coordinator's pending command in the journal's applied items.
const commandPrefix = "command:"

// commandRecord journals intent before typing, then the outcome and whether it was
// reported. An intent without an outcome is ambiguous and must never be retyped.
type commandRecord struct {
	Intent   bool `json:"intent,omitempty"`
	Failed   bool `json:"failed,omitempty"`
	Typed    bool `json:"typed"`
	Reported bool `json:"reported,omitempty"`
	// What the report needs, when it is sent after a restart.
	Lane       string `json:"lane,omitempty"`
	Generation int    `json:"generation,omitempty"`
	Command    string `json:"command,omitempty"`
	// TypedAt is when the Enter went to the pane, in epoch milliseconds: the lane's messages wait for discovery to
	// show a row observed after it (after_command.go), after a restart too.
	TypedAt int64 `json:"typed_at,omitempty"`
}

// waitingCommand is a coordinator's command that waits for its worker's prompt (worker-protocol.md, "Desired
// state": commands).
type waitingCommand struct {
	item      protocol.CommandItem
	consulted bool
	// typed says the submission attempt is settled and only its report is left.
	failed      bool
	typed       bool
	nextTry     time.Time
	lastFailure string
	// waitingFor is the reason of the last session.command_waiting journaled for the command, with the state for
	// not_at_prompt: a report goes only when it changes.
	waitingFor protocol.CommandWaiting
	// typedAt is when the Enter went to the pane; zero while it has not.
	typedAt time.Time
}

// applyCommands takes the commands of a snapshot, with d.mu held. A command it holds that the snapshot no longer
// lists was typed, replaced, expired or held back by a switch, and is let go; a held one comes back when the switch
// goes off.
func (d *Delivery) applyCommands(items []protocol.CommandItem) {
	listed := make(map[string]bool, len(items))
	for _, item := range items {
		listed[item.ID] = true
		if d.commands[item.ID] != nil {
			continue
		}
		if _, ok := d.settledCommands[item.ID]; ok {
			continue
		}
		d.commands[item.ID] = &waitingCommand{item: item}
	}
	for id, c := range d.commands {
		if !listed[id] && !c.typed {
			delete(d.commands, id)
		}
	}
}

// typeCommands types each waiting command whose worker is at its prompt, and returns the lanes whose commands still
// wait: the delivery holds back their messages, so a command goes before any message to its lane.
func (d *Delivery) typeCommands(ctx context.Context, rows map[string]protocol.SessionRow, now time.Time) map[string]bool {
	d.mu.Lock()
	waiting := make([]*waitingCommand, 0, len(d.commands))
	for _, c := range d.commands {
		waiting = append(waiting, c)
	}
	d.mu.Unlock()
	held := map[string]bool{}
	for _, c := range waiting {
		if ctx.Err() != nil {
			return held
		}
		if d.stepCommand(ctx, c, rows, now) {
			held[c.item.LaneID] = true
		}
	}
	return held
}

// stepCommand takes one command one step on. It reports whether the command still waits for its lane.
func (d *Delivery) stepCommand(ctx context.Context, c *waitingCommand, rows map[string]protocol.SessionRow, now time.Time) bool {
	item := c.item
	if !c.consulted {
		rec, ok, err := d.loadCommand(ctx, item.ID)
		if err != nil {
			d.log.Warn("a command's record cannot be read", "command", item.ID, "error", err)
			return true
		}
		c.consulted = true
		if ok && (rec.Typed || rec.Intent) {
			c.failed = rec.Failed || !rec.Typed
			c.typed = true
			if rec.Reported {
				d.forgetCommand(item.ID)
				return false
			}
		}
	}
	if c.typed {
		d.reportTyped(ctx, c)
		return false
	}
	if now.UnixMilli() >= item.ExpiresAt {
		// The console expires it at the same moment, and says so.
		d.log.Info("a command expired before its worker reached its prompt", "command", item.ID, "lane", item.LaneID)
		d.forgetCommand(item.ID)
		return false
	}
	row, ok := rows[item.LaneID]
	switch {
	case !ok || row.Generation < item.Generation:
		// Not in discovery's snapshot yet, or discovery has not seen the generation the command is for.
		return true
	case row.State == protocol.StateEnded || row.Generation > item.Generation:
		// The console drops it on its next look; nothing is typed into another generation.
		d.log.Info("a command's worker ended or moved on before its prompt", "command", item.ID, "lane", item.LaneID)
		d.forgetCommand(item.ID)
		return false
	case !atPrompt(row):
		d.reportCommandWaiting(ctx, c, protocol.CommandWaitingNotAtPrompt, row.State)
		return true
	case row.TmuxSocket == "" || row.TmuxTarget == "":
		d.reportCommandWaiting(ctx, c, protocol.CommandWaitingNoPane, "")
		return true
	case now.Before(c.nextTry):
		return true
	}
	attempted := false
	err := d.typeCommand(ctx, row, item.Text, func(ctx context.Context) error {
		if attempted {
			return nil
		}
		raw, err := json.Marshal(commandRecord{
			Intent: true, Lane: item.LaneID, Generation: item.Generation, Command: item.Command,
		})
		if err != nil {
			return err
		}
		if err := d.host.SetApplied(ctx, commandPrefix+item.ID, string(raw)); err != nil {
			return err
		}
		attempted = true
		return nil
	}, func() { c.typedAt = d.cfg.Now() })
	if !attempted {
		// Even a failed journal write may have committed before its error reached
		// us. Reload before another attempt rather than assuming there is no intent.
		c.consulted = false
		c.nextTry = now.Add(d.cfg.Timing.D(retryEvery))
		if err != nil && err.Error() != c.lastFailure {
			c.lastFailure = err.Error()
			d.log.Warn("a command could not be typed yet", "command", item.ID, "lane", item.LaneID, "error", err)
		}
		if reason := waitingReason(err); reason != "" {
			d.reportCommandWaiting(ctx, c, reason, "")
		}
		return true
	}
	c.typed, c.failed = true, err != nil
	if !c.typedAt.IsZero() {
		// The command may have started a turn or, as /clear does, the session's next generation, which discovery shows
		// only at the end of a later cycle: the lane's messages wait for that (after_command.go).
		d.mu.Lock()
		d.holdAfterCommandLocked(item.LaneID, item.Generation, c.typedAt)
		d.mu.Unlock()
	}
	d.reportTyped(ctx, c)
	return false
}

// waitingReason is the reason of session.command_waiting for a refusal before the first key: what the screen
// showed, or a pane that could not be found or read. Any other failure (the journal's) is no reason to report.
func waitingReason(err error) string {
	var notReady tmux.CommandNotReady
	switch {
	case errors.As(err, &notReady) && notReady.Code != tmux.CommandPromptEmpty:
		return notReady.Code
	case errors.Is(err, errNoPane):
		return protocol.CommandWaitingNoPane
	}
	return ""
}

// errNoPane marks a command's pane that could not be found or read before anything was typed.
var errNoPane = errors.New("the worker's pane cannot be found or read")

// reportCommandWaiting journals session.command_waiting when the reason a command waits, and the state with it, changed
// since the last one journaled (coordinators.md, "Commands when idle"). A report that cannot be journaled is tried
// again on the next step.
func (d *Delivery) reportCommandWaiting(ctx context.Context, c *waitingCommand, reason, state string) {
	data := protocol.CommandWaiting{CommandID: c.item.ID, Reason: reason, State: state}
	if c.waitingFor == data {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := d.host.Emit(ctx, daemon.EventSpec{
		Type: protocol.EventSessionCommandWaiting, LaneID: c.item.LaneID, Generation: c.item.Generation, Data: data,
	}); err != nil {
		d.log.Warn("why a command waits could not be journaled", "command", c.item.ID, "error", err)
		return
	}
	c.waitingFor = data
}

// atPrompt says a session waits at its prompt, where typed keys are a new prompt: idle, or waiting for input that
// is not a permission, which the keys could answer.
func atPrompt(row protocol.SessionRow) bool {
	return row.State == protocol.StateIdle ||
		(row.State == protocol.StateWaitingForInput && row.StateReason == protocol.StateReasonAwaitingInput)
}

// typeCommand types the text into the pane, then Enter after the pane input's delay, so the CLI reads typing and
// not a paste. entered is called just before the Enter goes to the pane.
func (d *Delivery) typeCommand(ctx context.Context, row protocol.SessionRow, text string, beforeTyping func(context.Context) error, entered func()) error {
	typer, err := d.cfg.Tmux(row.TmuxSocket)
	if err != nil {
		return errors.Join(errNoPane, err)
	}
	// A managed session's pane is the one found by @lab_lane, by its pane ID, so a rename between the text and the
	// Enter 700 milliseconds later changes nothing.
	target, err := paneTarget(ctx, typer, row)
	if err != nil {
		return errors.Join(errNoPane, err)
	}
	return tmux.SendCommand(ctx,
		func(ctx context.Context) (string, error) {
			view, err := typer.Screen(ctx, target)
			if err != nil {
				return "", errors.Join(errNoPane, err)
			}
			return view, nil
		},
		func(ctx context.Context, text string) error {
			if err := beforeTyping(ctx); err != nil {
				return err
			}
			return typer.Type(ctx, target, text)
		},
		func(ctx context.Context, keys ...string) error {
			if slices.Contains(keys, "Enter") {
				entered()
			}
			return typer.Keys(ctx, target, keys...)
		},
		text, d.cfg.Timing.D(protocol.PaneEnterDelay))
}

// reportTyped journals the submission outcome, and forgets the command once it is journaled. A journal failure is tried
// again on the next step; the command is not typed again.
func (d *Delivery) reportTyped(ctx context.Context, c *waitingCommand) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	item := c.item
	// Persist the outcome before its event. If this fails, the durable intent
	// remains and restart recovery reports ambiguity without touching the pane.
	if err := d.saveCommand(ctx, c, false); err != nil {
		d.log.Warn("a command outcome could not be written", "command", item.ID, "error", err)
		return
	}
	eventType := protocol.EventSessionCommandTyped
	data := protocol.CommandTyped{CommandID: item.ID, Command: item.Command, Generation: item.Generation}
	var payload any = data
	if c.failed {
		eventType = protocol.EventSessionCommandFailed
		payload = protocol.CommandFailed{CommandTyped: data}
	}
	_, err := d.host.Emit(ctx, daemon.EventSpec{
		Type: eventType, LaneID: item.LaneID, Generation: item.Generation, Data: payload,
	})
	if err != nil {
		d.log.Warn("a command outcome could not be journaled", "event", eventType, "command", item.ID, "error", err)
		return
	}
	if err := d.saveCommand(ctx, c, true); err != nil && ctx.Err() == nil {
		d.log.Warn("a command's record could not be written", "command", item.ID, "error", err)
	}
	d.forgetCommand(item.ID)
}

// forgetCommand lets a command go, and remembers that it is settled so a snapshot that still lists it does not
// bring it back.
func (d *Delivery) forgetCommand(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.commands, id)
	d.settledCommands[id] = d.cfg.Now()
}

func (d *Delivery) saveCommand(ctx context.Context, c *waitingCommand, reported bool) error {
	item := c.item
	rec := commandRecord{
		Intent: true, Typed: true, Reported: reported, Failed: c.failed, Lane: item.LaneID, Generation: item.Generation, Command: item.Command,
	}
	if !c.typedAt.IsZero() {
		rec.TypedAt = c.typedAt.UnixMilli()
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return d.host.SetApplied(ctx, commandPrefix+item.ID, string(raw))
}

func (d *Delivery) loadCommand(ctx context.Context, id string) (commandRecord, bool, error) {
	outcome, ok, err := d.host.Applied(ctx, commandPrefix+id)
	if err != nil || !ok {
		return commandRecord{}, false, err
	}
	var rec commandRecord
	if err := json.Unmarshal([]byte(outcome), &rec); err != nil {
		return commandRecord{}, false, fmt.Errorf("read command intent: %w", err)
	}
	return rec, true, nil
}

// resumeCommands recovers outcomes and ambiguous intents without retyping, with d.mu held.
func (d *Delivery) resumeCommands(ctx context.Context) error {
	items, err := d.host.AppliedWithPrefix(ctx, commandPrefix)
	if err != nil {
		return err
	}
	for _, item := range items {
		var rec commandRecord
		if err := json.Unmarshal([]byte(item.Outcome), &rec); err != nil {
			return fmt.Errorf("read command intent: %w", err)
		}
		if !rec.Typed && !rec.Intent {
			continue
		}
		id := item.Key[len(commandPrefix):]
		// The command may have been typed just before the restart: the lane's messages wait for discovery as they
		// would have. An intent with no outcome may have had its Enter sent, so it counts from the intent.
		typedAt := time.UnixMilli(item.At)
		if rec.TypedAt > 0 {
			typedAt = time.UnixMilli(rec.TypedAt)
		}
		d.holdAfterCommandLocked(rec.Lane, rec.Generation, typedAt)
		if rec.Reported {
			d.settledCommands[id] = time.UnixMilli(item.At)
			continue
		}
		if d.commands[id] == nil {
			d.commands[id] = &waitingCommand{
				item:      protocol.CommandItem{ID: id, LaneID: rec.Lane, Generation: rec.Generation, Command: rec.Command},
				consulted: true, typed: true, failed: rec.Failed || !rec.Typed, typedAt: typedAt,
			}
		}
	}
	return nil
}
