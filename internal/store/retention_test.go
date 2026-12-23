package store_test

import (
	"strconv"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

const day = 24 * time.Hour

func (f *fixture) at(d time.Duration) { f.clock.Set(t0.Add(-d)) }

func (f *fixture) count(t *testing.T, table, where string) int {
	t.Helper()
	n, err := f.RawCount(f.ctx, table, where)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRunRetention(t *testing.T) {
	f := newFixture(t)
	f.zone(t, "Europe/Paris")
	ago := func(d time.Duration) int64 { return t0.Add(-d).UnixMilli() }

	// Machines and projects are kept whatever their age.
	f.at(500 * day)
	live := f.machine(t, "alpha")
	revoked := f.machine(t, "gamma")
	if err := f.RevokeMachine(f.ctx, revoked.ID, owner); err != nil {
		t.Fatal(err)
	}
	p := f.project(t, "ropeshift")

	// Events: usage.* after 30 days, the rest after 180.
	appendAt := func(d time.Duration, typ string) {
		t.Helper()
		f.at(d)
		if _, err := f.AppendEvent(f.ctx, store.NewEvent{Type: typ, Actor: store.SystemActor,
			Subject: store.Subject{Kind: store.SubjectConsole, ID: "console"}}); err != nil {
			t.Fatal(err)
		}
	}
	appendAt(31*day, "usage.session")
	appendAt(29*day, "usage.window")
	appendAt(181*day, "console.old")
	appendAt(179*day, "console.recent")

	// Sessions: ended 401 and 399 days ago, and an old coordinator a younger session points at.
	endedSession := func(pid int, endedAgo time.Duration) store.Session {
		t.Helper()
		f.at(endedAgo + day)
		s := f.observed(t, live.ID, pid)
		if _, _, err := f.EndSession(f.ctx, s.LaneID, store.EndParams{Reason: store.EndExited, At: ago(endedAgo)}); err != nil {
			t.Fatal(err)
		}
		return s
	}
	oldSession := endedSession(1, 401*day)
	recentSession := endedSession(2, 399*day)
	coordinator := endedSession(3, 402*day)
	f.at(10 * day)
	worker := f.started(t, live.ID, p.ID, 4)
	if _, err := f.UpdateSession(f.ctx, worker.LaneID, store.SessionUpdate{CoordinatorLane: &coordinator.LaneID}); err != nil {
		t.Fatal(err)
	}

	// Messages and per-session usage that hang off the old session go with it.
	f.at(402 * day)
	f.at(401*day + day)
	if _, _, err := f.CreateMessage(f.ctx, store.NewMessage{Address: "owner", FromKind: store.FromSession, FromID: oldSession.LaneID,
		SenderSeq: 1, Kind: store.MsgNotice, Body: "bye"}); err != nil {
		t.Fatal(err)
	}
	f.at(410 * day)
	if _, err := f.RecordSessionUsage(f.ctx, store.SessionUsage{LaneID: oldSession.LaneID, Generation: 1, TakenAt: ago(410 * day),
		Provider: "claude", MachineID: live.ID, Source: store.SourceTranscript}); err != nil {
		t.Fatal(err)
	}

	// Settled messages are deleted 90 days after their last change; open ones stay.
	msg := func(seq int64, settledAgo time.Duration, settle bool) store.Message {
		t.Helper()
		f.at(settledAgo)
		m, _, err := f.CreateMessage(f.ctx, store.NewMessage{Address: "owner", FromKind: store.FromOwner, FromID: owner,
			SenderSeq: seq, Kind: store.MsgNotice, Body: "x", ToLaneID: worker.LaneID})
		if err != nil {
			t.Fatal(err)
		}
		if settle {
			if _, _, err := f.TransitionMessage(f.ctx, m.ID, store.MsgExpired, store.Transition{Reason: store.ReasonTimedOut}); err != nil {
				t.Fatal(err)
			}
		}
		return m
	}
	oldSettled := msg(10, 91*day, true)
	newSettled := msg(11, 89*day, true)
	oldOpen := msg(12, 91*day, false)

	// Usage: minutes of days that ended over 30 days ago are rolled up and then deleted.
	paris, _ := time.LoadLocation("Europe/Paris")
	oldMinute := time.Date(2026, 11, 1, 12, 0, 0, 0, paris).UnixMilli()
	recentMinute := time.Date(2026, 12, 10, 12, 0, 0, 0, paris).UnixMilli()
	f.at(0)
	for _, at := range []int64{oldMinute, recentMinute} {
		if err := f.AddUsageMinute(f.ctx, store.UsageMinute{MachineID: live.ID, Provider: "claude", MinuteAt: at, Model: "opus", InputTokens: 42}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.UpsertUsageDaily(f.ctx, store.UsageDaily{MachineID: live.ID, Provider: "claude", Day: "2020-01-01", Model: "opus",
		Source: store.SourceCcusage, CcusageVersion: ptr("20")}); err != nil {
		t.Fatal(err)
	}

	// Provider windows: 400 days.
	for _, d := range []time.Duration{401 * day, 399 * day} {
		f.at(d)
		if _, err := f.RecordProviderWindow(f.ctx, store.ProviderWindow{Provider: "claude", WindowName: "weekly", ObservedAt: ago(d),
			MachineID: live.ID, UsedPct: 5, Source: store.SourceStatusline}); err != nil {
			t.Fatal(err)
		}
	}

	// Approvals: decided or expired over 180 days ago go; a pending one past its expiry is expired first.
	f.at(185 * day)
	decidedOld, _, _ := f.CreateApproval(f.ctx, store.NewApproval{ProjectID: p.ID, LaunchID: "ap-old", Request: []byte(`{}`)})
	f.at(185*day - time.Hour)
	if _, _, err := f.DecideApproval(f.ctx, decidedOld.ID, store.Decision{By: owner}); err != nil {
		t.Fatal(err)
	}
	f.at(100 * day)
	decidedNew, _, _ := f.CreateApproval(f.ctx, store.NewApproval{ProjectID: p.ID, LaunchID: "ap-new", Request: []byte(`{}`)})
	if _, _, err := f.DecideApproval(f.ctx, decidedNew.ID, store.Decision{By: owner}); err != nil {
		t.Fatal(err)
	}
	f.at(3 * time.Hour)
	stalePending, _, _ := f.CreateApproval(f.ctx, store.NewApproval{ProjectID: p.ID, LaunchID: "ap-stale", Request: []byte(`{}`)})

	// Join grants: 30 days after the later of use, revocation and expiry; owner sessions at expiry.
	f.at(40 * day)
	grant := func(id, name string) {
		t.Helper()
		if _, err := f.CreateJoinGrant(f.ctx, store.JoinGrant{ID: id, SecretDigest: "s", MachineName: name, CreatedBy: owner,
			ExpiresAt: f.ms() + time.Hour.Milliseconds()}); err != nil {
			t.Fatal(err)
		}
	}
	grant("g-expired-old", "beta")
	grant("g-revoked-old", "delta")
	if err := f.RevokeJoinGrant(f.ctx, "g-revoked-old", owner); err != nil {
		t.Fatal(err)
	}
	f.at(29 * day)
	grant("g-expired-new", "mk2")
	f.at(0)
	if _, err := f.CreateJoinGrant(f.ctx, store.JoinGrant{ID: "g-open", SecretDigest: "s", MachineName: "mk3", CreatedBy: owner,
		ExpiresAt: ago(0) + time.Hour.Milliseconds()}); err != nil {
		t.Fatal(err)
	}
	f.at(2 * day)
	if _, err := f.CreateOwnerSession(f.ctx, "os-expired", owner, time.Hour); err != nil {
		t.Fatal(err)
	}
	f.at(0)
	if _, err := f.CreateOwnerSession(f.ctx, "os-live", owner, 12*time.Hour); err != nil {
		t.Fatal(err)
	}

	f.at(0)
	report, err := f.RunRetention(f.ctx)
	if err != nil {
		t.Fatalf("RunRetention: %v", err)
	}

	want := map[string]int64{
		"usage_events": 1, "events": 1, "usage_minute": 1, "session_usage": 1, "provider_windows": 1,
		"sessions": 1, "approvals": 1, "join_grants": 2, "owner_sessions": 1,
	}
	for table, n := range want {
		if got := report.Deleted[table]; got < n {
			t.Errorf("deleted from %s = %d, want at least %d", table, got, n)
		}
	}
	if report.ApprovalsExpired != 1 || report.DailyRollupRows != 2 {
		t.Errorf("report = %+v, want 1 approval expired and 2 rollup rows", report)
	}
	if report.Deleted["messages"] < 2 {
		t.Errorf("deleted messages = %d, want the old settled one and the old session's message", report.Deleted["messages"])
	}

	exists := func(table, col, id string) bool { return f.count(t, table, col+" = '"+id+"'") == 1 }
	check := func(name string, got, want bool) {
		t.Helper()
		if got != want {
			t.Errorf("%s: present = %v, want %v", name, got, want)
		}
	}
	check("usage.session event 31d", f.count(t, "events", "type = 'usage.session'") == 1, false)
	check("usage.window event 29d", f.count(t, "events", "type = 'usage.window'") == 1, true)
	check("old event 181d", f.count(t, "events", "type = 'console.old'") == 1, false)
	check("recent event 179d", f.count(t, "events", "type = 'console.recent'") == 1, true)
	check("session ended 401d", exists("sessions", "lane_id", oldSession.LaneID), false)
	check("its generations", f.count(t, "session_generations", "lane_id = '"+oldSession.LaneID+"'") == 1, false)
	check("its message", f.count(t, "messages", "from_id = '"+oldSession.LaneID+"'") == 1, false)
	check("its usage", f.count(t, "session_usage", "lane_id = '"+oldSession.LaneID+"'") == 1, false)
	check("session ended 399d", exists("sessions", "lane_id", recentSession.LaneID), true)
	check("old coordinator still referenced", exists("sessions", "lane_id", coordinator.LaneID), true)
	check("old settled message", exists("messages", "id", oldSettled.ID), false)
	check("new settled message", exists("messages", "id", newSettled.ID), true)
	check("old open message", exists("messages", "id", oldOpen.ID), true)
	check("old minute", f.count(t, "usage_minute", "minute_at = "+itoa(oldMinute)) == 1, false)
	check("recent minute", f.count(t, "usage_minute", "minute_at = "+itoa(recentMinute)) == 1, true)
	check("old window", f.count(t, "provider_windows", "observed_at = "+itoa(ago(401*day))) == 1, false)
	check("recent window", f.count(t, "provider_windows", "observed_at = "+itoa(ago(399*day))) == 1, true)
	check("approval decided 181d", exists("approvals", "id", decidedOld.ID), false)
	check("approval decided 100d", exists("approvals", "id", decidedNew.ID), true)
	check("stale approval, expired by the run", exists("approvals", "id", stalePending.ID), true)
	if got, _ := f.GetApproval(f.ctx, stalePending.ID); got.State != store.ApprovalExpired {
		t.Errorf("stale approval state = %s, want expired", got.State)
	}
	check("expired join grant", exists("join_grants", "id", "g-expired-old"), false)
	check("revoked join grant", exists("join_grants", "id", "g-revoked-old"), false)
	check("recently expired join grant", exists("join_grants", "id", "g-expired-new"), true)
	check("open join grant", exists("join_grants", "id", "g-open"), true)
	check("expired owner session", exists("owner_sessions", "token_digest", "os-expired"), false)
	check("live owner session", exists("owner_sessions", "token_digest", "os-live"), true)
	check("live machine", exists("machines", "id", live.ID), true)
	check("revoked machine", exists("machines", "id", revoked.ID), true)
	check("project", exists("projects", "id", p.ID), true)

	// The deleted minute lives on in the daily rollup, and so does the ccusage row.
	days, _ := f.ListUsageDaily(f.ctx, store.UsageDailyFilter{Source: store.SourceRollup})
	if len(days) != 2 || days[0].Day != "2026-11-01" || days[0].InputTokens != 42 {
		t.Fatalf("rollup rows = %+v", days)
	}
	if cc, _ := f.ListUsageDaily(f.ctx, store.UsageDailyFilter{Source: store.SourceCcusage}); len(cc) != 1 {
		t.Fatal("the ccusage row was deleted")
	}

	// A second run finds nothing more to delete.
	again, err := f.RunRetention(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for table, n := range again.Deleted {
		if n != 0 {
			t.Errorf("second run deleted %d from %s", n, table)
		}
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestRetentionDeletesInBatches(t *testing.T) {
	f := newFixture(t)
	f.zone(t, "Europe/Paris")
	const rows = 12_000 // more than two batches of 5,000
	if err := f.RawExec(f.ctx, `
WITH RECURSIVE g (n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM g WHERE n < $1)
INSERT INTO events (id, type, actor_kind, actor_id, subject_kind, subject_id, recorded_at)
SELECT 'bulk' || n, 'console.bulk', 'system', 'console', 'console', 'console', 1 FROM g`, rows); err != nil {
		t.Fatal(err)
	}
	fresh, err := f.AppendEvent(f.ctx, store.NewEvent{Type: "console.fresh", Actor: store.SystemActor, Subject: store.Subject{Kind: store.SubjectConsole, ID: "console"}})
	if err != nil {
		t.Fatal(err)
	}
	report, err := f.RunRetention(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if report.Deleted["events"] != rows {
		t.Fatalf("deleted events = %d, want %d", report.Deleted["events"], rows)
	}
	left, _ := f.EventsAfter(f.ctx, 0, 100)
	if len(left) != 1 || left[0].ID != fresh.ID {
		t.Fatalf("events left = %+v", left)
	}
}

func TestNextRetentionRun(t *testing.T) {
	paris, _ := time.LoadLocation("Europe/Paris")
	tests := []struct {
		name string
		now  time.Time
		want time.Time
	}{
		{"after today's run", time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC), time.Date(2026, 12, 14, 3, 30, 0, 0, paris)},
		{"before today's run", time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC), time.Date(2026, 12, 13, 3, 30, 0, 0, paris)},
		{"exactly at the run", time.Date(2026, 12, 13, 3, 30, 0, 0, paris), time.Date(2026, 12, 14, 3, 30, 0, 0, paris)},
		{"across the spring DST change", time.Date(2026, 3, 28, 20, 0, 0, 0, time.UTC), time.Date(2026, 3, 29, 3, 30, 0, 0, paris)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := store.NextRetentionRun(tt.now, "Europe/Paris")
			if err != nil || !got.Equal(tt.want) {
				t.Fatalf("NextRetentionRun(%s) = %s, %v, want %s", tt.now, got, err, tt.want)
			}
		})
	}
	if got, _ := store.NextRetentionRun(time.Date(2026, 3, 28, 20, 0, 0, 0, time.UTC), "Europe/Paris"); got.UTC().Hour() != 1 {
		t.Fatalf("03:30 CEST should be 01:30 UTC, got %s", got.UTC())
	}
}

func TestUsageMinuteCutoffIsAWholeDayOfTheZone(t *testing.T) {
	tests := []struct {
		now  time.Time
		want time.Time
	}{
		// 30 days before is 16:00 CET on Nov 13: the day that started 23:00 UTC on Nov 12.
		{time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC), time.Date(2026, 11, 12, 23, 0, 0, 0, time.UTC)},
		// 30 days before is 14:00 CEST on Apr 10, after the DST change: the day started 22:00 UTC on Apr 9.
		{time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC), time.Date(2026, 4, 9, 22, 0, 0, 0, time.UTC)},
		// 30 days before is exactly midnight: Nov 12 ended exactly 30 days ago, not more than, so it stays.
		{time.Date(2026, 12, 12, 23, 0, 0, 0, time.UTC), time.Date(2026, 11, 11, 23, 0, 0, 0, time.UTC)},
	}
	for _, tt := range tests {
		got, err := store.UsageMinuteCutoff(tt.now, "Europe/Paris")
		if err != nil || got != tt.want.UnixMilli() {
			t.Errorf("cutoff(%s) = %s, %v, want %s", tt.now, time.UnixMilli(got).UTC(), err, tt.want)
		}
	}
}
