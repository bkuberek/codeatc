package store

import (
	"context"
	"fmt"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// IdleWorkerGrace is the time an admitted warning gives the coordinator to answer.
const IdleWorkerGrace = 5 * time.Minute

type idleWorkerWatch struct {
	LaneID                string  `db:"lane_id"`
	Generation            int     `db:"generation"`
	CoordinatorGeneration int     `db:"coordinator_generation"`
	StateAt               int64   `db:"state_at"`
	ActivityAt            int64   `db:"activity_at"`
	IdleSince             int64   `db:"idle_since"`
	NoticeID              *string `db:"notice_id"`
	GraceSince            *int64  `db:"grace_since"`
}

// SuperviseIdleWorkers warns coordinators and stops idle workers, with eligibility,
// messages, tracking, and stop requests serialized with other console writes.
func (q *Queries) SuperviseIdleWorkers(ctx context.Context) (bool, error) {
	changed := false
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		handsOff, err := q.HandsOff(ctx)
		if err != nil {
			return err
		}
		// Never infer finished turns from output silence. Only the reported lane state
		// is authoritative; a pending delivery or command may start another turn.
		lanes, err := queryAll[struct {
			LaneID                string `db:"lane_id"`
			CoordinatorGeneration int    `db:"coordinator_generation"`
		}](ctx, q.db, `SELECT s.lane_id, c.generation AS coordinator_generation FROM sessions s
   JOIN projects p ON p.id = s.project_id
   JOIN sessions c ON c.lane_id = p.coordinator_lane_id
   WHERE NOT $1 AND NOT p.paused AND p.archived_at IS NULL AND p.autonomy <> 'manual'
   AND p.stop_idle_workers_after_minutes > 0
   AND `+launchedSQL("s")+` AND s.role NOT IN ('coordinator', 'driven')
   AND s.lane_id <> c.lane_id AND s.coordinator_lane_id = c.lane_id
   AND c.state NOT IN ('pending', 'ended') AND c.stop_requested_at IS NULL
   AND s.state = 'idle' AND s.stop_requested_at IS NULL
   AND (s.idle_stop_invalidated_at IS NULL OR s.state_at > s.idle_stop_invalidated_at)
   AND (s.role = 'worker' OR EXISTS (SELECT 1 FROM project_roles r
     WHERE r.project_id = p.id AND r.slug = s.role AND r.lifecycle = 'on_demand'))
   AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.to_lane_id = s.lane_id
     AND m.state IN ('queued', 'at_worker', 'handed_off'))
   AND NOT EXISTS (SELECT 1 FROM pending_commands pc WHERE pc.lane_id = s.lane_id)
   ORDER BY s.lane_id`, handsOff)
		if err != nil {
			return err
		}
		watches, err := queryAll[idleWorkerWatch](ctx, q.db, "SELECT lane_id, generation, coordinator_generation, state_at, activity_at, idle_since, notice_id, grace_since FROM idle_worker_watches")
		if err != nil {
			return err
		}
		held := make(map[string]idleWorkerWatch, len(watches))
		for _, w := range watches {
			held[w.LaneID] = w
		}
		for _, candidate := range lanes {
			lane := candidate.LaneID
			s, err := q.GetSession(ctx, lane)
			if err != nil {
				return err
			}
			p, err := q.GetProject(ctx, *s.ProjectID)
			if err != nil {
				return err
			}
			w, exists := held[lane]
			delete(held, lane)
			activity := int64(0)
			if s.LastActivityAt != nil {
				activity = *s.LastActivityAt
			}
			if !exists || w.Generation != s.Generation || w.CoordinatorGeneration != candidate.CoordinatorGeneration || w.StateAt != s.StateAt || w.ActivityAt != activity {
				_, err = q.db.Exec(ctx, `INSERT INTO idle_worker_watches
     (lane_id, generation, state_at, activity_at, idle_since, coordinator_generation, notice_id) VALUES ($1, $2, $3, $4, $5, $6, NULL)
     ON CONFLICT (lane_id) DO UPDATE SET generation = $2, coordinator_generation = $6, state_at = $3, activity_at = $4, idle_since = $5, notice_id = NULL, grace_since = NULL`,
					lane, s.Generation, s.StateAt, activity, q.nowMs(), candidate.CoordinatorGeneration)
				if err != nil {
					return err
				}
				continue
			}
			acted, err := q.superviseIdleWorker(ctx, p, s, w)
			if err != nil {
				return err
			}
			changed = changed || acted
		}
		for lane := range held {
			if _, err := q.db.Exec(ctx, "DELETE FROM idle_worker_watches WHERE lane_id = $1", lane); err != nil {
				return err
			}
		}
		return nil
	})
	return changed && err == nil, err
}

func (q *Queries) superviseIdleWorker(ctx context.Context, p Project, s Session, w idleWorkerWatch) (bool, error) {
	if w.NoticeID == nil {
		if q.nowMs()-w.IdleSince < int64(p.StopIdleWorkersAfterMinutes)*time.Minute.Milliseconds() {
			return false, nil
		}
		notice, err := q.idleWorkerNotice(ctx, *p.CoordinatorLaneID, fmt.Sprintf(
			"Worker lane:%s has been idle with no pending message for %d minutes. Assign its next task or stop it now. If it is waiting on review or CI it will act on, reply to this notice to keep it for another idle interval. Otherwise the console will stop it after a five-minute grace period once this notice is admitted.", s.LaneID, p.StopIdleWorkersAfterMinutes), true)
		if err != nil {
			return false, err
		}
		_, err = q.exec(ctx, "UPDATE idle_worker_watches SET notice_id = $2 WHERE lane_id = $1", s.LaneID, notice.ID)
		return true, err
	}
	notice, err := q.GetMessage(ctx, *w.NoticeID)
	if err != nil {
		return false, err
	}
	answered, err := queryOne[struct {
		Answered bool `db:"answered"`
	}](ctx, q.db, `SELECT EXISTS (SELECT 1 FROM messages
  WHERE thread_id = $1 AND from_kind = 'session' AND from_id = $2 AND id <> $1) AS answered`, notice.ThreadID, *p.CoordinatorLaneID)
	if err != nil {
		return false, err
	}
	if answered.Answered {
		_, err = q.exec(ctx, "UPDATE idle_worker_watches SET idle_since = $2, notice_id = NULL, grace_since = NULL WHERE lane_id = $1", s.LaneID, q.nowMs())
		return false, err
	}
	if notice.State == MsgRefused || notice.State == MsgExpired {
		_, err = q.exec(ctx, "UPDATE idle_worker_watches SET idle_since = $2, notice_id = NULL, grace_since = NULL WHERE lane_id = $1", s.LaneID, q.nowMs())
		return false, err
	}
	// A queued, refused, expired, or undeliverable warning cannot authorize a stop.
	if notice.State != MsgAdmitted && notice.State != MsgReplied {
		return false, nil
	}
	if w.GraceSince == nil {
		_, err := q.exec(ctx, "UPDATE idle_worker_watches SET grace_since = $2 WHERE lane_id = $1", s.LaneID, q.nowMs())
		return false, err
	}
	if q.nowMs()-*w.GraceSince < IdleWorkerGrace.Milliseconds() {
		return false, nil
	}
	_, changed, err := q.RequestStop(ctx, s.LaneID, StopRequest{
		Mode: StopGraceful, By: SystemActor, IdleStateAt: s.StateAt, KeepWorktree: true, ObservedConfirmed: s.Kind == KindObserved,
	})
	if err != nil {
		return false, err
	}
	if changed {
		if _, err = q.idleWorkerNotice(ctx, *p.CoordinatorLaneID, fmt.Sprintf("The console requested a graceful stop of idle worker lane:%s after the unanswered idle warning and five-minute grace period. Its worktree is retained.", s.LaneID), false); err != nil {
			return false, err
		}
	}
	_, err = q.exec(ctx, "DELETE FROM idle_worker_watches WHERE lane_id = $1", s.LaneID)
	return changed, err
}

func (q *Queries) idleWorkerNotice(ctx context.Context, lane, body string, acknowledge bool) (Message, error) {
	s, err := q.GetSession(ctx, lane)
	if err != nil {
		return Message{}, err
	}
	seq, err := q.NextSenderSeq(ctx, FromSystem, SystemActor.ID)
	if err != nil {
		return Message{}, err
	}
	id := q.newID()
	noticeKind, class := "", DigestConfirmation
	if acknowledge {
		noticeKind, class = NoticeAcknowledgement, ClassWake
		body += fmt.Sprintf(" To keep it: atc send --reply %s \"<reason>\" (or atc_send with reply_to). The reply goes to the console, which records it in this thread.", id)
	}
	msg, _, err := q.CreateMessage(ctx, NewMessage{ID: id, Address: protocol.AddressLane + lane,
		ToLaneID: lane, ToGeneration: &s.Generation, FromKind: FromSystem, FromID: SystemActor.ID,
		SenderSeq: seq, Kind: MsgNotice, Body: body, NoticeKind: noticeKind, Class: class})
	return msg, err
}

func nullableIdleState(at int64) *int64 {
	if at == 0 {
		return nil
	}
	return &at
}

// InvalidateIdleWorker cancels prior idle evidence before new work can race a stop.
func (q *Queries) InvalidateIdleWorker(ctx context.Context, lane string) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		if _, err := q.db.Exec(ctx, "DELETE FROM idle_worker_watches WHERE lane_id = $1", lane); err != nil {
			return err
		}
		s, err := q.GetSession(ctx, lane)
		if err != nil {
			return err
		}
		_, err = q.db.Exec(ctx, `UPDATE sessions SET idle_stop_invalidated_at = $2,
   stop_requested_at = CASE WHEN stop_idle_state_at IS NOT NULL THEN NULL ELSE stop_requested_at END,
   stop_requested_by = CASE WHEN stop_idle_state_at IS NOT NULL THEN NULL ELSE stop_requested_by END,
   stop_mode = CASE WHEN stop_idle_state_at IS NOT NULL THEN NULL ELSE stop_mode END,
   stop_keep_worktree = CASE WHEN stop_idle_state_at IS NOT NULL THEN FALSE ELSE stop_keep_worktree END,
   stop_idle_state_at = NULL WHERE lane_id = $1`, lane, q.nowMs())
		if err != nil {
			return err
		}
		if s.StopIdleStateAt != nil {
			_, err = q.bumpDesiredRev(ctx, s.MachineID)
		}
		return err
	})
}

func (q *Queries) idleStopEligible(ctx context.Context, s Session, at int64) (bool, error) {
	if s.State != StateIdle || s.StateAt != at || s.IdleStopInvalidatedAt != nil && at <= *s.IdleStopInvalidatedAt {
		return false, nil
	}
	var pending bool
	err := q.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM messages WHERE to_lane_id=$1 AND state IN ('queued','at_worker','handed_off')) OR EXISTS (SELECT 1 FROM pending_commands WHERE lane_id=$1)`, s.LaneID).Scan(&pending)
	return !pending, err
}
