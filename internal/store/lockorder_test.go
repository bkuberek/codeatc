package store_test

import (
	"context"
	"sync"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
)

// Write transactions that lock the same rows in opposite orders can deadlock. Ending a session settles its open
// messages, which appends events, before it moves the machine's revision; asking for a stop moves the revision
// before it appends its event; a batch of uploads locks the machine and then the sessions. The store therefore
// takes the events lock before anything else in every write transaction, and these never wait for each other's rows.
func TestWriteTransactionsOfOneMachineDoNotDeadlock(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	for i := 0; i < 12; i++ {
		ending := f.observed(t, m.ID, 1000+2*i)
		stopping := f.observed(t, m.ID, 1001+2*i)
		if _, _, err := f.CreateMessage(f.ctx, store.NewMessage{
			Address: "lane:" + ending.LaneID, ToLaneID: ending.LaneID, FromKind: store.FromOwner, FromID: owner,
			SenderSeq: int64(i + 1), Kind: store.MsgNotice, Body: "settle me",
		}); err != nil {
			t.Fatal(err)
		}

		var wg sync.WaitGroup
		errs := make(chan error, 3)
		run := func(fn func() error) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := fn(); err != nil {
					errs <- err
				}
			}()
		}
		run(func() error {
			_, _, err := f.EndSession(f.ctx, ending.LaneID, store.EndParams{Reason: store.EndExited})
			return err
		})
		run(func() error {
			_, _, err := f.RequestStop(f.ctx, stopping.LaneID, store.StopRequest{Mode: store.StopKill, By: store.OwnerActor(owner), ObservedConfirmed: true})
			return err
		})
		run(func() error {
			return f.InTx(f.ctx, func(ctx context.Context, tx *store.Tx) error {
				if _, err := tx.LockMachine(ctx, m.ID); err != nil {
					return err
				}
				_, err := tx.GetSession(ctx, stopping.LaneID)
				if err != nil {
					return err
				}
				_, _, err = tx.SetSessionState(ctx, stopping.LaneID, store.StateChange{To: store.StateWorking})
				return err
			})
		})
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("round %d: %v", i, err)
		}
	}
}
