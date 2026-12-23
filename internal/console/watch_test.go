package console_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// hint reads a hint, or fails the test when none comes in time.
func hint(t *testing.T, hints <-chan int64) int64 {
	t.Helper()
	select {
	case rev, ok := <-hints:
		if !ok {
			t.Fatal("the watch stream ended")
		}
		return rev
	case <-time.After(3 * time.Second):
		t.Fatal("no hint came")
	}
	return 0
}

func noHint(t *testing.T, hints <-chan int64) {
	t.Helper()
	select {
	case rev, ok := <-hints:
		if ok {
			t.Fatalf("an unexpected hint: %d", rev)
		}
		t.Fatal("the watch stream ended")
	case <-time.After(150 * time.Millisecond):
	}
}

func ended(t *testing.T, hints <-chan int64) {
	t.Helper()
	for {
		select {
		case _, ok := <-hints:
			if !ok {
				return
			}
		case <-time.After(3 * time.Second):
			t.Fatal("the watch stream did not end")
		}
	}
}

// The stream carries hints only: a revision greater than the one the reader holds, as soon as a change commits.
func TestTheWatchStreamHintsEachNewRevision(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	d.mustBeat(report(), nil)
	// The project goes in first: registering it moves every machine's revision in a transaction of its own, so
	// a launch that created it would make two revisions, and the stream could hint both.
	h.project("atc-tower")
	m, _ := h.st.GetMachine(h.ctx(), d.machineID)
	held := m.DesiredRev

	hints, err := d.client.Watch(h.ctx(), d.epoch, held)
	if err != nil {
		t.Fatal(err)
	}
	noHint(t, hints) // nothing is newer than what the reader holds

	h.launch(d, "codex")
	first := hint(t, hints)
	if first <= held {
		t.Errorf("hint %d is not newer than %d", first, held)
	}
	h.launch(d, "claude")
	if second := hint(t, hints); second <= first {
		t.Errorf("second hint %d, first %d", second, first)
	}
	noHint(t, hints)

	// A reader that reconnects with what it holds is told what it missed at once; one that is current is not.
	missed, err := d.client.Watch(h.ctx(), d.epoch, held)
	if err != nil {
		t.Fatal(err)
	}
	if got := hint(t, missed); got <= held {
		t.Errorf("hint after reconnect = %d", got)
	}
	current, err := d.client.Watch(h.ctx(), d.epoch, d.desired().Rev)
	if err != nil {
		t.Fatal(err)
	}
	noHint(t, current)
}

// A change a module makes itself pokes the hub, so that the hint does not wait for the next look.
func TestAPokeWakesTheStreamAtOnce(t *testing.T) {
	h := newHarness(t)
	h.con.Hub() // the module-facing handle exists
	d := h.joined("beta")
	d.mustBeat(report(), nil)
	hints, err := d.client.Watch(h.ctx(), d.epoch, d.desired().Rev)
	if err != nil {
		t.Fatal(err)
	}
	noHint(t, hints)
	if _, err := h.st.BumpDesiredRev(h.ctx(), d.machineID); err != nil {
		t.Fatal(err)
	}
	h.con.Hub().Poke()
	hint(t, hints)
}

func TestTheWatchStreamEndsWhenItsMachineIsRevokedOrAnotherProcessTakesOver(t *testing.T) {
	t.Run("revoked", func(t *testing.T) {
		h := newHarness(t)
		d := h.joined("beta")
		hints, err := d.client.Watch(h.ctx(), d.epoch, 0)
		if err != nil {
			t.Fatal(err)
		}
		if r := h.owner().post("/v1/machines/"+d.machineID+"/revoke", nil); r.StatusCode != http.StatusOK {
			t.Fatalf("revoke = %d %s", r.StatusCode, r.Body)
		}
		ended(t, hints)
	})
	t.Run("a new epoch", func(t *testing.T) {
		h := newHarness(t)
		d := h.joined("beta")
		hints, err := d.client.Watch(h.ctx(), d.epoch, 0)
		if err != nil {
			t.Fatal(err)
		}
		newer := &daemon{h: h, name: "beta", machineID: d.machineID, credential: d.credential, client: d.client}
		newer.open()
		ended(t, hints)
	})
	t.Run("the console shuts down", func(t *testing.T) {
		h := newHarness(t)
		d := h.joined("beta")
		hints, err := d.client.Watch(h.ctx(), d.epoch, 0)
		if err != nil {
			t.Fatal(err)
		}
		h.con.Close()
		ended(t, hints)
	})
}

// The console writes a comment after a silence, which is what keeps atcd's 45-second rule from firing.
func TestTheWatchStreamWritesKeepalivesAfterSilence(t *testing.T) {
	h := newHarness(t, console.WithKeepalive(30*time.Millisecond))
	d := h.joined("beta")
	ctx, cancel := context.WithCancel(h.ctx())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, h.srv.URL+protocol.MachinePath(d.machineID, "watch"), nil)
	req.Header.Set("Authorization", "Bearer "+d.credential)
	req.Header.Set(protocol.HeaderEpoch, "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("answer = %d %v", resp.StatusCode, resp.Header)
	}
	frames := readFrames(resp.Body)
	keepalives := 0
	deadline := time.After(3 * time.Second)
	for keepalives < 2 {
		select {
		case f := <-frames:
			if f.Event == "comment" && f.Data == "keepalive" {
				keepalives++
			}
		case <-deadline:
			t.Fatalf("saw %d keepalives", keepalives)
		}
	}
}
