package link_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// closeNow drops a socket without a close handshake, for the end of a test.
func closeNow(conn *websocket.Conn) { _ = conn.CloseNow() }

func contextWithCancel(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithCancel(t.Context())
}

// relayHandler accepts the relay socket as the console does, with the relay subprotocol.
func relayHandler(t *testing.T, serve func(ctx context.Context, conn *websocket.Conn)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{protocol.SubprotocolRelay}})
		if err != nil {
			t.Errorf("accept: %v", err)
			return
		}
		defer closeNow(conn)
		serve(r.Context(), conn)
	}
}

func TestDialRelayCarriesCredentialAndEpochAndSpeaksFrames(t *testing.T) {
	console := newFakeConsole()
	const relayID = "01JF8RE7AY0000000000000000"
	console.handle(protocol.PatternRelay, relayHandler(t, func(ctx context.Context, conn *websocket.Conn) {
		// The console asks for a resize, and atcd answers with a screen.
		resize, err := protocol.EncodeFrame(protocol.NewResize(100, 30))
		if err != nil {
			t.Error(err)
			return
		}
		if err := conn.Write(ctx, websocket.MessageText, resize); err != nil {
			t.Errorf("write: %v", err)
			return
		}
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Errorf("read: %v", err)
			return
		}
		frame, err := protocol.DecodeDaemonFrame(data)
		if err != nil {
			t.Errorf("the console cannot read what atcd sent: %v", err)
			return
		}
		if screen, ok := frame.(protocol.Screen); !ok || screen.Screen != "ready" {
			t.Errorf("frame %#v", frame)
		}
		_ = conn.Close(websocket.StatusNormalClosure, "done")
	}))
	client := newClient(t, console.serve(t).URL)
	conn, err := client.DialRelay(t.Context(), 7, relayID)
	if err != nil {
		t.Fatal(err)
	}
	defer closeNow(conn)
	if got := console.last(t); got.Authorization != "Bearer "+testCredential || got.Epoch != "7" || got.Path != protocol.RelayPath(testMachine, relayID) {
		t.Errorf("relay request %+v", got)
	}
	if conn.Subprotocol() != protocol.SubprotocolRelay {
		t.Errorf("subprotocol %q", conn.Subprotocol())
	}
	_, data, err := conn.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	frame, err := protocol.DecodeConsoleFrame(data)
	if err != nil {
		t.Fatal(err)
	}
	if resize, ok := frame.(protocol.Resize); !ok || resize.Cols != 100 || resize.Rows != 30 {
		t.Fatalf("frame %#v", frame)
	}
	reply, err := protocol.EncodeFrame(protocol.NewScreen("01JF2SESS10N00000000000000", 2, "ready"))
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Write(t.Context(), websocket.MessageText, reply); err != nil {
		t.Fatal(err)
	}
	// The console closes the socket when it has read the screen; the read ends with a normal close.
	if _, _, err := conn.Read(t.Context()); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Errorf("read after the console closed: %v", err)
	}
}

func TestDialRelayRefusals(t *testing.T) {
	console := newFakeConsole()
	console.handle(protocol.PatternRelay, func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("relay_id") {
		case "gone":
			protocol.WriteError(w, protocol.NewError(protocol.CodeNotFound, "no such relay"))
		case "stale":
			protocol.WriteError(w, protocol.NewError(protocol.CodeStaleEpoch, "old epoch"))
		default:
			// A console that does not speak the subprotocol accepts without it.
			conn, err := websocket.Accept(w, r, nil)
			if err == nil {
				_ = conn.CloseNow()
			}
		}
	})
	client := newClient(t, console.serve(t).URL)
	if _, err := client.DialRelay(t.Context(), 7, "gone"); link.Classify(err).Action != link.ActionDropTarget {
		t.Errorf("unknown relay: %v", err)
	}
	if _, err := client.DialRelay(t.Context(), 7, "stale"); link.Classify(err).Action != link.ActionReopen {
		t.Errorf("stale epoch: %v", err)
	}
	if _, err := client.DialRelay(t.Context(), 7, "plain"); err == nil {
		t.Error("a socket without the relay subprotocol was accepted")
	}
	down := newFakeConsole()
	server := down.serve(t)
	client = newClient(t, server.URL)
	server.Close()
	if _, err := client.DialRelay(t.Context(), 7, "x"); link.Classify(err).Action != link.ActionRetry {
		t.Errorf("a console that is down: %v", err)
	}
}

// Both ends ping, and a peer that never reads (no pong) is closed after the limit, so a laptop that
// slept does not hold a relay open.
func TestKeepAliveClosesAPeerThatStopsAnswering(t *testing.T) {
	console := newFakeConsole()
	silent := make(chan struct{})
	console.handle(protocol.PatternRelay, relayHandler(t, func(ctx context.Context, _ *websocket.Conn) {
		// This end never reads, so it never answers a ping.
		select {
		case <-silent:
		case <-ctx.Done():
		}
	}))
	t.Cleanup(func() { close(silent) })
	client := newClient(t, console.serve(t).URL)
	conn, err := client.DialRelay(t.Context(), 1, "r")
	if err != nil {
		t.Fatal(err)
	}
	defer closeNow(conn)
	// The library answers pings only while someone reads, so a reader runs on this end.
	go func() {
		for {
			if _, _, err := conn.Read(t.Context()); err != nil {
				return
			}
		}
	}()
	err = link.KeepAliveEvery(t.Context(), conn, 20*time.Millisecond, 200*time.Millisecond)
	if err == nil {
		t.Fatal("keepalive returned nil for a peer that never answered")
	}
}

func TestKeepAliveHoldsWhileThePeerAnswers(t *testing.T) {
	console := newFakeConsole()
	console.handle(protocol.PatternRelay, relayHandler(t, func(ctx context.Context, conn *websocket.Conn) {
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
	}))
	client := newClient(t, console.serve(t).URL)
	conn, err := client.DialRelay(t.Context(), 1, "r")
	if err != nil {
		t.Fatal(err)
	}
	defer closeNow(conn)
	go func() {
		for {
			if _, _, err := conn.Read(t.Context()); err != nil {
				return
			}
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 400*time.Millisecond)
	defer cancel()
	if err := link.KeepAliveEvery(ctx, conn, 20*time.Millisecond, time.Second); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("keepalive ended with %v, want the context's deadline", err)
	}
}
