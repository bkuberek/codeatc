package store

import "context"

// ProjectSessionCount is one live role/state bucket for the project cards.
type ProjectSessionCount struct {
	ProjectID string `db:"project_id"`
	Role      string `db:"role"`
	State     string `db:"state"`
	Count     int    `db:"count"`
}

func (q *Queries) ProjectSessionCounts(ctx context.Context) ([]ProjectSessionCount, error) {
	return queryAll[ProjectSessionCount](ctx, q.db, `SELECT project_id, role, state, count(*)::int AS count FROM sessions WHERE project_id IS NOT NULL AND state <> 'ended' GROUP BY project_id, role, state`)
}

// ProjectWaitingCount counts owner work without paginating or loading message bodies.
type ProjectWaitingCount struct {
	ProjectID       string `db:"project_id" json:"-"`
	Requests        int    `db:"requests" json:"requests"`
	Threads         int    `db:"threads" json:"threads"`
	LaunchApprovals int    `db:"launch_approvals" json:"launch_approvals"`
	HeldLaunches    int    `db:"held_launches" json:"held_launches"`
}

func (q *Queries) ProjectWaitingCounts(ctx context.Context) ([]ProjectWaitingCount, error) {
	return queryAll[ProjectWaitingCount](ctx, q.db, projectWaitingCountsSQL)
}

const projectWaitingCountsSQL = `WITH owner_threads AS (
 SELECT DISTINCT m.thread_id FROM messages m
 WHERE m.to_lane_id IS NULL AND m.address='owner' AND m.state='admitted'
 AND m.kind='instruction' AND m.from_kind='session'
 AND (m.request_id IS NOT NULL OR EXISTS
  (SELECT 1 FROM sessions c WHERE c.lane_id=m.from_id AND c.role='coordinator'))
), thread_projects AS (
 SELECT DISTINCT tm.thread_id, p.id AS project_id FROM owner_threads ot
 JOIN messages tm ON tm.thread_id=ot.thread_id
 JOIN projects p ON tm.address IN ('project:' || p.slug, 'coordinator:' || p.slug)
 UNION
 SELECT tm.thread_id, s.project_id FROM owner_threads ot
 JOIN messages tm ON tm.thread_id=ot.thread_id JOIN sessions s ON s.lane_id=tm.to_lane_id
 WHERE s.project_id IS NOT NULL
 UNION
 SELECT tm.thread_id, s.project_id FROM owner_threads ot
 JOIN messages tm ON tm.thread_id=ot.thread_id JOIN sessions s ON s.lane_id=tm.from_id
 WHERE tm.from_kind='session' AND s.project_id IS NOT NULL
), threads AS (
 SELECT tp.project_id, count(*) AS n FROM thread_projects tp
 JOIN owner_threads ot ON ot.thread_id=tp.thread_id GROUP BY tp.project_id
), requests AS (
 SELECT project_id, count(*) AS n FROM owner_requests WHERE state='at_owner' GROUP BY project_id
), approvals_count AS (
 SELECT project_id, count(*) AS n FROM approvals WHERE state='pending' GROUP BY project_id
), held AS (
 SELECT project_id, count(*) AS n FROM launch_queue WHERE state='queued' GROUP BY project_id
)
SELECT p.id AS project_id, coalesce(r.n,0)::int AS requests, coalesce(t.n,0)::int AS threads,
 coalesce(a.n,0)::int AS launch_approvals, coalesce(h.n,0)::int AS held_launches
 FROM projects p LEFT JOIN requests r ON r.project_id=p.id
 LEFT JOIN threads t ON t.project_id=p.id LEFT JOIN approvals_count a ON a.project_id=p.id
 LEFT JOIN held h ON h.project_id=p.id`
