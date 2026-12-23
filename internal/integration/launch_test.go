package integration

import (
	"encoding/json"
	"testing"

	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// A managed Claude session has no registry file and no transcript yet when it starts. Told of the launch, atcd
// binds it to the session ID that was passed with --session-id, with method flag, without waiting for the
// registry (session-discovery.md, "Merge algorithm"; terminal.md, "Launch flow").
func TestAManagedLaunchBindsByTheFlagBeforeTheRegistryFileExists(t *testing.T) {
	m := newMachine(t, "gamma")
	a := m.tmux.start("managed", "claude", nil)
	m.track(a)
	m.startLabd()

	const sessionID = "7d2c1f4e-3a5b-4c6d-8e9f-0a1b2c3d4e5f"
	m.source.NoteLaunch(discovery.Launch{
		Provider: protocol.ProviderClaude, ProviderSessionID: sessionID,
		PID: a.proc.PID, ProcessStartedAt: a.proc.StartedAt(),
	})

	var bound protocol.ProviderSessionBound
	eventually(t, "the managed session to bind by its launch", func() bool {
		for _, view := range m.owner.sessions() {
			if view.PID == nil || *view.PID != a.proc.PID {
				continue
			}
			for _, event := range m.owner.events(protocol.EventSessionProviderSessionBound, view.LaneID) {
				if err := json.Unmarshal(event.Data, &bound); err != nil {
					t.Fatal(err)
				}
				return true
			}
		}
		return false
	})
	if bound.Method != protocol.BindFlag || bound.ProviderSessionID != sessionID {
		t.Errorf("bound %q by %q, want %q by %q", bound.ProviderSessionID, bound.Method, sessionID, protocol.BindFlag)
	}
}
