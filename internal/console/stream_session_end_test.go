package console_test

import (
	"net/http"
	"testing"
	"time"
)

// An owner's event stream ends with the session that opened it (security.md, "Owner sign-in"): after sign-out, and
// after the 12-hour expiry, the stream opened before delivers no new event and closes.
func TestTheEventStreamEndsWithItsSession(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func(t *testing.T, h *harness, o *browser)
	}{
		{"sign-out", func(t *testing.T, _ *harness, o *browser) {
			if r := o.send(http.MethodDelete, "/v1/session", nil); r.StatusCode != http.StatusNoContent {
				t.Fatalf("sign-out = %d", r.StatusCode)
			}
		}},
		{"expiry", func(_ *testing.T, h *harness, _ *browser) {
			h.clock.Advance(13 * time.Hour)
			h.con.Hub().Poke()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			o := h.owner()
			_, frames := openEventStream(t, o, "/v1/events/stream")
			tc.end(t, h, o)
			if r := o.get("/v1/session"); r.StatusCode != http.StatusUnauthorized {
				t.Fatalf("after the session ended, GET /v1/session = %d", r.StatusCode)
			}
			appendEvent(t, h, "console.after_session_end")
			h.con.Hub().Poke()
			deadline := time.After(5 * time.Second)
			for {
				select {
				case f, ok := <-frames:
					if !ok {
						return
					}
					if f.Event == "event" {
						t.Fatalf("the stream of an ended session still delivered %s: %s", f.ID, f.Data)
					}
				case <-deadline:
					t.Fatal("the stream of an ended session is still open")
				}
			}
		})
	}
}

// Signing out ends the streams of that session only: another browser's stream keeps delivering.
func TestSigningOutLeavesAnotherSessionsStreamOpen(t *testing.T) {
	h := newHarness(t)
	leaving, staying := h.owner(), h.owner()
	_, frames := openEventStream(t, staying, "/v1/events/stream")
	if r := leaving.send(http.MethodDelete, "/v1/session", nil); r.StatusCode != http.StatusNoContent {
		t.Fatalf("sign-out = %d", r.StatusCode)
	}
	appendEvent(t, h, "console.still_streaming")
	h.con.Hub().Poke()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case f, ok := <-frames:
			if !ok {
				t.Fatal("another session's sign-out ended this stream")
			}
			if f.Event == "event" {
				return
			}
		case <-deadline:
			t.Fatal("the other session's stream delivered nothing")
		}
	}
}
