package daemon

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/bkuberek/codeatc/internal/protocol"
)

type idleBarrier struct {
	Generation int   `json:"generation"`
	At         int64 `json:"at"`
}

// InvalidateIdleStop persists local work before it can race an old stop snapshot.
func (h hostOf) InvalidateIdleStop(ctx context.Context, lane string, generation int) error {
	if lane == "" {
		return nil
	}
	lock := h.d.idleStopLock(lane)
	lock.Lock()
	defer lock.Unlock()
	at := h.d.cfg.Now().UnixMilli()
	previous, known, err := h.d.journal.Applied(ctx, "idle-work:"+lane)
	if err != nil {
		return err
	}
	if known {
		var barrier idleBarrier
		if err := json.Unmarshal([]byte(previous), &barrier); err != nil {
			return err
		}
		if barrier.Generation > generation {
			return nil
		}
		if barrier.Generation == generation {
			at = max(at, barrier.At)
		}
	}
	raw, err := json.Marshal(idleBarrier{Generation: generation, At: at})
	if err != nil {
		return err
	}
	return h.d.journal.SetApplied(ctx, "idle-work:"+lane, string(raw))
}

// IdleStopAllowed fails closed on missing, changed, or locally invalidated evidence.
func (h handlerHost) IdleStopAllowed(ctx context.Context, lane string, generation int, stateAt int64) bool {
	rows, complete := h.d.cfg.Source.Snapshot()
	if !complete {
		return false
	}
	raw, known, err := h.d.journal.Applied(ctx, "idle-work:"+lane)
	if err != nil {
		return false
	}
	if known {
		var barrier idleBarrier
		if json.Unmarshal([]byte(raw), &barrier) != nil || barrier.Generation > generation || barrier.Generation == generation && stateAt <= barrier.At {
			return false
		}
	}
	for _, row := range rows {
		if string(row.LaneID) == lane {
			return row.Generation == generation && row.State == protocol.StateIdle && row.StateAt == stateAt
		}
	}
	return false
}

func (d *daemon) idleStopLock(lane string) *sync.Mutex {
	lock, _ := d.idleStopLocks.LoadOrStore(lane, &sync.Mutex{})
	return lock.(*sync.Mutex)
}

// WithIdleStop serializes the final check and initial signal with local work invalidation.
func (h handlerHost) WithIdleStop(ctx context.Context, lane string, generation int, stateAt int64, signal func() error) (bool, error) {
	lock := h.d.idleStopLock(lane)
	lock.Lock()
	defer lock.Unlock()
	if !h.IdleStopAllowed(ctx, lane, generation, stateAt) {
		return false, nil
	}
	return true, signal()
}
