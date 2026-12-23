package protocol_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestMachineTerminalTargets(t *testing.T) {
	id := protocol.NewULID()
	relay := protocol.RelayItem{RelayID: protocol.NewULID(), Kind: protocol.RelayPane, TerminalID: id, TmuxConsole: true, TmuxSocket: "atc-tower", TmuxTarget: "term-test:@0.%1", ExpiresAt: 10}
	if err := relay.Validate(); err != nil {
		t.Fatal(err)
	}
	relay.LaneID = protocol.NewULID()
	relay.Generation = 1
	state := protocol.DesiredState{
		Relays:         []protocol.RelayItem{relay},
		Terminals:      []protocol.TerminalItem{{TerminalID: id, CWD: "relative", RequestedAt: 1, ExpiresAt: 2}, {TerminalID: id, RequestedAt: 1, ExpiresAt: 2}},
		TerminalCloses: []protocol.TerminalCloseItem{{TerminalID: "bad", RequestedAt: 1}},
	}
	clean, dropped := state.Sanitize()
	if len(dropped) != 3 || len(clean.Terminals) != 1 || len(clean.TerminalCloses) != 0 || len(clean.Relays) != 0 {
		t.Fatal("invalid terminal items survived")
	}
	frame := protocol.Screen{Type: protocol.FrameScreen, TerminalID: id, Screen: "hello"}
	wire, err := protocol.EncodeFrame(frame)
	if err != nil || strings.Contains(string(wire), "lane_id") || strings.Contains(string(wire), "generation") {
		t.Fatal("terminal screen named a lane")
	}
	frame.Generation = 1
	if frame.Validate() == nil {
		t.Fatal("accepted terminal generation")
	}
}
