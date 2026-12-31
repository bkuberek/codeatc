package terminal_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// pendingMachine is a machine that joined and is heartbeating once, whose atcd the test plays by hand.
func pendingMachine(t *testing.T, e *env, name string) *machine {
	t.Helper()
	return e.join(name, newHome(t))
}

// observedLane gives a machine an observed session with a tmux pane, which can be attached without atcd running.
func observedLane(t *testing.T, m *machine, pid int) string {
	t.Helper()
	return m.observe(observedRow(pid, "/tmp/tmux-1000/default", "main:@1.%1"))
}

func TestAttachRefusalsComeBeforeTheUpgrade(t *testing.T) {
	e := newEnv(t, terminal.WithOpenWait(300*time.Millisecond))
	m := pendingMachine(t, e, "beta")
	m.project("demo")
	owner := e.owner()
	observed := observedLane(t, m, 4242)

	// A launch that no atcd took has no process and no pane yet.
	pending, r := e.launch(owner, map[string]any{"machine": "beta", "project": "demo", "provider": "claude", "mode": "checkout"})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("launch = %d %s", r.StatusCode, r.Body)
	}
	// A launch that was stopped before it started has ended.
	ended, r := e.launch(owner, map[string]any{"machine": "beta", "project": "demo", "provider": "claude", "mode": "checkout"})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("launch = %d %s", r.StatusCode, r.Body)
	}
	if r := owner.post("/v1/sessions/"+ended+"/stop", map[string]any{}); r.StatusCode != http.StatusOK {
		t.Fatalf("stop = %d %s", r.StatusCode, r.Body)
	}

	tests := []struct {
		name   string
		path   string
		mutate func(http.Header)
		status int
		code   string
	}{
		{"a session that is gone", attachPath(protocol.NewULID(), interactive()), nil, http.StatusNotFound, protocol.CodeNotFound},
		{"an ended session", attachPath(ended, interactive()), nil, http.StatusConflict, protocol.CodeLaneEnded},
		{"a session without a pane", attachPath(pending, interactive()), nil, http.StatusConflict, protocol.CodeNoPane},
		{"an interactive attach to an observed session", attachPath(observed, interactive()), nil, http.StatusForbidden, protocol.CodeObservedConfirmationRequired},
		{"a size that is no size", attachPath(observed, protocol.AttachParams{Cols: 1, Rows: 30}), nil, http.StatusBadRequest, protocol.CodeInvalid},
		{"a query with no size", "/v1/sessions/" + observed + "/attach", nil, http.StatusBadRequest, protocol.CodeInvalid},
		{"no session cookie", attachPath(observed, interactive()), func(h http.Header) { h.Del("Cookie") }, http.StatusUnauthorized, protocol.CodeSessionRequired},
		{"another origin", attachPath(observed, protocol.AttachParams{Cols: 80, Rows: 24, ReadOnly: true}), func(h http.Header) { h.Set("Origin", "https://evil.example") }, http.StatusForbidden, protocol.CodeForbidden},
		{"no origin", attachPath(observed, protocol.AttachParams{Cols: 80, Rows: 24, ReadOnly: true}), func(h http.Header) { h.Del("Origin") }, http.StatusForbidden, protocol.CodeForbidden},
		{"another tailnet user", attachPath(observed, protocol.AttachParams{Cols: 80, Rows: 24, ReadOnly: true}), func(h http.Header) { h.Set("Tailscale-User-Login", "someone@else.example") }, http.StatusForbidden, protocol.CodeForbidden},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			conn, refused := owner.dial(tc.path, func(h http.Header) {
				if tc.mutate != nil {
					tc.mutate(h)
				}
			})
			if conn != nil {
				t.Fatal("the console upgraded a request it must refuse")
			}
			if refused.StatusCode != tc.status || refused.code() != tc.code {
				t.Errorf("answer = %d %s, want %d %s", refused.StatusCode, refused.Body, tc.status, tc.code)
			}
		})
	}

	// A read-only attach of an observed session needs no confirmation, and when its machine never opens the relay,
	// the browser's socket closes with 4504.
	conn, refused := owner.dial(attachPath(observed, protocol.AttachParams{Cols: 80, Rows: 24, ReadOnly: true}))
	if conn == nil {
		t.Fatalf("a read-only attach was refused: %d %s", refused.StatusCode, refused.Body)
	}
	tm := &term{t: t, conn: conn}
	if code := tm.closeCode(5 * time.Second); code != websocket.StatusCode(protocol.CloseMachineUnreachable) {
		t.Errorf("close code = %d, want %d", code, protocol.CloseMachineUnreachable)
	}
	// A relay that nobody opened leaves desired state.
	if relays := m.desired().Relays; len(relays) != 0 {
		t.Errorf("an expired relay is still in desired state: %+v", relays)
	}

	// The machine stops answering heartbeats: nothing can be attached to it.
	time.Sleep(10 * time.Millisecond)
	if _, err := e.st.MarkUnreachable(e.ctx(), time.Millisecond); err != nil {
		t.Fatal(err)
	}
	refused = owner.dialRefused("an attach to an unreachable machine", attachPath(observed, protocol.AttachParams{Cols: 80, Rows: 24, ReadOnly: true}))
	if refused.StatusCode != http.StatusConflict || refused.code() != protocol.CodeMachineUnreachable {
		t.Errorf("an unreachable machine: %d %s", refused.StatusCode, refused.Body)
	}
}

func (m *machine) desired() protocol.DesiredState {
	m.e.t.Helper()
	d, err := m.client.Desired(m.e.ctx(), m.epoch, 0)
	if err != nil {
		m.e.t.Fatal(err)
	}
	return d
}

// relayCapWait is how long a relay that atcd never opens holds its place in the limit tests. Such a relay is
// released when its wait ends, so a wait shorter than the test lets a later attach in under the limit; the console's
// close ends the waits when the test is over.
const relayCapWait = time.Hour

func TestASessionHoldsAtMostFourAttachRelays(t *testing.T) {
	e := newEnv(t, terminal.WithOpenWait(relayCapWait))
	m := pendingMachine(t, e, "beta")
	owner := e.owner()
	lane := observedLane(t, m, 4242)
	p := protocol.AttachParams{Cols: 80, Rows: 24, ReadOnly: true}
	for i := range protocol.MaxAttachPerSession {
		if conn, refused := owner.dial(attachPath(lane, p)); conn == nil {
			t.Fatalf("attach %d refused: %d %s", i+1, refused.StatusCode, refused.Body)
		}
	}
	refused := owner.dialRefused("the fifth attach", attachPath(lane, p))
	if refused.StatusCode != http.StatusConflict || refused.code() != protocol.CodeTooManyRelays {
		t.Errorf("the fifth attach: %d %s", refused.StatusCode, refused.Body)
	}
	if relays := m.desired().Relays; len(relays) != protocol.MaxAttachPerSession {
		t.Errorf("desired state holds %d relays, want %d", len(relays), protocol.MaxAttachPerSession)
	}
}

func TestAMachineHoldsAtMostSixteenRelays(t *testing.T) {
	e := newEnv(t, terminal.WithOpenWait(relayCapWait))
	m := pendingMachine(t, e, "beta")
	owner := e.owner()
	p := protocol.AttachParams{Cols: 80, Rows: 24, ReadOnly: true}
	for i := range protocol.MaxRelaysPerMachine {
		lane := observedLane(t, m, 5000+i)
		if conn, refused := owner.dial(attachPath(lane, p)); conn == nil {
			t.Fatalf("attach %d refused: %d %s", i+1, refused.StatusCode, refused.Body)
		}
	}
	lane := observedLane(t, m, 6000)
	refused := owner.dialRefused("the seventeenth relay", attachPath(lane, p))
	if refused.StatusCode != http.StatusConflict || refused.code() != protocol.CodeTooManyRelays {
		t.Errorf("the seventeenth relay: %d %s", refused.StatusCode, refused.Body)
	}
}

// a daemon played by hand: the relay route, with a script of what atcd sends.
func TestTheRelayRouteJoinsLabdsSocketToTheBrowsersAndEndsAsLabdSays(t *testing.T) {
	e := newEnv(t)
	m := pendingMachine(t, e, "beta")
	other := pendingMachine(t, e, "alpha")
	owner := e.owner()
	lane := observedLane(t, m, 4242)

	// The browser asks, and the relay is in the machine's desired state for the machine and nobody else.
	conn, refused := owner.dial(attachPath(lane, protocol.AttachParams{Cols: 90, Rows: 25, ReadOnly: false, Confirmed: true}))
	if conn == nil {
		t.Fatalf("attach refused: %d %s", refused.StatusCode, refused.Body)
	}
	tm := &term{t: t, conn: conn}
	var item protocol.RelayItem
	waitFor(t, "the relay in desired state", func() bool {
		relays := m.desired().Relays
		if len(relays) != 1 {
			return false
		}
		item = relays[0]
		return true
	})
	if item.Kind != protocol.RelayAttach || item.LaneID != lane || item.Generation != 1 || item.TmuxTarget != "main:@1.%1" ||
		item.TmuxSocket != "/tmp/tmux-1000/default" || item.TmuxConsole || item.ReadOnly || item.Cols != 90 || item.Rows != 25 ||
		item.ExpiresAt <= time.Now().UnixMilli() {
		t.Errorf("relay item = %+v", item)
	}
	if relays := other.desired().Relays; len(relays) != 0 {
		t.Errorf("another machine was asked for the relay: %+v", relays)
	}
	if err := item.Validate(); err != nil {
		t.Errorf("the console sent an item atcd refuses: %v", err)
	}

	// Another machine cannot take the relay, and a stale epoch cannot either.
	if c, err := other.client.DialRelay(e.ctx(), other.epoch, item.RelayID); err == nil {
		_ = c.CloseNow()
		t.Error("another machine opened the relay")
	} else if !protocol.IsCode(err, protocol.CodeNotFound) {
		t.Errorf("another machine: %v", err)
	}
	if c, err := m.client.DialRelay(e.ctx(), m.epoch+3, item.RelayID); err == nil {
		_ = c.CloseNow()
		t.Error("a stale epoch opened the relay")
	} else if !protocol.IsCode(err, protocol.CodeStaleEpoch) {
		t.Errorf("stale epoch: %v", err)
	}
	if _, err := m.client.DialRelay(e.ctx(), m.epoch, protocol.NewULID()); !protocol.IsCode(err, protocol.CodeNotFound) {
		t.Errorf("an unknown relay: %v", err)
	}

	// The machine opens it. The item leaves desired state, and a second dial is refused.
	daemon, err := m.client.DialRelay(e.ctx(), m.epoch, item.RelayID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = daemon.CloseNow() })
	if relays := m.desired().Relays; len(relays) != 0 {
		t.Errorf("an opened relay is still in desired state: %+v", relays)
	}
	if _, err := m.client.DialRelay(e.ctx(), m.epoch, item.RelayID); !protocol.IsCode(err, protocol.CodeNotFound) {
		t.Errorf("a second dial: %v", err)
	}

	// Bytes go both ways, and a resize frame reaches atcd as it was sent.
	if err := daemon.Write(e.ctx(), websocket.MessageBinary, []byte("screen from atcd")); err != nil {
		t.Fatal(err)
	}
	if !tm.until("screen from atcd", 5*time.Second) {
		t.Fatalf("the browser did not get atcd's bytes: %q", tm.seen.String())
	}
	tm.send("keys from the browser")
	kind, got, err := readWithin(daemon, 5*time.Second)
	if err != nil || kind != websocket.MessageBinary || string(got) != "keys from the browser" {
		t.Errorf("atcd got %v %q, %v", kind, got, err)
	}
	tm.resize(130, 45)
	kind, got, err = readWithin(daemon, 5*time.Second)
	if err != nil || kind != websocket.MessageText || string(got) != `{"type":"resize","cols":130,"rows":45}` {
		t.Errorf("atcd got %v %q, %v", kind, got, err)
	}
	// A resize outside the limits and a frame the browser may not send reach nobody.
	_ = tm.conn.Write(e.ctx(), websocket.MessageText, []byte(`{"type":"resize","cols":1,"rows":1}`))
	_ = tm.conn.Write(e.ctx(), websocket.MessageText, []byte(`{"type":"input","req_id":"x","text":"rm -rf"}`))
	tm.send("after the refused frames")
	kind, got, err = readWithin(daemon, 5*time.Second)
	if err != nil || kind != websocket.MessageBinary || string(got) != "after the refused frames" {
		t.Errorf("atcd got %v %q, %v: the console forwarded a frame it must drop", kind, got, err)
	}

	// atcd ends the attach because the session ended, and the browser is told with 4409.
	exit, err := protocol.EncodeFrame(protocol.NewExit(protocol.ExitSessionEnded, ""))
	if err != nil {
		t.Fatal(err)
	}
	if err := daemon.Write(e.ctx(), websocket.MessageText, exit); err != nil {
		t.Fatal(err)
	}
	if code := tm.closeCode(5 * time.Second); code != websocket.StatusCode(protocol.CloseSessionEnded) {
		t.Errorf("the browser's socket closed with %d, want %d", code, protocol.CloseSessionEnded)
	}
}

func readWithin(conn *websocket.Conn, limit time.Duration) (websocket.MessageType, []byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	return conn.Read(ctx)
}

func TestAReadOnlyViewerCannotTypeAndEveryEndOfAnAttachHasItsCloseCode(t *testing.T) {
	cases := []struct {
		name string
		exit string
		want int
	}{
		{"the owner detached", protocol.ExitDetached, protocol.CloseNormal},
		{"the session ended", protocol.ExitSessionEnded, protocol.CloseSessionEnded},
		{"the session was not found", protocol.ExitNotFound, protocol.CloseSessionEnded},
		{"atcd could not start the client", protocol.ExitError, protocol.CloseRelayFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			m := pendingMachine(t, e, "beta")
			owner := e.owner()
			lane := observedLane(t, m, 4242)
			conn, refused := owner.dial(attachPath(lane, protocol.AttachParams{Cols: 80, Rows: 24, ReadOnly: true}))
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
			if !item.ReadOnly {
				t.Errorf("a read-only attach asks atcd for a client without -r: %+v", item)
			}
			daemon, err := m.client.DialRelay(e.ctx(), m.epoch, item.RelayID)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = daemon.CloseNow() })

			// A read-only viewer's keystrokes are dropped by the console, before atcd.
			tm.send("typed by a read-only viewer")
			tm.resize(100, 30)
			kind, got, err := readWithin(daemon, 5*time.Second)
			if err != nil || kind != websocket.MessageText || string(got) != `{"type":"resize","cols":100,"rows":30}` {
				t.Fatalf("atcd got %v %q, %v: the read-only viewer's keys were not dropped", kind, got, err)
			}
			exit, _ := protocol.EncodeFrame(protocol.NewExit(tc.exit, ""))
			if err := daemon.Write(e.ctx(), websocket.MessageText, exit); err != nil {
				t.Fatal(err)
			}
			if code := tm.closeCode(5 * time.Second); code != websocket.StatusCode(tc.want) {
				t.Errorf("close code = %d, want %d", code, tc.want)
			}
		})
	}
}

func TestClosingTheBrowserClosesLabdsSocketWith1000AndFreesTheRelay(t *testing.T) {
	e := newEnv(t)
	m := pendingMachine(t, e, "beta")
	owner := e.owner()
	lane := observedLane(t, m, 4242)
	conn, _ := owner.dial(attachPath(lane, protocol.AttachParams{Cols: 80, Rows: 24, ReadOnly: true}))
	if conn == nil {
		t.Fatal("attach refused")
	}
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

	if err := conn.Close(websocket.StatusNormalClosure, ""); err != nil {
		t.Logf("close: %v", err)
	}
	_, _, err = readWithin(daemon, 5*time.Second)
	if code := websocket.CloseStatus(err); code != websocket.StatusNormalClosure {
		t.Errorf("atcd's socket closed with %d (%v), want 1000", code, err)
	}
	// The slot is free again: the session may hold four attaches once more.
	for i := range protocol.MaxAttachPerSession {
		if c, refused := owner.dial(attachPath(lane, protocol.AttachParams{Cols: 80, Rows: 24, ReadOnly: true})); c == nil {
			t.Fatalf("attach %d refused after the first closed: %d %s", i+1, refused.StatusCode, refused.Body)
		}
	}
}

func TestRevokingAMachineClosesItsViewers(t *testing.T) {
	e := newEnv(t)
	m := pendingMachine(t, e, "beta")
	owner := e.owner()
	lane := observedLane(t, m, 4242)
	conn, _ := owner.dial(attachPath(lane, protocol.AttachParams{Cols: 80, Rows: 24, ReadOnly: true}))
	if conn == nil {
		t.Fatal("attach refused")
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
	go func() { _, _, _ = daemon.Read(context.Background()) }()

	if r := owner.post("/v1/machines/"+m.id+"/revoke", nil); r.StatusCode != http.StatusOK {
		t.Fatalf("revoke = %d %s", r.StatusCode, r.Body)
	}
	if code := tm.closeCode(5 * time.Second); code != websocket.StatusCode(protocol.CloseRelayFailed) {
		t.Errorf("close code = %d, want %d", code, protocol.CloseRelayFailed)
	}
}

func TestALabdThatDropsItsSocketMakesTheBrowserHear4000(t *testing.T) {
	e := newEnv(t)
	m := pendingMachine(t, e, "beta")
	owner := e.owner()
	lane := observedLane(t, m, 4242)
	conn, _ := owner.dial(attachPath(lane, protocol.AttachParams{Cols: 80, Rows: 24, ReadOnly: true}))
	if conn == nil {
		t.Fatal("attach refused")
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
	// atcd restarts: its socket ends with no exit frame.
	_ = daemon.CloseNow()
	if code := tm.closeCode(5 * time.Second); code != websocket.StatusCode(protocol.CloseRelayFailed) {
		t.Errorf("close code = %d, want %d", code, protocol.CloseRelayFailed)
	}
}

func TestARelayThatLabdLetsPingsGoUnansweredEndsWith4504(t *testing.T) {
	e := newEnv(t, terminal.WithKeepalive(100*time.Millisecond, 300*time.Millisecond))
	m := pendingMachine(t, e, "beta")
	owner := e.owner()
	lane := observedLane(t, m, 4242)
	conn, _ := owner.dial(attachPath(lane, protocol.AttachParams{Cols: 80, Rows: 24, ReadOnly: true}))
	if conn == nil {
		t.Fatal("attach refused")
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
	// An atcd that is there and never reads its socket answers no ping: a laptop that went to sleep.
	daemon, err := m.client.DialRelay(e.ctx(), m.epoch, item.RelayID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = daemon.CloseNow() })
	if code := tm.closeCode(10 * time.Second); code != websocket.StatusCode(protocol.CloseMachineUnreachable) {
		t.Errorf("close code = %d, want %d", code, protocol.CloseMachineUnreachable)
	}
}

func TestTheConsoleShuttingDownDropsEverySocketAndDoesNotLeakTheRelay(t *testing.T) {
	e := newEnv(t)
	m := pendingMachine(t, e, "beta")
	owner := e.owner()
	lane := observedLane(t, m, 4242)
	conn, _ := owner.dial(attachPath(lane, protocol.AttachParams{Cols: 80, Rows: 24, ReadOnly: true}))
	if conn == nil {
		t.Fatal("attach refused")
	}
	tm := &term{t: t, conn: conn}
	waitFor(t, "the relay", func() bool { return len(m.desired().Relays) == 1 })
	e.con.Close()
	if code := tm.closeCode(5 * time.Second); code != websocket.StatusGoingAway {
		t.Errorf("close code = %d, want %d (going away)", code, websocket.StatusGoingAway)
	}
}
