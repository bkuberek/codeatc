package schedules

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

// countingTimerStore is the timer's store in its tests: it counts every query and answers from memory.
type countingTimerStore struct {
	mu        sync.Mutex
	schedules map[string]int64 // next_run_at by ID
	reads     int
	dueReads  int
}

func (s *countingTimerStore) EarliestScheduleRun(context.Context) (int64, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	var at int64
	ok := false
	for _, next := range s.schedules {
		if !ok || next < at {
			at, ok = next, true
		}
	}
	return at, ok, nil
}

func (s *countingTimerStore) DueSchedules(_ context.Context, now int64, _ int) ([]store.Schedule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dueReads++
	var out []store.Schedule
	for id, next := range s.schedules {
		if next <= now {
			out = append(out, store.Schedule{ID: id, Name: id, NextRunAt: ptr(next)})
		}
	}
	return out, nil
}

func (s *countingTimerStore) counts() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads, s.dueReads
}

// fakeTimer hands the loop's sleeps to the test, which fires them.
type fakeTimer struct {
	sleeps chan time.Duration
	fire   chan time.Time
}

func (f *fakeTimer) after(d time.Duration) <-chan time.Time {
	f.sleeps <- d
	return f.fire
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

type timerRig struct {
	m     *Module
	st    *countingTimerStore
	timer *fakeTimer
	clock *fakeClock
	fired chan string
}

func newTimerRig(t *testing.T, schedules map[string]int64) *timerRig {
	t.Helper()
	tr := &timerRig{
		st:    &countingTimerStore{schedules: schedules},
		timer: &fakeTimer{sleeps: make(chan time.Duration, 100), fire: make(chan time.Time)},
		clock: &fakeClock{t: t0},
		fired: make(chan string, 10),
	}
	m := New(nil, nil, nil, WithTimer(tr.timer.after))
	m.timer, m.now, m.log = tr.st, tr.clock.Now, slog.New(slog.NewTextHandler(io.Discard, nil))
	m.fire = func(_ context.Context, s store.Schedule) error {
		// A firing advances the schedule an hour, as a firing of an hourly schedule does.
		tr.st.mu.Lock()
		tr.st.schedules[s.ID] = *s.NextRunAt + time.Hour.Milliseconds()
		tr.st.mu.Unlock()
		tr.fired <- s.ID
		return nil
	}
	tr.m = m
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); m.timerLoop(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return tr
}

func (tr *timerRig) sleep(t *testing.T) time.Duration {
	t.Helper()
	select {
	case d := <-tr.timer.sleeps:
		return d
	case <-time.After(5 * time.Second):
		t.Fatal("the timer did not sleep")
		return 0
	}
}

// The timer reads the earliest run once and sleeps until it, at most 60 seconds at a time: a waking before the
// instant reads nothing, and the instant fires the due schedule and reads again.
func TestTimerSleepsWithoutQueries(t *testing.T) {
	due := t0.Add(150 * time.Second)
	tr := newTimerRig(t, map[string]int64{"a": due.UnixMilli()})
	if d := tr.sleep(t); d != maxSleep {
		t.Fatalf("first sleep = %s, want the 60-second cap", d)
	}
	for range 2 {
		tr.clock.Set(tr.clock.Now().Add(60 * time.Second))
		tr.timer.fire <- time.Now()
		d := tr.sleep(t)
		if reads, dueReads := tr.st.counts(); reads != 1 || dueReads != 0 {
			t.Fatalf("a waking before the instant queried: %d reads, %d due reads", reads, dueReads)
		}
		if d > maxSleep {
			t.Fatalf("sleep = %s", d)
		}
	}
	// 120 s passed: the last sleep is the 30 s left.
	tr.clock.Set(due)
	tr.timer.fire <- time.Now()
	select {
	case id := <-tr.fired:
		if id != "a" {
			t.Fatalf("fired %s", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the due schedule did not fire")
	}
	tr.sleep(t)
	if reads, dueReads := tr.st.counts(); reads != 2 || dueReads != 1 {
		t.Errorf("after the firing: %d reads, %d due reads, want 2 and 1", reads, dueReads)
	}
}

// A poke makes the timer read the earliest run again at once: a new schedule due sooner is not waited past.
func TestTimerPokeRereads(t *testing.T) {
	tr := newTimerRig(t, map[string]int64{})
	if d := tr.sleep(t); d != maxSleep {
		t.Fatalf("with no schedule the timer sleeps %s", d)
	}
	tr.st.mu.Lock()
	tr.st.schedules["soon"] = t0.Add(10 * time.Second).UnixMilli()
	tr.st.mu.Unlock()
	tr.m.Poke()
	if d := tr.sleep(t); d != 10*time.Second {
		t.Errorf("after a poke the timer sleeps %s, want 10s", d)
	}
	if reads, _ := tr.st.counts(); reads != 2 {
		t.Errorf("reads = %d", reads)
	}
}

// The wall clock jumps past the instant (the machine slept): the next waking fires, whatever the monotonic timer
// would have said.
func TestTimerWallClockJump(t *testing.T) {
	tr := newTimerRig(t, map[string]int64{"a": t0.Add(time.Hour).UnixMilli()})
	tr.sleep(t)
	tr.clock.Set(t0.Add(3 * time.Hour))
	tr.timer.fire <- time.Now()
	select {
	case <-tr.fired:
	case <-time.After(5 * time.Second):
		t.Fatal("a jump of the wall clock did not fire")
	}
}
