package logins_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The watch poll is an hour in this rig. No heartbeat or polling Desired call can deliver this relay.
func TestASignInRelayWakesTheMachineWithoutAHeartbeat(t *testing.T) {
	r := newRig(t)
	m := r.machine("beta", protocol.FeatureProviderLogin)
	m.beat(signedOut(protocol.ProviderClaude))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	before, err := m.client.Desired(ctx, m.epoch, 0)
	if err != nil {
		t.Fatal(err)
	}
	hints, err := m.client.Watch(ctx, m.epoch, before.Rev)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	status, body := r.do(http.MethodPost, "/v1/machines/beta/logins", map[string]any{"provider": "claude", "confirm": true})
	if status != http.StatusCreated {
		t.Fatalf("start = %d %s", status, body)
	}
	select {
	case rev, ok := <-hints:
		if !ok || rev <= before.Rev {
			t.Fatalf("hint = %d, open = %v", rev, ok)
		}
	case <-ctx.Done():
		t.Fatal("the sign-in did not push a watch hint")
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
