package coordinators_test

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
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
	want := []string{"idle workers", "launch queue", "compactions", "self commands", "load commands", "command wait notices", "expire approvals", "settle notices", "budget guard notices", "supervise", "supervise"}
	for _, stage := range []string{"idle workers", "launch queue", "compactions", "self commands", "load commands", "command wait notices", "expire approvals", "settle notices", "budget guard notices", "supervise"} {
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

// A panic in the expire commands stage, after the one-shot timer has fired, must not leave the timer unarmed: the
// command waiting then stays untyped past its expiry until another command is queued. The test never fires the timer
// by hand; the stage retries in a tick's time and the waiting command expires.
func TestAPanicInTheExpireCommandsStageStillExpiresTheWaitingCommand(t *testing.T) {
	var armed, panicOnce atomic.Bool
	panicked := make(chan struct{}, 1)
	r := newRig(t, coordinators.WithStageHook(func(_ context.Context, stage string) {
		if stage == "expire commands" && armed.Load() && panicOnce.CompareAndSwap(false, true) {
			panicked <- struct{}{}
			panic("bad row in " + stage)
		}
	}))
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/zeta"}},
		"autonomy": "autonomous", "max_workers": 6})
	coord := r.coordinator(alpha, p.ID)
	launched, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "work"})
	if err != nil {
		t.Fatal(err)
	}
	worker := r.started(launched, store.StateWorking, "")
	alpha.servePanes()
	if _, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: worker.LaneID, Command: "/compact", WhenIdle: true, TimeoutMs: time.Minute.Milliseconds()}); err != nil {
		t.Fatal(err)
	}

	// The expiry is reached: the timer fires by itself, the stage panics once, and nothing else arms the timer.
	r.clock.Advance(time.Minute)
	armed.Store(true)
	coordinators.ArmCommandTimer(r.coord)
	select {
	case <-panicked:
	case <-time.After(30 * time.Second):
		t.Fatal("the loop never ran the expire commands stage")
	}
	eventually(t, "the command expires after the stage panicked", func() bool {
		evs, _ := r.st.EventsOfType(t.Context(), protocol.EventSessionCommandExpired, 0, 10)
		return len(evs) == 1
	})
}
