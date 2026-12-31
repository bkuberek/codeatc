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
	"github.com/bkuberek/codeatc/internal/testwait"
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
	return serveWith(t, reader, once, Timing{Every: 100 * time.Millisecond})
}

// serveWith is serveFor with the relay's timing.
func serveWith(t *testing.T, reader Reader, once bool, timing Timing) *console {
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
		Serve(ctx, atcd, once, func() (Reader, error) { return reader, nil }, timing)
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

// relayClock is a relay's clock in a test: Now moves only when the test advances it, and each wait of a refresh is
// handed to the test, which fires it.
type relayClock struct {
	mu    sync.Mutex
	now   time.Time
	waits chan relayWait
}

// relayWait is one wait the relay asked for.
type relayWait struct {
	d    time.Duration
	fire chan time.Time
}

func newRelayClock() *relayClock {
	return &relayClock{now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), waits: make(chan relayWait, 8)}
}

func (c *relayClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *relayClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func (c *relayClock) after(d time.Duration) <-chan time.Time {
	w := relayWait{d: d, fire: make(chan time.Time, 1)}
	c.waits <- w
	return w.fire
}

// wait returns the next wait the relay asks for.
func (c *relayClock) wait(t *testing.T) relayWait {
	t.Helper()
	select {
	case w := <-c.waits:
		return w
	case <-time.After(10 * time.Second):
		t.Fatal("the relay never waited")
		return relayWait{}
	}
}

// timing is the relay's timing on this clock: its own reads never come by themselves.
func (c *relayClock) timing() Timing { return Timing{Every: time.Hour, Now: c.Now, After: c.after} }

// refreshed sends n refreshes, and then an item request whose answer says the relay has taken every refresh in.
func (c *console) refreshed(n int, reqID string) {
	c.t.Helper()
	for range n {
		c.send(protocol.NewRefresh())
	}
	c.send(protocol.NewItemRequest(reqID, "nowhere"))
	deadline := time.After(10 * time.Second)
	for {
		select {
		case f := <-c.frames:
			if e, ok := f.(protocol.ErrorFrame); ok && e.ReqID == reqID {
				return
			}
		case <-deadline:
			c.t.Fatalf("no answer to %s", reqID)
		}
	}
}

// waitReads waits until the reader was read n times.
func waitReads(t *testing.T, reader *fakeReader, n int32) {
	t.Helper()
	if !testwait.Until(10*time.Second, time.Millisecond, func() bool { return reader.reads.Load() >= n }) {
		t.Fatalf("the reader was read %d times, want %d", reader.reads.Load(), n)
	}
}

// A refresh reads at once, but at most once every RefreshAtMost.
func TestARefreshReadsAtMostEveryTwoSeconds(t *testing.T) {
	reader := &fakeReader{}
	reader.set([]protocol.WorkItem{todo("A")}, nil)
	clock := newRelayClock()
	c := serveWith(t, reader, false, clock.timing())
	if _, ok := c.next(10 * time.Second).(protocol.WorkSnapshot); !ok {
		t.Fatal("no first snapshot")
	}
	// Five refreshes right after the read wait out the whole window, and then read once.
	c.refreshed(5, "r1")
	w := clock.wait(t)
	if w.d != RefreshAtMost {
		t.Fatalf("a burst right after a read waits %v, want %v", w.d, RefreshAtMost)
	}
	if n := reader.reads.Load(); n != 1 {
		t.Fatalf("reads before the window ended = %d, want 1", n)
	}
	clock.Advance(RefreshAtMost)
	w.fire <- clock.Now()
	waitReads(t, reader, 2)
	// What is left of the burst, and another refresh, wait a whole window from that read: no third read comes
	// before it ends.
	c.refreshed(1, "r2")
	w = clock.wait(t)
	if w.d != RefreshAtMost {
		t.Fatalf("a refresh right after the second read waits %v, want %v", w.d, RefreshAtMost)
	}
	if n := reader.reads.Load(); n != 2 {
		t.Fatalf("five refreshes and one more read %d times before the window ended, want 2", n)
	}
}

// A refresh waits only what is left of the window, and reads at once after it.
func TestARefreshWaitsOnlyTheRestOfTheWindow(t *testing.T) {
	reader := &fakeReader{}
	reader.set([]protocol.WorkItem{todo("A")}, nil)
	clock := newRelayClock()
	c := serveWith(t, reader, false, clock.timing())
	if _, ok := c.next(10 * time.Second).(protocol.WorkSnapshot); !ok {
		t.Fatal("no first snapshot")
	}
	clock.Advance(RefreshAtMost / 4)
	c.refreshed(1, "r1")
	w := clock.wait(t)
	if want := RefreshAtMost - RefreshAtMost/4; w.d != want {
		t.Fatalf("a refresh a quarter into the window waits %v, want %v", w.d, want)
	}
	clock.Advance(w.d)
	w.fire <- clock.Now()
	waitReads(t, reader, 2)
	// A whole window after that read, a refresh reads without waiting.
	clock.Advance(RefreshAtMost)
	c.refreshed(1, "r2")
	waitReads(t, reader, 3)
	select {
	case w := <-clock.waits:
		t.Fatalf("a refresh after the window waited %v", w.d)
	default:
	}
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
