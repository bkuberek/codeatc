package link_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// recv reads a hint, or fails after a second.
func recv(t *testing.T, hints <-chan int64) (int64, bool) {
	t.Helper()
	select {
	case rev, ok := <-hints:
		return rev, ok
	case <-time.After(5 * time.Second):
		t.Fatal("no hint within 5 seconds")
		return 0, false
	}
}

func TestWatchDeliversHintsAndEndsWithTheStream(t *testing.T) {
	console := newFakeConsole()
	console.handle(protocol.PatternWatch, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		flusher := w.(http.Flusher)
		_, _ = w.Write([]byte(protocol.WatchKeepaliveComment))
		flusher.Flush()
		_, _ = w.Write(protocol.WatchHint(4190))
		flusher.Flush()
		_, _ = w.Write(protocol.WatchHint(4191))
		flusher.Flush()
	})
	client := newClient(t, console.serve(t).URL)
	hints, err := client.Watch(t.Context(), 7, 4182)
	if err != nil {
		t.Fatal(err)
	}
	var got []int64
	for {
		rev, ok := recv(t, hints)
		if !ok {
			break
		}
		got = append(got, rev)
	}
	if len(got) == 0 || got[len(got)-1] != 4191 {
		t.Errorf("hints %v, want to end with 4191", got)
	}
	req := console.last(t)
	if req.Epoch != "7" || req.LastEventID != "4182" || req.Authorization != "Bearer "+testCredential {
		t.Errorf("watch request %+v", req)
	}
}

// A reader that does not read loses old hints and keeps the newest, which is all a hint says.
func TestWatchKeepsTheNewestHintForASlowReader(t *testing.T) {
	console := newFakeConsole()
	done := make(chan struct{})
	console.handle(protocol.PatternWatch, func(w http.ResponseWriter, _ *http.Request) {
		flusher := w.(http.Flusher)
		for rev := int64(1); rev <= 50; rev++ {
			_, _ = w.Write(protocol.WatchHint(rev))
		}
		flusher.Flush()
		<-done
	})
	client := newClient(t, console.serve(t).URL)
	hints, err := client.Watch(t.Context(), 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { close(done) })
	time.Sleep(300 * time.Millisecond)
	if rev, _ := recv(t, hints); rev != 50 {
		t.Errorf("the reader got hint %d, want the newest, 50", rev)
	}
}

func TestWatchTreatsASilentStreamAsDead(t *testing.T) {
	console := newFakeConsole()
	release := make(chan struct{})
	console.handle(protocol.PatternWatch, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(protocol.WatchHint(1))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	client := newClient(t, console.serve(t).URL, link.WithWatchIdle(150*time.Millisecond))
	hints, err := client.Watch(t.Context(), 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { close(release) })
	if rev, ok := recv(t, hints); !ok || rev != 1 {
		t.Fatalf("first hint %d, %v", rev, ok)
	}
	start := time.Now()
	if _, ok := recv(t, hints); ok {
		t.Fatal("a hint arrived on a silent stream")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("a silent stream took %s to be declared dead", elapsed)
	}
}

// Comments keep a stream alive: a console that writes only keepalives is a console that is there.
func TestWatchStaysAliveOnKeepalives(t *testing.T) {
	console := newFakeConsole()
	console.handle(protocol.PatternWatch, func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		for range 10 {
			_, _ = w.Write([]byte(protocol.WatchKeepaliveComment))
			flusher.Flush()
			select {
			case <-time.After(50 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
		_, _ = w.Write(protocol.WatchHint(77))
		flusher.Flush()
	})
	client := newClient(t, console.serve(t).URL, link.WithWatchIdle(200*time.Millisecond))
	hints, err := client.Watch(t.Context(), 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if rev, ok := recv(t, hints); !ok || rev != 77 {
		t.Errorf("hint %d, %v after keepalives", rev, ok)
	}
}

func TestWatchRefusalsAndMalformedHints(t *testing.T) {
	console := newFakeConsole()
	console.handle(protocol.PatternWatch, func(w http.ResponseWriter, _ *http.Request) {
		protocol.WriteError(w, protocol.NewError(protocol.CodeStaleEpoch, "another process holds the machine"))
	})
	client := newClient(t, console.serve(t).URL)
	if _, err := client.Watch(t.Context(), 1, 0); link.Classify(err).Action != link.ActionReopen {
		t.Errorf("a stale epoch on watch: %v", err)
	}

	broken := newFakeConsole()
	broken.handle(protocol.PatternWatch, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("data: {not json}\n\n"))
	})
	client = newClient(t, broken.serve(t).URL)
	hints, err := client.Watch(t.Context(), 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := recv(t, hints); ok {
		t.Error("a malformed hint was delivered")
	}
}

func TestWatchEndsWhenTheContextEnds(t *testing.T) {
	console := newFakeConsole()
	console.handle(protocol.PatternWatch, func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	client := newClient(t, console.serve(t).URL)
	ctx, cancel := contextWithCancel(t)
	hints, err := client.Watch(ctx, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, ok := recv(t, hints); ok {
		t.Error("a hint arrived after cancel")
	}
}
