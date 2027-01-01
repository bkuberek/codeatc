package delivery

import (
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// commandSettle bounds how long a lane's messages wait, after a coordinator's command was typed into the lane, for
// discovery to show a row observed after the command. Discovery updates its snapshot at the end of a cycle, every
// half second or longer under load, and only once the provider wrote its files; a command whose effect it never
// sees (a /compact with nothing to compact, which ends before the next cycle) leaves the row as it was, and the
// messages go after this.
const commandSettle = 30 * time.Second

// afterCommand is a lane whose messages wait after a command typed into it: typedAt is when its Enter went to the
// pane, and generation the generation the command was for.
type afterCommand struct {
	typedAt    time.Time
	generation int
}

// holdAfterCommandLocked makes a lane's messages wait for discovery after a command, with d.mu held. A later command
// to the lane replaces an earlier one's wait.
func (d *Delivery) holdAfterCommandLocked(lane string, generation int, typedAt time.Time) {
	if lane == "" {
		return
	}
	if prev, ok := d.afterCommand[lane]; ok && prev.typedAt.After(typedAt) {
		return
	}
	d.afterCommand[lane] = afterCommand{typedAt: typedAt, generation: generation}
}

// holdAfterCommands adds to held the lanes whose messages still wait after a typed command: until discovery's
// snapshot has a row for the lane observed after the Enter (a state dated after it, or another generation), or
// commandSettle has passed. A message is never delivered from discovery's rows from before the command, which say
// idle while the command's turn runs, and name the generation a /clear ended (messaging.md, "Delivery by
// provider"). The wait is not a failed try, so it does not count toward giveUp.
func (d *Delivery) holdAfterCommands(held map[string]bool, rows map[string]protocol.SessionRow, now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for lane, a := range d.afterCommand {
		row, ok := rows[lane]
		if (ok && seenAfter(row, a)) || now.Sub(a.typedAt) >= d.cfg.Timing.D(commandSettle) {
			delete(d.afterCommand, lane)
			continue
		}
		held[lane] = true
	}
}

// seenAfter says discovery observed the lane's session after the command's Enter.
func seenAfter(row protocol.SessionRow, a afterCommand) bool {
	return row.Generation != a.generation || row.StateAt > a.typedAt.UnixMilli()
}
