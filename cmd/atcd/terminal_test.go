package main

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon/discover"
	"github.com/bkuberek/codeatc/internal/daemon/terminal"
	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// The terminal handler of `atcd run` tells the discovery source of its launches through launchNotes. The effect on
// binding is proven in internal/integration; this is the wiring: discovery is what terminal.Discovery asks for,
// and a launch passes through it.
func TestLaunchNotesAreTheDiscoveryOfTheTerminalHandler(t *testing.T) {
	source, err := discover.New(discovery.Config{Home: t.TempDir(), StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	var launches terminal.Discovery = launchNotes{source}
	launches.NoteLaunch(terminal.Launch{
		LaneID: "lane", Generation: 1, Provider: protocol.ProviderClaude, ProviderSessionID: "id", PID: 1, ProcessStartedAt: 2,
	})
	if terminalHandler(nil, launches) == nil || terminalHandler(nil, nil) == nil {
		t.Error("no terminal handler")
	}
}

// A resume launch asks atcd's discovery whether a live session holds the conversation: the source is a
// terminal.Conversations, and a live row of the provider with the ID holds it.
func TestTheDiscoverySourceAnswersWhoHoldsAConversation(t *testing.T) {
	source, err := discover.New(discovery.Config{Home: t.TempDir(), StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	var notes terminal.Discovery = launchNotes{source}
	if _, ok := notes.(terminal.Conversations); !ok {
		t.Fatal("launchNotes does not answer who holds a conversation")
	}
	rows := []protocol.SessionRow{
		{LaneID: "ended", Provider: protocol.ProviderClaude, ProviderSessionID: "a", State: protocol.StateEnded},
		{LaneID: "codex", Provider: protocol.ProviderCodex, ProviderSessionID: "a", State: protocol.StateIdle},
		{LaneID: "live", Provider: protocol.ProviderClaude, ProviderSessionID: "a", State: protocol.StateWorking},
	}
	if lane, held := conversationHolder(rows, protocol.ProviderClaude, "a"); !held || lane != "live" {
		t.Errorf("holder = %q, %v", lane, held)
	}
	if _, held := conversationHolder(rows, protocol.ProviderClaude, "b"); held {
		t.Error("an unknown conversation is held")
	}
	if _, held := conversationHolder(rows, protocol.ProviderClaude, ""); held {
		t.Error("no ID is held")
	}
}
