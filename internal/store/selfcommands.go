package store

import (
	"context"
	"errors"
	"fmt"
)

// SelfCommand waits for a coordinator's own prompt. The console, not atcd, types it.
type SelfCommand struct {
	LaneID            string `db:"lane_id"`
	Generation        int    `db:"generation"`
	Command           string `db:"command"`
	Text              string `db:"text"`
	InstructionsBytes int    `db:"instructions_bytes"`
	RequestedAt       int64  `db:"requested_at"`
	ActorKind         string `db:"actor_kind"`
	ActorID           string `db:"actor_id"`
}

const selfCommandCols = "lane_id, generation, command, text, instructions_bytes, requested_at, actor_kind, actor_id"

// QueueSelfCommand replaces a lane's command, retaining the first request time for
// identical text in the same generation. Session locking serializes concurrent queues.
func (q *Queries) QueueSelfCommand(ctx context.Context, c SelfCommand) (SelfCommand, *SelfCommand, error) {
	var previous *SelfCommand
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		if _, err := q.lockSession(ctx, c.LaneID); err != nil {
			return err
		}
		old, err := queryOne[SelfCommand](ctx, q.db, "SELECT "+selfCommandCols+" FROM self_commands WHERE lane_id = $1", c.LaneID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		c.RequestedAt = q.nowMs()
		if err == nil && old.Generation == c.Generation {
			previous = &old
			if old.Text == c.Text {
				c.RequestedAt = old.RequestedAt
			}
		}
		_, err = q.db.Exec(ctx, `INSERT INTO self_commands (`+selfCommandCols+`) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
ON CONFLICT (lane_id) DO UPDATE SET generation = EXCLUDED.generation, command = EXCLUDED.command,
text = EXCLUDED.text, instructions_bytes = EXCLUDED.instructions_bytes, requested_at = EXCLUDED.requested_at,
actor_kind = EXCLUDED.actor_kind, actor_id = EXCLUDED.actor_id`, c.LaneID, c.Generation, c.Command, c.Text, c.InstructionsBytes, c.RequestedAt, c.ActorKind, c.ActorID)
		return mapErr(err)
	})
	if err != nil {
		return c, previous, fmt.Errorf("store: queue self command: %w", err)
	}
	return c, previous, nil
}

// ListSelfCommands reads the durable queue each coordinator tick, including after restart.
func (q *Queries) ListSelfCommands(ctx context.Context) ([]SelfCommand, error) {
	return queryAll[SelfCommand](ctx, q.db, "SELECT "+selfCommandCols+" FROM self_commands ORDER BY requested_at, lane_id")
}

// DropSelfCommand removes only the observed request, preserving a newer replacement.
func (q *Queries) DropSelfCommand(ctx context.Context, c SelfCommand) (bool, error) {
	tag, err := q.exec(ctx, `DELETE FROM self_commands WHERE lane_id = $1 AND generation = $2 AND requested_at = $3 AND text = $4`, c.LaneID, c.Generation, c.RequestedAt, c.Text)
	if err != nil {
		return false, fmt.Errorf("store: drop self command: %w", mapErr(err))
	}
	return tag.RowsAffected() != 0, nil
}

// RestoreSelfCommand retries a known pre-dispatch failure without replacing newer work.
func (q *Queries) RestoreSelfCommand(ctx context.Context, c SelfCommand) error {
	_, err := q.exec(ctx, `INSERT INTO self_commands (`+selfCommandCols+`) VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT (lane_id) DO NOTHING`, c.LaneID, c.Generation, c.Command, c.Text, c.InstructionsBytes, c.RequestedAt, c.ActorKind, c.ActorID)
	if err != nil {
		return fmt.Errorf("store: restore self command: %w", mapErr(err))
	}
	return nil
}
