package work

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestCanceledFirstSubscriberDoesNotPublishHub(t *testing.T) {
	m := New()
	m.st = storetest.New(t)
	target := target{kind: protocol.TrackerFiles, err: protocol.NewError(protocol.WorkErrNoMachine, "choose a tracker machine")}
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // target resolution completed, but the initial session read is canceled
	if h, err := m.acquireTarget(ctx, "example", target); h != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled acquisition: hub=%p err=%v", h, err)
	}
	m.mu.Lock()
	published := m.hubs["example"]
	m.mu.Unlock()
	if published != nil {
		t.Fatal("canceled first subscriber published an unstarted hub")
	}
	h, err := m.acquireTarget(t.Context(), "example", target)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { h.release(); h.close() }()
	if h.view().Error == nil {
		t.Fatal("second subscriber did not start its hub: tracker failure was silently empty")
	}
}

func TestConcurrentFirstSubscribersShareInitializedHub(t *testing.T) {
	m := New()
	m.st = storetest.New(t)
	target := target{kind: protocol.TrackerFiles, err: protocol.NewError(protocol.WorkErrNoMachine, "choose a tracker machine")}
	const subscribers = 16
	start := make(chan struct{})
	hubs := make(chan *hub, subscribers)
	var wg sync.WaitGroup
	for range subscribers {
		wg.Go(func() {
			<-start
			h, err := m.acquireTarget(t.Context(), "example", target)
			if err != nil {
				t.Error(err)
				return
			}
			hubs <- h
		})
	}
	close(start)
	wg.Wait()
	close(hubs)
	var shared *hub
	for h := range hubs {
		if shared == nil {
			shared = h
		}
		if h != shared {
			t.Error("concurrent subscribers received different hubs")
		}
		h.release()
	}
	if shared != nil {
		shared.close()
	}
}
