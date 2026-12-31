package daemon

import (
	"context"
	"time"
)

// Timing scales every wait of atcd: the heartbeat, the backoff, the settle before an upload, the window of
// the stale-epoch rule. Production uses the zero value, which leaves them as the spec sets them. Tests of the
// loops set a small Scale and run in milliseconds.
type Timing struct {
	// Scale multiplies every duration. Zero means 1.
	Scale float64
	// Settle replaces the wait before an upload that follows a new event (publishSettle, 1 second of the spec) when it
	// is not zero.
	Settle time.Duration
	// makeSettleTimer lets upload-loop tests control expiry independently of journal or scheduler speed.
	makeSettleTimer func(time.Duration) (<-chan time.Time, func())
	// makeTimer replaces the timer of the link's waits: the backoff and heartbeat waits of waitOrWake and the poll
	// for a new credential. Tests hand it a fake clock and move it; production keeps the real timer.
	makeTimer func(time.Duration) (<-chan time.Time, func())
}

// settle returns how long atcd waits after the first new event before it uploads.
func (t Timing) settle() time.Duration {
	if t.Settle > 0 {
		return t.Settle
	}
	return t.D(publishSettle)
}

// D scales a duration of the spec.
func (t Timing) D(d time.Duration) time.Duration {
	if t.Scale == 0 {
		return d
	}
	return time.Duration(float64(d) * t.Scale)
}

// newSettleTimer supplies a cancellable timer; production keeps the spec's duration.
func (t Timing) newSettleTimer() (<-chan time.Time, func()) {
	if t.makeSettleTimer != nil {
		return t.makeSettleTimer(t.settle())
	}
	timer := time.NewTimer(t.settle())
	return timer.C, func() { timer.Stop() }
}

// newTimer supplies the timer of one of the link's waits, already scaled.
func (t Timing) newTimer(d time.Duration) (<-chan time.Time, func()) {
	if t.makeTimer != nil {
		return t.makeTimer(d)
	}
	timer := time.NewTimer(d)
	return timer.C, func() { timer.Stop() }
}

// waitOrWake waits for d, and reports whether the wait ended because of a wake and whether the context is still alive.
func (t Timing) waitOrWake(ctx context.Context, d time.Duration, wake <-chan struct{}) (woken, alive bool) {
	fired, stop := t.newTimer(d)
	defer stop()
	select {
	case <-ctx.Done():
		return false, false
	case <-wake:
		return true, true
	case <-fired:
		return false, true
	}
}

// sleep waits for d or until the context ends, and returns the context's error in that case.
func (t Timing) sleep(ctx context.Context, d time.Duration) error {
	fired, stop := t.newTimer(d)
	defer stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-fired:
		return nil
	}
}
