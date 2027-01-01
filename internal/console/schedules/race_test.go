package schedules

import (
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

// raceAt makes the module's clock run fn once, the first time a route reads it. The owner routes read the clock
// after they read the schedule and before they write it, so fn commits a change in that window, as another tab or
// the console itself would.
func (r *rig) raceAt(fn func()) {
	base := r.sched.now
	var hit atomic.Bool
	r.sched.now = func() time.Time {
		if hit.CompareAndSwap(false, true) {
			fn()
		}
		return base()
	}
	r.t.Cleanup(func() { r.sched.now = base })
}

// A pause that commits between a timing edit's request and its transaction leaves the schedule paused, with no
// next run, and the timer does not fire it (X103). The edit reads and writes in one transaction (X129), so the pause
// lands at the seam before it.
func TestTimingEditRacingAPauseLeavesItPaused(t *testing.T) {
	r := newRig(t)
	s, _ := r.sendSchedule("nightly", "0 * * * *")
	r.sched.beforePatchTx = func() {
		if got := r.do(http.MethodPost, "/v1/schedules/nightly/pause", nil); got.status != http.StatusOK {
			t.Errorf("pause = %d %s", got.status, got.body)
		}
	}
	if got := r.do(http.MethodPatch, "/v1/schedules/nightly", map[string]any{"cron": "30 * * * *"}); got.status != http.StatusOK {
		t.Fatalf("patch = %d %s", got.status, got.body)
	}
	after := r.schedule(s.ID)
	if !after.Paused || after.NextRunAt != nil {
		t.Fatalf("after the race: paused=%v next_run_at=%v; a paused schedule has no next run", after.Paused, after.NextRunAt)
	}
	if after.Cron == nil || *after.Cron != "30 * * * *" {
		t.Errorf("cron = %v, want the edit's", after.Cron)
	}

	// Resumed, it runs on the edited cron.
	if got := r.do(http.MethodPost, "/v1/schedules/nightly/resume", nil); got.status != http.StatusOK {
		t.Fatalf("resume = %d %s", got.status, got.body)
	}
	if got := r.schedule(s.ID); got.NextRunAt == nil || time.UnixMilli(*got.NextRunAt).Minute() != 30 {
		t.Errorf("next run after resume = %v, want a :30 slot", got.NextRunAt)
	}
}

// A resume computes its next run from the timing it locks: a timing edit that commits between the resume's read
// and its write moves the next run to the edited timing's slot, not the old one's (X103).
func TestResumeRacingATimingEditUsesTheEditedTiming(t *testing.T) {
	r := newRig(t)
	s, _ := r.sendSchedule("hourly", "0 * * * *")
	if got := r.do(http.MethodPost, "/v1/schedules/hourly/pause", nil); got.status != http.StatusOK {
		t.Fatalf("pause = %d %s", got.status, got.body)
	}
	r.raceAt(func() {
		if got := r.do(http.MethodPatch, "/v1/schedules/hourly", map[string]any{"cron": "30 3 * * *"}); got.status != http.StatusOK {
			t.Errorf("patch = %d %s", got.status, got.body)
		}
	})
	if got := r.do(http.MethodPost, "/v1/schedules/hourly/resume", nil); got.status != http.StatusOK {
		t.Fatalf("resume = %d %s", got.status, got.body)
	}
	after := r.schedule(s.ID)
	if after.Paused || after.NextRunAt == nil {
		t.Fatalf("after resume: paused=%v next_run_at=%v", after.Paused, after.NextRunAt)
	}
	paris, _ := time.LoadLocation("Europe/Paris")
	if next := time.UnixMilli(*after.NextRunAt).In(paris); next.Hour() != 3 || next.Minute() != 30 {
		t.Errorf("next run %s does not match the stored cron %v", next.Format(time.RFC3339), deref(after.Cron))
	}
}

// A resume racing a change of the time zone computes its next run in the zone that committed (X103).
func TestResumeRacingAZoneChangeUsesTheNewZone(t *testing.T) {
	r := newRig(t)
	s, _ := r.sendSchedule("nine", "0 9 * * *")
	if got := r.do(http.MethodPost, "/v1/schedules/nine/pause", nil); got.status != http.StatusOK {
		t.Fatalf("pause = %d %s", got.status, got.body)
	}
	r.raceAt(func() {
		if got := r.do(http.MethodPatch, "/v1/settings", map[string]any{"time_zone": "America/New_York"}); got.status != http.StatusOK {
			t.Errorf("settings = %d %s", got.status, got.body)
		}
	})
	if got := r.do(http.MethodPost, "/v1/schedules/nine/resume", nil); got.status != http.StatusOK {
		t.Fatalf("resume = %d %s", got.status, got.body)
	}
	after := r.schedule(s.ID)
	if after.NextRunAt == nil {
		t.Fatal("resumed with no next run")
	}
	ny, _ := time.LoadLocation("America/New_York")
	if next := time.UnixMilli(*after.NextRunAt).In(ny); next.Hour() != 9 || next.Minute() != 0 {
		t.Errorf("next run %s is not 09:00 in the new zone", next.Format(time.RFC3339))
	}
}

// A row the old race wrote, paused with a next run that has come, does not fire: the firing clears the next run
// and writes no run (X103 review).
func TestPausedRowWithADueNextRunDoesNotFire(t *testing.T) {
	r := newRig(t)
	s, _ := r.sendSchedule("stale", "0 * * * *")
	if err := r.st.RawExec(t.Context(), "UPDATE schedules SET paused = true WHERE id = $1", s.ID); err != nil {
		t.Fatal(err)
	}
	stale := r.schedule(s.ID)
	if !stale.Paused || stale.NextRunAt == nil {
		t.Fatalf("setup: paused=%v next_run_at=%v", stale.Paused, stale.NextRunAt)
	}
	r.clock.Set(time.UnixMilli(*stale.NextRunAt))
	if err := r.fire(s.ID); err != nil {
		t.Fatalf("fire: %v", err)
	}
	if runs := r.runs(s.ID); len(runs) != 0 {
		t.Errorf("a paused schedule wrote %d runs", len(runs))
	}
	if got := r.schedule(s.ID); !got.Paused || got.NextRunAt != nil {
		t.Errorf("after the firing: paused=%v next_run_at=%v, want paused with no next run", got.Paused, got.NextRunAt)
	}
}
