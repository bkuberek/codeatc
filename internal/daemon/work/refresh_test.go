package work

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// heldReader answers its first read at once and holds every later read until released. It records the branch hints
// Serve hands it, as the heads reader takes them.
type heldReader struct {
	reads   atomic.Int32
	started chan struct{}
	release chan struct{}

	mu    sync.Mutex
	hints [][]protocol.WorkBranch
}

func newHeldReader() *heldReader {
	return &heldReader{started: make(chan struct{}, 1), release: make(chan struct{})}
}

func (r *heldReader) Snapshot(ctx context.Context) (snapshot, error) {
	var s snapshot
	s.add(protocol.WorkItem{ID: "B4", Title: "B4", State: protocol.WorkTodo, StateLabel: "todo"}, nil)
	if r.reads.Add(1) == 1 {
		return s, nil
	}
	select {
	case r.started <- struct{}{}:
	default:
	}
	select {
	case <-r.release:
		return s, nil
	case <-ctx.Done():
		return snapshot{}, ctx.Err()
	}
}

func (r *heldReader) Item(context.Context, string) (protocol.WorkItem, error) {
	return protocol.WorkItem{}, readErr(protocol.CodeNotFound, "no such item")
}

func (r *heldReader) setBranches(branches []protocol.WorkBranch) {
	r.mu.Lock()
	r.hints = append(r.hints, branches)
	r.mu.Unlock()
}

func (r *heldReader) lastHints() ([]protocol.WorkBranch, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.hints) == 0 {
		return nil, false
	}
	return r.hints[len(r.hints)-1], true
}

// A refresh that arrives during a slow read must not stop atcd reading the socket: pings are still answered
// (Q5 item 5). The console's hub sends branches on every refresh; [] decodes as a non-nil slice.
func TestRefreshDuringSlowReadStillAnswersPings(t *testing.T) {
	r := newHeldReader()
	c := serveFor(t, r, false)
	if _, ok := c.next(5 * time.Second).(protocol.WorkSnapshot); !ok {
		t.Fatal("no first snapshot")
	}
	<-r.started // the second read is now running
	c.send(protocol.Refresh{Type: protocol.FrameRefresh, Branches: []protocol.WorkBranch{}})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := c.conn.Ping(ctx)
	close(r.release)
	if err != nil {
		t.Fatalf("atcd answered no ping while a read was running and a refresh waited: %v", err)
	}
}

// Without a refresh, a slow read never stopped the socket reader.
func TestSlowReadStillAnswersPings(t *testing.T) {
	r := newHeldReader()
	c := serveFor(t, r, false)
	c.next(5 * time.Second)
	<-r.started
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := c.conn.Ping(ctx)
	close(r.release)
	if err != nil {
		t.Fatal(err)
	}
}

// Hints that arrive during a read reach the reader before the next read starts.
func TestRefreshHintsDuringReadReachNextRead(t *testing.T) {
	r := newHeldReader()
	c := serveFor(t, r, false)
	c.next(5 * time.Second)
	<-r.started
	hint := []protocol.WorkBranch{{ItemID: "B4", Branch: "task/b4", Repository: "demo"}}
	c.send(protocol.Refresh{Type: protocol.FrameRefresh, Branches: hint})
	// The socket reader has taken the frame once a ping sent after it is answered.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.conn.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if got, ok := r.lastHints(); ok && len(got) != 0 {
		t.Fatalf("the hints reached the reader during its read: %v", got)
	}
	reads := r.reads.Load()
	r.release <- struct{}{} // finish the held read; the next read takes the hints first
	for r.reads.Load() < reads+1 {
		select {
		case <-r.started:
		case <-ctx.Done():
			t.Fatal("no next read")
		}
	}
	got, ok := r.lastHints()
	close(r.release)
	if !ok || len(got) != 1 || got[0] != hint[0] {
		t.Fatalf("the next read took hints %v, want %v", got, hint)
	}
}
