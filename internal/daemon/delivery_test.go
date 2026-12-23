package daemon_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// fakeDelivery is a Delivery of a test: it records the snapshots of messages it is given, hands the test the host
// it runs with, and can be made to fail its run.
type fakeDelivery struct {
	mu       sync.Mutex
	messages [][]protocol.MessageItem
	hosts    chan daemon.DeliveryHost
	sources  chan daemon.SessionSource
	runs     int
	failRuns int
}

func newFakeDelivery() *fakeDelivery {
	return &fakeDelivery{hosts: make(chan daemon.DeliveryHost, 8), sources: make(chan daemon.SessionSource, 8)}
}

func (f *fakeDelivery) Apply(_ context.Context, d protocol.DesiredState) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messages = append(f.messages, d.Messages)
	return nil
}

func (f *fakeDelivery) Run(ctx context.Context, host daemon.DeliveryHost, sessions daemon.SessionSource) error {
	f.mu.Lock()
	f.runs++
	fail := f.runs <= f.failRuns
	f.mu.Unlock()
	f.hosts <- host
	f.sources <- sessions
	if fail {
		return errors.New("delivery broke")
	}
	<-ctx.Done()
	return nil
}

func (f *fakeDelivery) applied() [][]protocol.MessageItem {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]protocol.MessageItem(nil), f.messages...)
}

func (f *fakeDelivery) host(t *testing.T) daemon.DeliveryHost {
	t.Helper()
	select {
	case host := <-f.hosts:
		return host
	case <-time.After(wait):
		t.Fatal("the delivery was never run")
		return nil
	}
}

// The delivery is given the messages of desired state, and the host it runs with is the daemon's own: it journals
// events and keeps the record of what it did.
func TestDeliveryIsGivenTheMessagesAndTheHostOfTheDaemon(t *testing.T) {
	r := newRig(t)
	delivery := newFakeDelivery()
	r.start(func(c *daemon.Config) { c.Delivery = delivery })
	host := delivery.host(t)
	if sessions := <-delivery.sources; sessions != daemon.SessionSource(r.source) {
		t.Fatalf("the delivery's sessions are %T, not the daemon's source", sessions)
	}

	desired := specDesired(t)
	r.console.SetDesired(desired)
	eventually(t, "the messages to reach the delivery", func() bool {
		for _, batch := range delivery.applied() {
			if len(batch) == len(desired.Messages) && len(batch) > 0 {
				return true
			}
		}
		return false
	})

	// Events go through the daemon's queue, which checks each as the console will.
	ctx := context.Background()
	lane := protocol.NewULID()
	if _, err := host.Emit(ctx, daemon.EventSpec{
		Type: protocol.EventMessageReport, LaneID: lane, Generation: 1,
		Data: protocol.MessageReport{MessageID: protocol.NewULID(), State: protocol.MessageAtWorker},
	}); err != nil {
		t.Fatalf("a message report: %v", err)
	}
	if _, err := host.Emit(ctx, daemon.EventSpec{Type: protocol.EventMessageReport, Data: protocol.MessageReport{State: "queued"}}); !errors.Is(err, daemon.ErrInvalidEvent) {
		t.Fatalf("an invalid report: %v", err)
	}
	eventually(t, "the report to reach the console", func() bool {
		for _, e := range r.console.Events() {
			if e.Type == protocol.EventMessageReport {
				return true
			}
		}
		return false
	})

	// The record of applied items is the journal's, and survives what the delivery does.
	if err := host.SetApplied(ctx, "message:one", "taken"); err != nil {
		t.Fatal(err)
	}
	if err := host.SetApplied(ctx, "message:one", "handed_off"); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := host.Applied(ctx, "message:one"); err != nil || !ok || got != "handed_off" {
		t.Fatalf("Applied = %q %v %v", got, ok, err)
	}
	if items, err := host.AppliedWithPrefix(ctx, "message:"); err != nil || len(items) != 1 {
		t.Fatalf("AppliedWithPrefix = %v, %v", items, err)
	}
	if n, err := host.PruneApplied(ctx, "message:", time.Now().Add(time.Hour)); err != nil || n != 1 {
		t.Fatalf("PruneApplied = %d, %v", n, err)
	}
}

// A delivery that stops with an error is run again after a pause, and the daemon keeps running.
func TestDeliveryThatBreaksIsRunAgain(t *testing.T) {
	r := newRig(t)
	delivery := newFakeDelivery()
	delivery.failRuns = 2
	run := r.start(func(c *daemon.Config) { c.Delivery = delivery })
	for range 3 {
		delivery.host(t)
	}
	delivery.mu.Lock()
	runs := delivery.runs
	delivery.mu.Unlock()
	if runs != 3 {
		t.Fatalf("the delivery ran %d times, want 3", runs)
	}
	if !strings.Contains(r.logs.String(), "message delivery ended; starting it again") {
		t.Errorf("the log does not say the delivery broke:\n%s", r.logs.String())
	}
	if err := run.Stop(); err != nil {
		t.Fatal(err)
	}
}

// With a delivery, the daemon does not say it was asked for messages it does not deliver; without one it does.
func TestMessagesAreWarnedAboutOnlyWhenNothingDeliversThem(t *testing.T) {
	r := newRig(t)
	r.start(func(c *daemon.Config) { c.Delivery = newFakeDelivery() })
	r.console.SetDesired(protocol.DesiredState{Messages: specDesired(t).Messages})
	eventually(t, "the desired state to be read", func() bool { return strings.Contains(r.logs.String(), "desired state read") })
	time.Sleep(50 * time.Millisecond)
	if strings.Contains(r.logs.String(), "does not do yet") {
		t.Errorf("atcd warned that it does not deliver:\n%s", r.logs.String())
	}

	bare := newRig(t)
	bare.start()
	bare.console.SetDesired(protocol.DesiredState{Messages: specDesired(t).Messages})
	eventually(t, "the warning", func() bool {
		return strings.Contains(bare.logs.String(), "messages=") && strings.Contains(bare.logs.String(), "does not do yet")
	})
}
