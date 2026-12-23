package console

import (
	"sync"
	"time"
)

// failureLimiter is the guess limit of registration (worker-protocol.md, "Register"). Behind tailscale serve every
// request arrives from 127.0.0.1, so the count is global: after limit failures within window, it refuses for
// window, and the refusal asks to wait that long. It lives in memory, and a console restart resets it, as the
// data model says.
type failureLimiter struct {
	limit  int
	window time.Duration

	mu          sync.Mutex
	failures    []time.Time
	lockedUntil time.Time
}

func newFailureLimiter(limit int, window time.Duration) *failureLimiter {
	return &failureLimiter{limit: limit, window: window}
}

// blocked says whether the limiter refuses at now, and for how much longer.
func (l *failureLimiter) blocked(now time.Time) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Before(l.lockedUntil) {
		return l.lockedUntil.Sub(now), true
	}
	return 0, false
}

// fail records a failed guess. The failure that reaches the limit starts the lockout.
func (l *failureLimiter) fail(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	kept := l.failures[:0]
	for _, at := range l.failures {
		if now.Sub(at) < l.window {
			kept = append(kept, at)
		}
	}
	l.failures = append(kept, now)
	if len(l.failures) >= l.limit {
		l.lockedUntil = now.Add(l.window)
		l.failures = nil
	}
}
