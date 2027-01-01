package store

import (
	"context"
	"fmt"
)

// BumpAllDesiredRevs moves every live machine to a new revision, so every atcd
// reads desired state again. The project registry is part of every machine's
// desired state, and a kill switch changes which messages and launches each
// machine is offered.
func (q *Queries) BumpAllDesiredRevs(ctx context.Context) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		return q.bumpAllDesiredRevs(ctx)
	})
}

func (q *Queries) bumpAllDesiredRevs(ctx context.Context) error {
	_, err := q.exec(ctx,
		"UPDATE machines SET desired_rev = nextval('desired_rev_seq'), updated_at = $1 WHERE revoked_at IS NULL", q.nowMs())
	if err != nil {
		return fmt.Errorf("store: bump every desired rev: %w", mapErr(err))
	}
	return nil
}

// ApprovalsAwaitingNotice returns the approvals that are no longer pending
// whose inbox message, which shares the approval's ID, still waits for an
// answer: the coordinators feature settles the message and tells the
// coordinator. Oldest first.
func (q *Queries) ApprovalsAwaitingNotice(ctx context.Context, limit int) ([]Approval, error) {
	return queryAll[Approval](ctx, q.db, `
SELECT `+prefixed("a", approvalCols)+` FROM approvals a JOIN messages m ON m.id = a.id
WHERE a.state <> 'pending' AND m.to_lane_id IS NULL AND m.state = 'admitted'
ORDER BY a.created_at, a.id LIMIT $1`, clampLimit(limit))
}

// RelaunchesSince counts the generations of a lane that a relaunch started at
// or after a time: the coordinators' restart limit.
func (q *Queries) RelaunchesSince(ctx context.Context, laneID string, since int64) (int, error) {
	var n int
	err := q.db.QueryRow(ctx, `SELECT count(*) FROM session_generations
		WHERE lane_id = $1 AND start_reason IN ('relaunch', 'resume') AND started_at >= $2`, laneID, since).Scan(&n)
	return n, mapErr(err)
}

// SetSessionRole changes a session's role and writes session.role_changed.
// Only the console's coordinators feature calls it: when the owner adopts a
// session as a project's coordinator or a standing role's session, and when
// the console lets one go. The role is a built-in or a slug of the project's
// roles. atcd's rows never carry a role, so nothing a machine reports
// changes it back. Setting the current role changes nothing.
func (q *Queries) SetSessionRole(ctx context.Context, laneID, role, projectID string, by Actor) (Session, error) {
	var out Session
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		if err := q.checkSessionRole(ctx, role, projectID); err != nil {
			return err
		}
		cur, err := q.lockSession(ctx, laneID)
		if err != nil {
			return err
		}
		out = cur
		if cur.Role == role {
			return nil
		}
		out, err = queryOne[Session](ctx, q.db,
			"UPDATE sessions SET role = $2, updated_at = $3 WHERE lane_id = $1 RETURNING "+sessionCols, laneID, role, q.nowMs())
		if err != nil {
			return fmt.Errorf("store: set session role: %w", err)
		}
		if err := q.emit(ctx, by, "session.role_changed", Subject{SubjectSession, laneID},
			map[string]any{"from": cur.Role, "to": role, "project_id": nullString(projectID)}); err != nil {
			return err
		}
		return q.dropPendingCommandOfRole(ctx, out)
	})
	return out, err
}

// dropPendingCommandOfRole deletes the pending command of a session whose role just changed, with
// session.command_expired (reason role_changed), and moves its machine to a new revision so the command leaves
// desired state. A coordinator queued it for the session as it was: its rules (coordinators.md, atc_command) were
// checked then, and a session adopted as a coordinator or a standing role's session, or let go, is no longer the
// worker they allowed (X113).
func (q *Queries) dropPendingCommandOfRole(ctx context.Context, s Session) error {
	dropped, err := queryAll[PendingCommand](ctx, q.db,
		"DELETE FROM pending_commands WHERE lane_id = $1 RETURNING "+pendingCommandCols, s.LaneID)
	if err != nil {
		return fmt.Errorf("store: drop pending command: %w", mapErr(err))
	}
	for _, c := range dropped {
		if err := q.emit(ctx, SystemActor, "session.command_expired", Subject{SubjectSession, s.LaneID},
			map[string]any{"command_id": c.ID, "command": c.Command, "reason": CommandExpiredRoleChanged}); err != nil {
			return err
		}
		if _, err := q.bumpDesiredRev(ctx, s.MachineID); err != nil {
			return err
		}
	}
	return nil
}

// RecordCommandSent writes session.command_sent: a coordinator typed a slash
// command at its worker's prompt (atc_command). It records the command and the
// size of its instructions, never their text.
func (q *Queries) RecordCommandSent(ctx context.Context, laneID string, generation int, command string, instructionsBytes int, by Actor) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		if err := q.InvalidateIdleWorker(ctx, laneID); err != nil {
			return err
		}
		_, err := q.AppendEvent(ctx, NewEvent{
			Type: "session.command_sent", Actor: by, Subject: Subject{SubjectSession, laneID},
			Data: map[string]any{"command": command, "generation": generation, "instructions_bytes": instructionsBytes},
		})
		return err
	})
}

// RecordAnswerSent writes session.answer_sent: a coordinator answered a question or dialog of its worker
// (atc_answer). It records the key and the size of the text, never the text.
func (q *Queries) RecordAnswerSent(ctx context.Context, laneID string, generation int, key string, textBytes int, enter bool, by Actor) error {
	data := map[string]any{"generation": generation, "text_bytes": textBytes, "enter": enter}
	if key != "" {
		data["key"] = key
	}
	_, err := q.AppendEvent(ctx, NewEvent{
		Type: "session.answer_sent", Actor: by, Subject: Subject{SubjectSession, laneID}, Data: data,
	})
	return err
}

// ProjectsCoordinatedBy returns the projects, archived ones left out, that
// name a lane as their coordinator.
func (q *Queries) ProjectsCoordinatedBy(ctx context.Context, laneID string) ([]Project, error) {
	return queryAll[Project](ctx, q.db,
		"SELECT "+projectCols+" FROM projects WHERE coordinator_lane_id = $1 AND archived_at IS NULL ORDER BY slug", laneID)
}

// LaunchFailure is why the current generation of a lane failed to launch: the
// code and detail of its latest session.launch_failed, and when it occurred.
type LaunchFailure struct {
	LaneID     string `db:"lane_id"`
	Code       string `db:"code"`
	Detail     string `db:"detail"`
	OccurredAt int64  `db:"occurred_at"`
}

// LaunchFailures reads, for each lane named, the latest session.launch_failed
// of its current generation: the one whose launch_id is the lane's launch_id
// now. A lane with none is left out of the map. It is one read for every lane,
// each an index scan of the lane's events from the newest that stops at the
// first match, and it writes nothing.
func (q *Queries) LaunchFailures(ctx context.Context, laneIDs []string) (map[string]LaunchFailure, error) {
	out := map[string]LaunchFailure{}
	if len(laneIDs) == 0 {
		return out, nil
	}
	rows, err := queryAll[LaunchFailure](ctx, q.db, `
SELECT s.lane_id, coalesce(e.data->>'code', '') AS code, coalesce(e.data->>'detail', '') AS detail,
  coalesce(e.occurred_at, e.recorded_at) AS occurred_at
FROM sessions s
JOIN events e ON e.rev = (
  SELECT f.rev FROM events f
  WHERE f.subject_kind = 'session' AND f.subject_id = s.lane_id AND f.type = 'session.launch_failed'
    AND f.data->>'launch_id' = s.launch_id
  ORDER BY f.rev DESC LIMIT 1
)
WHERE s.lane_id = ANY($1)`, laneIDs)
	if err != nil {
		return nil, fmt.Errorf("store: launch failures: %w", err)
	}
	for _, r := range rows {
		out[r.LaneID] = r
	}
	return out, nil
}

// LastLaunchFailure is LaunchFailures for one lane; ok is false when the
// lane's current generation has no launch failure.
func (q *Queries) LastLaunchFailure(ctx context.Context, laneID string) (f LaunchFailure, ok bool, err error) {
	all, err := q.LaunchFailures(ctx, []string{laneID})
	if err != nil {
		return LaunchFailure{}, false, err
	}
	f, ok = all[laneID]
	return f, ok, nil
}

// RoleRestartsSince counts restarts across every lane of a role, including machine failovers.
func (q *Queries) RoleRestartsSince(ctx context.Context, projectID, role string, since int64) (int, error) {
	var n int
	err := q.db.QueryRow(ctx, `SELECT count(*) FROM session_generations g JOIN sessions s ON s.lane_id = g.lane_id
 WHERE s.project_id = $1 AND s.role = $2 AND s.kind = 'managed'
 AND g.start_reason IN ('relaunch', 'resume') AND g.started_at >= $3`, projectID, role, since).Scan(&n)
	return n, mapErr(err)
}

// SetSessionStreamCoordinator makes a session a stream's coordinator: its role coordinator and its stream the
// stream, in one write, with session.role_changed naming the stream (coordinators.md, "Streams"). The owner's
// adoption of a session into a standing stream's coordinator calls it; a session that holds both already changes
// nothing.
func (q *Queries) SetSessionStreamCoordinator(ctx context.Context, laneID, projectID, streamID string, by Actor) (Session, error) {
	var out Session
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		cur, err := q.lockSession(ctx, laneID)
		if err != nil {
			return err
		}
		out = cur
		if cur.Role == RoleCoordinator && deref(cur.StreamID) == streamID {
			return nil
		}
		out, err = queryOne[Session](ctx, q.db, "UPDATE sessions SET role = $2, stream_id = $3, updated_at = $4 WHERE lane_id = $1 RETURNING "+sessionCols,
			laneID, RoleCoordinator, streamID, q.nowMs())
		if err != nil {
			return fmt.Errorf("store: set stream coordinator session: %w", err)
		}
		return q.emit(ctx, by, "session.role_changed", Subject{SubjectSession, laneID},
			map[string]any{"from": cur.Role, "to": RoleCoordinator, "project_id": nullString(projectID), "stream_id": streamID})
	})
	return out, err
}
