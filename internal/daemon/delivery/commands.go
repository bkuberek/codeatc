package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// commandPrefix starts the key of a coordinator's pending command in the journal's applied items.
const commandPrefix = "command:"

// commandRecord is what the journal keeps of a command atcd typed: that it typed it, and whether the console was
// told, so an atcd that restarts neither types it twice nor forgets to report it.
type commandRecord struct {
	Failed   bool `json:"failed,omitempty"`
	Typed    bool `json:"typed"`
	Reported bool `json:"reported,omitempty"`
	// What the report needs, when it is sent after a restart.
	Lane       string `json:"lane,omitempty"`
	Generation int    `json:"generation,omitempty"`
	Command    string `json:"command,omitempty"`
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
		if ok && rec.Typed {
			c.failed = rec.Failed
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
	case !atPrompt(row) || row.TmuxSocket == "" || row.TmuxTarget == "" || now.Before(c.nextTry):
		return true
	}
	if err := d.typeCommand(ctx, row, item.Text); err != nil {
		if errors.Is(err, tmux.ErrCommandSubmit) {
			c.failed, c.typed = true, true
			if err := d.saveCommand(ctx, item, false, true); err != nil {
				d.log.Error("a failed command's record could not be written", "command", item.ID, "error", err)
			}
			d.reportTyped(ctx, c)
			return false
		}
		c.nextTry = now.Add(d.cfg.Timing.D(retryEvery))
		if text := err.Error(); text != c.lastFailure {
			c.lastFailure = text
			d.log.Warn("a command could not be typed yet", "command", item.ID, "lane", item.LaneID, "error", err)
		}
		return true
	}
	c.typed = true
	d.log.Info("typed a coordinator's command at its worker's prompt", "command", item.ID, "lane", item.LaneID, "name", item.Command)
	if err := d.saveCommand(ctx, item, false, false); err != nil && ctx.Err() == nil {
		d.log.Error("a command's record could not be written", "command", item.ID, "error", err)
	}
	d.reportTyped(ctx, c)
	return false
}

// atPrompt says a session waits at its prompt, where typed keys are a new prompt: idle, or waiting for input that
// is not a permission, which the keys could answer.
func atPrompt(row protocol.SessionRow) bool {
	return row.State == protocol.StateIdle ||
		(row.State == protocol.StateWaitingForInput && row.StateReason == protocol.StateReasonAwaitingInput)
}

// typeCommand types the text into the pane, then Enter after the pane input's delay, so the CLI reads typing and
// not a paste.
func (d *Delivery) typeCommand(ctx context.Context, row protocol.SessionRow, text string) error {
	typer, err := d.cfg.Tmux(row.TmuxSocket)
	if err != nil {
		return err
	}
	// A managed session's pane is the one found by @lab_lane, by its pane ID, so a rename between the text and the
	// Enter 700 milliseconds later changes nothing.
	target, err := paneTarget(ctx, typer, row)
	if err != nil {
		return err
	}
	return tmux.SendCommand(ctx,
		func(ctx context.Context) (string, error) { return typer.Screen(ctx, target) },
		func(ctx context.Context, text string) error { return typer.Type(ctx, target, text) },
		func(ctx context.Context, keys ...string) error { return typer.Keys(ctx, target, keys...) },
		text, d.cfg.Timing.D(protocol.PaneEnterDelay))
}

// reportTyped journals the submission outcome, and forgets the command once it is journaled. A journal failure is tried
// again on the next step; the command is not typed again.
func (d *Delivery) reportTyped(ctx context.Context, c *waitingCommand) {
	item := c.item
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
	if err := d.saveCommand(ctx, item, true, c.failed); err != nil && ctx.Err() == nil {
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

func (d *Delivery) saveCommand(ctx context.Context, item protocol.CommandItem, reported, failed bool) error {
	raw, err := json.Marshal(commandRecord{
		Typed: true, Reported: reported, Failed: failed, Lane: item.LaneID, Generation: item.Generation, Command: item.Command,
	})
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
		return commandRecord{}, false, nil
	}
	return rec, true, nil
}

// resumeCommands picks up the commands typed before a restart whose report was not journaled, with d.mu held.
func (d *Delivery) resumeCommands(ctx context.Context) error {
	items, err := d.host.AppliedWithPrefix(ctx, commandPrefix)
	if err != nil {
		return err
	}
	for _, item := range items {
		var rec commandRecord
		if json.Unmarshal([]byte(item.Outcome), &rec) != nil || !rec.Typed {
			continue
		}
		id := item.Key[len(commandPrefix):]
		if rec.Reported {
			d.settledCommands[id] = time.UnixMilli(item.At)
			continue
		}
		if d.commands[id] == nil {
			d.commands[id] = &waitingCommand{
				item:      protocol.CommandItem{ID: id, LaneID: rec.Lane, Generation: rec.Generation, Command: rec.Command},
				consulted: true, typed: true, failed: rec.Failed,
			}
		}
	}
	return nil
}
