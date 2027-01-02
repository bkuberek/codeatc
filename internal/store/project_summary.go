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
	return queryAll[ProjectWaitingCount](ctx, q.db, `SELECT p.id AS project_id,
 (SELECT count(*) FROM owner_requests r WHERE r.project_id=p.id AND r.state='at_owner')::int AS requests,
 (SELECT count(DISTINCT m.thread_id) FROM messages m WHERE m.to_lane_id IS NULL AND m.address='owner'
  AND m.state='admitted' AND m.kind='instruction' AND m.from_kind='session'
  AND (m.request_id IS NOT NULL OR EXISTS (SELECT 1 FROM sessions c WHERE c.lane_id=m.from_id AND c.role='coordinator'))
  AND EXISTS (SELECT 1 FROM messages tm WHERE tm.thread_id=m.thread_id AND
   (tm.address IN ('project:' || p.slug, 'coordinator:' || p.slug) OR EXISTS
    (SELECT 1 FROM sessions s WHERE s.project_id=p.id AND (s.lane_id=tm.to_lane_id OR (tm.from_kind='session' AND s.lane_id=tm.from_id))))))::int AS threads,
 (SELECT count(*) FROM approvals a WHERE a.project_id=p.id AND a.state='pending')::int AS launch_approvals,
 (SELECT count(*) FROM launch_queue l WHERE l.project_id=p.id AND l.state='queued')::int AS held_launches
 FROM projects p`)
}
