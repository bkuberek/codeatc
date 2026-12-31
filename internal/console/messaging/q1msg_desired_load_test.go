package messaging_test

import (
	"context"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// A machine's desired state is answered with a few thousand messages queued to it in a project past its 300 an hour
// (messaging.md, "Guards"; X121). store.DesiredMessages used to decide the project hold of every queued message with
// a correlated count of the project's messages of the hour that rank before it, so its cost grew with the square of
// the queued count: the hold is for loops, which keep storing held messages (20 per sender and target in 10 minutes,
// unlimited from the owner's shell), and past atcd's request timeout (protocol.RequestTimeout, 15 s) the machine got
// no desired state at all: not its messages, and not the stop the owner asks for to end the loop.
//
// Before the fix, on SQLite without the race detector, 16,000 messages spread over 47 minutes took more than 15 s
// (4,000 took 1.4 s, 8,000 4.2 s), and 2,500 did under the race detector; Postgres also passed 15 s at 16,000. With
// one cutoff per project the read takes tens of milliseconds.
func TestQ1DesiredStateOfAMachineWithManyHeldMessagesTimesOut(t *testing.T) {
	n := 16000
	if q1Race {
		n = 2500
	}
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("example")
	looping := r.session(alpha, seat{name: "looping", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/looping.sock"})

	// A loop's messages to the session, spread over the last 47 minutes.
	step := 47 * time.Minute / time.Duration(n)
	err := r.st.InTx(r.ctx(), func(ctx context.Context, tx *store.Tx) error {
		for seq := range int64(n) {
			if _, _, err := tx.CreateMessage(ctx, store.NewMessage{
				Address: "lane:" + looping.LaneID, ToLaneID: looping.LaneID, FromKind: store.FromOwner, FromID: ownerLogin, SenderSeq: seq + 1,
				Kind: store.MsgInstruction, Body: "again",
			}); err != nil {
				return err
			}
			r.clock.Advance(step)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The owner stops the looping session.
	if _, _, err := r.st.RequestStop(r.ctx(), looping.LaneID, store.StopRequest{
		Mode: store.StopGraceful, By: store.OwnerActor(ownerLogin), ObservedConfirmed: true,
	}); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	d, err := alpha.client.Desired(r.ctx(), alpha.epoch, 0)
	took := time.Since(start)
	t.Logf("n=%d desired took %v", n, took)
	if err != nil {
		t.Fatalf("with %d messages queued to lane:%s, the machine's desired state is not answered within %v (took %v): %v; "+
			"the owner's stop of that session never reaches its machine", n, looping.LaneID, protocol.RequestTimeout, took.Round(time.Millisecond), err)
	}
	if len(d.Stops) != 1 || len(d.Messages) != protocol.MaxDesiredMessages {
		t.Errorf("desired state = %d stops, %d messages; want 1 stop and %d messages", len(d.Stops), len(d.Messages), protocol.MaxDesiredMessages)
	}
}
