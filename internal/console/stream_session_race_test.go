package console_test

import (
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// waitStreamEnds waits on the condition that the stream's channel closes.
func waitStreamEnds(t *testing.T, frames <-chan frame, what string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-frames:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal(what)
		}
	}
}

// A stream that authenticates while its session signs out ends at once, though the sign-out found no hold to end
// (security.md, "Sign-out"). The hook signs the session out between the stream's authentication and its hold.
func TestAStreamOpenedWhileItsSessionSignsOutEndsAtOnce(t *testing.T) {
	var owner atomic.Pointer[browser]
	var fired atomic.Bool
	h := newHarness(t, console.WithAfterAuthenticate(func() {
		o := owner.Load()
		if o == nil || !fired.CompareAndSwap(false, true) {
			return
		}
		if r := o.send(http.MethodDelete, "/v1/session", nil); r.StatusCode != http.StatusNoContent {
			t.Errorf("sign-out = %d", r.StatusCode)
		}
	}))
	o := h.owner()
	owner.Store(o)
	_, frames := openEventStream(t, o, "/v1/events/stream")
	if !fired.Load() {
		t.Fatal("the hook did not run")
	}
	waitStreamEnds(t, frames, "a stream that opened while its session signed out is still open")
}

// A session that is gone from the store, with no sign-out on this console (another console's, or a deleted row),
// ends the stream at the next recheck, which the console's option sets short here.
func TestAStreamEndsWhenItsSessionIsGoneFromTheStore(t *testing.T) {
	h := newHarness(t, console.WithRecheckEvery(10*time.Millisecond))
	o := h.owner()
	_, frames := openEventStream(t, o, "/v1/events/stream")
	if err := h.st.DeleteOwnerSession(h.ctx(), protocol.Digest(o.cookie.Value)); err != nil {
		t.Fatal(err)
	}
	// The owner cache trusts the session for OwnerCacheFor; move the clock past it so that the recheck reads the store.
	h.clock.Advance(console.OwnerCacheFor + time.Second)
	waitStreamEnds(t, frames, "a stream whose session left the store is still open")
}
