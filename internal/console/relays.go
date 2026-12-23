package console

import (
	"net/http"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// RelayClaimer is a module that asks atcd for relays (worker-protocol.md, "On-demand relay WebSocket"): the terminal
// module's attach and pane relays, the work module's work relays. The console owns the one route atcd dials, and
// hands each socket to the module that reserved the relay.
type RelayClaimer interface {
	// ClaimRelay answers how to attach atcd's socket to the relay relayID of machineID, and false when the module
	// did not ask for that relay, or it is opened, over or expired.
	ClaimRelay(machineID, relayID string) (attach func(*websocket.Conn) bool, ok bool)
}

// relayRoute is `GET /v1/machines/{id}/relays/{relay_id}` with the machine's credential and epoch and the
// subprotocol lab.relay.v1. It answers 101, or 404 not_found for a relay no module claims (unknown, expired or
// taken), and 409 stale_epoch for an old epoch, which the gate of the route answers before this runs.
func (c *Console) relayRoute(w http.ResponseWriter, r *http.Request, machine store.Machine) error {
	var attach func(*websocket.Conn) bool
	for _, claimer := range c.claimers {
		if a, ok := claimer.ClaimRelay(machine.ID, r.PathValue("relay_id")); ok {
			attach = a
			break
		}
	}
	if attach == nil {
		return protocol.NewError(protocol.CodeNotFound, "no such relay")
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
	// The daemon routes ask for no Origin: atcd is no browser. The Bearer credential is the gate.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols: []string{protocol.SubprotocolRelay}, InsecureSkipVerify: true,
	})
	if err != nil {
		// Accept answered the failed upgrade itself.
		return nil
	}
	conn.SetReadLimit(protocol.MaxRelayMessageBytes)
	if conn.Subprotocol() != protocol.SubprotocolRelay {
		_ = conn.Close(websocket.StatusProtocolError, "the relay socket speaks "+protocol.SubprotocolRelay)
		return nil
	}
	if !attach(conn) {
		// Another dial won, or the viewer left while the upgrade ran.
		_ = conn.Close(websocket.StatusCode(protocol.CloseRelayFailed), "the relay is gone")
	}
	return nil
}
