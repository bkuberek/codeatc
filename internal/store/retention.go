package store

import (
	"context"
	"fmt"
	"time"
)

// Retention windows from data-model.md's Retention table.
const (
	retentionUsageEvents    = 30 * 24 * time.Hour
	retentionEvents         = 180 * 24 * time.Hour
	usageMinuteKeep         = 30 * 24 * time.Hour
	retentionSessionUsage   = 30 * 24 * time.Hour
	retentionProviderWindow = 400 * 24 * time.Hour
	retentionMessages       = 90 * 24 * time.Hour
	retentionSessions       = 400 * 24 * time.Hour
	retentionApprovals      = 180 * 24 * time.Hour
	retentionJoinGrants     = 30 * 24 * time.Hour

	// RetentionBatch is the most rows one delete statement removes.
	RetentionBatch = 5000

	retentionHour   = 3
	retentionMinute = 30
)

// RetentionReport counts what one retention run did.
type RetentionReport struct {
	ApprovalsExpired int
	DailyRollupRows  int64
	Deleted          map[string]int64 // rows deleted, by table (events are split into usage_events and events)
}

// NextRetentionRun returns the next 03:30 in zone (the time_zone setting) after
// now: when the console should run RunRetention next.
func NextRetentionRun(now time.Time, zone string) (time.Time, error) {
	loc, err := time.LoadLocation(zone)
	if err != nil || zone == "" {
		return time.Time{}, fmt.Errorf("store: load time zone %q: %w", zone, ErrNoTimeZone)
	}
	t := now.In(loc)
	next := time.Date(t.Year(), t.Month(), t.Day(), retentionHour, retentionMinute, 0, 0, loc)
	if !next.After(t) {
		next = time.Date(t.Year(), t.Month(), t.Day()+1, retentionHour, retentionMinute, 0, 0, loc)
	}
	return next, nil
}

// usageMinuteCutoff is the start of the day of zone that contains the instant
// just before 30 days ago. A day that ended more than 30 days ago ends before
// that instant, so its minutes are the rows below the cutoff.
func usageMinuteCutoff(now time.Time, zone string) (int64, error) {
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return 0, fmt.Errorf("store: load time zone %q: %w", zone, err)
	}
	t := now.Add(-usageMinuteKeep - time.Millisecond).In(loc)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc).UnixMilli(), nil
}

// RunRetention is the daily job. It expires pending approvals past their
// expiry, rolls usage_minute up into usage_daily, and then deletes what the
// retention table lets go, in statements of at most RetentionBatch rows until
// nothing is left to delete. It rolls up before it deletes any minute. Each
// statement commits on its own, so an interrupted run resumes where it stopped.
func (q *Queries) RunRetention(ctx context.Context) (RetentionReport, error) {
	now := q.now()
	nowMs := now.UnixMilli()
	ago := func(d time.Duration) int64 { return now.Add(-d).UnixMilli() }
	report := RetentionReport{Deleted: map[string]int64{}}

	var err error
	if report.ApprovalsExpired, err = q.ExpireApprovals(ctx); err != nil {
		return report, err
	}
	var zone string
	if report.DailyRollupRows, zone, err = q.rollupUsageDaily(ctx); err != nil {
		return report, err
	}
	minuteCutoff, err := usageMinuteCutoff(now, zone)
	if err != nil {
		return report, err
	}

	steps := []struct {
		name, table, where string
		arg                int64
	}{
		{"terminals", "terminals", "state = 'closed' AND closed_at < $1", ago(30 * 24 * time.Hour)},
		{"file_deliveries", "file_deliveries", "created_at < $1", ago(FileDeliveryKeep)},
		{"usage_events", "events", "type LIKE 'usage.%' AND recorded_at < $1", ago(retentionUsageEvents)},
		{"events", "events", "type NOT LIKE 'usage.%' AND recorded_at < $1", ago(retentionEvents)},
		{"usage_minute", "usage_minute", "minute_at < $1", minuteCutoff},
		{"session_usage", "session_usage", "taken_at < $1", ago(retentionSessionUsage)},
		{"provider_windows", "provider_windows", "observed_at < $1", ago(retentionProviderWindow)},
		{"messages", "messages",
			"state IN ('admitted', 'replied', 'refused', 'expired') AND updated_at < $1", ago(retentionMessages)},
		{"owner_requests", "owner_requests", "closed_at IS NOT NULL AND closed_at < $1", ago(RequestRetention)},
		{"schedule_runs", "schedule_runs", "fired_at < $1", ago(retentionScheduleRuns)},
		{"schedule_runs_beyond", "schedule_runs", `t.id IN (SELECT r.id FROM (SELECT id, row_number() OVER (
			PARTITION BY schedule_id ORDER BY due_at DESC, id DESC) AS n FROM schedule_runs) r WHERE r.n > $1)`, ScheduleRunsKept},
		{"sessions", "sessions", `state = 'ended' AND ended_at < $1
			AND NOT EXISTS (SELECT 1 FROM sessions c WHERE c.coordinator_lane_id = t.lane_id)`, ago(retentionSessions)},
		{"approvals", "approvals", "state <> 'pending' AND coalesce(decided_at, expires_at) < $1", ago(retentionApprovals)},
		{"join_grants", "join_grants",
			"greatest(coalesce(used_at, 0), coalesce(revoked_at, 0), expires_at) < $1", ago(retentionJoinGrants)},
		{"owner_sessions", "owner_sessions", "expires_at <= $1", nowMs},
	}
	for _, s := range steps {
		deleteRows := q.deleteInBatches
		if s.table == "sessions" {
			// Deleting a lane pauses the resume schedules that name it, in the statement's transaction.
			deleteRows = func(ctx context.Context, _, where string, arg int64) (int64, error) {
				return q.deleteSessionsInBatches(ctx, where, arg)
			}
		}
		n, err := deleteRows(ctx, s.table, s.where, s.arg)
		report.Deleted[s.name] = n
		if err != nil {
			return report, err
		}
	}
	return report, nil
}

// deleteInBatches deletes the rows of table that match where (written against
// the alias t, with one parameter $1) in statements of at most RetentionBatch
// rows, until a statement deletes none.
func (q *Queries) deleteInBatches(ctx context.Context, table, where string, arg int64) (int64, error) {
	sql := fmt.Sprintf(
		"DELETE FROM %[1]s WHERE ctid IN (SELECT t.ctid FROM %[1]s t WHERE %[2]s LIMIT %[3]d)",
		table, where, RetentionBatch)
	var total int64
	for {
		tag, err := q.db.Exec(ctx, sql, arg)
		if err != nil {
			return total, fmt.Errorf("store: retention delete from %s: %w", table, mapErr(err))
		}
		n := tag.RowsAffected()
		total += n
		if n < RetentionBatch {
			return total, nil
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
}
