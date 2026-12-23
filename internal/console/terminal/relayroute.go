package terminal

import (
	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/console"
)

var _ console.RelayClaimer = (*Module)(nil)

// ClaimRelay hands atcd's socket to the attach or pane relay the module asked for (worker-protocol.md, "On-demand
// relay WebSocket"). A relay that is unknown, of another machine, opened, over or expired is not the module's.
func (m *Module) ClaimRelay(machineID, relayID string) (func(*websocket.Conn) bool, bool) {
	rel, err := m.claim(machineID, relayID)
	if err != nil {
		return nil, false
	}
	return rel.attach, true
}
