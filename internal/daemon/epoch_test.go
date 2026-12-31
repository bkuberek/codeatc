package daemon_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/fakeconsole"
	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestStaleEpochOpensANewSessionOnce(t *testing.T) {
	r := newRig(t)
	run := r.start()
	host := r.source.Host(t)
	eventually(t, "the first session", func() bool { return len(r.console.Sessions()) == 1 })

	// Another process opens the next epoch: this one is stale at its next call.
	r.console.BumpEpoch()
	eventually(t, "a second session", func() bool { return len(r.console.Sessions()) == 2 })
	eventually(t, "heartbeats of the new epoch", func() bool {
		beat, ok := lastBeat(r.console)
		return ok && beat.Epoch == r.console.Epoch()
	})

	// The new session works: events go up under it.
	events := emitStopped(t, host, 3)
	eventually(t, "events stored", func() bool { return r.console.HighWater() == 3 })
	assertStoredInOrder(t, r.console, events)
	if err := run.Stop(); err != nil {
		t.Fatalf("atcd ended with %v", err)
	}
}

func TestSecondStaleEpochWithinTheWindowExitsWithFour(t *testing.T) {
	r := newRig(t)
	run := r.start()
	eventually(t, "the first session", func() bool { return len(r.console.Sessions()) == 1 })
	r.console.BumpEpoch()
	eventually(t, "the second session", func() bool { return len(r.console.Sessions()) == 2 })
	// Another atcd of this machine is running: it takes the epoch again at once.
	r.console.BumpEpoch()

	err := run.Exited()
	if daemon.ExitCode(err) != daemon.ExitDuplicateProcess {
		t.Fatalf("atcd ended with %v (status %d), want status 4", err, daemon.ExitCode(err))
	}
	if !strings.Contains(err.Error(), "another atcd") {
		t.Fatalf("the message does not say why: %v", err)
	}
}

func TestStaleEpochAfterTheWindowOpensAnotherSession(t *testing.T) {
	r := newRig(t)
	clock := newFakeClock()
	run := r.start(func(c *daemon.Config) { c.Now = clock.Now })
	eventually(t, "the first session", func() bool { return len(r.console.Sessions()) == 1 })
	r.console.BumpEpoch()
	eventually(t, "the second session", func() bool { return len(r.console.Sessions()) == 2 })
	// The window is 60 s of the spec, 600 ms here: the clock moves past it.
	clock.Advance(daemon.Timing{Scale: scale}.D(protocol.StaleEpochWindow) + time.Millisecond)
	r.console.BumpEpoch()
	eventually(t, "a third session", func() bool { return len(r.console.Sessions()) == 3 })
	select {
	case err := <-run.done:
		t.Fatalf("atcd ended with %v", err)
	default:
	}
}

func TestProtocolTheConsoleDoesNotAcceptExitsWithThree(t *testing.T) {
	r := newRig(t)
	r.console.SetProtocol(5) // accepts 4 and 5
	run := r.start()
	err := run.Exited()
	if daemon.ExitCode(err) != daemon.ExitProtocol {
		t.Fatalf("atcd ended with %v (status %d), want status 3", err, daemon.ExitCode(err))
	}
	if !strings.Contains(err.Error(), "4 to 5") || !strings.Contains(err.Error(), "speaks 1") {
		t.Fatalf("the message does not name both versions: %v", err)
	}
}

func TestProtocolRefusedMidSessionExitsWithThree(t *testing.T) {
	r := newRig(t)
	run := r.start()
	eventually(t, "a session", func() bool { return len(r.console.Heartbeats()) > 0 })
	r.console.FailEvery(fakeconsole.RouteHeartbeat, protocol.UnsupportedProtocol(1, 4, 5))
	if err := run.Exited(); daemon.ExitCode(err) != daemon.ExitProtocol {
		t.Fatalf("atcd ended with %v, want status 3", err)
	}
}

func TestRefusedCredentialStopsEveryCallAndKeepsRunning(t *testing.T) {
	r := newRig(t)
	clock := newFakeClock()
	var calls callCounter
	run := r.start(func(c *daemon.Config) {
		c.Timing = c.Timing.WithTimer(clock.timer)
		c.Dial = calls.dial
	})
	host := r.source.Host(t)
	eventually(t, "a heartbeat", func() bool { return len(r.console.Heartbeats()) > 0 })
	r.console.RevokeMachine(r.identity.MachineID)

	// The next heartbeat is refused. The clock moves a heartbeat interval (1 s of the spec) at a time until it comes.
	interval := daemon.Timing{Scale: scale}.D(time.Second)
	eventually(t, "atcd to say so", func() bool {
		clock.Advance(interval)
		return strings.Contains(r.logs.String(), "machine credential refused: join again")
	})
	// The epoch has ended, and with it every timer but the poll for a new credential.
	eventually(t, "the poll for a new credential", func() bool { return clock.Pending() == 1 })
	// Every call stops: atcd starts none, whatever it has to say. The epoch's calls have all returned, so the count
	// is final; the console's own count is not, as a call cut short may still reach it.
	count := calls.started.Load
	before := count()
	emitStopped(t, host, 3)
	// Three polls (10 s each of the spec) go by with events to send.
	poll := daemon.Timing{Scale: scale}.D(10 * time.Second)
	for range 3 {
		made := clock.Made()
		clock.Advance(poll)
		clock.timerMade(t, made+1)
	}
	if got := count(); got != before {
		t.Fatalf("atcd called the console %d more times after its credential was refused", got-before)
	}
	select {
	case err := <-run.done:
		t.Fatalf("atcd ended with %v: it must keep running its sessions", err)
	default:
	}

	// The local socket still answers, and says what happened.
	status, err := localapi.NewClient(r.paths.Socket).Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if status.Console.State != localapi.LinkCredentialRefused || !strings.Contains(status.Console.Error, "join again") {
		t.Fatalf("status says %+v", status.Console)
	}
	if strings.Contains(mustJSON(status), r.credential) {
		t.Fatal("the status holds the credential")
	}
}

func TestJoiningAgainAfterARefusedCredentialStopsLabdForItsServiceManager(t *testing.T) {
	r := newRig(t)
	run := r.start()
	eventually(t, "a heartbeat", func() bool { return len(r.console.Heartbeats()) > 0 })
	r.console.RevokeMachine(r.identity.MachineID)
	eventually(t, "atcd to park", func() bool { return strings.Contains(r.logs.String(), "machine credential refused") })

	// The owner removes the two files and joins again, as the spec says.
	for _, path := range []string{r.paths.Identity, r.paths.Credential} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := daemon.Join(t.Context(), daemon.JoinOptions{
		JoinString: r.console.NewJoinString("gamma"), Name: "gamma", Paths: r.paths, Timing: daemon.Timing{Scale: scale},
	}); err != nil {
		t.Fatal(err)
	}
	// atcd ends cleanly, so that the service manager starts it with the new identity.
	if err := run.Exited(); err != nil {
		t.Fatalf("atcd ended with %v, want a clean exit", err)
	}
}

func TestJournalOfAnotherMachineIsMovedAside(t *testing.T) {
	r := newRig(t)
	// The journal of the machine that was revoked, with an event the console never got.
	seedForeignJournal(t, r.paths.Journal)
	r.start()
	host := r.source.Host(t)
	events := emitStopped(t, host, 2)
	eventually(t, "the new events stored", func() bool { return r.console.HighWater() == 2 })
	assertStoredInOrder(t, r.console, events)

	moved, err := filepath.Glob(r.paths.Journal + ".replaced-*")
	if err != nil || len(moved) == 0 {
		t.Fatalf("the old journal was not kept: %v %v", moved, err)
	}
}
