package store

import (
	"context"
	"fmt"
)

// addLaunchOptions puts what session.launch_requested records of the launch options in an event's data: the extra
// directories, and the codex_config keys with their recorded values. Neither is written when empty.
func addLaunchOptions(data map[string]any, addDirs []string, codexConfig map[string]any) {
	if len(addDirs) > 0 {
		data["add_dirs"] = addDirs
	}
	if len(codexConfig) > 0 {
		data["codex_config"] = codexConfig
	}
}

// relaunchRequestedData is session.launch_requested of a relaunch: the lane as it is after the update, the
// generation it starts and why, and what the request carried.
func relaunchRequestedData(r Relaunch, s Session, generation int) map[string]any {
	data := map[string]any{
		"launch_id": r.LaunchID, "handle": s.Handle, "provider": s.Provider, "project_id": s.ProjectID, "machine_id": s.MachineID,
		"role": s.Role, "branch": s.Branch, "issue_ref": s.IssueRef, "approval_id": s.ApprovalID,
		"model": r.Model, "effort": r.Effort, "prompt_bytes": r.PromptBytes, "generation": generation, "start_reason": r.Reason,
	}
	addLaunchOptions(data, r.AddDirs, r.CodexConfig)
	if r.ResumeSkipped != "" {
		data["resume_skipped"] = r.ResumeSkipped
		if r.ContextPct != nil {
			data["context_pct"] = *r.ContextPct
		}
	}
	if r.ScheduleID != "" {
		data["schedule_id"] = r.ScheduleID
	}
	if s.Tier != "" {
		data["tier"] = s.Tier
	}
	if len(r.TierOverride) > 0 {
		data["tier_override"] = r.TierOverride
	}
	addOverride(data, r.Override, r.Overridden)
	return data
}

// LiveConversationHolder is the live session of a provider that holds a provider session ID: the writer a resume of
// that conversation would race (terminal.md, "Resuming a conversation"). One lookup on sessions_provider_id.
func (q *Queries) LiveConversationHolder(ctx context.Context, provider, providerSessionID string) (Session, bool, error) {
	if providerSessionID == "" {
		return Session{}, false, nil
	}
	rows, err := queryAll[Session](ctx, q.db, "SELECT "+sessionCols+` FROM sessions
WHERE provider = $1 AND provider_session_id = $2 AND state <> 'ended' ORDER BY created_at LIMIT 1`, provider, providerSessionID)
	if err != nil {
		return Session{}, false, fmt.Errorf("store: conversation holder: %w", err)
	}
	if len(rows) == 0 {
		return Session{}, false, nil
	}
	return rows[0], true, nil
}

// CountWorkerLaunchesSince counts the generations of a project's managed workers and role sessions (roles.md,
// "Limits": every managed session that is neither a coordinator nor driven) and on-demand leads (coordinators.md,
// "Leads") that a launch or a relaunch started since a time (start reasons initial, resume and relaunch; a /clear
// does not count), on the partial index session_generations_started: the launches_per_hour limit (coordinators.md, "Limits").
func (q *Queries) CountWorkerLaunchesSince(ctx context.Context, projectID string, since int64) (int, error) {
	var n int
	err := q.db.QueryRow(ctx, countWorkerLaunchesSQL, projectID, since).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: count launches: %w", mapErr(err))
	}
	return n, nil
}

const countWorkerLaunchesSQL = `SELECT count(*) FROM session_generations g JOIN sessions s ON s.lane_id = g.lane_id
WHERE g.started_at >= $2 AND g.start_reason IN ('initial', 'resume', 'relaunch')
  AND s.project_id = $1 AND (s.role NOT IN ('coordinator', 'driven') OR s.lead > 0) AND s.kind = 'managed' AND s.parent_lane_id IS NULL`

// GetGeneration is one generation of a lane.
func (q *Queries) GetGeneration(ctx context.Context, laneID string, generation int) (GenerationRow, error) {
	return queryOne[GenerationRow](ctx, q.db, "SELECT "+generationCols+" FROM session_generations WHERE lane_id = $1 AND generation = $2",
		laneID, generation)
}

// ResumedLane is a lane resumed here from an observed one.
type ResumedLane struct {
	LaneID    string `db:"lane_id" json:"lane_id"`
	Handle    string `db:"handle" json:"handle"`
	CreatedAt int64  `db:"created_at" json:"created_at"`
}

// ResumedAs lists the lanes resumed from an observed lane, newest first, on sessions_resumed_from.
func (q *Queries) ResumedAs(ctx context.Context, laneID string) ([]ResumedLane, error) {
	out, err := queryAll[ResumedLane](ctx, q.db, `SELECT lane_id, handle, created_at FROM sessions
WHERE resumed_from_lane_id = $1 ORDER BY created_at DESC, lane_id DESC LIMIT 100`, laneID)
	if err != nil {
		return nil, fmt.Errorf("store: resumed as: %w", err)
	}
	if out == nil {
		out = []ResumedLane{}
	}
	return out, nil
}
