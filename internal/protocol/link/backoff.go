package link

import (
	"context"
	"math/rand/v2"
	"time"
)

// The retry timing of worker-protocol.md, "Retry, backoff and sleep". RopeShift retries every second;
// atcd backs off instead, because a laptop that sleeps on a train must not spin.
const (
	// BackoffBase is the wait after the first failed call.
	BackoffBase = time.Second
	// BackoffMax caps the wait.
	BackoffMax = 60 * time.Second
	// BackoffJitter is the spread of each wait: a random factor in [1 - jitter, 1 + jitter].
	BackoffJitter = 0.2
	// UnavailableWait is the wait after a 503 that names none.
	UnavailableWait = 5 * time.Second
)

// Backoff computes the waits between failed calls: one second, doubling per consecutive failure, capped at
// 60 seconds, each multiplied by a random factor in [0.8, 1.2]. It resets after any successful heartbeat.
// A Backoff is not safe for concurrent use; each loop owns one.
type Backoff struct {
	failures int
	// Float returns a number in [0, 1). Nil uses the global random source; tests fix it.
	Float func() float64
}

// Failure records a failed call and returns how long to wait before the next one. err decides the wait when
// the console asked for one: a 429 or a 503 waits for its Retry-After instead of the backoff, and a 503 that
// names none waits UnavailableWait.
func (b *Backoff) Failure(err error) time.Duration {
	if wait, ok := RetryAfterOf(err); ok {
		return wait
	}
	return b.Next()
}

// Next records a failed call and returns the wait of the exponential schedule, with jitter.
func (b *Backoff) Next() time.Duration {
	wait := BackoffBase
	for range b.failures {
		wait *= 2
		if wait >= BackoffMax {
			wait = BackoffMax
			break
		}
	}
	b.failures++
	float := b.Float
	if float == nil {
		float = rand.Float64
	}
	factor := 1 - BackoffJitter + 2*BackoffJitter*float()
	return time.Duration(float64(wait) * factor)
}

// Reset forgets the failures, after a successful heartbeat.
func (b *Backoff) Reset() { b.failures = 0 }

// Failures returns how many consecutive failures the backoff has seen.
func (b *Backoff) Failures() int { return b.failures }

// Sleep waits for d or until the context ends, and returns the context's error in that case.
func Sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
