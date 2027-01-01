package work

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// Several viewers deferring the same change to the end of the sessions interval read it once between them: the
// first deferred read covers it, and the others read nothing (work.md, "Sessions on an item").
func TestViewersDeferringOneChangeReadItOnce(t *testing.T) {
	var reads atomic.Int32
	m := New(WithTiming(time.Second, time.Second, time.Hour), WithAfterRequestsRead(func() { reads.Add(1) }))
	m.st = storetest.New(t)
	tg := target{kind: protocol.TrackerFiles, err: protocol.NewError(protocol.WorkErrNoMachine, "choose a tracker machine")}
	h, err := m.acquireTarget(t.Context(), "example", tg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { h.release(); h.close() }()
	if n := reads.Load(); n != 1 {
		t.Fatalf("reads as the view opened = %d, want 1", n)
	}
	const viewers = 8
	readAll := func(changed time.Time) (deferred int) {
		var wg sync.WaitGroup
		var mu sync.Mutex
		for range viewers {
			wg.Go(func() {
				wait, err := h.readAfter(t.Context(), changed)
				if err != nil {
					t.Error(err)
				}
				if wait > 0 {
					mu.Lock()
					deferred++
					mu.Unlock()
				}
			})
		}
		wg.Wait()
		return deferred
	}
	// A burst of wakes inside the interval: every viewer defers, and nothing is read.
	changed := time.Now()
	if d := readAll(changed); d != viewers {
		t.Fatalf("viewers deferring a change inside the interval = %d, want %d", d, viewers)
	}
	if n := reads.Load(); n != 1 {
		t.Fatalf("reads inside the interval = %d, want 1", n)
	}
	// The interval ends and every viewer's deferred read comes due together: one reads, the rest see it covered.
	h.mu.Lock()
	h.readAt = h.readAt.Add(-2 * time.Hour)
	h.mu.Unlock()
	if d := readAll(changed); d != 0 {
		t.Fatalf("viewers deferring again at the interval's end = %d, want 0", d)
	}
	if n := reads.Load(); n != 2 {
		t.Fatalf("reads at the interval's end = %d, want 2", n)
	}
	// A change after that read is not covered by it, and is deferred again rather than lost.
	if d := readAll(time.Now()); d != viewers {
		t.Fatalf("viewers deferring a later change = %d, want %d", d, viewers)
	}
}
