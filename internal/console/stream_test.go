package console_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// frame is one server-sent event.
type frame struct{ ID, Event, Data string }

// answer is the status line and headers of a stream's answer.
type answer struct {
	StatusCode int
	Header     http.Header
}

// openEventStream opens the owner's event stream and returns its frames. A comment shows as a frame whose Event
// is "comment" and whose Data is its text.
func openEventStream(t *testing.T, b *browser, path string, mutate ...func(*http.Request)) (answer, <-chan frame) {
	t.Helper()
	ctx, cancel := context.WithCancel(b.h.ctx())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.h.srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(console.HeaderTailscaleLogin, b.login)
	req.AddCookie(b.cookie)
	for _, m := range mutate {
		m(req)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return answer{StatusCode: resp.StatusCode, Header: resp.Header}, readFrames(resp.Body)
}

// readFrames parses a server-sent event stream on its own goroutine and closes the channel when it ends.
func readFrames(body io.Reader) <-chan frame {
	frames := make(chan frame, 64)
	go func() {
		defer close(frames)
		var cur frame
		scan := bufio.NewScanner(body)
		scan.Buffer(make([]byte, 1<<20), 1<<20)
		for scan.Scan() {
			line := scan.Text()
			switch {
			case line == "":
				if cur != (frame{}) {
					frames <- cur
				}
				cur = frame{}
			case strings.HasPrefix(line, ":"):
				frames <- frame{Event: "comment", Data: strings.TrimSpace(line[1:])}
			case strings.HasPrefix(line, "id: "):
				cur.ID = line[4:]
			case strings.HasPrefix(line, "event: "):
				cur.Event = line[7:]
			case strings.HasPrefix(line, "data: "):
				cur.Data = line[6:]
			}
		}
	}()
	return frames
}

// nextEvent returns the next frame that is an event, skipping comments.
func nextEvent(t *testing.T, frames <-chan frame) frame {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case f, ok := <-frames:
			if !ok {
				t.Fatal("the stream ended")
			}
			if f.Event != "comment" {
				return f
			}
		case <-deadline:
			t.Fatal("no event came")
		}
	}
}

func appendEvent(t *testing.T, h *harness, typ string) store.Event {
	t.Helper()
	e, err := h.st.AppendEvent(h.ctx(), store.NewEvent{
		Type: typ, Actor: store.OwnerActor(ownerLogin), Subject: store.Subject{Kind: store.SubjectConsole, ID: store.ConsoleSubjectID},
	})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// The browser's live feed starts at the newest event, carries each new one as it is written with its revision as
// the event ID, and a reader that reconnects with the last ID it saw is told what it missed.
func TestTheEventStreamFollowsTheLog(t *testing.T) {
	h := newHarness(t)
	o := h.owner()
	old := appendEvent(t, h, "console.before")

	resp, frames := openEventStream(t, o, "/v1/events/stream")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("answer = %d %v", resp.StatusCode, resp.Header)
	}
	first := appendEvent(t, h, "console.first")
	h.con.Hub().Poke()
	got := nextEvent(t, frames)
	var rec protocol.EventRecord
	if err := json.Unmarshal([]byte(got.Data), &rec); err != nil {
		t.Fatal(err)
	}
	if got.Event != "event" || got.ID != strconv.FormatInt(first.Rev, 10) || rec.Type != "console.first" || rec.Rev != first.Rev ||
		rec.Actor.Kind != "owner" || rec.Subject.Kind != "console" {
		t.Errorf("frame = %+v, record = %+v: the stream starts after %d", got, rec, old.Rev)
	}

	second, third := appendEvent(t, h, "console.second"), appendEvent(t, h, "console.third")
	if a, b := nextEvent(t, frames), nextEvent(t, frames); a.ID != strconv.FormatInt(second.Rev, 10) || b.ID != strconv.FormatInt(third.Rev, 10) {
		t.Errorf("frames %s and %s, want %d and %d, in order", a.ID, b.ID, second.Rev, third.Rev)
	}

	// Reconnecting with the ID of the first event replays the second and the third.
	_, replay := openEventStream(t, o, "/v1/events/stream", func(r *http.Request) { r.Header.Set("Last-Event-ID", strconv.FormatInt(first.Rev, 10)) })
	if a, b := nextEvent(t, replay), nextEvent(t, replay); a.ID != strconv.FormatInt(second.Rev, 10) || b.ID != strconv.FormatInt(third.Rev, 10) {
		t.Errorf("replay %s and %s", a.ID, b.ID)
	}
}

func TestTheEventStreamNeedsTheOwnersSession(t *testing.T) {
	h := newHarness(t)
	req, _ := http.NewRequestWithContext(h.ctx(), http.MethodGet, h.srv.URL+"/v1/events/stream", nil)
	req.Header.Set(console.HeaderTailscaleLogin, ownerLogin)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("a stream with no session = %d", resp.StatusCode)
	}
}

func TestTheEventStreamWritesKeepalivesAfterSilence(t *testing.T) {
	h := newHarness(t, console.WithKeepalive(30*time.Millisecond))
	_, frames := openEventStream(t, h.owner(), "/v1/events/stream")
	deadline := time.After(3 * time.Second)
	comments := 0
	for comments < 2 {
		select {
		case f := <-frames:
			if f.Event == "comment" && f.Data == "still here" {
				comments++
			}
		case <-deadline:
			t.Fatalf("saw %d keepalives", comments)
		}
	}
}
