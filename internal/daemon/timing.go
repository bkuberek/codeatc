package daemon

import "time"

// Timing scales every wait of atcd: the heartbeat, the backoff, the settle before an upload, the window of
// the stale-epoch rule. Production uses the zero value, which leaves them as the spec sets them. Tests of the
// loops set a small Scale and run in milliseconds.
type Timing struct {
	// Scale multiplies every duration. Zero means 1.
	Scale float64
	// Settle replaces the wait before an upload that follows a new event (publishSettle, 1 second of the spec) when it
	// is not zero. A test that checks that a burst of events is one upload needs a window that a slow disk cannot
	// outlast, which the scaled second is not.
	Settle time.Duration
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
