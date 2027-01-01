package messaging_test

import (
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
// The messages are stored by one statement, so the test costs little under the race detector, which CI always runs with.
// On the old query 4,000 messages fail on both backends under it (2,000 already do; the record, odd/tasks/X121, has the
// numbers); with one cutoff per project the read takes under a second.
func TestQ1DesiredStateOfAMachineWithManyHeldMessagesAnswersInTime(t *testing.T) {
	n := q1HeldMessages
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("example")
	looping := r.session(alpha, seat{name: "looping", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/looping.sock"})

	// A loop's messages to the session, spread over the last 47 minutes, stored by one statement: the cost under test
	// is the desired read, and CreateMessage once per row would cost minutes under the race detector.
	first := r.clock.Now().UnixMilli()
	step := int64(47 * time.Minute / time.Millisecond / time.Duration(n))
	err := r.st.RawExec(r.ctx(), `
WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM seq WHERE i < CAST($1 AS BIGINT))
INSERT INTO messages (id, address, to_lane_id, thread_id, from_kind, from_id, sender_seq, kind, body, created_at,
  stale_at, expires_at, state, updated_at)
SELECT '01Q100000000' || CAST(10000000000000 + i AS TEXT), 'lane:' || $2, $2, '01Q100000000' || CAST(10000000000000 + i AS TEXT), 'owner', $3, i, 'instruction', 'again', CAST($4 AS BIGINT) + i * $5,
  $4 + 4 * 3600000, $4 + 24 * 3600000, 'queued', CAST($4 AS BIGINT) + i * $5
FROM seq`, n, looping.LaneID, ownerLogin, first, step)
	if err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(47 * time.Minute)
	if err := r.st.RawExec(r.ctx(), "UPDATE machines SET desired_rev = nextval('desired_rev_seq') WHERE id = $1", alpha.id); err != nil {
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

// q1HeldMessages is the number of messages queued to the looping session.
const q1HeldMessages = 4000
