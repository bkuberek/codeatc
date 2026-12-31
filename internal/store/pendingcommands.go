package store

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Why a pending command expired (data-model.md, session.command_expired).
const (
	CommandExpiredTimeout           = "timeout"
	CommandExpiredLaneEnded         = "lane_ended"
	CommandExpiredGenerationChanged = "generation_changed"
	CommandExpiredRoleChanged       = "role_changed"
)

// PendingCommand is a coordinator's slash command that waits for its worker's prompt (atc_command with when_idle,
// coordinators.md "Commands when idle"). A lane has at most one. The row is written when the command is queued and
// deleted when it is typed, replaced or expired; nothing updates it while it waits.
type PendingCommand struct {
	LaneID            string `db:"lane_id"`
	ID                string `db:"id"`
	Generation        int    `db:"generation"`
	Command           string `db:"command"`
	Text              string `db:"text"`
	InstructionsBytes int    `db:"instructions_bytes"`
	QueuedByLaneID    string `db:"queued_by_lane_id"`
	QueuedAt          int64  `db:"queued_at"`
	ExpiresAt         int64  `db:"expires_at"`
}

const pendingCommandCols = "lane_id, id, generation, command, text, instructions_bytes, queued_by_lane_id, queued_at, expires_at"

// NewPendingCommand is what QueueCommand stores: the worker's lane and generation, the command and the text atcd
// types, the coordinator that asked, and how long the command waits.
type NewPendingCommand struct {
	LaneID            string
	Generation        int
	Command           string
	Text              string
	InstructionsBytes int
	By                string
	// Role is the session's role when the caller checked the coordinator's rules: a session whose role changed since
	// is refused (ErrConflict), since adopting it into a role drops its pending command (X113).
	Role    string
	Timeout time.Duration
}

// QueueCommand stores a lane's pending command in place of the one it had, writes session.command_queued (and
// session.command_replaced for the one it replaced), and moves the lane's machine to a new revision, all in one
// transaction. It returns the command, and the one it replaced when there was one.
func (q *Queries) QueueCommand(ctx context.Context, c NewPendingCommand) (PendingCommand, *PendingCommand, error) {
	if c.Timeout <= 0 {
		return PendingCommand{}, nil, invalid("a pending command needs a timeout")
	}
	var out PendingCommand
	var replaced *PendingCommand
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		s, err := q.lockSession(ctx, c.LaneID)
		if err != nil {
			return err
		}
		if s.Role != c.Role {
			return fmt.Errorf("%w: lane:%s is a %s session now, no longer the %s it was checked as", ErrConflict, c.LaneID, s.Role, c.Role)
		}
		old, err := queryOne[PendingCommand](ctx, q.db,
			"SELECT "+pendingCommandCols+" FROM pending_commands WHERE lane_id = $1", c.LaneID)
		switch {
		case err == nil:
			replaced = &old
		case !errors.Is(err, ErrNotFound):
			return fmt.Errorf("store: queue command: %w", err)
		}
		if err := q.InvalidateIdleWorker(ctx, c.LaneID); err != nil {
			return err
		}
		now := q.nowMs()
		out, err = queryOne[PendingCommand](ctx, q.db, `
INSERT INTO pending_commands (`+pendingCommandCols+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (lane_id) DO UPDATE SET id = EXCLUDED.id, generation = EXCLUDED.generation, command = EXCLUDED.command,
  text = EXCLUDED.text, instructions_bytes = EXCLUDED.instructions_bytes, queued_by_lane_id = EXCLUDED.queued_by_lane_id,
  queued_at = EXCLUDED.queued_at, expires_at = EXCLUDED.expires_at
RETURNING `+pendingCommandCols,
			c.LaneID, q.newID(), c.Generation, c.Command, c.Text, c.InstructionsBytes, c.By, now, now+c.Timeout.Milliseconds())
		if err != nil {
			return fmt.Errorf("store: queue command: %w", err)
		}
		subject, by := Subject{SubjectSession, c.LaneID}, SessionActor(c.By)
		queued := map[string]any{
			"command_id": out.ID, "command": out.Command, "generation": out.Generation,
			"instructions_bytes": out.InstructionsBytes, "expires_at": out.ExpiresAt,
		}
		if replaced != nil {
			queued["replaced_command_id"] = replaced.ID
			if err := q.emit(ctx, by, "session.command_replaced", subject,
				map[string]any{"command_id": replaced.ID, "command": replaced.Command, "replaced_by": out.ID}); err != nil {
				return err
			}
		}
		if err := q.emit(ctx, by, "session.command_queued", subject, queued); err != nil {
			return err
		}
		_, err = q.bumpDesiredRev(ctx, s.MachineID)
		return err
	})
	return out, replaced, err
}

// ListPendingCommands returns every pending command, soonest to expire first: the coordinators module reads them
// once at start and keeps their expiries in memory after that.
func (q *Queries) ListPendingCommands(ctx context.Context) ([]PendingCommand, error) {
	return queryAll[PendingCommand](ctx, q.db, "SELECT "+pendingCommandCols+" FROM pending_commands ORDER BY expires_at, id")
}

// GetPendingCommand returns a lane's pending command.
func (q *Queries) GetPendingCommand(ctx context.Context, laneID string) (PendingCommand, error) {
	return queryOne[PendingCommand](ctx, q.db, "SELECT "+pendingCommandCols+" FROM pending_commands WHERE lane_id = $1", laneID)
}

// SettleTypedCommand applies session.command_typed: it deletes the lane's pending command when it is the one
// atcd typed, and moves the lane's machine to a new revision, so the item leaves desired state. A command that was
// already replaced or expired leaves the lane's pending one alone; it reports whether it deleted one.
func (q *Queries) SettleTypedCommand(ctx context.Context, laneID, commandID string) (bool, error) {
	var deleted bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		machines, err := queryAll[machineRef](ctx, q.db, `DELETE FROM pending_commands
			WHERE lane_id = $1 AND id = $2 AND EXISTS (SELECT 1 FROM sessions s WHERE s.lane_id = pending_commands.lane_id)
			RETURNING (SELECT s.machine_id FROM sessions s WHERE s.lane_id = pending_commands.lane_id) AS machine_id`, laneID, commandID)
		if err != nil {
			return fmt.Errorf("store: settle typed command: %w", err)
		}
		for _, m := range machines {
			if err := q.InvalidateIdleWorker(ctx, laneID); err != nil {
				return err
			}
			deleted = true
			if _, err := q.bumpDesiredRev(ctx, m.ID); err != nil {
				return err
			}
		}
		return nil
	})
	return deleted, err
}

// expiringCommand is a pending command that is to go, with its machine and why.
type expiringCommand struct {
	PendingCommand
	MachineID string `db:"machine_id"`
	Reason    string `db:"reason"`
}

// ExpirePendingCommands deletes the pending commands past their expiry, and those whose worker ended or moved to
// another generation, with session.command_expired for each, and moves their machines to a new revision. The
// coordinators module calls it only when the earliest expiry it holds in memory is due; only when the read finds
// a command to drop does it take the events lock and write. It returns what it expired, and asOf, the time its read
// compared the expiries against: every command due by asOf that it did not return had left the table already, and
// one due after asOf the read did not look at, so the caller has to keep its timer for it.
func (q *Queries) ExpirePendingCommands(ctx context.Context) (expired []PendingCommand, asOf int64, err error) {
	asOf = q.nowMs()
	due, err := queryAll[expiringCommand](ctx, q.db, `
SELECT `+prefixed("pc", pendingCommandCols)+`, s.machine_id,
  CASE WHEN s.state = 'ended' THEN 'lane_ended' WHEN s.generation <> pc.generation THEN 'generation_changed' ELSE 'timeout' END AS reason
FROM pending_commands pc JOIN sessions s ON s.lane_id = pc.lane_id
WHERE pc.expires_at <= $1 OR s.state = 'ended' OR s.generation <> pc.generation
ORDER BY pc.queued_at, pc.id`, asOf)
	if err != nil || len(due) == 0 {
		return nil, asOf, err
	}
	err = q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		expired = expired[:0]
		bumped := map[string]bool{}
		for _, c := range due {
			tag, err := q.db.Exec(ctx, "DELETE FROM pending_commands WHERE lane_id = $1 AND id = $2", c.LaneID, c.ID)
			if err != nil {
				return fmt.Errorf("store: expire pending commands: %w", mapErr(err))
			}
			if tag.RowsAffected() == 0 {
				// Typed or replaced since the look.
				continue
			}
			if err := q.emit(ctx, SystemActor, "session.command_expired", Subject{SubjectSession, c.LaneID},
				map[string]any{"command_id": c.ID, "command": c.Command, "reason": c.Reason}); err != nil {
				return err
			}
			if !bumped[c.MachineID] {
				bumped[c.MachineID] = true
				if _, err := q.bumpDesiredRev(ctx, c.MachineID); err != nil {
					return err
				}
			}
			expired = append(expired, c.PendingCommand)
		}
		return nil
	})
	return expired, asOf, err
}

// DesiredCommands returns the pending commands a machine's atcd is to type: those of its live sessions, in the
// generation they were queued for and not expired, oldest first. A project at the manual level or paused holds
// its workers' commands, and hands-off holds them all, since only coordinators queue them; the timeout runs
// meanwhile.
func (q *Queries) DesiredCommands(ctx context.Context, machineID string) ([]PendingCommand, error) {
	handsOff, err := q.HandsOff(ctx)
	if err != nil || handsOff {
		return nil, err
	}
	return queryAll[PendingCommand](ctx, q.db, `
SELECT `+prefixed("pc", pendingCommandCols)+` FROM pending_commands pc
JOIN sessions s ON s.lane_id = pc.lane_id JOIN projects p ON p.id = s.project_id
WHERE s.machine_id = $1 AND s.state <> 'ended' AND s.generation = pc.generation AND pc.expires_at > $2
  AND NOT p.paused AND p.autonomy <> 'manual'
ORDER BY pc.queued_at, pc.id`, machineID, q.nowMs())
}

// bumpMachinesWithPendingCommands raises the desired revision of every machine with a pending command of a
// project's workers (of any project when projectID is empty), so that what a switch or the manual level held
// reaches the machine once it no longer does, and what they now hold leaves it.
func (q *Queries) bumpMachinesWithPendingCommands(ctx context.Context, projectID string) error {
	rows, err := queryAll[machineRef](ctx, q.db, `
SELECT DISTINCT s.machine_id FROM pending_commands pc JOIN sessions s ON s.lane_id = pc.lane_id
WHERE s.state <> 'ended' AND ($1 = '' OR s.project_id = $1)`, projectID)
	if err != nil {
		return fmt.Errorf("store: machines with pending commands: %w", err)
	}
	for _, r := range rows {
		if _, err := q.bumpDesiredRev(ctx, r.ID); err != nil {
			return err
		}
	}
	return nil
}
