package requests

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

// countingStore is the expiry loop's store in its tests: it counts every call, and expires a request by the
// test's clock.
type countingStore struct {
	mu      sync.Mutex
	now     func() time.Time
	open    []store.RequestDeadline
	closed  map[string]bool
	reads   int
	expires []string
}

func (s *countingStore) OpenRequestDeadlines(context.Context) ([]store.RequestDeadline, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	return s.open, nil
}

func (s *countingStore) ExpireRequest(_ context.Context, id string) (store.Request, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expires = append(s.expires, id)
	if s.closed[id] {
		return store.Request{ID: id, State: store.RequestAnswered}, false, nil
	}
	s.closed[id] = true
	return store.Request{ID: id, State: store.RequestExpired}, true, nil
}

func (s *countingStore) calls() (int, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads, append([]string(nil), s.expires...)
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

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type expiryRig struct {
	m     *Module
	st    *countingStore
	timer *fakeTimer
	clock *clock
	stop  context.CancelFunc
	done  chan struct{}
}

func newExpiryRig(t *testing.T, open ...store.RequestDeadline) *expiryRig {
	t.Helper()
	c := &clock{t: time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)}
	st := &countingStore{now: c.Now, open: open, closed: map[string]bool{}}
	timer := &fakeTimer{sleeps: make(chan time.Duration), fire: make(chan time.Time)}
	m := New(nil, WithTimer(timer.after))
	m.expiry, m.now, m.log = st, c.Now, slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	r := &expiryRig{m: m, st: st, timer: timer, clock: c, stop: cancel, done: make(chan struct{})}
	go func() { defer close(r.done); m.expiryLoop(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-r.done
	})
	return r
}

// sleep waits for the loop to go to sleep, and returns how long it asked for.
func (r *expiryRig) sleep(t *testing.T) time.Duration {
	t.Helper()
	select {
	case d := <-r.timer.sleeps:
		return d
	case <-time.After(5 * time.Second):
		t.Fatal("the loop did not go to sleep")
	}
	return 0
}

func (r *expiryRig) ms(d time.Duration) int64 { return r.clock.Now().Add(d).UnixMilli() }

func TestExpiryLoadsOnceAndQueriesNothingWhileWaiting(t *testing.T) {
	r := newExpiryRig(t)
	if d := r.sleep(t); d != maxExpirySleep {
		t.Fatalf("an empty heap sleeps %s, want the cap", d)
	}
	for range 5 {
		r.clock.Advance(maxExpirySleep)
		r.timer.fire <- r.clock.Now()
		if d := r.sleep(t); d != maxExpirySleep {
			t.Fatalf("sleep = %s", d)
		}
	}
	reads, expires := r.st.calls()
	if reads != 1 || len(expires) != 0 {
		t.Fatalf("reads = %d, expiries = %v: the loop queried while it waited", reads, expires)
	}
}

func TestExpiryExpiresEachRequestOnceAtItsDeadline(t *testing.T) {
	c := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	soon := store.RequestDeadline{ID: "A", ExpiresAt: c.Add(30 * time.Second).UnixMilli()}
	later := store.RequestDeadline{ID: "B", ExpiresAt: c.Add(5 * time.Minute).UnixMilli()}
	r := newExpiryRig(t, later, soon)
	if d := r.sleep(t); d != 30*time.Second {
		t.Fatalf("first sleep = %s, want until the earliest", d)
	}
	r.clock.Advance(30 * time.Second)
	r.timer.fire <- r.clock.Now()
	if d := r.sleep(t); d != maxExpirySleep {
		t.Fatalf("second sleep = %s, want the 60-second cap", d)
	}
	if _, expires := r.st.calls(); len(expires) != 1 || expires[0] != "A" {
		t.Fatalf("expired %v", expires)
	}
	r.clock.Advance(5 * time.Minute)
	r.timer.fire <- r.clock.Now()
	r.sleep(t)
	r.clock.Advance(time.Hour)
	r.timer.fire <- r.clock.Now()
	r.sleep(t)
	if reads, expires := r.st.calls(); reads != 1 || len(expires) != 2 || expires[1] != "B" {
		t.Fatalf("reads = %d, expired %v", reads, expires)
	}
}

func TestExpiryANewRequestWakesTheLoopAndAnAnswerRemovesIt(t *testing.T) {
	r := newExpiryRig(t)
	r.sleep(t)
	r.m.push("A", r.ms(10*time.Second))
	if d := r.sleep(t); d != 10*time.Second {
		t.Fatalf("after a push the loop sleeps %s", d)
	}
	r.m.mu.Lock()
	r.m.deadlines.remove("A")
	r.m.mu.Unlock()
	r.clock.Advance(time.Minute)
	r.timer.fire <- r.clock.Now()
	r.sleep(t)
	if _, expires := r.st.calls(); len(expires) != 0 {
		t.Fatalf("an answered request was expired: %v", expires)
	}
}

func TestExpiryStopsWhenTheConsoleCloses(t *testing.T) {
	c := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	r := newExpiryRig(t, store.RequestDeadline{ID: "A", ExpiresAt: c.Add(time.Minute).UnixMilli()})
	r.sleep(t)
	r.stop()
	<-r.done
	r.clock.Advance(time.Hour)
	if _, expires := r.st.calls(); len(expires) != 0 {
		t.Fatalf("expired after the console closed: %v", expires)
	}
}
