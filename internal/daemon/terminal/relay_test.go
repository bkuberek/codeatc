package terminal_test

import (
	"context"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// tmuxOut runs a tmux command on the rig's server and returns its output.
func (r *rig) tmuxOut(args ...string) string {
	r.t.Helper()
	out, err := exec.Command("tmux", append([]string{"-u", "-f", "/dev/null", "-L", r.socket}, args...)...).Output()
	if err != nil {
		r.t.Fatalf("tmux %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out))
}

// relayRig is a rig whose relays dial a console stand-in.
func relayRig(t *testing.T) (*rig, *consoleStub, repo) {
	t.Helper()
	r := newRig(t, func(o *rigOptions) {
		o.timing.PaneInterval = 50 * time.Millisecond
		o.timing.EnterDelay = 150 * time.Millisecond
	})
	stub := newConsoleStub(t)
	r.host.mu.Lock()
	r.host.relayTo = stub.wsURL()
	r.host.mu.Unlock()
	return r, stub, r.newRepo("demo")
}

func (r *rig) relayItem(kind string, item protocol.LaunchItem, started protocol.LaunchStarted) protocol.RelayItem {
	return protocol.RelayItem{
		RelayID: protocol.NewULID(), Kind: kind, LaneID: item.LaneID, Generation: item.Generation, TmuxSocket: started.TmuxSocket,
		TmuxConsole: true, TmuxTarget: started.TmuxTarget, Cols: 100, Rows: 30, ExpiresAt: time.Now().Add(time.Minute).UnixMilli(),
	}
}

func (r *rig) applyRelay(items ...protocol.RelayItem) {
	r.t.Helper()
	r.apply(protocol.DesiredState{Rev: 9, Relays: items})
}

// terminalOf reads the terminal bytes a socket carries, and says when a text has been seen.
type terminalOf struct {
	t      *testing.T
	conn   *websocket.Conn
	seen   strings.Builder
	frames []protocol.Frame
}

// until reads frames until the text is in what was read, and returns false after the limit. A text frame is kept.
func (tm *terminalOf) until(want string, limit time.Duration) bool {
	tm.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	for !strings.Contains(tm.seen.String(), want) {
		kind, data, err := tm.conn.Read(ctx)
		if err != nil {
			return false
		}
		switch kind {
		case websocket.MessageBinary:
			tm.seen.Write(data)
		case websocket.MessageText:
			frame, err := protocol.DecodeDaemonFrame(data)
			if err != nil {
				tm.t.Fatalf("a frame atcd sent is malformed: %v: %s", err, data)
			}
			tm.frames = append(tm.frames, frame)
		}
	}
	return true
}

func (tm *terminalOf) send(data string) {
	tm.t.Helper()
	if err := tm.conn.Write(context.Background(), websocket.MessageBinary, []byte(data)); err != nil {
		tm.t.Fatal(err)
	}
}

func (tm *terminalOf) sendFrame(f protocol.Frame) {
	tm.t.Helper()
	data, err := protocol.EncodeFrame(f)
	if err != nil {
		tm.t.Fatal(err)
	}
	if err := tm.conn.Write(context.Background(), websocket.MessageText, data); err != nil {
		tm.t.Fatal(err)
	}
}

// exit reads until the exit frame and returns it.
func (tm *terminalOf) exit(limit time.Duration) (protocol.Exit, bool) {
	tm.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	for {
		kind, data, err := tm.conn.Read(ctx)
		if err != nil {
			return protocol.Exit{}, false
		}
		if kind == websocket.MessageBinary {
			tm.seen.Write(data)
			continue
		}
		frame, err := protocol.DecodeDaemonFrame(data)
		if err != nil {
			tm.t.Fatalf("a frame atcd sent is malformed: %v", err)
		}
		if exit, ok := frame.(protocol.Exit); ok {
			return exit, true
		}
	}
}

func TestAnAttachRelayCarriesTerminalBytesBothWaysAndResizes(t *testing.T) {
	r, stub, rp := relayRig(t)
	item := r.launchItem(rp)
	started := r.launched(item)
	relay := r.relayItem(protocol.RelayAttach, item, started)
	r.applyRelay(relay)
	tm := &terminalOf{t: t, conn: stub.accepted(t, relay.RelayID)}

	if !tm.until("fake claude ready", 10*time.Second) {
		t.Fatalf("the screen never showed the CLI: %q", tm.seen.String())
	}
	tm.send("hello\r")
	if !tm.until("echo: hello", 10*time.Second) {
		t.Fatalf("the CLI never answered the typed line: %q", tm.seen.String())
	}
	if !r.screenHas(session(item.LaneID), "echo: hello") {
		t.Error("what the viewer typed did not reach the pane")
	}

	// The PTY has the size the relay was opened with, and a resize frame changes it.
	if got := r.tmuxOut("list-clients", "-t", "="+session(item.LaneID)+":", "-F", "#{client_width}x#{client_height}"); got != "100x30" {
		t.Errorf("client size = %q, want 100x30", got)
	}
	tm.sendFrame(protocol.NewResize(120, 40))
	waitFor(t, "the PTY to be resized", func() bool {
		return r.tmuxOut("list-clients", "-t", "="+session(item.LaneID)+":", "-F", "#{client_width}x#{client_height}") == "120x40"
	})
	if got := r.tmuxOut("list-clients", "-t", "="+session(item.LaneID)+":", "-F", "#{client_readonly}"); got != "0" {
		t.Errorf("an interactive attach is read-only: %q", got)
	}
	// The item is applied once: the journal holds its outcome.
	waitFor(t, "the relay's outcome", func() bool { return r.host.outcome("relay:"+relay.RelayID) == "opened" })
}

func TestAnAttachClosedByItsBrowserEndsTheClientAndLeavesTheSession(t *testing.T) {
	r, stub, rp := relayRig(t)
	item := r.launchItem(rp)
	started := r.launched(item)
	relay := r.relayItem(protocol.RelayAttach, item, started)
	r.applyRelay(relay)
	tm := &terminalOf{t: t, conn: stub.accepted(t, relay.RelayID)}
	tm.until("fake claude ready", 10*time.Second)
	clients := func() int {
		n, err := r.console.Clients(context.Background(), session(item.LaneID))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	waitFor(t, "a client", func() bool { return clients() == 1 })

	// The console closes the relay with code 1000 when the browser's tab closes.
	if err := tm.conn.Close(websocket.StatusNormalClosure, ""); err != nil {
		t.Logf("close: %v", err)
	}
	waitFor(t, "the client to end", func() bool { return clients() == 0 })
	if !r.screenHas(session(item.LaneID), "fake claude ready") {
		t.Error("closing the browser ended the session")
	}
	pane, err := r.console.Pane(context.Background(), session(item.LaneID))
	if err != nil || pane.Dead || pane.PID != started.PID {
		t.Errorf("the process did not survive the detach: %+v, %v", pane, err)
	}
}

func TestTheDetachKeyEndsTheRelayWithDetached(t *testing.T) {
	r, stub, rp := relayRig(t)
	item := r.launchItem(rp)
	started := r.launched(item)
	relay := r.relayItem(protocol.RelayAttach, item, started)
	r.applyRelay(relay)
	tm := &terminalOf{t: t, conn: stub.accepted(t, relay.RelayID)}
	tm.until("fake claude ready", 10*time.Second)

	tm.send("\x02d") // Ctrl-b d
	exit, ok := tm.exit(10 * time.Second)
	if !ok || exit.Reason != protocol.ExitDetached {
		t.Fatalf("exit = %+v, %v", exit, ok)
	}
	if !r.screenHas(session(item.LaneID), "fake claude ready") {
		t.Error("the detach ended the session")
	}
}

func TestAnAttachedSessionThatEndsEndsTheRelayWithSessionEnded(t *testing.T) {
	r, stub, rp := relayRig(t)
	item := r.launchItem(rp)
	started := r.launched(item)
	relay := r.relayItem(protocol.RelayAttach, item, started)
	r.applyRelay(relay)
	tm := &terminalOf{t: t, conn: stub.accepted(t, relay.RelayID)}
	tm.until("fake claude ready", 10*time.Second)

	if err := r.console.Close(context.Background(), session(item.LaneID)); err != nil {
		t.Fatal(err)
	}
	exit, ok := tm.exit(10 * time.Second)
	if !ok || exit.Reason != protocol.ExitSessionEnded {
		t.Fatalf("exit = %+v, %v", exit, ok)
	}
}

func TestAnAttachToASessionThatIsNotThereIsNotFound(t *testing.T) {
	r, stub, rp := relayRig(t)
	item := r.launchItem(rp)
	started := r.launched(item)
	relay := r.relayItem(protocol.RelayAttach, item, started)
	if err := r.console.Close(context.Background(), session(item.LaneID)); err != nil {
		t.Fatal(err)
	}
	r.applyRelay(relay)
	tm := &terminalOf{t: t, conn: stub.accepted(t, relay.RelayID)}
	exit, ok := tm.exit(10 * time.Second)
	if !ok || exit.Reason != protocol.ExitNotFound {
		t.Fatalf("exit = %+v, %v", exit, ok)
	}
}

func TestAReadOnlyAttachShowsTheSessionAndDropsInput(t *testing.T) {
	r, stub, rp := relayRig(t)
	item := r.launchItem(rp)
	started := r.launched(item)
	relay := r.relayItem(protocol.RelayAttach, item, started)
	relay.ReadOnly = true
	r.applyRelay(relay)
	tm := &terminalOf{t: t, conn: stub.accepted(t, relay.RelayID)}
	if !tm.until("fake claude ready", 10*time.Second) {
		t.Fatalf("a read-only viewer sees no screen: %q", tm.seen.String())
	}
	if got := r.tmuxOut("list-clients", "-t", "="+session(item.LaneID)+":", "-F", "#{client_readonly}"); got != "1" {
		t.Errorf("client_readonly = %q: the client was not attached with -r", got)
	}
	// The viewer is told the window's size (not the 100 by 30 its browser asked for), and its client has that size.
	window := r.tmuxOut("display-message", "-p", "-t", "="+session(item.LaneID)+":", "#{window_width} #{window_height}")
	var told string
	for _, f := range tm.frames {
		if size, ok := f.(protocol.Size); ok {
			told = fmt.Sprintf("%d %d", size.Cols, size.Rows)
		}
	}
	if told != window {
		t.Errorf("the size frame says %q, the window is %q", told, window)
	}
	if got := r.tmuxOut("list-clients", "-t", "="+session(item.LaneID)+":", "-F", "#{client_width} #{client_height}"); got != window {
		t.Errorf("the client is %q, the window is %q: the read-only PTY did not take the window's size", got, window)
	}
	tm.send("secret\r")
	time.Sleep(500 * time.Millisecond)
	if r.screenHas(session(item.LaneID), "echo: secret") {
		t.Error("a read-only viewer typed into the session")
	}
}

func TestSeveralViewersAttachToOneSessionAtOnce(t *testing.T) {
	r, stub, rp := relayRig(t)
	item := r.launchItem(rp)
	started := r.launched(item)
	var terms []*terminalOf
	var relays []protocol.RelayItem
	for i := range 3 {
		relay := r.relayItem(protocol.RelayAttach, item, started)
		relay.ReadOnly = i == 2
		relays = append(relays, relay)
	}
	r.applyRelay(relays...)
	for _, relay := range relays {
		tm := &terminalOf{t: t, conn: stub.accepted(t, relay.RelayID)}
		if !tm.until("fake claude ready", 10*time.Second) {
			t.Fatalf("a viewer sees no screen")
		}
		terms = append(terms, tm)
	}
	waitFor(t, "three clients", func() bool {
		n, err := r.console.Clients(context.Background(), session(item.LaneID))
		return err == nil && n == 3
	})
	terms[0].send("from the first\r")
	for i, tm := range terms {
		if !tm.until("echo: from the first", 10*time.Second) {
			t.Errorf("viewer %d does not see what the first typed", i)
		}
	}
}

func TestAnObservedSessionIsAttachedReadOnlyOnItsOwnSocket(t *testing.T) {
	r, stub, _ := relayRig(t)
	other := newOtherServer(t)
	other.output("new-session", "-d", "-s", "byhand", "-x", "100", "-y", "30", "/bin/sh", "-c", "echo observed-line; cat")
	laneID := protocol.NewULID()
	relay := protocol.RelayItem{
		RelayID: protocol.NewULID(), Kind: protocol.RelayAttach, LaneID: laneID, Generation: 1, TmuxSocket: other.path,
		TmuxConsole: false, TmuxTarget: "byhand:@0.%0", ReadOnly: true, Cols: 100, Rows: 30, ExpiresAt: time.Now().Add(time.Minute).UnixMilli(),
	}
	r.applyRelay(relay)
	tm := &terminalOf{t: t, conn: stub.accepted(t, relay.RelayID)}
	if !tm.until("observed-line", 10*time.Second) {
		t.Fatalf("the observed session is not shown: %q", tm.seen.String())
	}
	if got := other.output("list-clients", "-t", "=byhand:", "-F", "#{client_readonly}"); got != "1" {
		t.Errorf("client_readonly = %q", got)
	}
	tm.send("typed-by-viewer\r")
	time.Sleep(500 * time.Millisecond)
	if strings.Contains(other.output("capture-pane", "-p", "-t", "=byhand:"), "typed-by-viewer") {
		t.Error("a read-only viewer typed into an observed session")
	}
	// A read-only viewer has no detach key (its keys are dropped); closing the tab is how it leaves, and the
	// owner's own session stays.
	if err := tm.conn.Close(websocket.StatusNormalClosure, ""); err != nil {
		t.Logf("close: %v", err)
	}
	waitFor(t, "the viewer's client to end", func() bool { return other.output("list-clients", "-t", "=byhand:", "-F", "#{client_name}") == "" })
	if !other.sessionExists("byhand") {
		t.Error("the observed session was closed")
	}
}

func TestARelayThatExpiredOrWasTakenIsNotRetried(t *testing.T) {
	r, _, rp := relayRig(t)
	item := r.launchItem(rp)
	started := r.launched(item)
	expired := r.relayItem(protocol.RelayAttach, item, started)
	expired.ExpiresAt = time.Now().Add(-time.Second).UnixMilli()
	r.applyRelay(expired)
	waitFor(t, "the outcome", func() bool { return r.host.outcome("relay:"+expired.RelayID) == "expired" })
	r.host.mu.Lock()
	dials := len(r.host.dials)
	r.host.mu.Unlock()
	if dials != 0 {
		t.Errorf("atcd dialed an expired relay %d times", dials)
	}
}

// paneFrames reads a relay socket in a goroutine, so that a wait for a frame never cancels a read, which would
// close the socket.
type paneFrames struct {
	t      *testing.T
	frames chan protocol.Frame
}

func readFrames(t *testing.T, conn *websocket.Conn) *paneFrames {
	t.Helper()
	p := &paneFrames{t: t, frames: make(chan protocol.Frame, 256)}
	go func() {
		defer close(p.frames)
		for {
			kind, data, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			if kind != websocket.MessageText {
				continue
			}
			frame, err := protocol.DecodeDaemonFrame(data)
			if err != nil {
				t.Errorf("malformed daemon frame: %v: %s", err, data)
				return
			}
			p.frames <- frame
		}
	}()
	return p
}

// await returns the first frame of type T that the accept function takes, within the limit.
func await[T protocol.Frame](p *paneFrames, limit time.Duration, accept func(T) bool) (T, bool) {
	p.t.Helper()
	var zero T
	timeout := time.After(limit)
	for {
		select {
		case frame, ok := <-p.frames:
			if !ok {
				return zero, false
			}
			if typed, ok := frame.(T); ok && accept(typed) {
				return typed, true
			}
		case <-timeout:
			return zero, false
		}
	}
}

// frameOf adapts an accept function of one frame type to awaitEach.
func frameOf[T protocol.Frame](accept func(T) bool) func(protocol.Frame) bool {
	return func(f protocol.Frame) bool {
		typed, ok := f.(T)
		return ok && accept(typed)
	}
}

// awaitEach reads frames until each named accept function has taken one, in whatever order they come, within the
// limit, and returns the names of those that took none. The ack of an input and the screen the input changes race each
// other: awaiting one, then the other, drops the second if it came first, and an unchanged screen is not sent again.
func awaitEach(p *paneFrames, limit time.Duration, accepts map[string]func(protocol.Frame) bool) []string {
	p.t.Helper()
	waiting := maps.Clone(accepts)
	timeout := time.After(limit)
	for len(waiting) > 0 {
		select {
		case frame, ok := <-p.frames:
			if !ok {
				return slices.Sorted(maps.Keys(waiting))
			}
			maps.DeleteFunc(waiting, func(_ string, accept func(protocol.Frame) bool) bool { return accept(frame) })
		case <-timeout:
			return slices.Sorted(maps.Keys(waiting))
		}
	}
	return nil
}

// quiet says whether no frame arrives within d.
func (p *paneFrames) quiet(d time.Duration) bool {
	select {
	case <-p.frames:
		return false
	case <-time.After(d):
		return true
	}
}

func TestAPaneRelaySendsTheScreenOnlyWhenItChanges(t *testing.T) {
	r, stub, rp := relayRig(t)
	item := r.launchItem(rp)
	started := r.launched(item)
	relay := r.relayItem(protocol.RelayPane, item, started)
	r.applyRelay(relay)
	frames := readFrames(t, stub.accepted(t, relay.RelayID))

	first, ok := await(frames, 10*time.Second, func(s protocol.Screen) bool { return strings.Contains(s.Screen, "fake claude ready") })
	if !ok || first.LaneID != item.LaneID || first.Generation != 1 {
		t.Fatalf("first screen = %+v, %v", first, ok)
	}
	// Nothing changes for a while (the relay reads every 50 ms here): no frame follows.
	if !frames.quiet(600 * time.Millisecond) {
		t.Fatal("an unchanged screen was sent again")
	}
	// The pane changes, and one frame follows.
	if err := r.console.Type(context.Background(), session(item.LaneID), "typed on the phone"); err != nil {
		t.Fatal(err)
	}
	next, ok := await(frames, 10*time.Second, func(s protocol.Screen) bool { return strings.Contains(s.Screen, "typed on the phone") })
	if !ok || next.Screen == first.Screen {
		t.Errorf("next screen = %+v, %v", next, ok)
	}
}

func TestAPaneRelayTypesTextThenKeysAndAnswersEachRequest(t *testing.T) {
	r, stub, rp := relayRig(t)
	item := r.launchItem(rp)
	started := r.launched(item)
	relay := r.relayItem(protocol.RelayPane, item, started)
	r.applyRelay(relay)
	conn := stub.accepted(t, relay.RelayID)
	tm := &terminalOf{t: t, conn: conn}
	frames := readFrames(t, conn)

	request := func(f protocol.Frame) { tm.sendFrame(f) }
	request(protocol.NewInput("req-1", "typed text", "Enter"))
	if _, ok := await(frames, 10*time.Second, func(a protocol.Ack) bool { return a.ReqID == "req-1" }); !ok {
		t.Fatal("no ack for the text and the key")
	}
	waitFor(t, "the line to reach the CLI", func() bool { return r.screenHas(session(item.LaneID), "echo: typed text") })

	request(protocol.NewInput("req-2", "", "a", "b", "Enter"))
	if _, ok := await(frames, 10*time.Second, func(a protocol.Ack) bool { return a.ReqID == "req-2" }); !ok {
		t.Fatal("no ack for the keys")
	}
	waitFor(t, "the keys to reach the CLI", func() bool { return r.screenHas(session(item.LaneID), "echo: ab") })
}

func TestAPaneRelayReadsTheScrollback(t *testing.T) {
	r, stub, rp := relayRig(t)
	item := r.launchItem(rp)
	started := r.launched(item)
	for i := range 90 {
		if err := r.console.Type(context.Background(), session(item.LaneID), fmt.Sprintf("line %d", i)); err != nil {
			t.Fatal(err)
		}
		if err := r.console.Keys(context.Background(), session(item.LaneID), "Enter"); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "the output to scroll", func() bool { return r.screenHas(session(item.LaneID), "echo: line 89") })
	relay := r.relayItem(protocol.RelayPane, item, started)
	r.applyRelay(relay)
	conn := stub.accepted(t, relay.RelayID)
	tm := &terminalOf{t: t, conn: conn}
	frames := readFrames(t, conn)

	tm.sendFrame(protocol.NewScrollback("req-s", 30))
	result, ok := await(frames, 10*time.Second, func(s protocol.ScrollbackResult) bool { return s.ReqID == "req-s" })
	if !ok || result.Size < 30 || result.Limit != 50000 || strings.Count(result.Lines, "\n") != 30 {
		t.Errorf("scrollback = %d lines of %d/%d, %v", strings.Count(result.Lines, "\n"), result.Size, result.Limit, ok)
	}
}

func TestAPaneRelayOfASessionThatIsGoneSaysSoAndEnds(t *testing.T) {
	r, stub, rp := relayRig(t)
	item := r.launchItem(rp)
	started := r.launched(item)
	relay := r.relayItem(protocol.RelayPane, item, started)
	r.applyRelay(relay)
	frames := readFrames(t, stub.accepted(t, relay.RelayID))
	if _, ok := await(frames, 10*time.Second, func(protocol.Screen) bool { return true }); !ok {
		t.Fatal("no screen")
	}
	if err := r.console.Close(context.Background(), session(item.LaneID)); err != nil {
		t.Fatal(err)
	}
	lane, ok := await(frames, 10*time.Second, func(protocol.Lane) bool { return true })
	if !ok || lane.State != protocol.StateEnded || lane.LaneID != item.LaneID {
		t.Fatalf("lane frame = %+v, %v", lane, ok)
	}
	if exit, ok := await(frames, 10*time.Second, func(protocol.Exit) bool { return true }); !ok || exit.Reason != protocol.ExitNotFound {
		t.Errorf("exit = %+v, %v", exit, ok)
	}
}

func TestAPaneRelayReadsAndTypesIntoAnObservedPane(t *testing.T) {
	r, stub, _ := relayRig(t)
	other := newOtherServer(t)
	other.output("new-session", "-d", "-s", "byhand", "-x", "100", "-y", "30", "/bin/sh", "-c", "echo observed-line; cat")
	relay := protocol.RelayItem{
		RelayID: protocol.NewULID(), Kind: protocol.RelayPane, LaneID: protocol.NewULID(), Generation: 1, TmuxSocket: other.path,
		TmuxTarget: "byhand:@0.%0", ExpiresAt: time.Now().Add(time.Minute).UnixMilli(),
	}
	r.applyRelay(relay)
	conn := stub.accepted(t, relay.RelayID)
	tm := &terminalOf{t: t, conn: conn}
	frames := readFrames(t, conn)
	if _, ok := await(frames, 10*time.Second, func(s protocol.Screen) bool { return strings.Contains(s.Screen, "observed-line") }); !ok {
		t.Fatal("the observed pane is not shown")
	}
	tm.sendFrame(protocol.NewInput("req-o", "confirmed text", "Enter"))
	if _, ok := await(frames, 10*time.Second, func(a protocol.Ack) bool { return a.ReqID == "req-o" }); !ok {
		t.Fatal("no ack")
	}
	waitFor(t, "the text in the observed pane", func() bool {
		return strings.Contains(other.output("capture-pane", "-p", "-t", "=byhand:"), "confirmed text")
	})
}
