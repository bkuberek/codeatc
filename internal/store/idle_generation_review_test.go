package store_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
)

func TestIdleStopDoesNotSurviveGenerationChange(t *testing.T) {
	r := newIdleRig(t)
	s, err := r.GetSession(r.ctx, r.worker.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.RequestStop(r.ctx, s.LaneID, store.StopRequest{Mode: store.StopGraceful, By: store.SystemActor, IdleStateAt: s.StateAt}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.StartGeneration(r.ctx, s.LaneID, store.GenerationStart{Reason: store.StartClear, ProviderSessionID: "next-conversation"}); err != nil {
		t.Fatal(err)
	}
	r.stopped(t, false)
}
