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
