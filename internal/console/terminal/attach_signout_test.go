package terminal_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// An interactive attach ends when the owner signs out (security.md, "Owner sign-in"; terminal.md, "Attach relay"):
// the browser's socket closes with 4401, so the page sends the owner to sign-in, and atcd's socket closes, so no
// keystroke of the signed-out browser reaches the pane and none of the pane's output reaches the browser.
func TestAnAttachEndsWhenTheOwnerSignsOut(t *testing.T) {
	e := newEnv(t)
	m := pendingMachine(t, e, "beta")
	owner := e.owner()
	lane := observedLane(t, m, 4242)
	conn, refused := owner.dial(attachPath(lane, protocol.AttachParams{Cols: 80, Rows: 24, Confirmed: true}))
	if conn == nil {
		t.Fatalf("attach refused: %d %s", refused.StatusCode, refused.Body)
	}
	tm := &term{t: t, conn: conn}
	var item protocol.RelayItem
	waitFor(t, "the relay", func() bool {
		relays := m.desired().Relays
		if len(relays) == 1 {
			item = relays[0]
		}
		return len(relays) == 1
	})
	daemon, err := m.client.DialRelay(e.ctx(), m.epoch, item.RelayID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = daemon.CloseNow() })
	tm.send("before\r")
	if kind, got, err := readWithin(daemon, 5*time.Second); err != nil || kind != websocket.MessageBinary || string(got) != "before\r" {
		t.Fatalf("before sign-out atcd read %v %q %v", kind, got, err)
	}

	if r := owner.do(http.MethodDelete, "/v1/session", nil); r.StatusCode != http.StatusNoContent {
		t.Fatalf("sign-out = %d %s", r.StatusCode, r.Body)
	}
	if code := tm.closeCode(5 * time.Second); code != websocket.StatusCode(protocol.CloseSignedOut) {
		t.Errorf("after sign-out the browser's socket closed with %d, want %d", code, protocol.CloseSignedOut)
	}
	// atcd's half closes too: what it reads next is the end, never a keystroke.
	for {
		kind, got, err := readWithin(daemon, 5*time.Second)
		if err != nil {
			if code := websocket.CloseStatus(err); code != websocket.StatusNormalClosure {
				t.Errorf("atcd's socket ended with %v, want a normal close", err)
			}
			break
		}
		if kind == websocket.MessageBinary {
			t.Fatalf("after sign-out atcd still received the browser's keystrokes %q", got)
		}
	}
	if err := daemon.Write(context.Background(), websocket.MessageBinary, []byte("pane output after sign-out")); err == nil {
		t.Error("atcd's socket still takes the pane's output after sign-out")
	}
}

// An attach ends when its session expires: the clock moves past expires_at, the hub is poked, and the browser's
// socket closes with 4401. Only the session watcher can end it; an attach never asks SessionEnded.
func TestAnAttachEndsWhenTheOwnerSessionExpires(t *testing.T) {
	e := newEnv(t)
	m := pendingMachine(t, e, "beta")
	owner := e.owner()
	lane := observedLane(t, m, 4242)
	conn, refused := owner.dial(attachPath(lane, protocol.AttachParams{Cols: 80, Rows: 24, Confirmed: true}))
	if conn == nil {
		t.Fatalf("attach refused: %d %s", refused.StatusCode, refused.Body)
	}
	tm := &term{t: t, conn: conn}
	waitFor(t, "the relay", func() bool { return len(m.desired().Relays) == 1 })
	e.advance(13 * time.Hour)
	e.con.Hub().Poke()
	if code := tm.closeCode(5 * time.Second); code != websocket.StatusCode(protocol.CloseSignedOut) {
		t.Errorf("after expiry the browser's socket closed with %d, want %d", code, protocol.CloseSignedOut)
	}
}

// A browser that never answers the close does not hold atcd's socket open: atcd's closes at once, and nothing the
// browser sends after the end reaches it.
func TestAnAttachClosesAtcdWhenTheBrowserNeverAnswersTheClose(t *testing.T) {
	e := newEnv(t)
	m := pendingMachine(t, e, "beta")
	owner := e.owner()
	lane := observedLane(t, m, 4242)
	conn, refused := owner.dial(attachPath(lane, protocol.AttachParams{Cols: 80, Rows: 24, Confirmed: true}))
	if conn == nil {
		t.Fatalf("attach refused: %d %s", refused.StatusCode, refused.Body)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	var item protocol.RelayItem
	waitFor(t, "the relay", func() bool {
		relays := m.desired().Relays
		if len(relays) == 1 {
			item = relays[0]
		}
		return len(relays) == 1
	})
	daemon, err := m.client.DialRelay(e.ctx(), m.epoch, item.RelayID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = daemon.CloseNow() })
	// The browser's socket is never read, so its close frame is never answered.
	if r := owner.do(http.MethodDelete, "/v1/session", nil); r.StatusCode != http.StatusNoContent {
		t.Fatalf("sign-out = %d %s", r.StatusCode, r.Body)
	}
	// atcd's socket ends well inside the library's 5 s wait for the browser's close.
	start := time.Now()
	for {
		kind, got, err := readWithin(daemon, 3*time.Second)
		if err != nil {
			if time.Since(start) > 2*time.Second {
				t.Fatalf("atcd's socket closed after %v, not at once: %v", time.Since(start), err)
			}
			break
		}
		if kind == websocket.MessageBinary {
			t.Fatalf("atcd received %q after the end", got)
		}
	}
	// A keystroke sent after the end goes nowhere.
	_ = conn.Write(e.ctx(), websocket.MessageBinary, []byte("rm -rf after-signout\r"))
}
