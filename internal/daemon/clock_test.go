package daemon_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// fakeClock is the clock of a test that drives atcd's timers itself: Now runs with the wall clock plus what the test
// moved it by, and a timer made through timer fires only when Advance reaches it.
type fakeClock struct {
	mu     sync.Mutex
	offset time.Duration
	timers []*fakeTimer
	// made holds the duration of every timer made, in order: each one is a pass of the loop that waits on it.
	made []time.Duration
}

type fakeTimer struct {
	left time.Duration
	fire chan time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{} }

// Now is the clock of daemon.Config.
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.offset)
}

// timer is the timer of daemon.Timing.WithTimer. A wait of zero or less fires at once and is not counted.
func (c *fakeClock) timer(d time.Duration) (<-chan time.Time, func()) {
	fire := make(chan time.Time, 1)
	if d <= 0 {
		fire <- c.Now()
		return fire, func() {}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	timer := &fakeTimer{left: d, fire: fire}
	c.timers = append(c.timers, timer)
	c.made = append(c.made, d)
	return fire, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		for i, t := range c.timers {
			if t == timer {
				c.timers = append(c.timers[:i], c.timers[i+1:]...)
				return
			}
		}
	}
}

// Advance moves the clock and fires every timer it reaches.
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.offset += d
	now := time.Now().Add(c.offset)
	kept := c.timers[:0]
	for _, t := range c.timers {
		t.left -= d
		if t.left > 0 {
			kept = append(kept, t)
			continue
		}
		t.fire <- now
	}
	c.timers = kept
}

// Made returns how many timers were made.
func (c *fakeClock) Made() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.made)
}

// Pending returns how many timers wait to fire.
func (c *fakeClock) Pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}

// timerMade waits for the nth timer (counted from 1) and returns its duration.
func (c *fakeClock) timerMade(t *testing.T, n int) time.Duration {
	t.Helper()
	eventually(t, "a timer", func() bool { return c.Made() >= n })
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.made[n-1]
}

// callCounter counts the calls of the link loop atcd starts: session, heartbeat, desired state, watch and upload. A
// call counts when atcd makes it, not when the console receives it.
type callCounter struct{ started atomic.Int64 }

// dial is the Dial of daemon.Config: atcd's HTTP link, counted.
func (c *callCounter) dial(identity daemon.Identity, credential string) (link.Link, error) {
	client, err := link.New(link.ServerLink{URL: identity.ConsoleURL, CASHA256: identity.CASHA256})
	if err != nil {
		return nil, err
	}
	return countingLink{Link: client.WithIdentity(identity.MachineID, credential), started: &c.started}, nil
}

// countingLink is a link whose loop calls a callCounter counts.
type countingLink struct {
	link.Link
	started *atomic.Int64
}

func (c countingLink) OpenSession(ctx context.Context, req protocol.SessionRequest) (protocol.SessionResponse, error) {
	c.started.Add(1)
	return c.Link.OpenSession(ctx, req)
}

func (c countingLink) Heartbeat(ctx context.Context, req protocol.HeartbeatRequest) (protocol.HeartbeatResponse, error) {
	c.started.Add(1)
	return c.Link.Heartbeat(ctx, req)
}

func (c countingLink) Desired(ctx context.Context, epoch, since int64) (protocol.DesiredState, error) {
	c.started.Add(1)
	return c.Link.Desired(ctx, epoch, since)
}

func (c countingLink) Watch(ctx context.Context, epoch, after int64) (<-chan int64, error) {
	c.started.Add(1)
	return c.Link.Watch(ctx, epoch, after)
}

func (c countingLink) Upload(ctx context.Context, req protocol.UploadRequest) (protocol.UploadReply, error) {
	c.started.Add(1)
	return c.Link.Upload(ctx, req)
}
