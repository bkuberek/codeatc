package store_test

import (
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

func TestReviewAdmittedWorkResetsIdleStopGrace(t *testing.T) {
	r := newIdleRig(t)
	r.tick(t)
	r.clock.Advance(30 * time.Minute)
	r.tick(t)
	r.admit(t, r.warning(t))
	r.clock.Advance(store.IdleWorkerGrace)
	// Delivery can complete between supervisor ticks. Discovery has not yet
	// reported the running turn when the admission acknowledgement arrives.
	message, _, err := r.CreateMessage(r.ctx, store.NewMessage{FromKind: store.FromSession, FromID: r.coord.LaneID, SenderSeq: 1, Kind: store.MsgInstruction, Address: "lane:" + r.worker.LaneID, ToLaneID: r.worker.LaneID, Body: "Next task."})
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{store.MsgAtWorker, store.MsgAdmitted} {
		if _, _, err := r.TransitionMessage(r.ctx, message.ID, state, store.Transition{Actor: store.SystemActor}); err != nil {
			t.Fatal(err)
		}
	}
	r.tick(t)
	r.stopped(t, false)
}

func TestReviewCommandsInvalidateOldIdleEvidence(t *testing.T) {
	for _, queued := range []bool{false, true} {
		t.Run(map[bool]string{false: "immediate", true: "queued"}[queued], func(t *testing.T) {
			r := newIdleRig(t)
			r.tick(t)
			r.clock.Advance(30 * time.Minute)
			r.tick(t)
			r.admit(t, r.warning(t))
			r.clock.Advance(store.IdleWorkerGrace)
			if queued {
				pc, _ := r.queue(t, r.worker, r.coord, "/compact")
				if _, err := r.SettleTypedCommand(r.ctx, r.worker.LaneID, pc.ID); err != nil {
					t.Fatal(err)
				}
			} else if err := r.RecordCommandSent(r.ctx, r.worker.LaneID, 1, "/compact", 0, store.SessionActor(r.coord.LaneID)); err != nil {
				t.Fatal(err)
			}
			r.tick(t)
			r.stopped(t, false)
			r.clock.Advance(time.Hour)
			r.tick(t)
			r.stopped(t, false)
			msgs, err := r.ListOpenMessages(r.ctx, r.coord.LaneID)
			if err != nil || len(msgs) != 0 {
				t.Fatalf("old idle evidence rearmed: %v %v", msgs, err)
			}
			if _, _, err := r.SetSessionState(r.ctx, r.worker.LaneID, store.StateChange{To: store.StateWorking}); err != nil {
				t.Fatal(err)
			}
			r.clock.Advance(time.Millisecond)
			if _, _, err := r.SetSessionState(r.ctx, r.worker.LaneID, store.StateChange{To: store.StateIdle}); err != nil {
				t.Fatal(err)
			}
			r.tick(t)
			r.clock.Advance(30 * time.Minute)
			r.tick(t)
			r.admit(t, r.warning(t))
			r.clock.Advance(store.IdleWorkerGrace)
			r.tick(t)
			r.stopped(t, true)
		})
	}
}

func TestReviewNewWorkCancelsOnlyAutomaticStops(t *testing.T) {
	for _, automatic := range []bool{false, true} {
		t.Run(map[bool]string{false: "owner", true: "automatic"}[automatic], func(t *testing.T) {
			r := newIdleRig(t)
			s, err := r.GetSession(r.ctx, r.worker.LaneID)
			if err != nil {
				t.Fatal(err)
			}
			req := store.StopRequest{Mode: store.StopGraceful, By: store.OwnerActor(owner)}
			if automatic {
				req.IdleStateAt = s.StateAt
				req.By = store.SystemActor
			}
			if _, _, err := r.RequestStop(r.ctx, s.LaneID, req); err != nil {
				t.Fatal(err)
			}
			if err := r.InvalidateIdleWorker(r.ctx, s.LaneID); err != nil {
				t.Fatal(err)
			}
			r.stopped(t, !automatic)
		})
	}
}

func TestReviewIdleStopPersistsWorktreeRetention(t *testing.T) {
	r := newIdleRig(t)
	r.tick(t)
	r.clock.Advance(30 * time.Minute)
	r.tick(t)
	r.admit(t, r.warning(t))
	r.clock.Advance(store.IdleWorkerGrace)
	r.tick(t)
	s, err := r.GetSession(r.ctx, r.worker.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	if !s.StopKeepWorktree || s.StopIdleStateAt == nil {
		t.Fatalf("idle stop did not persist retention: keep=%v evidence=%v", s.StopKeepWorktree, s.StopIdleStateAt)
	}
}
