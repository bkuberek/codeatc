package console

import "sync"

// Hub wakes the streams that wait for a change. A change commits first and pokes after, so a stream that wakes
// reads what changed. A poke is only a nudge: every stream also looks on its own timer, which is what makes a
// missed poke cost latency and never correctness, as the worker protocol requires of the watch stream.
//
// The console polls instead of using LISTEN/NOTIFY (worker-protocol.md, "Watch stream"). There is one console
// process, so the changes it makes itself poke at once, and a dedicated listening connection would add a failure
// mode (a dropped connection loses notifications silently) for a gain of at most one poll interval.
type Hub struct {
	mu       sync.Mutex
	wake     chan struct{}
	browsers int
}

func newHub() *Hub { return &Hub{wake: make(chan struct{})} }

// Poke wakes every stream that is waiting.
func (h *Hub) Poke() {
	h.mu.Lock()
	defer h.mu.Unlock()
	close(h.wake)
	h.wake = make(chan struct{})
}

// Wait returns a channel that closes at the next poke. Take it before reading what the stream shows, so that a
// poke between the read and the wait is not lost.
func (h *Hub) Wait() <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.wake
}

// BrowserOpened counts authenticated event streams, independent of machine watches.
// The returned function releases this browser exactly once.
func (h *Hub) BrowserOpened() func() {
	h.mu.Lock()
	h.browsers++
	h.mu.Unlock()
	h.Poke()
	return sync.OnceFunc(func() {
		h.mu.Lock()
		h.browsers--
		h.mu.Unlock()
		h.Poke()
	})
}

// HasBrowsers reports whether any owner browser event stream is connected.
func (h *Hub) HasBrowsers() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.browsers > 0
}
