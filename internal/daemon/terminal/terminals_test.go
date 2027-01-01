package terminal_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func shellRig(t *testing.T) (*rig, *atomic.Int64) {
	return shellRigWith(t, terminal.Timing{})
}

// shellRigWith is shellRig with the handler's timing.
func shellRigWith(t *testing.T, timing terminal.Timing) (*rig, *atomic.Int64) {
	return bindShellRig(t, newRig(t, func(o *rigOptions) { o.noBind = true; o.timing = timing }), "echo ready-$ATC_MACHINE-$ATC_TERMINAL_ID")
}

// bindShellRig gives an unbound rig a login shell that runs the line, then an interactive shell, and binds it.
func bindShellRig(t *testing.T, r *rig, line string) (*rig, *atomic.Int64) {
	clock := &atomic.Int64{}
	clock.Store(time.Now().UnixMilli())
	r.cfg.Now = func() time.Time { return time.UnixMilli(clock.Load()) }

	path := filepath.Join(r.bin, "login")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n[ \"$1\" = -l ] || exit 1\n"+line+"\nexec /bin/sh -i\n"), 0700); err != nil {
		t.Fatal(err)
	}
	r.cfg.Run = func(_ context.Context, name string, _ ...string) ([]byte, error) {
		switch name {
		case "dscl":
			return []byte("UserShell: " + path), nil
		case "getent":
			return []byte("test:x:1:1::/tmp:" + path), nil
		}
		return nil, nil
	}
	r.handler = terminal.New(r.cfg)
	if err := r.handler.Bind(r.ctx, r.host); err != nil {
		t.Fatal(err)
	}
	return r, clock
}

func shellItem() protocol.TerminalItem {
	now := time.Now()
	return protocol.TerminalItem{TerminalID: protocol.NewULID(), RequestedAt: now.UnixMilli(), ExpiresAt: now.Add(2 * time.Minute).UnixMilli()}
}

func TestMachineTerminalFailures(t *testing.T) {
	r, _ := shellRig(t)
	for i, code := range []string{"open_expired", "cwd_missing", "shell_missing"} {
		item := shellItem()
		switch code {
		case "open_expired":
			item.ExpiresAt = 1
		case "cwd_missing":
			item.CWD = filepath.Join(r.home, "missing")
		case "shell_missing":
			if err := os.Remove(filepath.Join(r.bin, "login")); err != nil {
				t.Fatal(err)
			}
		}
		r.apply(protocol.DesiredState{Terminals: []protocol.TerminalItem{item}})
		if got := decode[protocol.TerminalOpenFailed](t, r.waitEvent(protocol.EventTerminalOpenFailed, i+1)); got.Code != code {
			t.Fatalf("got %v want %s", got, code)
		}
	}
}

func TestMachineTerminalLifecycle(t *testing.T) {
	for _, reason := range []string{"closed", "idle", "process_gone", "exited"} {
		t.Run(reason, func(t *testing.T) {
			r, clock := shellRig(t)
			item := shellItem()
			id := item.TerminalID
			desired := protocol.DesiredState{Terminals: []protocol.TerminalItem{item}}
			r.apply(desired)
			opened := decode[protocol.TerminalOpened](t, r.waitEvent(protocol.EventTerminalOpened, 1))
			name, _, _ := strings.Cut(opened.TmuxTarget, ":")
			waitFor(t, "login", func() bool { return r.screenHas(name, "ready-testbox-"+id) })
			if st, err := os.Stat(filepath.Join(r.state, "terminals.json")); err != nil || st.Mode().Perm() != 0600 {
				t.Fatal("missing or insecure ledger")
			}
			switch reason {
			case "closed":
				r = newRigOn(t, r)
				r.apply(desired)
				again := decode[protocol.TerminalOpened](t, r.waitEvent(protocol.EventTerminalOpened, 1))
				if again.PID != opened.PID {
					t.Fatal("duplicate shell")
				}
				r.apply(protocol.DesiredState{TerminalCloses: []protocol.TerminalCloseItem{{TerminalID: id, RequestedAt: clock.Load()}}})
			case "process_gone":
				if err := r.console.KillServer(r.ctx); err != nil {
					t.Fatal(err)
				}
				r.handler.TestReap()
			case "idle", "exited":
				stub := newConsoleStub(t)
				r.host.mu.Lock()
				r.host.relayTo = stub.wsURL()
				r.host.mu.Unlock()
				relay := protocol.RelayItem{RelayID: protocol.NewULID(), Kind: protocol.RelayAttach, TerminalID: id, TmuxConsole: true, TmuxSocket: r.socket, TmuxTarget: opened.TmuxTarget, Cols: 100, Rows: 30, ExpiresAt: item.ExpiresAt}
				r.applyRelay(relay)
				tm := &terminalOf{t: t, conn: stub.accepted(t, relay.RelayID)}
				if !tm.until("ready-testbox", 5*time.Second) {
					t.Fatal("no shell")
				}
				tm.send("echo $((123*321))\r")
				if !tm.until("39483", 5*time.Second) {
					t.Fatal("echo failed")
				}
				tm.sendFrame(protocol.NewResize(120, 40))
				waitFor(t, "resize", func() bool { return r.tmuxOut("list-clients", "-F", "#{client_width}x#{client_height}") == "120x40" })
				if reason == "idle" {
					clock.Add((25 * time.Hour).Milliseconds())
					r.handler.TestReap()
					if len(r.events.ofType(protocol.EventTerminalClosed)) != 0 {
						t.Fatal("closed attached shell")
					}
					_ = tm.conn.CloseNow()
					waitFor(t, "detach", func() bool { n, err := r.console.Clients(r.ctx, name); return err == nil && n == 0 })
					r.handler.TestReap()
				} else {
					tm.send("exit\r")
				}
			}
			if got := decode[protocol.TerminalClosed](t, r.waitEvent(protocol.EventTerminalClosed, 1)); got.Reason != reason {
				t.Fatalf("got %v", got)
			}
			r.handler.TestReap()
			if len(r.events.ofType(protocol.EventTerminalClosed)) != 1 {
				t.Fatal("duplicate close")
			}
		})
	}
}

func TestMachineTerminalPane(t *testing.T) {
	r, _ := shellRig(t)
	item := shellItem()
	r.apply(protocol.DesiredState{Terminals: []protocol.TerminalItem{item}})
	opened := decode[protocol.TerminalOpened](t, r.waitEvent(protocol.EventTerminalOpened, 1))
	stub := newConsoleStub(t)
	r.host.mu.Lock()
	r.host.relayTo = stub.wsURL()
	r.host.mu.Unlock()
	relay := protocol.RelayItem{
		RelayID: protocol.NewULID(), Kind: protocol.RelayPane, TerminalID: item.TerminalID,
		TmuxConsole: true, TmuxSocket: r.socket, TmuxTarget: opened.TmuxTarget, ExpiresAt: item.ExpiresAt,
	}
	r.applyRelay(relay)
	conn := stub.accepted(t, relay.RelayID)
	frames := readFrames(t, conn)
	tm := &terminalOf{t: t, conn: conn}
	tm.sendFrame(protocol.NewInput("echo", "echo $((42*42))", "Enter"))
	screen, ok := await(frames, 10*time.Second, func(f protocol.Screen) bool { return strings.Contains(f.Screen, "1764") })
	if !ok || screen.TerminalID != item.TerminalID || screen.LaneID != "" || screen.Generation != 0 {
		t.Fatal("missing terminal screen")
	}
	tm.sendFrame(protocol.NewScrollback("history", 30))
	if _, ok := await(frames, 10*time.Second, func(f protocol.ScrollbackResult) bool { return f.ReqID == "history" }); !ok {
		t.Fatal("no history")
	}
}

func TestMachineTerminalKeepsAgentRemainOnExit(t *testing.T) {
	r, _ := shellRig(t)
	agent := r.launchItem(r.newRepo("demo"))
	r.launched(agent)
	check := func(name, want string) {
		t.Helper()
		if got := r.tmuxOut("show-options", "-wAv", "-t", "="+name+":", "remain-on-exit"); got != want {
			t.Fatalf("remain-on-exit for %s = %q, want %q", name, got, want)
		}
	}
	check(agent.TmuxSession, "on")
	item := shellItem()
	r.apply(protocol.DesiredState{Terminals: []protocol.TerminalItem{item}})
	r.waitEvent(protocol.EventTerminalOpened, 1)
	check("term-"+strings.ToLower(item.TerminalID), "off")
	check(agent.TmuxSession, "on")
	if got := r.tmuxOut("show-options", "-wgv", "remain-on-exit"); got != "on" {
		t.Fatalf("global remain-on-exit = %q, want on", got)
	}
}
