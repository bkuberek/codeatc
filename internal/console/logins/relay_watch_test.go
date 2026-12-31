package logins_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/logins"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// The watch poll is an hour in this rig. No heartbeat or polling Desired call can deliver this relay.
//
// The test measures nothing against the clock: the sign-in's open wait is an hour too, so the login cannot fail
// before the machine dials, and the test waits on the hint itself under the test's own context. A slow machine
// makes it slow, never red; a lost hint leaves it waiting until go test's -timeout names the stuck goroutines. The
// watch therefore uses its own client with an hour's idle limit: the default (protocol.WatchDeadAfter) would close the
// hints after 45 seconds of silence and fail the test on a clock after all.
func TestASignInRelayWakesTheMachineWithoutAHeartbeat(t *testing.T) {
	r := newRig(t, logins.WithTiming(time.Hour, 20*time.Second, time.Hour, 5*time.Second))
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the console's log:\n%s", r.log.String())
		}
	})
	m := r.machine("beta", protocol.FeatureProviderLogin)
	m.beat(signedOut(protocol.ProviderClaude))
	ctx := t.Context()
	before, err := m.client.Desired(ctx, m.epoch, 0)
	if err != nil {
		t.Fatal(err)
	}
	watcher, err := link.New(link.ServerLink{URL: r.srv.URL}, link.WithWatchIdle(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(watcher.Close)
	hints, err := watcher.WithIdentity(m.id, m.credential).Watch(ctx, m.epoch, before.Rev)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	status, body := r.do(http.MethodPost, "/v1/machines/beta/logins", map[string]any{"provider": "claude", "confirm": true})
	if status != http.StatusCreated {
		t.Fatalf("start = %d %s", status, body)
	}
	rev, ok := <-hints
	if !ok || rev <= before.Rev {
		t.Fatalf("hint = %d, open = %v: the sign-in did not push a watch hint", rev, ok)
	}
	desired, err := m.client.Desired(ctx, m.epoch, before.Rev)
	if err != nil {
		t.Fatal(err)
	}
	if len(desired.Relays) != 1 || desired.Relays[0].Kind != protocol.RelayLogin {
		t.Fatalf("desired relays = %+v", desired.Relays)
	}
	conn, err := m.client.DialRelay(ctx, m.epoch, desired.Relays[0].RelayID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.CloseNow() }()
	t.Logf("sign-in request through watch hint, desired state and relay open: %s", time.Since(started))
}
