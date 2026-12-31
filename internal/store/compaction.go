package store

import (
	"context"
	"fmt"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// EventCompactionQueued is the event of a compaction the console queued for a coordinator between tasks
// (coordinators.md, "Compaction").
const EventCompactionQueued = protocol.EventSessionCompactionQueued

// CompactionCandidate is a project's coordinator that is between tasks: idle, with nothing waiting for it, and with
// a session of its own launch that ended or reported done or in review since the coordinator's generation started or
// the console last queued a compaction for it. The caller compares its context with the project's threshold.
type CompactionCandidate struct {
	ProjectID     string `db:"project_id"`
	LaneID        string `db:"lane_id"`
	Generation    int    `db:"generation"`
	Provider      string `db:"provider"`
	TriggerLaneID string `db:"trigger_lane_id"`
	TriggerHandle string `db:"trigger_handle"`
	TriggerReason string `db:"trigger_reason"`
	// Since is when the coordinator last became a candidate: the later of its generation's start and the last
	// compaction queued for it. A usage reading taken at or before it predates that compaction.
	Since int64 `db:"since"`
}

// CompactionCandidates lists the coordinators that are between tasks, one row each, naming the newest session of
// their launch that put them there. Hands-off, a paused or archived project, a coordinator asked to stop, one not
// idle, one with a message queued, at its machine or handed off (a message held for its digest, or riding with one, does
// not count: the message that carries it does), and one with a command of its own or a pending
// command waiting are left out.
func (q *Queries) CompactionCandidates(ctx context.Context) ([]CompactionCandidate, error) {
	handsOff, err := q.HandsOff(ctx)
	if err != nil {
		return nil, err
	}
	if handsOff {
		return nil, nil
	}
	rows, err := queryAll[CompactionCandidate](ctx, q.db, `
WITH c AS (
  SELECT p.id AS project_id, s.lane_id, s.generation, s.provider,
    CASE WHEN coalesce(g.started_at, 0) > coalesce(e.at, 0) THEN coalesce(g.started_at, 0) ELSE coalesce(e.at, 0) END AS since
  FROM projects p
  JOIN sessions s ON s.lane_id = p.coordinator_lane_id
  LEFT JOIN session_generations g ON g.lane_id = s.lane_id AND g.generation = s.generation
  LEFT JOIN (SELECT subject_id, max(recorded_at) AS at FROM events
    WHERE subject_kind = 'session' AND type = $1 GROUP BY subject_id) e ON e.subject_id = s.lane_id
  WHERE s.state = 'idle'
  AND `+compactionGates+`
  AND NOT EXISTS (SELECT 1 FROM self_commands sc WHERE sc.lane_id = s.lane_id)
), t AS (
  SELECT c.project_id, c.lane_id, c.generation, c.provider, c.since, w.lane_id AS trigger_lane_id, w.handle AS trigger_handle,
    CASE WHEN w.ended_at IS NOT NULL AND w.ended_at > c.since THEN 'ended' ELSE w.work_state END AS trigger_reason,
    row_number() OVER (PARTITION BY c.lane_id ORDER BY
      CASE WHEN w.ended_at IS NOT NULL AND w.ended_at > c.since THEN w.ended_at ELSE w.work_at END DESC, w.lane_id) AS rn
  FROM c JOIN sessions w ON w.coordinator_lane_id = c.lane_id AND w.lane_id <> c.lane_id
  WHERE (w.ended_at IS NOT NULL AND w.ended_at > c.since)
    OR (w.work_state IN ('done', 'in_review') AND w.work_at IS NOT NULL AND w.work_at > c.since)
)
SELECT project_id, lane_id, generation, provider, since, trigger_lane_id, trigger_handle, trigger_reason FROM t WHERE rn = 1
ORDER BY lane_id`, EventCompactionQueued)
	if err != nil {
		return nil, fmt.Errorf("store: compaction candidates: %w", err)
	}
	return rows, nil
}

// compactionGates is the part of a compaction's conditions that can change between queueing it and typing it: no
// message to the coordinator queued, at its machine or handed off (one held for its digest waits for no turn of its
// own), no pending command, and a project neither paused nor archived. It reads the aliases p (the project) and s
// (the coordinator's session).
const compactionGates = `NOT p.paused AND p.archived_at IS NULL AND s.stop_requested_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.to_lane_id = s.lane_id
    AND m.state IN ('queued', 'at_worker', 'handed_off') AND m.digest_class IS NULL)
  AND NOT EXISTS (SELECT 1 FROM pending_commands pc WHERE pc.lane_id = s.lane_id)`

// CompactionGatesClear says nothing now holds back a compaction the console queued for the coordinator: hands-off is
// off and compactionGates hold. The console checks it again before typing the command, which may have waited out a
// refusal while the owner sent a message or turned hands-off on.
func (q *Queries) CompactionGatesClear(ctx context.Context, laneID string) (bool, error) {
	handsOff, err := q.HandsOff(ctx)
	if err != nil {
		return false, err
	}
	if handsOff {
		return false, nil
	}
	rows, err := queryAll[struct {
		N int `db:"n"`
	}](ctx, q.db, `
SELECT 1 AS n FROM projects p JOIN sessions s ON s.lane_id = p.coordinator_lane_id
WHERE s.lane_id = $1 AND `+compactionGates, laneID)
	if err != nil {
		return false, fmt.Errorf("store: compaction gates: %w", err)
	}
	return len(rows) > 0, nil
}

// CompactionQueued is what an automatic compaction records in its event.
type CompactionQueued struct {
	ContextUsedTokens int64
	ThresholdTokens   int64
	TriggerLaneID     string
	TriggerReason     string
}

// QueueCompaction queues /compact for a coordinator, as the console, and writes session.compaction_queued in the same
// transaction. It never replaces a command already waiting for the coordinator: it says false and writes nothing.
func (q *Queries) QueueCompaction(ctx context.Context, c SelfCommand, why CompactionQueued) (bool, error) {
	queued := false
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		if _, err := q.lockSession(ctx, c.LaneID); err != nil {
			return err
		}
		c.RequestedAt = q.nowMs()
		tag, err := q.exec(ctx, `INSERT INTO self_commands (`+selfCommandCols+`) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
ON CONFLICT (lane_id) DO NOTHING`, c.LaneID, c.Generation, c.Command, c.Text, c.InstructionsBytes, c.RequestedAt, c.ActorKind, c.ActorID)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		queued = true
		_, err = q.AppendEvent(ctx, NewEvent{
			Type: EventCompactionQueued, Actor: Actor{c.ActorKind, c.ActorID}, Subject: Subject{SubjectSession, c.LaneID},
			Data: map[string]any{
				"command": protocol.CommandCompact, "generation": c.Generation, "instructions_bytes": c.InstructionsBytes,
				"context_used_tokens": why.ContextUsedTokens, "threshold_tokens": why.ThresholdTokens,
				"trigger_lane_id": why.TriggerLaneID, "trigger_reason": why.TriggerReason,
			},
		})
		return err
	})
	if err != nil {
		return false, fmt.Errorf("store: queue compaction: %w", err)
	}
	return queued, nil
}
