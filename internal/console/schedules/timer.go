package schedules

import (
	"context"
	"errors"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

// timerLoop is the module's one loop (schedules.md, "Timer"). It reads the earliest next run once, keeps it in
// memory, and sleeps until it, at most maxSleep at a time: a waking before the instant compares the wall clock with
// it and sleeps again with no query, which also covers a machine that slept, whose monotonic timer fires late. When
// the instant has come it reads the due schedules, fires each in its own transaction, and reads the earliest run
// again. A poke, after every owner change and the settings hook, makes it read again at once. It stops when the
// console closes.
func (m *Module) timerLoop(ctx context.Context) {
	for ctx.Err() == nil {
		next, ok, err := m.timer.EarliestScheduleRun(ctx)
		if err != nil {
			if ctx.Err() == nil {
				m.log.Warn("the next schedule run could not be read; trying again in a minute", "error", err)
			}
			if !m.sleep(ctx, m.maxSleep) {
				return
			}
			continue
		}
		if !m.waitFor(ctx, next, ok) {
			if ctx.Err() != nil {
				return
			}
			continue // poked: read again
		}
		if m.fireDue(ctx) && !m.sleep(ctx, m.maxSleep) {
			return
		}
	}
}

// waitFor sleeps until the instant has come, and answers true then; false when it was poked or the console closes.
// With no instant it sleeps until a poke.
func (m *Module) waitFor(ctx context.Context, at int64, ok bool) bool {
	for {
		sleep := m.maxSleep
		if ok {
			left := time.Duration(at-m.now().UnixMilli()) * time.Millisecond
			if left <= 0 {
				return true
			}
			sleep = min(sleep, left)
		}
		select {
		case <-ctx.Done():
			return false
		case <-m.wake:
			return false
		case <-m.after(sleep):
		}
	}
}

// sleep waits d, or less when poked; false when the console closes.
func (m *Module) sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-m.wake:
	case <-m.after(d):
	}
	return true
}

// fireDue fires the schedules whose next run has come, at most dueBatch, oldest first. A firing the owner's change
// or another claim rolled back is left to the next read. It answers true when a firing failed otherwise, so the
// loop waits before it tries again rather than spin on it.
func (m *Module) fireDue(ctx context.Context) bool {
	due, err := m.timer.DueSchedules(ctx, m.now().UnixMilli(), dueBatch)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("the due schedules could not be read", "error", err)
		}
		return true
	}
	stuck := false
	for _, s := range due {
		if ctx.Err() != nil {
			return false
		}
		err := m.fire(ctx, s)
		switch {
		case err == nil, errors.Is(err, store.ErrScheduleMoved), errors.Is(err, store.ErrSlotClaimed):
		case ctx.Err() != nil:
			return false
		default:
			m.log.Warn("a schedule could not fire; it is tried again in a minute", "schedule", s.Name, "error", err)
			stuck = true
		}
	}
	return stuck
}
