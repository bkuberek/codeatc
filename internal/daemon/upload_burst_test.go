package daemon

import (
	"context"
	"log/slog"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/journal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

type burstUploadLink struct {
	link.Link
	batches chan protocol.UploadRequest
}

func (l burstUploadLink) Upload(_ context.Context, req protocol.UploadRequest) (protocol.UploadReply, error) {
	l.batches <- req
	return protocol.UploadReply{HighWater: req.Events[len(req.Events)-1].Seq}, nil
}

// The burst ends when the test releases the armed settle timer, regardless of disk speed.
// Heartbeats are deliberately absent: their immediate uploads have separate integration tests.
func TestABurstOfEventsIsOneUpload(t *testing.T) {
	j, err := journal.Open(filepath.Join(t.TempDir(), "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = j.Close() })
	queue := NewQueue(j, time.Now)
	queue.SetEpoch(1)
	armed := make(chan chan time.Time, 32)
	batches := make(chan protocol.UploadRequest, 32)
	ctx, cancel := context.WithCancelCause(t.Context())
	e := &epochRun{
		linkLoop: &linkLoop{
			journal: j, queue: queue, now: time.Now, state: &linkState{}, source: NoSource{},
			log: slog.New(slog.DiscardHandler), link: burstUploadLink{batches: batches},
			timing: Timing{makeSettleTimer: func(d time.Duration) (<-chan time.Time, func()) {
				if d != publishSettle {
					t.Errorf("settle duration %s, want %s", d, publishSettle)
				}
				tick := make(chan time.Time, 1)
				armed <- tick
				return tick, func() {}
			}},
		},
		session: protocol.SessionResponse{Epoch: 1}, ctx: ctx, cancel: cancel,
		uploadNow: make(chan struct{}, 1),
	}
	done := make(chan struct{})
	go func() { defer close(done); e.uploads() }()
	t.Cleanup(func() {
		cancel(nil)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("upload loop did not stop")
		}
	})
	emit := func() protocol.Event {
		event, err := queue.Emit(ctx, EventSpec{Type: protocol.EventSessionStopped, LaneID: protocol.NewULID(), Generation: 1,
			Data: protocol.SessionStopped{Mode: "graceful", EndReason: "stopped"}})
		if err != nil {
			t.Fatal(err)
		}
		return event
	}
	events := []protocol.Event{emit()}
	var tick chan time.Time
	select {
	case tick = <-armed:
	case <-time.After(10 * time.Second):
		t.Fatal("settle timer was not armed")
	}
	for range 24 {
		events = append(events, emit())
	}
	select {
	case <-batches:
		t.Fatal("uploaded before the settle timer expired")
	default:
	}
	tick <- time.Now()
	var batch protocol.UploadRequest
	select {
	case batch = <-batches:
	case <-time.After(10 * time.Second):
		t.Fatal("settle expiry did not upload the burst")
	}
	if batch.Epoch != 1 || !reflect.DeepEqual(batch.Events, events) {
		t.Fatalf("upload has epoch %d and %d events; want epoch 1 and all 25 events in order", batch.Epoch, len(batch.Events))
	}
	// Later events leave one wake token. Re-arming proves the entire first drain,
	// including its confirmation, finished; it must not have split the burst.
	select {
	case <-armed:
	case <-time.After(10 * time.Second):
		t.Fatal("upload loop did not finish the drain")
	}
	if got := e.cursor.Load(); got != 25 {
		t.Fatalf("confirmed through %d, want 25", got)
	}
	select {
	case <-batches:
		t.Fatal("the burst took more than one upload")
	default:
	}
}
