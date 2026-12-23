package terminal_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// After the upgrade atcd manages the sessions that labd launched on the old console server, lab-console, which is
// here a disposable socket: it adopts a lab-<lane> session under its handle's atc- name on that server, and stops
// it there, and it never starts anything on it (deployment.md, "Old tmux socket").
func TestAtcdManagesTheSessionsALabdLaunchedOnTheOldServer(t *testing.T) {
	labd := newRig(t)
	rp := labd.newRepo("demo")
	item := labd.legacyItem(rp)
	old := "lab-" + strings.ToLower(item.LaneID)
	started := labd.launchedAs(item, old)

	// atcd starts on the same state with a server of its own; labd's server is its old one.
	labd.cfg.LegacySocketName, labd.cfg.SocketName = labd.socket, labd.socket+"-new"
	r := newRigOn(t, labd)
	own, err := tmux.NewConsole(tmux.Options{SocketName: r.cfg.SocketName})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = own.KillServer(ctx)
		_ = os.Remove(filepath.Join("/tmp", fmt.Sprintf("tmux-%d", os.Getuid()), r.cfg.SocketName))
	})

	r.applyRenames(5, renameItem(item, "atc-demo-worker-4"))
	waitFor(t, "the session on the old server to take its atc- name", func() bool { return r.named(item.LaneID, "atc-demo-worker-4") })
	pane, err := r.console.Pane(context.Background(), "atc-demo-worker-4")
	if err != nil || pane.Dead || pane.PID != started.PID {
		t.Errorf("the process did not survive the rename: %+v, %v", pane, err)
	}

	r.applyStop(stopItem(item, started, protocol.StopGraceful))
	stopped := decode[protocol.SessionStopped](t, r.waitEvent(protocol.EventSessionStopped, 1))
	if stopped.EndReason != protocol.EndStopped {
		t.Errorf("session.stopped = %+v", stopped)
	}
	waitFor(t, "the session to be closed on the old server", func() bool {
		_, ok := r.laneSession(item.LaneID)
		return !ok
	})
	if sessions, err := own.ListSessions(context.Background()); len(sessions) != 0 || err != nil && !errors.Is(err, tmux.ErrNotFound) {
		t.Errorf("atcd's own server holds %v (%v)", sessions, err)
	}
}

// The browser's terminal reaches a session that labd launched on the old server: the attach relay finds it by its
// lane there, attaches a client to the old server, and the owner's typing reaches its pane (deployment.md, "Old tmux
// socket"). Before the fix the client was built for atcd's own server, which holds no such session.
func TestAnAttachRelayReachesASessionOnTheOldServer(t *testing.T) {
	labd, stub, rp := relayRig(t)
	item := labd.legacyItem(rp)
	started := labd.launchedAs(item, "lab-"+strings.ToLower(item.LaneID))

	labd.cfg.LegacySocketName, labd.cfg.SocketName = labd.socket, labd.socket+"-new"
	r := newRigOn(t, labd)
	r.host.mu.Lock()
	r.host.relayTo = stub.wsURL()
	r.host.mu.Unlock()
	own, err := tmux.NewConsole(tmux.Options{SocketName: r.cfg.SocketName})
	if err != nil {
		t.Fatal(err)
	}
	// atcd's own server runs a session of its own, as it does after its first launch.
	if _, err := own.Open(context.Background(), tmux.PaneSpec{Name: "atc-other", Dir: labd.home, Command: []string{"sleep", "300"}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = own.KillServer(ctx)
	})

	relay := r.relayItem(protocol.RelayAttach, item, started)
	r.applyRelay(relay)
	tm := &terminalOf{t: t, conn: stub.accepted(t, relay.RelayID)}
	if !tm.until("fake claude ready", 10*time.Second) {
		t.Fatalf("the attach did not reach the old server's session: %q", tm.seen.String())
	}
	tm.send("one\r")
	if !tm.until("echo: one", 10*time.Second) {
		t.Fatalf("the typed line did not reach the pane: %q", tm.seen.String())
	}
}
