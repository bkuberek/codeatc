package merge_test

import (
	"reflect"
	"testing"

	"github.com/bkuberek/codeatc/internal/discovery/claude"
	"github.com/bkuberek/codeatc/internal/discovery/merge"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// A Claude Code session's messaging details reach its row, with the setting that says whether it takes messages
// from other sessions when the registry names one (messaging.md, "Claude Code").
func TestMessagingOfAClaudeSessionCarriesTheInboundSetting(t *testing.T) {
	join := func(reg claude.Registry) *protocol.Messaging {
		sessions := merge.Join(merge.Input{
			Now: t0, Table: proc.NewTable([]proc.Proc{p(100, 1, "claude")}), Claude: []merge.ClaudeInput{{Proc: p(100, 1, "claude"), Registry: &reg}},
		})
		if len(sessions) != 1 {
			t.Fatalf("sessions = %d", len(sessions))
		}
		return sessions[0].Messaging
	}
	base := claude.Registry{PID: 100, SessionID: "s", CWD: "/x", Status: "idle", MessagingSocketPath: "/tmp/cc-socks/100.sock", PeerProtocol: 1}

	if got, want := join(base), (&protocol.Messaging{SocketPath: "/tmp/cc-socks/100.sock", PeerProtocol: 1}); !reflect.DeepEqual(got, want) {
		t.Errorf("a registry with no setting: %+v, want %+v", got, want)
	}
	for _, setting := range []string{"allow", "hold", "refuse"} {
		reg := base
		reg.CrossSessionInbound = setting
		if got := join(reg); got == nil || got.Inbound != setting || got.SocketPath != base.MessagingSocketPath {
			t.Errorf("a registry with %q: %+v", setting, got)
		}
	}
	// A registry with the setting and no socket still says so.
	reg := claude.Registry{PID: 100, SessionID: "s", CWD: "/x", Status: "idle", CrossSessionInbound: "refuse"}
	if got := join(reg); got == nil || got.Inbound != "refuse" || got.SocketPath != "" {
		t.Errorf("a registry with the setting and no socket: %+v", got)
	}
}
