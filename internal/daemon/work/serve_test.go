package work

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// fakeReader answers what the test sets, and counts its reads.
type fakeReader struct {
	mu         sync.Mutex
	items      []protocol.WorkItem
	err        error
	dropped    int
	lowerBound bool
	reads      atomic.Int32
}

func (f *fakeReader) set(items []protocol.WorkItem, err error) {
	f.mu.Lock()
	f.items, f.err = items, err
	f.mu.Unlock()
}

func (f *fakeReader) Snapshot(context.Context) (snapshot, error) {
	f.reads.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return snapshot{}, f.err
	}
	var s snapshot
	s.dropped, s.droppedLowerBound = f.dropped, f.lowerBound
	for _, it := range f.items {
		s.add(it, nil)
	}
	return s, nil
}

func (f *fakeReader) Item(_ context.Context, id string) (protocol.WorkItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, it := range f.items {
		if it.ID == id {
			it.Body = "# " + id
			return it, nil
		}
	}
	return protocol.WorkItem{}, readErr(protocol.CodeNotFound, "no such item")
}

// console is the test's end of a relay: it reads atcd's frames into a channel.
type console struct {
	t      *testing.T
	conn   *websocket.Conn
	frames chan protocol.Frame
	closed chan struct{}
}

func serveFor(t *testing.T, reader Reader, once bool) *console {
	t.Helper()
	labdSide := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		labdSide <- conn
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	consoleConn, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	atcd := <-labdSide
	c := &console{t: t, conn: consoleConn, frames: make(chan protocol.Frame, 64), closed: make(chan struct{})}
	go func() {
		defer close(c.closed)
		for {
			_, data, err := consoleConn.Read(ctx)
			if err != nil {
				return
			}
			frame, err := protocol.DecodeDaemonFrame(data)
			if err != nil {
				t.Errorf("atcd sent %s: %v", data, err)
				return
			}
			c.frames <- frame
		}
	}()
	done := make(chan struct{})
	go func() {
		defer close(done)
		Serve(ctx, atcd, once, func() (Reader, error) { return reader, nil }, Timing{Every: 100 * time.Millisecond})
	}()
	t.Cleanup(func() { cancel(); <-done })
	return c
}

func (c *console) next(within time.Duration) protocol.Frame {
	c.t.Helper()
	select {
	case f := <-c.frames:
		return f
	case <-time.After(within):
		c.t.Fatal("no frame arrived")
		return nil
	}
}

func (c *console) none(during time.Duration) {
	c.t.Helper()
	select {
	case f := <-c.frames:
		c.t.Fatalf("a frame arrived: %#v", f)
	case <-time.After(during):
	}
}

func (c *console) send(f protocol.Frame) {
	c.t.Helper()
	data, err := protocol.EncodeFrame(f)
	if err != nil {
		c.t.Fatal(err)
	}
	if err := c.conn.Write(context.Background(), websocket.MessageText, data); err != nil {
		c.t.Fatal(err)
	}
}

func todo(id string) protocol.WorkItem {
	return protocol.WorkItem{ID: id, Title: id, State: protocol.WorkTodo, StateLabel: "todo"}
}

// A snapshot only when the read differs; an error once, then the snapshot again when the read works; an item on
// request.
func TestARelaySendsOnlyWhatChanged(t *testing.T) {
	reader := &fakeReader{}
	reader.set([]protocol.WorkItem{todo("A")}, nil)
	c := serveFor(t, reader, false)
	if snap, ok := c.next(time.Second).(protocol.WorkSnapshot); !ok || len(snap.Items) != 1 {
		t.Fatalf("first frame = %#v", snap)
	}
	c.none(350 * time.Millisecond)
	if reader.reads.Load() < 3 {
		t.Errorf("reads = %d: atcd did not keep reading", reader.reads.Load())
	}

	reader.set([]protocol.WorkItem{todo("A"), todo("B")}, nil)
	if snap := c.next(time.Second).(protocol.WorkSnapshot); len(snap.Items) != 2 {
		t.Fatalf("changed snapshot = %+v", snap)
	}

	reader.set(nil, readErr(protocol.WorkErrBdFailed, "bd failed: boom"))
	if e := c.next(time.Second).(protocol.ErrorFrame); e.Code != protocol.WorkErrBdFailed || e.ReqID != "" {
		t.Fatalf("error = %+v", e)
	}
	c.none(300 * time.Millisecond)
	reader.set([]protocol.WorkItem{todo("A"), todo("B")}, nil)
	if snap, ok := c.next(time.Second).(protocol.WorkSnapshot); !ok || len(snap.Items) != 2 {
		t.Fatalf("after the error = %#v", snap)
	}

	c.send(protocol.NewItemRequest("r1", "B"))
	if res := c.next(time.Second).(protocol.ItemResult); res.ReqID != "r1" || res.Item.Body != "# B" {
		t.Fatalf("item = %+v", res)
	}
	c.send(protocol.NewItemRequest("r2", "Z"))
	if e := c.next(time.Second).(protocol.ErrorFrame); e.ReqID != "r2" || e.Code != protocol.CodeNotFound {
		t.Fatalf("unknown item = %+v", e)
	}
}

// A refresh reads at once, but at most once every RefreshAtMost.
func TestARefreshReadsAtMostEveryTwoSeconds(t *testing.T) {
	reader := &fakeReader{}
	reader.set([]protocol.WorkItem{todo("A")}, nil)
	labdSide := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		labdSide <- conn
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	go func() {
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
	}()
	done := make(chan struct{})
	go func() {
		defer close(done)
		Serve(ctx, <-labdSide, false, func() (Reader, error) { return reader, nil }, Timing{Every: time.Hour})
	}()
	waitReads := func(n int32, within time.Duration) bool {
		deadline := time.Now().Add(within)
		for time.Now().Before(deadline) {
			if reader.reads.Load() >= n {
				return true
			}
			time.Sleep(10 * time.Millisecond)
		}
		return false
	}
	if !waitReads(1, time.Second) {
		t.Fatal("no first read")
	}
	refresh, _ := protocol.EncodeFrame(protocol.NewRefresh())
	for range 5 {
		if err := conn.Write(ctx, websocket.MessageText, refresh); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(time.Second)
	if n := reader.reads.Load(); n != 1 {
		t.Errorf("reads 1 s after five refreshes = %d, want 1", n)
	}
	if !waitReads(2, 2*time.Second) {
		t.Error("the refresh never read")
	}
	time.Sleep(500 * time.Millisecond)
	if n := reader.reads.Load(); n != 2 {
		t.Errorf("five refreshes read %d times, want 2 in all", n)
	}
	cancel()
	<-done
}

// once ends the relay after its first snapshot, with exit detached.
func TestAOnceRelayEndsAfterItsFirstRead(t *testing.T) {
	reader := &fakeReader{}
	reader.set([]protocol.WorkItem{todo("A")}, nil)
	c := serveFor(t, reader, true)
	if _, ok := c.next(time.Second).(protocol.WorkSnapshot); !ok {
		t.Fatal("no snapshot")
	}
	if e, ok := c.next(time.Second).(protocol.Exit); !ok || e.Reason != protocol.ExitDetached {
		t.Fatalf("exit = %#v", e)
	}
	select {
	case <-c.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("the socket stayed open")
	}
}

// A change of dropped_lower_bound alone is a change: the console must hear that an exact count became a guess.
func TestARelaySendsWhenOnlyTheLowerBoundFlagChanges(t *testing.T) {
	reader := &fakeReader{}
	reader.set([]protocol.WorkItem{todo("A")}, nil)
	reader.mu.Lock()
	reader.dropped = 1
	reader.mu.Unlock()
	c := serveFor(t, reader, false)
	if snap, ok := c.next(time.Second).(protocol.WorkSnapshot); !ok || snap.Dropped != 1 || snap.DroppedLowerBound {
		t.Fatalf("first frame = %#v", snap)
	}
	reader.mu.Lock()
	reader.lowerBound = true
	reader.mu.Unlock()
	snap, ok := c.next(time.Second).(protocol.WorkSnapshot)
	if !ok || snap.Dropped != 1 || !snap.DroppedLowerBound || len(snap.Items) != 1 {
		t.Fatalf("frame after only the flag changed = %#v", snap)
	}
}
