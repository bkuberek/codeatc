package requests

import (
	"container/heap"
	"context"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

// expiryStore is what the expiry loop reads and writes: the store, or a counting fake in its tests.
type expiryStore interface {
	OpenRequestDeadlines(ctx context.Context) ([]store.RequestDeadline, error)
	ExpireRequest(ctx context.Context, id string) (store.Request, bool, error)
}

// maxExpirySleep is the longest the expiry loop sleeps before it compares the wall clock with its deadlines again.
const maxExpirySleep = 60 * time.Second

// deadline is an open request's expiry in the min-heap.
type deadline struct {
	at    int64
	id    string
	index int
}

// deadlines is a min-heap of open requests by expiry, with an index by ID so that an answered or canceled request
// leaves it.
type deadlines struct {
	items []*deadline
	byID  map[string]*deadline
}

func (d deadlines) Len() int { return len(d.items) }
func (d deadlines) Less(i, j int) bool {
	if d.items[i].at != d.items[j].at {
		return d.items[i].at < d.items[j].at
	}
	return d.items[i].id < d.items[j].id
}
func (d deadlines) Swap(i, j int) {
	d.items[i], d.items[j] = d.items[j], d.items[i]
	d.items[i].index, d.items[j].index = i, j
}
func (d *deadlines) Push(x any) {
	item := x.(*deadline)
	item.index = len(d.items)
	d.items = append(d.items, item)
}
func (d *deadlines) Pop() any {
	old := d.items
	item := old[len(old)-1]
	d.items = old[:len(old)-1]
	return item
}

// add puts a deadline in the heap, or moves the one the ID has.
func (d *deadlines) add(id string, at int64) {
	if d.byID == nil {
		d.byID = map[string]*deadline{}
	}
	if item, ok := d.byID[id]; ok {
		item.at = at
		heap.Fix(d, item.index)
		return
	}
	item := &deadline{at: at, id: id}
	heap.Push(d, item)
	d.byID[id] = item
}

// remove takes an ID out of the heap.
func (d *deadlines) remove(id string) {
	if item, ok := d.byID[id]; ok {
		heap.Remove(d, item.index)
		delete(d.byID, id)
	}
}

// due pops every deadline at or before now.
func (d *deadlines) due(now int64) []string {
	var ids []string
	for len(d.items) > 0 && d.items[0].at <= now {
		item := heap.Pop(d).(*deadline)
		delete(d.byID, item.id)
		ids = append(ids, item.id)
	}
	return ids
}

// next is the earliest deadline, and false when there is none.
func (d *deadlines) next() (int64, bool) {
	if len(d.items) == 0 {
		return 0, false
	}
	return d.items[0].at, true
}

// push keeps a new request's deadline, and wakes the loop when it is the earliest.
func (m *Module) push(id string, at int64) {
	m.mu.Lock()
	m.deadlines.add(id, at)
	m.mu.Unlock()
	m.kick()
}

// closed forgets an answered or canceled request's deadline and tells the browsers.
func (m *Module) closed(id string) {
	m.mu.Lock()
	m.deadlines.remove(id)
	m.mu.Unlock()
	m.poke()
}

func (m *Module) kick() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// expiryLoop expires the requests whose time is up (owner-requests.md, "Expiry"). It reads the open requests once
// at start, then keeps their deadlines in memory and sleeps until the earliest, at most maxExpirySleep at a time; no
// query runs while it waits. Each due request expires in its own transaction, and one an answer closed in between
// changes nothing. It stops when the console closes.
func (m *Module) expiryLoop(ctx context.Context) {
	open, err := m.expiry.OpenRequestDeadlines(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("the open requests could not be read; their expiry waits for the next start", "error", err)
		}
	} else {
		m.mu.Lock()
		for _, d := range open {
			m.deadlines.add(d.ID, d.ExpiresAt)
		}
		m.mu.Unlock()
	}
	close(m.loaded)
	for {
		m.expireDue(ctx)
		sleep := m.maxSleep
		m.mu.Lock()
		if at, ok := m.deadlines.next(); ok {
			sleep = min(sleep, max(time.Duration(at-m.now().UnixMilli())*time.Millisecond, 0))
		}
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-m.wake:
		case <-m.after(sleep):
		}
	}
}

// expireDue expires every request whose deadline has passed.
func (m *Module) expireDue(ctx context.Context) {
	m.mu.Lock()
	ids := m.deadlines.due(m.now().UnixMilli())
	m.mu.Unlock()
	expired := false
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		r, moved, err := m.expiry.ExpireRequest(ctx, id)
		switch {
		case err != nil:
			if ctx.Err() == nil {
				m.log.Warn("a request could not be expired; it is tried again in a minute", "request", id, "error", err)
				m.mu.Lock()
				m.deadlines.add(id, m.now().Add(maxExpirySleep).UnixMilli())
				m.mu.Unlock()
			}
		case moved:
			expired = true
		case r.Open():
			// Not yet due by the store's clock: keep it, a moment later, so the loop does not spin.
			m.mu.Lock()
			m.deadlines.add(id, max(r.ExpiresAt, m.now().UnixMilli()+1))
			m.mu.Unlock()
		}
	}
	if expired {
		m.poke()
	}
}
