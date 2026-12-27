package terminal_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestAttachCloseWhileResizing(t *testing.T) {
	for _, readOnly := range []bool{true, false} {
		t.Run(fmt.Sprintf("read_only=%t", readOnly), func(t *testing.T) {
			r := newRig(t, func(o *rigOptions) { o.timing.WindowPoll = time.Millisecond })
			stub := newConsoleStub(t)
			r.host.mu.Lock()
			r.host.relayTo = stub.wsURL()
			r.host.mu.Unlock()
			item := r.launchItem(r.newRepo("example"))
			started := r.launched(item)
			t.Cleanup(func() {
				// Let tmux reap the fake provider before stopping its server; killing
				// both together can leave process-table cleanup waiting on a zombie.
				r.applyStop(stopItem(item, started, protocol.StopGraceful))
				r.waitEvent(protocol.EventSessionStopped, 1)
				waitFor(t, "the test session to close", func() bool {
					sessions, err := r.console.ListSessions(context.Background())
					return err != nil || len(sessions) == 0
				})
			})
			for range 8 {
				relay := r.relayItem(protocol.RelayAttach, item, started)
				relay.ReadOnly = readOnly
				r.applyRelay(relay)
				conn := stub.accepted(t, relay.RelayID)
				tm := &terminalOf{t: t, conn: conn}
				if !tm.until("fake claude ready", 10*time.Second) {
					t.Fatal("the attach did not show the session")
				}

				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				if readOnly {
					// Each size frame precedes Setsize in the follower. Begin closing
					// without waiting for that goroutine to finish applying the new size.
					r.tmuxOut("resize-window", "-t", "="+session(item.LaneID)+":", "-x", "110", "-y", "35")
					for {
						kind, data, err := conn.Read(ctx)
						if err != nil {
							cancel()
							t.Fatal(err)
						}
						if kind != websocket.MessageText {
							continue
						}
						frame, err := protocol.DecodeDaemonFrame(data)
						if size, ok := frame.(protocol.Size); err == nil && ok && size.Cols == 110 && size.Rows == 35 {
							break
						}
					}
				} else {
					tm.sendFrame(protocol.NewResize(110, 35))
				}
				// Continue queuing resizes as the socket closes. Read-only frames are
				// ignored; interactive frames exercise the input reader's Setsize.
				resized := make(chan struct{})
				go func() {
					defer close(resized)
					for cols := 111; ; cols = 111 + (cols-110)%10 {
						data, _ := protocol.EncodeFrame(protocol.NewResize(cols, 35))
						if conn.Write(ctx, websocket.MessageText, data) != nil {
							return
						}
					}
				}()
				_ = conn.CloseNow()
				cancel()
				<-resized
				waitFor(t, "the attach client to end", func() bool {
					return r.tmuxOut("list-clients", "-t", "="+session(item.LaneID)+":", "-F", "#{client_pid}") == ""
				})
				// Ensure the next round has a different initial window size.
				r.tmuxOut("resize-window", "-t", "="+session(item.LaneID)+":", "-x", "100", "-y", "30")
			}
			if !r.screenHas(session(item.LaneID), "fake claude ready") {
				t.Error("closing an attach ended the session")
			}
		})
	}
}
