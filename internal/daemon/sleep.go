package daemon

import (
	"context"
	"time"
)

// The sleep detection of worker-protocol.md, "Retry, backoff and sleep".
const (
	// sleepTick is how often atcd looks at the clocks.
	sleepTick = 5 * time.Second
	// sleepJump is how far the wall clock may run ahead of the monotonic clock between two ticks before atcd
	// takes the machine to have slept.
	sleepJump = 30 * time.Second
)

// slept says whether the wall clock ran ahead of the monotonic clock by more than the threshold between two
// ticks. The monotonic clock stands still while a machine sleeps (macOS and Linux both), and the wall clock does
// not, so the difference is the time asleep.
func slept(wall, mono, threshold time.Duration) bool { return wall-mono > threshold }

// watchSleep sends a token on wake each time the machine wakes up, until the context ends. It never blocks on a
// full channel: a wake that is waiting already covers the next.
func watchSleep(ctx context.Context, timing Timing, wake chan<- struct{}) {
	ticker := time.NewTicker(timing.D(sleepTick))
	defer ticker.Stop()
	previous := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			// Round(0) strips the monotonic reading, so the first difference is the wall clock's and the second is
			// the monotonic clock's.
			wall := now.Round(0).Sub(previous.Round(0))
			mono := now.Sub(previous)
			previous = now
			if slept(wall, mono, timing.D(sleepJump)) {
				signal(wake)
			}
		}
	}
}

// signal puts a token in a channel of one, and drops it when one is there already.
func signal(ch chan<- struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}
