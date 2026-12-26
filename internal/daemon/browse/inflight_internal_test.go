package browse

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// A request's last frame that waits behind a write that does not finish keeps its slot: with the socket stuck, the
// relay holds at most protocol.MaxFilesInFlight answers waiting to be written, and refuses the next request busy
// (files.md, "Limits"). Only the frame that holds the socket has given its slot up.
func TestALastFrameWaitingBehindAStuckWriteKeepsItsSlot(t *testing.T) {
	stuck := make(chan struct{})
	writing := make(chan struct{}, 1)
	waiting := make(chan string, 16)
	var mu sync.Mutex
	var written []protocol.Frame
	s := &server{
		slots: make(chan struct{}, protocol.MaxFilesInFlight),
		write: func(_ context.Context, data []byte) error {
			select {
			case writing <- struct{}{}:
			default:
			}
			<-stuck
			f, err := protocol.DecodeDaemonFrame(data)
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			written = append(written, f)
			mu.Unlock()
			return nil
		},
		waiting: func(f protocol.Frame) {
			switch f := f.(type) {
			case protocol.RootsResult:
				waiting <- f.ReqID
			case protocol.ErrorFrame:
				waiting <- f.ReqID
			}
		},
	}
	p := Project{ID: protocol.NewULID(), Registry: func() []protocol.ProjectRef { return nil }}
	ctx := t.Context()
	var wg sync.WaitGroup
	next := func(want string) {
		t.Helper()
		select {
		case got := <-waiting:
			if got != want {
				t.Fatalf("the frame waiting for the socket answers %s, want %s", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("no frame of %s waits for the socket", want)
		}
	}

	// The first answer takes the socket, gives its slot up, and its write does not finish.
	s.request(ctx, p, protocol.NewRoots("a"), &wg)
	next("a")
	select {
	case <-writing:
	case <-time.After(10 * time.Second):
		t.Fatal("the first answer never reached the socket")
	}
	if n := len(s.slots); n != 0 {
		t.Fatalf("slots held while the first answer is written = %d, want 0", n)
	}
	// The next two answers wait for the socket, each with its slot.
	for i, id := range []string{"b", "c"} {
		s.request(ctx, p, protocol.NewRoots(id), &wg)
		next(id)
		if n := len(s.slots); n != i+1 {
			t.Fatalf("slots held with %d answers waiting = %d", i+1, n)
		}
	}
	// A fourth is refused busy: the refusal waits for the socket too, as the read loop would.
	refused := make(chan struct{})
	go func() {
		defer close(refused)
		s.request(ctx, p, protocol.NewRoots("d"), &wg)
	}()
	next("d")

	close(stuck)
	<-refused
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	answers := map[string]string{}
	for _, f := range written {
		switch f := f.(type) {
		case protocol.RootsResult:
			answers[f.ReqID] = "roots"
		case protocol.ErrorFrame:
			answers[f.ReqID] = f.Code
		}
	}
	want := map[string]string{"a": "roots", "b": "roots", "c": "roots", "d": protocol.CodeBusy}
	if len(answers) != len(want) {
		t.Fatalf("answers = %v, want %v", answers, want)
	}
	for id, kind := range want {
		if answers[id] != kind {
			t.Errorf("answer to %s = %q, want %q", id, answers[id], kind)
		}
	}
}
