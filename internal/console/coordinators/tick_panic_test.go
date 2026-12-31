package coordinators_test

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
)

type tickMark struct{}

// A panic in one stage of a tick is logged, and the stages after it still run: before, one bad row in any stage
// crashed the console at every start.
func TestAPanicInOneStageOfATickDoesNotStopTheTick(t *testing.T) {
	var (
		target atomic.Value // the stage that panics for a marked tick
		mu     sync.Mutex
		seen   []string
	)
	target.Store("")
	r := newRig(t, coordinators.WithStageHook(func(ctx context.Context, stage string) {
		if ctx.Value(tickMark{}) == nil {
			return
		}
		mu.Lock()
		seen = append(seen, stage)
		mu.Unlock()
		if stage == target.Load().(string) {
			panic("bad row in " + stage)
		}
	}))
	roleProject(r, "example", "autonomous", nil)
	roleProject(r, "example-two", "autonomous", nil)
	want := []string{"idle workers", "launch queue", "self commands", "load commands", "expire approvals", "settle notices", "supervise", "supervise"}
	for _, stage := range []string{"idle workers", "launch queue", "self commands", "load commands", "expire approvals", "settle notices", "supervise"} {
		t.Run(stage, func(t *testing.T) {
			mu.Lock()
			seen = nil
			mu.Unlock()
			target.Store(stage)
			coordinators.SuperviseAll(context.WithValue(t.Context(), tickMark{}, true), r.coord)
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(seen, want) {
				t.Errorf("stages that began = %v, want %v", seen, want)
			}
		})
	}
}

// A panic in the stage that expires commands, which the loop runs when its timer fires, does not end the loop.
func TestAPanicInTheExpireCommandsStageDoesNotEndTheLoop(t *testing.T) {
	var armed atomic.Bool
	panicked := make(chan struct{}, 8)
	r := newRig(t, coordinators.WithStageHook(func(_ context.Context, stage string) {
		if stage == "expire commands" && armed.Load() {
			panicked <- struct{}{}
			panic("bad row in " + stage)
		}
	}))
	armed.Store(true)
	for i := range 2 {
		coordinators.FireCommandTimer(r.coord)
		select {
		case <-panicked:
		case <-time.After(30 * time.Second):
			t.Fatalf("the loop never ran the expire commands stage the %d. time", i+1)
		}
	}
}
