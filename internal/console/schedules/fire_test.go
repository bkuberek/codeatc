package schedules

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// sendSchedule makes a schedule that sends to a live worker, and answers it with the worker.
func (r *rig) sendSchedule(name, cron string) (scheduleView, store.Session) {
	r.t.Helper()
	beta := r.machine("beta-" + name)
	p := r.project("p-"+name, nil)
	w := r.launched(beta, p.ID, store.RoleWorker, "w-"+name)
	return r.create(map[string]any{"name": name, "cron": cron,
		"action": map[string]any{"kind": "send", "to": w.Handle, "body": "ping"}}), w
}

// A firing claims the slot, advances the schedule, writes one event and performs the action in one transaction; a
// claim that exists rolls the whole firing back, and so does an owner's edit between the timer's read and the lock.
func TestFiringClaimsOnceAndRollsBackOnAnExistingClaim(t *testing.T) {
	r := newRig(t)
	s, _ := r.sendSchedule("hourly", "0 * * * *")
	slot := time.UnixMilli(*s.NextRunAt)
	r.clock.Set(slot.Add(5 * time.Minute))
	runs := r.mustFire(s.ID)
	if len(runs) != 1 || runs[0].DueAt != slot.UnixMilli() || runs[0].Trigger != "schedule" || runs[0].Outcome != "done" {
		t.Fatalf("runs = %+v", runs)
	}
	got := r.schedule(s.ID)
	if *got.NextRunAt != slot.Add(time.Hour).UnixMilli() || *got.LastRunAt != slot.UnixMilli() || *got.LastOutcome != "done" {
		t.Errorf("advanced to %v, last %v %v", got.NextRunAt, got.LastRunAt, got.LastOutcome)
	}
	if f := r.fired(s.ID); len(f) != 1 || f[0].LateMs != (5*time.Minute).Milliseconds() || f[0].Missed != 0 {
		t.Errorf("fired = %+v", f)
	}
	// The timer's read of before the firing is stale now: firing it again changes nothing.
	if err := r.sched.fireSchedule(t.Context(), s.schedule()); !errors.Is(err, store.ErrScheduleMoved) {
		t.Errorf("a stale read fired: %v", err)
	}

	// Another console claimed the next slot already: the firing rolls back whole.
	next := slot.Add(time.Hour)
	if err := r.st.InTx(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		return tx.InsertScheduleRuns(ctx, []store.ScheduleRun{{ID: tx.NewID(), ScheduleID: s.ID, Trigger: "schedule",
			DueAt: next.UnixMilli(), FiredAt: next.UnixMilli(), Outcome: "done"}})
	}); err != nil {
		t.Fatal(err)
	}
	r.clock.Set(next.Add(time.Minute))
	messagesBefore := r.inboxAndLaneMessages()
	if err := r.fire(s.ID); !errors.Is(err, store.ErrSlotClaimed) {
		t.Fatalf("fire over a claim = %v", err)
	}
	if got := r.schedule(s.ID); *got.NextRunAt != next.UnixMilli() || len(r.fired(s.ID)) != 1 || r.inboxAndLaneMessages() != messagesBefore {
		t.Errorf("a claimed slot changed things: next %v, events %d", got.NextRunAt, len(r.fired(s.ID)))
	}

	// The owner edits the schedule between the timer's read and the lock: the firing rolls back.
	read := r.schedule(s.ID)
	if got := r.do(http.MethodPatch, "/v1/schedules/hourly", map[string]any{"cron": "30 * * * *"}); got.status != 200 {
		t.Fatalf("patch = %d %s", got.status, got.body)
	}
	if err := r.sched.fireSchedule(t.Context(), read); !errors.Is(err, store.ErrScheduleMoved) {
		t.Errorf("fire after an edit = %v", err)
	}
}

func (v scheduleView) schedule() store.Schedule {
	return store.Schedule{ID: v.ID, Name: v.Name, Cron: v.Cron, RunAt: v.At, NextRunAt: v.NextRunAt}
}

// inboxAndLaneMessages counts every message, to see that a rolled-back firing sent none.
func (r *rig) inboxAndLaneMessages() int {
	r.t.Helper()
	n := 0
	for _, kind := range []string{store.SubjectMessage} {
		all, err := r.st.EventsAfter(r.t.Context(), 0, 5000)
		if err != nil {
			r.t.Fatal(err)
		}
		for _, e := range all {
			if e.SubjectKind == kind {
				n++
			}
		}
	}
	return n
}

// A slot less than an hour late fires once, and the slots before it are missed; an hour late or more, every slot is
// missed. Each missed slot is a run of its own, and the owner hears of it once an hour.
func TestMissedSlots(t *testing.T) {
	r := newRig(t)
	s, _ := r.sendSchedule("every-ten", "*/10 * * * *")
	first := time.UnixMilli(*s.NextRunAt)
	// The console was down for three slots and comes back 5 minutes after the fourth.
	r.clock.Set(first.Add(35 * time.Minute))
	runs := r.mustFire(s.ID)
	if len(runs) != 4 || runs[0].Outcome != "done" || runs[0].DueAt != first.Add(30*time.Minute).UnixMilli() {
		t.Fatalf("runs = %+v", runs)
	}
	for _, run := range runs[1:] {
		if run.Outcome != "skipped" || reasonOf(run) != "missed" {
			t.Errorf("missed run = %+v", run)
		}
	}
	if f := r.fired(s.ID); len(f) != 1 || f[0].Missed != 3 || f[0].Outcome != "done" {
		t.Errorf("fired = %+v", f)
	}
	if n := r.notices("every-ten missed 3 runs"); n != 1 {
		t.Errorf("notices = %d", n)
	}

}

// A slot an hour late or more is missed even when it is the latest: nothing is sent.
func TestASlotAnHourLateIsMissed(t *testing.T) {
	r := newRig(t)
	s, _ := r.sendSchedule("daily", "0 9 * * *")
	slot := time.UnixMilli(*s.NextRunAt)
	r.clock.Set(slot.Add(time.Hour))
	runs := r.mustFire(s.ID)
	if len(runs) != 1 || runs[0].Outcome != "skipped" || reasonOf(runs[0]) != "missed" || runs[0].MessageIDs != nil {
		t.Fatalf("an hour late = %+v", runs)
	}
	got := r.schedule(s.ID)
	if deref(got.LastOutcome) != "skipped" || *got.NextRunAt != slot.AddDate(0, 0, 1).UnixMilli() {
		t.Errorf("after: next %v last %v", got.NextRunAt, got.LastOutcome)
	}
	if f := r.fired(s.ID); len(f) != 1 || f[0].Missed != 1 || f[0].Reason != "missed" || f[0].LateMs != time.Hour.Milliseconds() {
		t.Errorf("fired = %+v", f)
	}
	if n := r.notices("daily missed 1 runs"); n != 1 {
		t.Errorf("notices = %d", n)
	}
	// 59 minutes late fires.
	slot = slot.AddDate(0, 0, 1)
	r.clock.Set(slot.Add(59 * time.Minute))
	if runs := r.mustFire(s.ID); runs[0].Outcome != "done" {
		t.Errorf("59 minutes late = %+v", runs[0])
	}
}

// A firing records at most 1,000 missed slots one by one, then one row for the rest: its due_at is the first slot
// it covers, and its detail the count and the last slot.
func TestMissedSlotsAreCapped(t *testing.T) {
	r := newRig(t)
	s, _ := r.sendSchedule("minutely", "* * * * *")
	first := time.UnixMilli(*s.NextRunAt)
	// 1,501 slots are due: the latest fires, 1,500 are missed.
	r.clock.Set(first.Add(1500 * time.Minute))
	runs := r.mustFire(s.ID)
	if len(runs) != 1002 {
		t.Fatalf("runs = %d, want 1,000 missed, one summary and the one that fired", len(runs))
	}
	if runs[0].Outcome != "done" || runs[0].DueAt != first.Add(1500*time.Minute).UnixMilli() {
		t.Errorf("fired = %+v", runs[0])
	}
	var summary store.ScheduleRun
	for _, run := range runs {
		if run.Detail != nil {
			summary = run
		}
	}
	if summary.DueAt != first.Add(1000*time.Minute).UnixMilli() || !strings.HasPrefix(deref(summary.Detail), "500 more slots were missed, the last at 2026-12-22T16:00:00+01:00") {
		t.Errorf("summary = %+v %q", summary, deref(summary.Detail))
	}
	if f := r.fired(s.ID); f[0].Missed != 1500 {
		t.Errorf("missed = %d", f[0].Missed)
	}
}

// Pausing clears the next run and resuming sets it from now, so the slots of the pause are neither run nor missed.
// Repeating either changes nothing and writes nothing.
func TestPauseAndResumeSkipThePausedSlots(t *testing.T) {
	r := newRig(t)
	s, _ := r.sendSchedule("paused-one", "0 * * * *")
	for range 2 {
		if got := r.do(http.MethodPost, "/v1/schedules/paused-one/pause", nil); got.status != 200 {
			t.Fatalf("pause = %d %s", got.status, got.body)
		}
	}
	if got := r.schedule(s.ID); got.NextRunAt != nil || !got.Paused {
		t.Errorf("paused: %+v", got)
	}
	if n := len(r.events(store.SubjectSchedule, s.ID, protocol.EventSchedulePaused)); n != 1 {
		t.Errorf("schedule.paused written %d times", n)
	}
	r.clock.Advance(5 * time.Hour)
	if got := r.do(http.MethodPost, "/v1/schedules/paused-one/resume", nil); got.status != 200 {
		t.Fatalf("resume = %d %s", got.status, got.body)
	}
	got := r.schedule(s.ID)
	if got.NextRunAt == nil || *got.NextRunAt <= r.clock.Now().UnixMilli() || *got.NextRunAt > r.clock.Now().Add(time.Hour).UnixMilli() {
		t.Errorf("resumed next = %v", got.NextRunAt)
	}
	r.clock.Set(time.UnixMilli(*got.NextRunAt))
	if runs := r.mustFire(s.ID); len(runs) != 1 {
		t.Errorf("runs after a pause = %d, want the one slot", len(runs))
	}
}

// A once-schedule runs at its instant and has no next run after it.
func TestOnceScheduleRunsOnce(t *testing.T) {
	r := newRig(t)
	beta := r.machine("beta")
	p := r.project("lyra", nil)
	w := r.launched(beta, p.ID, store.RoleWorker, "w")
	s := r.create(map[string]any{"name": "once", "at": "2026-12-24T09:00",
		"action": map[string]any{"kind": "send", "to": w.Handle, "body": "merry"}})
	for _, at := range []string{"2026-12-20T09:00", "2027-03-28T02:30"} {
		got := r.do(http.MethodPost, protocol.PathSchedules, map[string]any{"name": "bad", "at": at,
			"action": map[string]any{"kind": "send", "to": w.Handle, "body": "x"}})
		if got.code() != "invalid" {
			t.Errorf("at %s = %d %s", at, got.status, got.body)
		}
	}
	if s.At == nil || *s.At != paris(t, "2026-12-24T09:00").UnixMilli() || *s.NextRunAt != *s.At || !strings.HasPrefix(s.TimingText, "Once, at 2026-12-24 09:00") {
		t.Fatalf("once = %+v", s.Schedule)
	}
	r.at("2026-12-24T09:00")
	runs := r.mustFire(s.ID)
	if len(runs) != 1 || runs[0].Outcome != "done" {
		t.Fatalf("runs = %+v", runs)
	}
	if got := r.schedule(s.ID); got.NextRunAt != nil {
		t.Errorf("a once-schedule that ran has next %v", *got.NextRunAt)
	}
}

// A firing computes the next slot in the zone the database holds when the firing's transaction runs, not in the
// zone read before it began (schedules.md, "Firing"). The zone changes without the settings hook, so the schedule's
// next_run_at stays what the timer read and only the zone read decides the next slot.
func TestFiringReadsTheZoneInsideItsTransaction(t *testing.T) {
	r := newRig(t)
	s, _ := r.sendSchedule("nine", "0 9 * * *")
	slot := time.UnixMilli(*s.NextRunAt) // 09:00 in Paris
	r.clock.Set(slot.Add(5 * time.Minute))
	r.sched.beforeFireTx = func() { storetest.SetTimeZone(t, r.st, "America/New_York") }
	r.mustFire(s.ID)
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 12, 22, 9, 0, 0, 0, ny)
	if got := r.schedule(s.ID); got.NextRunAt == nil || *got.NextRunAt != want.UnixMilli() {
		t.Errorf("next = %v, want %v", deref(got.NextRunAt), want.UnixMilli())
	}
}

// A firing in a fall-back interval advances a dense cron past the repeated interval, never to no next run (X140).
func TestFiringAtFallBackKeepsADenseScheduleRunning(t *testing.T) {
	for _, c := range []struct{ zone, expr, now, next string }{
		{"America/New_York", "* */1 * * *", "2026-11-01T05:59:00Z", "2026-11-01T07:00:00Z"},
		{"America/New_York", "*/5 1 * * *", "2026-11-01T05:55:00Z", "2026-11-02T06:00:00Z"},
		{"Australia/Lord_Howe", "* 1 * * *", "2026-04-04T14:59:00Z", "2026-04-05T14:30:00Z"},
		{"Australia/Lord_Howe", "45 1 * * *", "2026-04-04T14:45:00Z", "2026-04-05T15:15:00Z"},
	} {
		t.Run(c.zone+" "+c.expr, func(t *testing.T) {
			r := newRig(t)
			storetest.SetTimeZone(t, r.st, c.zone)
			now, _ := time.Parse(time.RFC3339, c.now)
			r.clock.Set(now.Add(-time.Minute))
			s, _ := r.sendSchedule("dense", c.expr)
			if s.NextRunAt == nil || *s.NextRunAt != now.UnixMilli() {
				t.Fatalf("control: next run %v, want %s", s.NextRunAt, c.now)
			}
			r.clock.Set(now)
			if runs := r.mustFire(s.ID); len(runs) != 1 || runs[0].Outcome != "done" {
				t.Fatalf("runs = %+v", runs)
			}
			got := r.schedule(s.ID)
			want, _ := time.Parse(time.RFC3339, c.next)
			if got.Paused || got.NextRunAt == nil || *got.NextRunAt != want.UnixMilli() {
				t.Fatalf("after the firing: paused %t, next %v; want %s", got.Paused, got.NextRunAt, c.next)
			}
		})
	}
}

// A once-schedule at a wall time a half-hour fall-back repeats is stored at its first occurrence (X140).
func TestOnceScheduleAtHalfHourFallBackTakesTheFirstOccurrence(t *testing.T) {
	r := newRig(t)
	storetest.SetTimeZone(t, r.st, "Australia/Lord_Howe")
	r.clock.Set(time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC))
	beta := r.machine("beta")
	p := r.project("lyra", nil)
	w := r.launched(beta, p.ID, store.RoleWorker, "w")
	s := r.create(map[string]any{"name": "once", "at": "2026-04-05T01:45",
		"action": map[string]any{"kind": "send", "to": w.Handle, "body": "hello"}})
	first := time.Date(2026, 4, 4, 14, 45, 0, 0, time.UTC).UnixMilli()
	if s.At == nil || *s.At != first || s.NextRunAt == nil || *s.NextRunAt != first {
		t.Fatalf("once at %v next %v; want the first occurrence %d", s.At, s.NextRunAt, first)
	}
}
